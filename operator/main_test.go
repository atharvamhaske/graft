package main

import (
	"context"
	"slices"
	"testing"

	batch "k8s.io/api/batch/v1"
	core "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"
)

type store struct {
	dynamic.ResourceInterface
	jobs             map[string]*unstructured.Unstructured
	created, updates int
}

func (s *store) Get(_ context.Context, name string, _ meta.GetOptions, _ ...string) (*unstructured.Unstructured, error) {
	if s.jobs[name] == nil {
		return nil, apierrors.NewNotFound(batch.Resource("jobs"), name)
	}
	return s.jobs[name], nil
}

func (s *store) Create(_ context.Context, job *unstructured.Unstructured, _ meta.CreateOptions, _ ...string) (*unstructured.Unstructured, error) {
	s.created++
	if s.jobs == nil {
		s.jobs = make(map[string]*unstructured.Unstructured)
	}
	s.jobs[job.GetName()] = job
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
	if s.created != 1 || s.updates != 1 || !meta.IsControlledBy(s.jobs["graft-123"], m) {
		t.Fatal("expected one owned Job and one status update")
	}
	containers, _, err := unstructured.NestedSlice(s.jobs["graft-123"].Object, "spec", "template", "spec", "containers")
	if err != nil || len(containers) != 1 {
		t.Fatal("missing worker", err)
	}
	args, _, err := unstructured.NestedStringSlice(containers[0].(map[string]any), "args")
	if err != nil || !slices.Equal(args, []string{"shop", "orders", "$$(DATABASE_URL)", "qty:bigint"}) {
		t.Fatal(args, err)
	}
	s.jobs["graft-123"].Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": "Complete", "status": "True"}}}
	if err := c.reconcile(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	s.jobs = nil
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

func TestWorkerSettings(t *testing.T) {
	for _, online := range []bool{false, true} {
		spec := map[string]any{"database": "shop", "collection": "orders", "table": "orders_copy", "batchRows": int64(50)}
		if online {
			spec["reader"] = "postgres"
			spec["online"] = true
			spec["workers"] = int64(4)
		}
		m := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		m.SetUID("same-run")
		obj, err := workerJob(m, "job", "worker:test", "")
		if err != nil {
			t.Fatal(err)
		}
		var job batch.Job
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &job); err != nil {
			t.Fatal(err)
		}
		env := map[string]core.EnvVar{}
		for _, v := range job.Spec.Template.Spec.Containers[0].Env {
			env[v.Name] = v
		}
		if env["GRAFT_RUN_ID"].Value != "same-run" {
			t.Fatal("missing migration UID")
		}
		if env["GRAFT_PARTITIONS"].Value != "1" {
			t.Fatal("expected ordinary table by default")
		}
		if env["GRAFT_BATCH_ROWS"].Value != "50" {
			t.Fatal("lost batch size")
		}
		source, ok := env["GRAFT_SOURCE_PG"]
		if !online {
			if env["GRAFT_READER"].Value != "wire" || ok || env["GRAFT_WORKERS"].Value != "1" {
				t.Fatal("expected one offline worker without backend credentials")
			}
			continue
		}
		if env["GRAFT_READER"].Value != "postgres" || env["GRAFT_WORKERS"].Value != "4" || !ok || source.ValueFrom == nil || source.ValueFrom.SecretKeyRef == nil {
			t.Fatal("missing parallel capture configuration")
		}
		ref := source.ValueFrom.SecretKeyRef
		if ref.Name != "graft-connections" || ref.Key != "GRAFT_SOURCE_PG" || source.Value != "" {
			t.Fatal("unexpected source credential reference")
		}
	}
}

func TestInvalidReader(t *testing.T) {
	for _, spec := range []map[string]any{{"reader": "postgres"}, {"reader": "bad", "online": true}} {
		m := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		if _, err := workerJob(m, "job", "worker:test", ""); err == nil {
			t.Errorf("accepted %v", spec)
		}
	}
}

func (s *store) Delete(_ context.Context, name string, opts meta.DeleteOptions, _ ...string) error {
	if opts.Preconditions == nil || opts.Preconditions.UID == nil || *opts.Preconditions.UID != s.jobs[name].GetUID() {
		panic("unsafe deletion")
	}
	delete(s.jobs, name)
	return nil
}

func TestDistributedJobs(t *testing.T) {
	for _, fail := range []string{"", "graft-123", "graft-123-workers"} {
		t.Run("failure="+fail, func(t *testing.T) {
			m := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "graft.atharvamhaske.dev/v1alpha1", "kind": "GraftMigration",
				"metadata": map[string]any{"namespace": "lab", "name": "orders", "uid": "123"},
				"spec":     map[string]any{"database": "shop", "collection": "orders", "table": "orders_copy", "batchRows": int64(100), "workers": int64(12), "workerPods": int64(3), "partitions": int64(64)},
			}}
			s := new(store)
			c := controller{resources: s, jobs: s, image: "worker:test"}
			check := func(want string) {
				t.Helper()
				if err := c.reconcile(t.Context(), m); err != nil {
					t.Fatal(err)
				}
				phase, _, _ := unstructured.NestedString(m.Object, "status", "phase")
				if phase != want {
					t.Fatalf("phase %q, want %q", phase, want)
				}
			}
			check("Pending")
			check("Pending")
			if s.created != 2 || len(s.jobs) != 2 {
				t.Fatalf("created %d jobs", s.created)
			}
			for name, role := range map[string]string{"graft-123": "coordinator", "graft-123-workers": "worker"} {
				obj := s.jobs[name]
				if obj == nil || !meta.IsControlledBy(obj, m) {
					t.Fatalf("missing owned %s", name)
				}
				var job batch.Job
				if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &job); err != nil {
					t.Fatal(err)
				}
				env := job.Spec.Template.Spec.Containers[0].Env
				if !slices.Contains(env, core.EnvVar{Name: "GRAFT_RUN_ID", Value: "123"}) {
					t.Fatalf("missing run identity on %s", role)
				}
				if !slices.Contains(env, core.EnvVar{Name: "GRAFT_PARTITIONS", Value: "64"}) {
					t.Fatalf("missing partition count on %s", role)
				}
				if !slices.Contains(env, core.EnvVar{Name: "GRAFT_ROLE", Value: role}) {
					t.Fatalf("missing %s role", role)
				}
				spread := job.Spec.Template.Spec.TopologySpreadConstraints
				if role == "coordinator" && len(spread) != 0 {
					t.Fatal("coordinator must not count toward worker placement")
				}
				if role == "worker" {
					if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != 6 {
						t.Fatal("expected two retries per worker in the Job budget")
					}
					const key = "graft.atharvamhaske.dev/worker-group"
					if len(spread) != 1 || spread[0].TopologyKey != core.LabelHostname || spread[0].WhenUnsatisfiable != core.ScheduleAnyway || spread[0].MaxSkew != 1 || spread[0].LabelSelector == nil || spread[0].LabelSelector.MatchLabels[key] != "123" || job.Spec.Template.Labels[key] != "123" {
						t.Fatal("expected per-migration worker spread")
					}
				}
				if role == "worker" && (*job.Spec.Parallelism != 3 || *job.Spec.Completions != 3) {
					t.Fatal("worker pod count")
				}
			}
			finish := func(name, condition string) {
				s.jobs[name].Object["status"] = map[string]any{"conditions": []any{map[string]any{"type": condition, "status": "True"}}}
			}
			if fail != "" {
				finish(fail, "Failed")
				check("Failed")
				if len(s.jobs) != 1 || s.jobs[fail] == nil {
					t.Fatal("failed to stop peer")
				}
				check("Failed")
				return
			}
			s.jobs["graft-123"].Object["status"] = map[string]any{"active": int64(1)}
			finish("graft-123-workers", "Complete")
			check("Running")
			finish("graft-123", "Complete")
			check("Succeeded")
		})
	}
}

func TestForeignWorkerJob(t *testing.T) {
	m := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"uid": "123"},
		"spec":     map[string]any{"workerPods": int64(2), "workers": int64(4)},
	}}
	s := &store{jobs: map[string]*unstructured.Unstructured{"graft-123-workers": {Object: map[string]any{}}}}
	c := controller{resources: s, jobs: s, image: "worker:test"}
	if err := c.reconcile(t.Context(), m); err == nil || s.created != 0 || s.updates != 0 || len(s.jobs) != 1 {
		t.Fatalf("foreign Job changed migration: %v", err)
	}
}

func TestInvalidPartitionCount(t *testing.T) {
	for _, n := range []int64{-1, 0, 1025} {
		m := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"partitions": n}}}
		if _, err := workerJob(m, "job", "worker:test", ""); err == nil {
			t.Fatalf("accepted %d partitions", n)
		}
	}
}

func TestSnapshotJobs(t *testing.T) {
	for _, tc := range []struct {
		mode       string
		fields     map[string]any
		args       []string
		connection string
	}{
		{"stage", map[string]any{"database": "shop", "collection": "orders"}, []string{"--stage-s3", "shop", "orders", "$(GRAFT_S3_ROOT)/run-1"}, "FERRETDB_URI"},
		{"restore", map[string]any{"table": "orders_copy", "mappings": []any{"qty:bigint"}}, []string{"--restore-s3", "$(GRAFT_S3_ROOT)/run-1", "orders_copy", "qty:bigint"}, "DATABASE_URL"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			tc.fields["snapshot"] = map[string]any{"action": tc.mode, "name": "run-1"}
			m := &unstructured.Unstructured{Object: map[string]any{"spec": tc.fields}}
			m.SetUID("migration-1")
			obj, err := workerJob(m, "job", "worker:test", "")
			if err != nil {
				t.Fatal(err)
			}
			var job batch.Job
			if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &job); err != nil {
				t.Fatal(err)
			}
			c := job.Spec.Template.Spec.Containers[0]
			if !slices.Equal(c.Args, tc.args) {
				t.Fatal(c.Args)
			}
			if len(c.VolumeMounts) != 1 || !c.VolumeMounts[0].ReadOnly || c.VolumeMounts[0].MountPath != "/etc/graft/certs" {
				t.Fatal("expected read-only CA mount")
			}
			keys := map[string]string{}
			for _, v := range c.Env {
				if v.ValueFrom == nil {
					continue
				}
				ref := v.ValueFrom.SecretKeyRef
				if ref == nil || ref.Key != v.Name {
					t.Fatal(v)
				}
				optional := v.Name == "GRAFT_S3_ENDPOINT" || v.Name == "AWS_SESSION_TOKEN"
				if (ref.Optional != nil && *ref.Optional) != optional {
					t.Errorf("incorrect optional flag for %s", v.Name)
				}
				keys[v.Name] = ref.Name
			}
			if keys[tc.connection] != "graft-connections" {
				t.Fatal(keys)
			}
			delete(keys, tc.connection)
			for _, key := range []string{"GRAFT_S3_ROOT", "AWS_REGION", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "GRAFT_S3_ENDPOINT"} {
				if keys[key] != "graft-s3-"+tc.mode {
					t.Fatal(keys)
				}
				delete(keys, key)
			}
			if len(keys) != 0 || len(c.EnvFrom) != 0 {
				t.Fatal("excess credentials", keys)
			}
			tc.fields["online"] = true
			if _, err := workerJob(m, "job", "worker:test", ""); err == nil {
				t.Fatal("accepted online snapshot")
			}
		})
	}
}

func TestSnapshotValidation(t *testing.T) {
	for _, name := range []string{"", "-invalid", "../other", "one/two", "$(AWS_SECRET_ACCESS_KEY)", "a.b"} {
		spec := map[string]any{"snapshot": map[string]any{"action": "stage", "name": name}, "database": "shop", "collection": "orders"}
		if _, err := workerJob(&unstructured.Unstructured{Object: map[string]any{"spec": spec}}, "job", "worker:test", ""); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, spec := range []map[string]any{
		{"database": "--restore-s3", "collection": "orders", "table": "other"},
		{"snapshot": map[string]any{"action": "copy", "name": "run"}, "table": "other"},
		{"snapshot": map[string]any{"action": "stage", "name": "run"}, "table": "other"},
		{"snapshot": map[string]any{"action": "restore", "name": "run"}, "table": "other", "workers": int64(2)},
	} {
		if _, err := workerJob(&unstructured.Unstructured{Object: map[string]any{"spec": spec}}, "job", "worker:test", ""); err == nil {
			t.Errorf("accepted %v", spec)
		}
	}
}
