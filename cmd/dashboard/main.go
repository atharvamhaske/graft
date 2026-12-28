package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"time"
)

//go:embed all:out
var export embed.FS

type dashboard struct {
	contextName, namespace string
	run                    func(context.Context, []byte, ...string) ([]byte, error)
}

type migration struct {
	Snapshot                                                                                *struct{ Action, Name string }
	Started, Finished                                                                       string
	UID, Name, Database, Collection, Table, Phase, Message, Job, WorkerJob, Created, Reader string
	Workers, WorkerPods, Partitions, BatchRows, Active, Succeeded, Failed                   int
	Online                                                                                  bool
	Mappings, Conditions                                                                    []string
}

type view struct {
	Context, Namespace, Error, Notice          string
	Migrations                                 []migration
	Total, Running, Succeeded, Failed, Pending int
}

func main() {
	contextName := flag.String("context", "kind-graft-dev", "kubectl context")
	namespace := flag.String("namespace", "default", "Kubernetes namespace")
	port := flag.Int("port", 8080, "loopback HTTP port")
	flag.Parse()
	if *contextName == "" || *namespace == "" || *port < 1 || *port > 65535 {
		log.Fatal("provide a context, namespace and valid port")
	}
	addr := "127.0.0.1:" + strconv.Itoa(*port)
	d := dashboard{contextName: *contextName, namespace: *namespace, run: func(ctx context.Context, input []byte, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "kubectl", args...)
		cmd.Stdin = bytes.NewReader(input)
		cmd.WaitDelay = time.Second
		return cmd.Output()
	}}
	server := http.Server{Addr: addr, Handler: d.handler(addr), ReadTimeout: 5 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: time.Minute}
	log.Printf("Graft dashboard http://%s", addr)
	log.Fatal(server.ListenAndServe())
}

func (d dashboard) kubectl(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	return d.run(ctx, input, append([]string{"--context", d.contextName, "--namespace", d.namespace}, args...)...)
}

func (d dashboard) list(ctx context.Context, resource string, dest any) error {
	raw, err := d.kubectl(ctx, nil, "get", resource, "-o", "json")
	if err != nil {
		return fmt.Errorf("kubectl get %s: %w", resource, err)
	}
	return json.Unmarshal(raw, dest)
}

type migrationList struct {
	Items []struct {
		Metadata struct{ UID, Name, CreationTimestamp, DeletionTimestamp string }
		Spec     migration
		Status   struct{ Phase, Message, JobName, WorkerJobName string }
	}
}

func (d dashboard) load(ctx context.Context, v *view) error {
	var list migrationList
	if err := d.list(ctx, "graftmigrations", &list); err != nil {
		return err
	}
	v.Total = len(list.Items)
	for _, item := range list.Items {
		m := item.Spec
		if m.Mappings == nil {
			m.Mappings = []string{}
		}
		m.Conditions = []string{}
		m.UID, m.Name, m.Created = item.Metadata.UID, item.Metadata.Name, item.Metadata.CreationTimestamp
		m.Job, m.WorkerJob = item.Status.JobName, item.Status.WorkerJobName
		m.Phase, m.Message = item.Status.Phase, item.Status.Message
		m.Workers, m.WorkerPods, m.Partitions = max(1, m.Workers), max(1, m.WorkerPods), max(1, m.Partitions)
		switch m.Phase {
		case "Running":
			v.Running++
		case "Succeeded":
			v.Succeeded++
		case "Failed":
			v.Failed++
		default:
			m.Phase = "Pending"
			v.Pending++
		}
		v.Migrations = append(v.Migrations, m)
	}
	if v.Total == 0 {
		return nil
	}
	type jobStatus struct {
		Active, Succeeded, Failed int
		StartTime, CompletionTime time.Time
		Conditions                []struct {
			Type, Status, Reason string
			LastTransitionTime   time.Time
		}
	}
	var jobs struct {
		Items []struct {
			Metadata struct{ Name string }
			Status   jobStatus
		}
	}
	if err := d.list(ctx, "jobs", &jobs); err != nil {
		return err
	}
	byName := make(map[string]jobStatus)
	for _, job := range jobs.Items {
		byName[job.Metadata.Name] = job.Status
	}
	for i := range v.Migrations {
		m := &v.Migrations[i]
		var started, finished time.Time
		allDone := m.Job != ""
		for _, name := range []string{m.Job, m.WorkerJob} {
			if name == "" {
				continue
			}
			job := byName[name]
			if !job.StartTime.IsZero() && (started.IsZero() || job.StartTime.Before(started)) {
				started = job.StartTime
			}
			end := job.CompletionTime
			m.Active += job.Active
			m.Succeeded += job.Succeeded
			m.Failed += job.Failed
			for _, c := range job.Conditions {
				if c.Status == "True" {
					if end.IsZero() && (c.Type == "Failed" || c.Type == "Complete") {
						end = c.LastTransitionTime
					}
					m.Conditions = append(m.Conditions, name+" · "+c.Type+" "+c.Reason)
				}
			}
			if end.IsZero() {
				allDone = false
			}
			if end.After(finished) {
				finished = end
			}
		}
		if !started.IsZero() {
			m.Started = started.UTC().Format(time.RFC3339)
		}
		if allDone && !finished.IsZero() {
			m.Finished = finished.UTC().Format(time.RFC3339)
		}
	}
	return nil
}

func (d dashboard) handler(addr string) http.Handler {
	mux := http.NewServeMux()
	post := func(path string, handler http.HandlerFunc) {
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Origin") != "http://"+addr {
				http.Error(w, "Same-origin request required", http.StatusForbidden)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1024)
			handler(w, r)
		})
	}
	post("/restore", d.restore)
	post("/launch", func(w http.ResponseWriter, r *http.Request) {
		if r.ParseForm() != nil || len(r.PostForm["sample"]) != 1 {
			http.Error(w, "Expected one sample", 400)
			return
		}
		var file string
		switch r.PostForm.Get("sample") {
		case "orders":
			file = "operator/example.yaml"
		case "jsonplaceholder":
			file = "operator/testdata/jsonplaceholder.yaml"
		default:
			http.Error(w, "Unknown sample", 400)
			return
		}
		if _, err := d.kubectl(r.Context(), nil, "apply", "-f", file); err != nil {
			log.Printf("kubectl apply %s: %v", file, err)
			http.Error(w, "Could not apply sample. Check kubectl access and run the dashboard from the repository root.", http.StatusBadGateway)
			return
		}
		http.Redirect(w, r, "/?applied=1", http.StatusSeeOther)
	})
	files, err := fs.Sub(export, "out")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/overview", func(w http.ResponseWriter, r *http.Request) {
		v := view{Context: d.contextName, Namespace: d.namespace, Migrations: []migration{}}
		if err := d.load(r.Context(), &v); err != nil {
			v.Error = "Could not load Kubernetes status. Check the context, namespace and kubectl access."
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if err := json.NewEncoder(w).Encode(v); err != nil {
			log.Print(err)
		}
	})
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != addr {
			http.Error(w, "Invalid host", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		protected.ServeHTTP(w, r.WithContext(ctx))
	})
}
