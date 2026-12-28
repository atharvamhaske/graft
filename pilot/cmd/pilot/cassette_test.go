package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPineconeCassette(t *testing.T) {
	path := filepath.Join(t.TempDir(), "search.json")
	t.Setenv("PILOT_PINECONE_ROUTE", "pinecone/private-id/indexes/demo")
	old := privateClient
	t.Cleanup(func() { privateClient = old })
	calls := 0
	privateClient = &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		calls++
		body := `{"matches":[{"signature":"` + signature + `","action":"restore_clean_fork","verified":true,"extra":"private-data"},{"signature":"private-input","verified":true}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	var out bytes.Buffer
	if err := recordSearch(t.Context(), path, []string{"PRIVATE_KEY=value"}, &out); err == nil || calls != 0 {
		t.Fatal("credential check bypassed")
	}
	if err := recordSearch(t.Context(), path, nil, &out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "private") || calls != 1 {
		t.Fatal("unsafe cassette", err)
	}
	t.Setenv("PILOT_PINECONE_ROUTE", "")
	out.Reset()
	if err := replaySearch(context.Background(), path, &out); err != nil || !strings.Contains(out.String(), `"verified_match":true`) || calls != 1 {
		t.Fatal(err, out.String())
	}
	if err := os.WriteFile(path, bytes.ReplaceAll(data, []byte("POST"), []byte("DELETE")), 0600); err != nil {
		t.Fatal(err)
	}
	if replaySearch(t.Context(), path, &out) == nil || calls != 1 {
		t.Fatal("replayed wrong request")
	}
}
