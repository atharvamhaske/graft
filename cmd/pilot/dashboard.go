package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

//go:embed dashboard.html
var page string
var dashboard = template.Must(template.New("pilot").Parse(page))

func latest(dir string) (report, error) {
	var latest report
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return latest, err
	}
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			return latest, err
		}
		var r report
		if err = json.Unmarshal(data, &r); err != nil {
			return latest, err
		}
		if r.Started.After(latest.Started) {
			latest = r
		}
	}
	return latest, nil
}

func handler(dir string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/env-check", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"scope": "dashboard process environment variable names only", "matches": matches(os.Environ())})
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/" && req.URL.Path != "/api/report" {
			http.NotFound(w, req)
			return
		}
		r, err := latest(dir)
		if err != nil {
			http.Error(w, "report unavailable", 500)
			return
		}
		if req.URL.Path == "/api/report" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err = dashboard.Execute(w, r); err != nil {
			return
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func serve(ctx context.Context) error {
	addr := "127.0.0.1:8080"
	if os.Getenv("PILOT_PUBLIC_VIEW") == "1" {
		addr = ":8080"
	}
	s := http.Server{Addr: addr, Handler: handler(".pilot"), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	go func() { <-ctx.Done(); _ = s.Close() }()
	if err := s.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
