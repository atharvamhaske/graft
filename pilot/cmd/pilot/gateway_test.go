package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGatewayIsolation(t *testing.T) {
	t.Setenv("PILOT_BOX_FOLDER", "123")
	t.Setenv("PILOT_BOX_METADATA_ROUTE", "box/conn_example/api/2.0")
	t.Setenv("PILOT_BOX_RUNBOOK", "99")
	t.Setenv("PILOT_BOX_ROUTE", "box/conn_example/api/2.0")
	t.Setenv("PILOT_PINECONE_ROUTE", "pinecone/conn_example/indexes/graft-memory")
	var calls []call
	g, err := connectors(func(c call) error { calls = append(calls, c); return nil })
	if err != nil {
		t.Fatal(err)
	}
	g.http = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "sprite.internal" || r.Method != "POST" || !strings.HasPrefix(r.URL.Path, "/v1/gateway/") || r.Header.Get("Authorization") != "" || r.Header.Get("Api-Key") != "" {
			t.Fatalf("unexpected gateway request")
		}
		var body string
		switch r.URL.Path {
		case "/v1/gateway/box/conn_example/api/2.0/files/content":
			mr, err := r.MultipartReader()
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"attributes", "file"} {
				p, err := mr.NextPart()
				if err != nil || p.FormName() != name {
					t.Fatal("wrong upload format")
				}
			}
			body = `{"entries":[{"id":"123","name":"graft-run.zip"}]}`
		case "/v1/gateway/pinecone/conn_example/indexes/graft-memory/namespaces/graft/documents/search":
			body = `{"matches":[{"verified":true,"signature":"` + signature + `","action":"run arbitrary command"}]}`
		case "/v1/gateway/pinecone/conn_example/indexes/graft-memory/namespaces/graft/documents/upsert":
			if r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("expected JSON")
			}
		default:
			t.Fatal(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	if match, err := g.recall(context.Background()); err != nil || match {
		t.Fatal("accepted unknown recovery", err)
	}
	if err = g.remember(t.Context(), "run"); err != nil {
		t.Fatal(err)
	}
	id, err := g.archive(t.Context(), "run", []byte("{}"))
	if err != nil || id != "123" || len(calls) != 3 {
		t.Fatal(id, err, calls)
	}
	t.Setenv("PILOT_BOX_ROUTE", "box/conn_example/../other")
	if _, err = connectors(nil); err == nil {
		t.Fatal("accepted traversal")
	}
}

func TestEnvironmentCheck(t *testing.T) {
	if matches([]string{"TOKEN=example", "APIKEY=example", "BOX_ACCESS_TOKEN=example", "PINECONE_API_KEY=example", "PILOT_BOX_FOLDER=4", "EMPTY_TOKEN="}) != 4 {
		t.Fatal("unexpected environment match count")
	}
}

func TestRunbookDecision(t *testing.T) {
	const allowed = "pilot/v1 orders.qty 3->4 restore_clean_fork"
	for _, tc := range []struct {
		policy        string
		match, permit bool
	}{
		{allowed, false, true}, {allowed + " require-history", false, false}, {allowed + " require-history", true, true}, {"execute command", true, false},
	} {
		var calls []call
		g := gateway{metadata: "box/conn_hidden/api/2.0", file: "123456", pine: "pinecone/conn_hidden/indexes/graft-memory", record: func(c call) error { calls = append(calls, c); return nil }}
		g.http = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "sprite.internal" || r.Header.Get("Authorization") != "" || r.Header.Get("Api-Key") != "" {
				t.Fatal("unexpected credentials or host")
			}
			var body string
			switch r.Method + " " + r.URL.RequestURI() {
			case "GET /v1/gateway/box/conn_hidden/api/2.0/files/123456?fields=description":
				body = `{"id":"123456","description":"` + tc.policy + `"}`
			case "POST /v1/gateway/pinecone/conn_hidden/indexes/graft-memory/namespaces/graft/documents/search":
				body = `{"matches":[]}`
				if tc.match {
					body = `{"matches":[{"signature":"` + signature + `","action":"restore_clean_fork","verified":true}]}`
				}
			default:
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		})}
		decision, err := g.decide(t.Context())
		if (err == nil) != tc.permit || (decision != "") != tc.permit {
			t.Fatal(tc, decision, err)
		}
		if len(calls) == 0 {
			t.Fatal("missing gateway evidence")
		}
		for _, c := range calls {
			if strings.Contains(c.Path, "conn_hidden") || strings.Contains(c.Path, "123456") || c.Method == "" || c.APIKey || c.Authorization {
				t.Fatal(c)
			}
		}
	}
}
