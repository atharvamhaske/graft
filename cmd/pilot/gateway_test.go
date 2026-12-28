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
	t.Setenv("PILOT_BOX_ROUTE", "box/conn_example/api/2.0")
	t.Setenv("PILOT_PINECONE_ROUTE", "pinecone/conn_example")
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
			body = `{"entries":[{"id":"123","name":"graft-run.json"}]}`
		case "/v1/gateway/pinecone/conn_example/records/namespaces/graft/search":
			body = `{"result":{"hits":[{"fields":{"verified":true,"signature":"` + signature + `","action":"run arbitrary command"}}]}}`
		case "/v1/gateway/pinecone/conn_example/records/namespaces/graft/upsert":
			if r.Header.Get("Content-Type") != "application/x-ndjson" {
				t.Fatal("expected NDJSON")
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
	if matches([]string{"BOX_ACCESS_TOKEN=example", "PINECONE_API_KEY=example", "PILOT_BOX_FOLDER=4", "EMPTY_TOKEN="}) != 2 {
		t.Fatal("unexpected environment match count")
	}
}
