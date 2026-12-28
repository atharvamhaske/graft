package main

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatus(t *testing.T) {
	d := dashboard{contextName: "kind-graft-dev", namespace: "default", page: template.Must(template.New("test").Parse(`{{.Total}} {{.Succeeded}} {{range .Migrations}}{{.Name}} {{.Table}} {{.Phase}} {{.Succeeded}} {{.Workers}} {{.Reader}} {{.Message}}{{end}}`))}
	d.run = func(ctx context.Context, args ...string) ([]byte, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing timeout")
		}
		switch strings.Join(args, " ") {
		case "--context kind-graft-dev --namespace default get graftmigrations -o json":
			return []byte(`{"items":[{"metadata":{"name":"todos"},"spec":{"table":"eval_todos","workers":4,"reader":"postgres"},"status":{"phase":"Succeeded","message":"<bad>","jobName":"main","workerJobName":"workers"}}]}`), nil
		case "--context kind-graft-dev --namespace default get jobs -o json":
			return []byte(`{"items":[{"metadata":{"name":"main"},"status":{"succeeded":1}},{"metadata":{"name":"workers"},"status":{"succeeded":2}},{"metadata":{"name":"other"},"status":{"succeeded":9}}]}`), nil
		default:
			t.Fatalf("unexpected kubectl arguments %v", args)
			return nil, nil
		}
	}
	w := httptest.NewRecorder()
	d.handler("127.0.0.1:8080").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/", nil))
	if got := w.Body.String(); got != "1 1 todos eval_todos Succeeded 3 4 postgres &lt;bad&gt;" {
		t.Fatal(got)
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
		d := dashboard{contextName: "lab", namespace: "demo", run: func(ctx context.Context, args ...string) ([]byte, error) {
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
	page := template.Must(template.New("index").Parse(index))
	var out strings.Builder
	if err := page.Execute(&out, view{Migrations: []migration{{Name: "demo", Phase: "Running", Message: "<unsafe>", Table: "target", Workers: 1, Partitions: 1}}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"demo", "target", "1 worker · 1 partition", "&lt;unsafe&gt;", `action="/launch"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}
