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

type snapshotSpec struct {
	Action string `json:"action"`
	Name   string `json:"name"`
}

type migrationSpec struct {
	Snapshot   *snapshotSpec `json:"snapshot,omitempty"`
	Database   string        `json:"database"`
	Collection string        `json:"collection"`
	Table      string        `json:"table"`
	Mappings   []string      `json:"mappings"`
	Partitions int64         `json:"partitions"`
	BatchRows  int64         `json:"batchRows"`
	WorkerPods int64         `json:"workerPods,omitempty"`
	Workers    int64         `json:"workers"`
	Reader     string        `json:"reader"`
	Online     bool          `json:"online"`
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
	pods, _, err := unstructured.NestedInt64(m.Object, "spec", "workerPods")
	if err != nil {
		return err
	}
	jobs := []managedJob{{name: name}}
	if pods > 0 {
		jobs[0].role = "coordinator"
		jobs = append(jobs, managedJob{name: name + "-workers", role: "worker"})
	}
	for i := range jobs {
		if err := c.inspectJob(ctx, m, &jobs[i]); err != nil {
			return err
		}
	}
	next, message := jobs[0].phase, jobs[0].message
	if next != "Succeeded" {
		for i, job := range jobs {
			if job.phase == "Failed" {
				next, message = "Failed", job.name+": "+job.message
				if len(jobs) == 2 {
					if err := c.stopJob(ctx, jobs[1-i]); err != nil {
						return err
					}
				}
				break
			}
			if job.phase == "Running" {
				next = "Running"
			}
		}
	}
	if next != "Failed" && next != "Succeeded" {
		for _, job := range jobs {
			if job.object != nil {
				continue
			}
			desired, err := workerJob(m, job.name, c.image, job.role)
			if err != nil {
				return err
			}
			if _, err := c.jobs.Create(ctx, desired, meta.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
				return err
			}
		}
	}
	if next == phase {
		return nil
	}
	status := map[string]any{"phase": next, "jobName": name, "message": message}
	if pods > 0 {
		status["workerJobName"] = jobs[1].name
	}
	m.Object["status"] = status
	_, err = c.resources.UpdateStatus(ctx, m, meta.UpdateOptions{})
	return err
}

type managedJob struct {
	name, role, phase, message string
	object                     *unstructured.Unstructured
}

func (c controller) inspectJob(ctx context.Context, m *unstructured.Unstructured, j *managedJob) error {
	job, err := c.jobs.Get(ctx, j.name, meta.GetOptions{})
	if apierrors.IsNotFound(err) {
		j.phase = "Pending"
		return nil
	}
	if err != nil {
		return err
	}
	if !meta.IsControlledBy(job, m) {
		return fmt.Errorf("job %s belongs to another owner", j.name)
	}
	j.object = job
	var status batch.JobStatus
	if raw, ok := job.Object["status"].(map[string]any); ok {
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &status); err != nil {
			return err
		}
	}
	j.phase, j.message = jobPhase(status)
	return nil
}

func (c controller) stopJob(ctx context.Context, j managedJob) error {
	if j.object == nil || j.phase == "Succeeded" || j.phase == "Failed" {
		return nil
	}
	uid := j.object.GetUID()
	policy := meta.DeletePropagationBackground
	err := c.jobs.Delete(ctx, j.name, meta.DeleteOptions{Preconditions: &meta.Preconditions{UID: &uid}, PropagationPolicy: &policy})
	if apierrors.IsNotFound(err) {
		return nil
	}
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

func workerJob(m *unstructured.Unstructured, name, image, role string) (*unstructured.Unstructured, error) {
	var spec migrationSpec
	fields, ok := m.Object["spec"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("missing migration spec")
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(fields, &spec); err != nil {
		return nil, err
	}
	if _, ok := fields["partitions"]; !ok {
		spec.Partitions = 1
	}
	if spec.Partitions < 1 || spec.Partitions > 1024 {
		return nil, fmt.Errorf("partitions must be between 1 and 1024")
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
		{Name: "GRAFT_RUN_ID", Value: string(m.GetUID())},
		{Name: "GRAFT_READER", Value: spec.Reader},
		{Name: "GRAFT_PARTITIONS", Value: strconv.FormatInt(spec.Partitions, 10)},
		{Name: "GRAFT_BATCH_ROWS", Value: strconv.FormatInt(spec.BatchRows, 10)},
		{Name: "GRAFT_WORKERS", Value: strconv.FormatInt(spec.Workers, 10)},
	}
	if role != "" {
		if spec.Workers < 2 || spec.WorkerPods < 1 || spec.WorkerPods > spec.Workers || spec.Workers > 32 {
			return nil, fmt.Errorf("invalid distributed range or pod count")
		}
		env = append(env, core.EnvVar{Name: "GRAFT_ROLE", Value: role})
	}
	keys := []string{"FERRETDB_URI", "DATABASE_URL"}
	if spec.Online {
		keys = append(keys, "GRAFT_SOURCE_PG")
	}
	args := append([]string{spec.Database, spec.Collection, spec.Table}, spec.Mappings...)
	// Preserve literal field names through kubelet environment expansion.
	for i, arg := range args {
		args[i] = strings.ReplaceAll(arg, "$", "$$")
	}
	if snap := spec.Snapshot; snap != nil {
		if role != "" || spec.WorkerPods != 0 || spec.Online || spec.Workers != 1 || spec.Reader != "wire" || spec.Partitions != 1 || (spec.BatchRows != 0 && spec.BatchRows != 2000) {
			return nil, fmt.Errorf("snapshot requires default offline copy settings")
		}
		if snap.Name == "" || len(snap.Name) > 128 || strings.Trim(snap.Name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") != "" || strings.ContainsAny(snap.Name[:1], "-_") {
			return nil, fmt.Errorf("invalid snapshot name")
		}
		uri := "$(GRAFT_S3_ROOT)/" + snap.Name
		switch snap.Action {
		case "stage":
			if spec.Database == "" || spec.Collection == "" || spec.Table != "" || len(spec.Mappings) != 0 {
				return nil, fmt.Errorf("stage requires only a database and collection")
			}
			args = []string{"--stage-s3", args[0], args[1], uri}
			keys = []string{"FERRETDB_URI"}
		case "restore":
			if spec.Table == "" || spec.Database != "" || spec.Collection != "" {
				return nil, fmt.Errorf("restore requires a target table and optional mappings")
			}
			args = append([]string{"--restore-s3", uri}, args[2:]...)
			keys = []string{"DATABASE_URL"}
		default:
			return nil, fmt.Errorf("invalid snapshot action")
		}
		env = []core.EnvVar{{Name: "GRAFT_RUN_ID", Value: string(m.GetUID())}, {Name: "AWS_EC2_METADATA_DISABLED", Value: "true"}, {Name: "SSL_CERT_DIR", Value: "/etc/graft/certs"}}
		for _, key := range []string{"GRAFT_S3_ROOT", "AWS_REGION", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "GRAFT_S3_ENDPOINT"} {
			env = append(env, secretVar("graft-s3-"+snap.Action, key, key == "AWS_SESSION_TOKEN" || key == "GRAFT_S3_ENDPOINT"))
		}
	} else if spec.Database == "--stage-s3" || spec.Database == "--restore-s3" {
		return nil, fmt.Errorf("reserved database name")
	}
	for _, key := range keys {
		env = append(env, secretVar("graft-connections", key, false))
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
	if spec.Snapshot != nil {
		pod := &job.Spec.Template.Spec
		pod.Volumes = []core.Volume{{Name: "s3-ca", VolumeSource: core.VolumeSource{ConfigMap: &core.ConfigMapVolumeSource{LocalObjectReference: core.LocalObjectReference{Name: "graft-s3-ca"}, Optional: new(true)}}}}
		pod.Containers[0].VolumeMounts = []core.VolumeMount{{Name: "s3-ca", MountPath: "/etc/graft/certs", ReadOnly: true}}
	}
	if role == "worker" {
		labels := map[string]string{"graft.atharvamhaske.dev/worker-group": string(m.GetUID())}
		job.Spec.Template.Labels = labels
		job.Spec.Template.Spec.TopologySpreadConstraints = []core.TopologySpreadConstraint{{
			MaxSkew: 1, TopologyKey: core.LabelHostname, WhenUnsatisfiable: core.ScheduleAnyway,
			LabelSelector: &meta.LabelSelector{MatchLabels: labels},
		}}
		// Kubernetes counts failed pods across the entire Job.
		*job.Spec.BackoffLimit *= int32(spec.WorkerPods)
		job.Spec.Parallelism = new(int32(spec.WorkerPods))
		job.Spec.Completions = new(int32(spec.WorkerPods))
	}
	obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&job)
	return &unstructured.Unstructured{Object: obj}, err
}

func secretVar(secret, key string, optional bool) core.EnvVar {
	return core.EnvVar{Name: key, ValueFrom: &core.EnvVarSource{SecretKeyRef: &core.SecretKeySelector{
		LocalObjectReference: core.LocalObjectReference{Name: secret}, Key: key, Optional: &optional,
	}}}
}
