package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyDashboard(t *testing.T) {
	t.Setenv("BOX_ACCESS_TOKEN", "must-stay-private")
	h := handler(t.TempDir(), nil)
	for _, path := range []string{"/", "/api/env-check", "/api/report", "/dashboard.js"} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			if method == "POST" && w.Code != 405 || method == "GET" && w.Code != 200 || strings.Contains(w.Body.String(), "must-stay-private") {
				t.Fatalf("unsafe response %s %s", method, path)
			}
		}
	}
}

func TestLocalRunGuard(t *testing.T) {
	release := make(chan struct{})
	runner := &localRunner{start: func() error { <-release; return nil }}
	defer func() { close(release); runner.jobs.Wait() }()
	h := handler(t.TempDir(), runner)
	const origin = "http://127.0.0.1:8080"
	for _, tc := range []struct {
		host, origin, action string
		status               int
	}{
		{origin, "https://example.com", "local", 403},
		{"http://example.com", origin, "local", 403},
		{origin, origin, "", 403},
		{origin, origin, "local", 202},
		{origin, origin, "local", 409},
	} {
		r := httptest.NewRequest("POST", tc.host+"/api/local", nil)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Pilot-Action", tc.action)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Fatalf("got %d, want %d", w.Code, tc.status)
		}
	}
}

func TestPublicHistory(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"first", "second"} {
		data := "{\"run_id\":\"" + id + "\",\"started\":\"2026-12-28T17:46:47Z\"}"
		if err := os.WriteFile(filepath.Join(dir, id+".json"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := handler(dir, nil)
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/?run=second", 200},
		{"GET", "/api/report?run=second", 200},
		{"GET", "/api/report?run=../other", 404},
		{"POST", "/api/local", 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code || strings.Contains(w.Body.String(), "Run local rehearsal") || tc.code == 200 && !strings.Contains(w.Body.String(), "second") {
			t.Fatal(tc, w.Code)
		}
	}
}
