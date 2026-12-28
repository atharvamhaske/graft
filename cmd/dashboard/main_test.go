package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatus(t *testing.T) {
	d := dashboard{contextName: "kind-graft-dev", namespace: "default"}
	d.run = func(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing timeout")
		}
		switch strings.Join(args, " ") {
		case "--context kind-graft-dev --namespace default get graftmigrations -o json":
			return []byte(`{"items":[{"metadata":{"name":"todos","creationTimestamp":"2026-01-01T10:00:00Z"},"spec":{"table":"eval_todos","workers":4,"reader":"postgres"},"status":{"phase":"Succeeded","message":"<bad>","jobName":"main","workerJobName":"workers"}},{"metadata":{"name":"backup","uid":"ab12-3456"},"spec":{"snapshot":{"action":"stage","name":"jan"}},"status":{"phase":"Running","jobName":"backup"}}]}`), nil
		case "--context kind-graft-dev --namespace default get jobs -o json":
			return []byte(`{"items":[{"metadata":{"name":"main"},"status":{"succeeded":1,"startTime":"2026-01-01T10:00:02Z","completionTime":"2026-01-01T10:10:00Z"}},{"metadata":{"name":"workers"},"status":{"succeeded":2,"startTime":"2026-01-01T10:00:01Z","completionTime":"2026-01-01T10:09:00Z"}},{"metadata":{"name":"other"},"status":{"succeeded":9}}]}`), nil
		default:
			t.Fatalf("unexpected kubectl arguments %v", args)
			return nil, nil
		}
	}
	v := overview(t, d)
	if v.Total != 2 || v.Succeeded != 1 || v.Running != 1 || len(v.Migrations) != 2 {
		t.Fatal(v)
	}
	m := v.Migrations[0]
	if m.Name != "todos" || m.Snapshot != nil || m.Table != "eval_todos" || m.Phase != "Succeeded" || m.Succeeded != 3 || m.Workers != 4 || m.Reader != "postgres" || m.Message != "<bad>" {
		t.Fatal(m)
	}
	if m.Created != "2026-01-01T10:00:00Z" || m.Started != "2026-01-01T10:00:01Z" || m.Finished != "2026-01-01T10:10:00Z" {
		t.Fatal(m)
	}
	backup := v.Migrations[1]
	if backup.UID != "ab12-3456" || backup.Snapshot == nil || backup.Snapshot.Action != "stage" || backup.Snapshot.Name != "jan" || backup.Finished != "" {
		t.Fatal(backup)
	}
}

func overview(t *testing.T, d dashboard) view {
	t.Helper()
	w := httptest.NewRecorder()
	d.handler("127.0.0.1:8080").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/overview", nil))
	var v view
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Migrations == nil || !strings.Contains(w.Body.String(), `"Migrations":[`) {
		t.Fatal(w.Body.String())
	}
	return v
}

func TestOverviewFailure(t *testing.T) {
	d := dashboard{run: func(context.Context, []byte, ...string) ([]byte, error) { return nil, errors.New("sensitive token") }}
	v := overview(t, d)
	if v.Error == "" || strings.Contains(v.Error, "sensitive") || len(v.Migrations) > 0 {
		t.Fatal(v)
	}
}

func TestLaunch(t *testing.T) {
	const host = "127.0.0.1:8080"
	for _, tc := range []struct {
		host, origin, sample, file string
		code                       int
	}{
		{host, "http://" + host, "orders", "operator/example.yaml", 303},
		{host, "http://" + host, "jsonplaceholder", "operator/testdata/jsonplaceholder.yaml", 303},
		{host, "http://" + host, "../other.yaml", "", 400},
		{host, "https://evil.invalid", "orders", "", 403},
		{"evil.invalid", "http://evil.invalid", "orders", "", 403},
		{host, "", "orders", "", 403},
	} {
		called := false
		d := dashboard{contextName: "lab", namespace: "demo", run: func(ctx context.Context, _ []byte, args ...string) ([]byte, error) {
			called = true
			if got := strings.Join(args, " "); got != "--context lab --namespace demo apply -f "+tc.file {
				t.Errorf("unexpected launch %s", got)
			}
			return nil, nil
		}}
		r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/launch", strings.NewReader("sample="+tc.sample))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		d.handler(host).ServeHTTP(w, r)
		if w.Code != tc.code || called != (tc.file != "") {
			t.Errorf("%+v got %d called=%t", tc, w.Code, called)
		}
	}
}

func TestEmbeddedPage(t *testing.T) {
	h := dashboard{}.handler("127.0.0.1:8080")
	scripts, err := fs.Glob(export, "out/_next/static/chunks/*.js")
	if err != nil || len(scripts) == 0 {
		t.Fatal("missing Next.js scripts", err)
	}
	for _, path := range []string{"/", strings.TrimPrefix(scripts[0], "out"), "/main.go"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080"+path, nil))
		if path == "/main.go" {
			if w.Code != 404 {
				t.Error("served Go source")
			}
		} else if w.Code != 200 || w.Body.Len() == 0 {
			t.Errorf("GET %s: %d", path, w.Code)
		}
	}
}
