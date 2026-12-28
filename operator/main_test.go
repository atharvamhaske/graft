package main

import (
	"context"
	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"slices"
	"testing"
)

type store struct {
	dynamic.ResourceInterface
	job              *unstructured.Unstructured
	created, updates int
}

func (s *store) Get(_ context.Context, name string, _ meta.GetOptions, _ ...string) (*unstructured.Unstructured, error) {
	if s.job == nil {
		return nil, apierrors.NewNotFound(batch.Resource("jobs"), name)
	}
	return s.job, nil
}

func (s *store) Create(_ context.Context, job *unstructured.Unstructured, _ meta.CreateOptions, _ ...string) (*unstructured.Unstructured, error) {
	s.created++
	s.job = job
	return job, nil
}

func (s *store) UpdateStatus(_ context.Context, obj *unstructured.Unstructured, _ meta.UpdateOptions) (*unstructured.Unstructured, error) {
	s.updates++
	return obj, nil
}

func TestReconcile(t *testing.T) {
	m := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "graft.atharvamhaske.dev/v1alpha1", "kind": "GraftMigration",
		"metadata": map[string]any{"namespace": "lab", "name": "orders", "uid": "123"},
		"spec":     map[string]any{"database": "shop", "collection": "orders", "table": "$(DATABASE_URL)", "batchRows": int64(100), "mappings": []any{"qty:bigint"}},
	}}
	s := new(store)
	c := controller{resources: s, jobs: s, image: "worker:test"}
	for range 2 {
		if err := c.reconcile(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if s.created != 1 || s.updates != 1 || !meta.IsControlledBy(s.job, m) {
		t.Fatal("expected one owned Job and one status update")
	}
	containers, _, err := unstructured.NestedSlice(s.job.Object, "spec", "template", "spec", "containers")
	if err != nil || len(containers) != 1 {
		t.Fatal("missing worker", err)
	}
	args, _, err := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
	if err != nil || !slices.Equal(args, []string{"shop", "orders", "$$(DATABASE_URL)", "qty:bigint"}) {
		t.Fatal(args, err)
	}
	s.job.Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Complete", "status": "True"}}}
	if err := c.reconcile(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	s.job = nil
	if err := c.reconcile(t.Context(), m); err != nil || s.created != 1 || s.updates != 2 {
		t.Fatal("restarted terminal migration", err)
	}
}

func TestJobFailure(t *testing.T) {
	status := batch.JobStatus{Failed: 1}
	if phase, _ := jobPhase(status); phase == "Failed" {
		t.Fatal("failed before retries finished")
	}
	status.Conditions = []batch.JobCondition{{Type: batch.JobFailed, Status: core.ConditionTrue, Message: "retry limit reached"}}
	if phase, msg := jobPhase(status); phase != "Failed" || msg != "retry limit reached" {
		t.Fatal(phase, msg)
	}
}
