package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
)

var migrations = schema.GroupVersionResource{Group: "graft.atharvamhaske.dev", Version: "v1alpha1", Resource: "graftmigrations"}

type controller struct {
	resources, jobs dynamic.ResourceInterface
	image           string
}

type migrationSpec struct {
	Database   string   `json:"database"`
	Collection string   `json:"collection"`
	Table      string   `json:"table"`
	Mappings   []string `json:"mappings"`
	BatchRows  int64    `json:"batchRows"`
	Workers    int64    `json:"workers"`
	Reader     string   `json:"reader"`
	Online     bool     `json:"online"`
}

func main() {
	namespace, image := os.Getenv("POD_NAMESPACE"), os.Getenv("WORKER_IMAGE")
	if namespace == "" || image == "" {
		log.Fatal("POD_NAMESPACE and WORKER_IMAGE required")
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		log.Fatal(err)
	}
	config.Timeout = 30 * time.Second
	client, err := dynamic.NewForConfig(config)
	if err != nil {
		log.Fatal(err)
	}
	c := controller{
		resources: client.Resource(migrations).Namespace(namespace),
		jobs:      client.Resource(batch.SchemeGroupVersion.WithResource("jobs")).Namespace(namespace),
		image:     image,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		list, err := c.resources.List(ctx, meta.ListOptions{})
		if err != nil {
			log.Printf("list migrations: %v", err)
		} else {
			for i := range list.Items {
				item := &list.Items[i]
				if err := c.reconcile(ctx, item); err != nil {
					log.Printf("%s: %v", item.GetName(), err)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c controller) reconcile(ctx context.Context, m *unstructured.Unstructured) error {
	phase, _, err := unstructured.NestedString(m.Object, "status", "phase")
	if err != nil || m.GetDeletionTimestamp() != nil || phase == "Succeeded" || phase == "Failed" {
		return err
	}
	name := "graft-" + string(m.GetUID())
	job, err := c.jobs.Get(ctx, name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		desired, buildErr := workerJob(m, name, c.image)
		if buildErr != nil {
			return buildErr
		}
		job, err = c.jobs.Create(ctx, desired, meta.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if !meta.IsControlledBy(job, m) {
		return fmt.Errorf("job %s belongs to another owner", name)
	}
	var status batch.JobStatus
	if raw, ok := job.Object["status"].(map[string]any); ok {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &status); err != nil {
			return err
		}
	}
	next, message := jobPhase(status)
	if next == phase {
		return nil
	}
	m.Object["status"] = map[string]any{"phase": next, "jobName": name, "message": message}
	_, err = c.resources.UpdateStatus(ctx, m, meta.UpdateOptions{})
	return err
}

func jobPhase(status batch.JobStatus) (string, string) {
	for _, condition := range status.Conditions {
		if condition.Status != core.ConditionTrue {
			continue
		}
		switch condition.Type {
		case batch.JobComplete:
			return "Succeeded", condition.Message
		case batch.JobFailed:
			return "Failed", condition.Message
		}
	}
	if status.Active > 0 {
		return "Running", ""
	}
	return "Pending", ""
}

func workerJob(m *unstructured.Unstructured, name, image string) (*unstructured.Unstructured, error) {
	var spec migrationSpec
	fields, ok := m.Object["spec"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing migration spec")
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(fields, &spec); err != nil {
		return nil, err
	}
	if spec.Workers == 0 {
		spec.Workers = 1
	}
	if spec.Reader == "" {
		spec.Reader = "wire"
	}
	if spec.Reader != "wire" && (spec.Reader != "postgres" || !spec.Online) {
		return nil, fmt.Errorf("reader must be wire or, for online copies, postgres")
	}
	env := []core.EnvVar{
		{Name: "GRAFT_READER", Value: spec.Reader},
		{Name: "GRAFT_BATCH_ROWS", Value: strconv.FormatInt(spec.BatchRows, 10)},
		{Name: "GRAFT_WORKERS", Value: strconv.FormatInt(spec.Workers, 10)},
	}
	keys := []string{"FERRETDB_URI", "DATABASE_URL"}
	if spec.Online {
		keys = append(keys, "GRAFT_SOURCE_PG")
	}
	for _, key := range keys {
		env = append(env, core.EnvVar{Name: key, ValueFrom: &core.EnvVarSource{SecretKeyRef: &core.SecretKeySelector{
			LocalObjectReference: core.LocalObjectReference{Name: "graft-connections"}, Key: key,
		}}})
	}
	args := append([]string{spec.Database, spec.Collection, spec.Table}, spec.Mappings...)
	// Preserve literal field names through kubelet environment expansion.
	for i, arg := range args {
		args[i] = strings.ReplaceAll(arg, "$", "$$")
	}
	owner := meta.NewControllerRef(m, m.GroupVersionKind())
	owner.BlockOwnerDeletion = nil
	job := batch.Job{
		TypeMeta:   meta.TypeMeta{APIVersion: "batch/v1", Kind: "Job"},
		ObjectMeta: meta.ObjectMeta{Name: name, Namespace: m.GetNamespace(), OwnerReferences: []meta.OwnerReference{*owner}},
		Spec: batch.JobSpec{
			BackoffLimit: new(int32(2)),
			Template: core.PodTemplateSpec{Spec: core.PodSpec{
				AutomountServiceAccountToken: new(false), RestartPolicy: core.RestartPolicyNever,
				Containers: []core.Container{{
					Name: "graft", Image: image, ImagePullPolicy: core.PullIfNotPresent,
					Args: args, Env: env,
					SecurityContext: &core.SecurityContext{
						RunAsNonRoot: new(true), AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true),
						Capabilities:   &core.Capabilities{Drop: []core.Capability{"ALL"}},
						SeccompProfile: &core.SeccompProfile{Type: core.SeccompProfileTypeRuntimeDefault},
					},
				}},
			}},
		},
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&job)
	return &unstructured.Unstructured{Object: obj}, err
}
