package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

//go:embed dashboard.html
var page string
var dashboard = template.Must(template.New("pilot").Parse(page))

//go:embed dashboard.js
var script string

type view struct {
	report
	Runs     []report
	Selected string
	Local    bool
	Busy     bool
}

func history(dir, id string) (view, error) {
	v := view{Selected: id}
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return v, err
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return v, err
		}
		var r report
		if err = json.Unmarshal(data, &r); err != nil {
			return v, err
		}
		v.Runs = append(v.Runs, r)
	}
	slices.SortFunc(v.Runs, func(a, b report) int { return b.Started.Compare(a.Started) })
	for _, r := range v.Runs {
		if id == "" || id == r.ID {
			v.report = r
			break
		}
	}
	return v, nil
}

type localRunner struct {
	start func() error
	jobs  sync.WaitGroup
}

func handler(dir string, runner *localRunner) http.Handler {
	var lock sync.Mutex
	busy := false

	mux := http.NewServeMux()
	mux.HandleFunc("GET /dashboard.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(script))
	})
	if runner != nil {
		mux.HandleFunc("POST /api/local", func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "127.0.0.1:8080" || r.Header.Get("Origin") != "http://127.0.0.1:8080" || r.Header.Get("X-Pilot-Action") != "local" || r.ContentLength != 0 {
				http.Error(w, "local browser only", 403)
				return
			}
			lock.Lock()
			if busy {
				lock.Unlock()
				http.Error(w, "rehearsal in progress", 409)
				return
			}
			busy = true
			lock.Unlock()
			runner.jobs.Go(func() {
				defer func() { lock.Lock(); busy = false; lock.Unlock() }()
				if err := runner.start(); err != nil {
					log.Printf("local rehearsal: %v", err)
				}
			})
			w.WriteHeader(http.StatusAccepted)
		})
	}
	mux.HandleFunc("GET /api/env-check", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"scope": "dashboard process environment variable names only", "matches": matches(os.Environ())})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/metrics" && req.URL.Path != "/" && req.URL.Path != "/api/report" && req.URL.Path != "/api/audit" {
			http.NotFound(w, req)
			return
		}
		r, err := history(dir, req.URL.Query().Get("run"))
		if err != nil {
			http.Error(w, "report unavailable", 500)
			return
		}
		if r.Selected != "" && r.ID == "" {
			http.NotFound(w, req)
			return
		}
		if req.URL.Path == "/metrics" {
			writeMetrics(w, r.report)
			return
		}
		r.Local = runner != nil
		lock.Lock()
		r.Busy = busy
		lock.Unlock()
		if req.URL.Path == "/api/audit" {
			if r.BundleSHA == "" || !filepath.IsLocal(r.ID) || filepath.Base(r.ID) != r.ID {
				http.NotFound(w, req)
				return
			}
			data, err := os.ReadFile(filepath.Join(dir, r.ID+".zip"))
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != r.BundleSHA {
				http.Error(w, "audit unavailable", 409)
				return
			}
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", "attachment; filename=pilot-audit.zip")
			_, _ = w.Write(data)
			return
		}
		if req.URL.Path == "/api/report" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(r.report)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err = dashboard.Execute(w, r); err != nil {
			return
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func serve(ctx context.Context) error {
	addr := "127.0.0.1:8080"
	var runner *localRunner

	if os.Getenv("PILOT_PUBLIC_VIEW") == "1" {
		addr = ":8080"
	} else if os.Getenv("PILOT_LOCAL_RUNS") == "1" {
		runner = &localRunner{start: func() error { return launch(ctx, "local") }}
		defer runner.jobs.Wait()
	}
	s := http.Server{Addr: addr, Handler: handler(".pilot", runner), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		_ = s.Shutdown(context.Background())
		close(done)
	}()
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}

// Metrics describe one report, so the values can decrease when the run changes.
func writeMetrics(w http.ResponseWriter, r report) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintln(w, "# TYPE pilot_phase_duration_seconds gauge")
	for _, e := range r.Events {
		switch e.Phase {
		case "checkpoint", "fork", "fault", "restore", "verify":
			fmt.Fprintf(w, "pilot_phase_duration_seconds{phase=%q} %.3f\n", e.Phase, float64(e.Millis)/1000)
		}
	}
	var failed int
	var ms int64
	for _, c := range r.Calls {
		if c.Status < 200 || c.Status >= 300 {
			failed++
		}
		ms += c.Millis
	}
	fmt.Fprintf(w, "# TYPE pilot_gateway_requests gauge\npilot_gateway_requests %d\n", len(r.Calls))
	fmt.Fprintf(w, "# TYPE pilot_gateway_errors gauge\npilot_gateway_errors %d\n", failed)
	fmt.Fprintf(w, "# TYPE pilot_gateway_duration_seconds gauge\npilot_gateway_duration_seconds %.3f\n", float64(ms)/1000)
}
