package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBriefOnlyAfterVerification(t *testing.T) {
	const base = "../../../site/public/evidence/87f475ebd41a"
	for _, item := range os.Environ() {
		if matches([]string{item}) != 0 {
			key, _, _ := strings.Cut(item, "=")
			t.Setenv(key, "")
		}
	}
	t.Setenv("PILOT_DEEPGRAM_ROUTE", "deepgram/hidden")
	old := privateClient
	t.Cleanup(func() { privateClient = old })
	calls := 0
	privateClient = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Host != "sprite.internal" || r.URL.Path != "/v1/gateway/deepgram/hidden/v1/speak" || r.Header.Get("Authorization") != "" || r.Header.Get("Api-Key") != "" || strings.Contains(string(body), "87f475ebd41a") || !strings.Contains(string(body), "one thousand") {
			t.Fatal("unexpected speech request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ID3fixture")), Header: http.Header{"Content-Type": {"audio/mpeg"}}}, nil
	})}
	path := filepath.Join(t.TempDir(), "audit.mp3")
	if brief(t.Context(), base+".json", base+".json", path) == nil || calls != 0 {
		t.Fatal("sent unverified audit")
	}
	if err := brief(t.Context(), base+".zip", base+".json", path); err != nil {
		t.Fatal(err)
	}
	if brief(t.Context(), base+".zip", base+".json", path) == nil || calls != 1 {
		t.Fatal("overwrote previous audio")
	}
}
