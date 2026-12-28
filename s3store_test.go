package main

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestObjectStore(t *testing.T) {
	data := []byte("snapshot")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned request")
		}
		switch r.URL.Path {
		case "/snapshots/run/sized", "/snapshots/run/truncated", "/snapshots/run/corrupt":
			w.Header().Set("Content-Length", "8")
			if r.URL.Path == "/snapshots/run/corrupt" {
				w.Header().Set("X-Amz-Checksum-Sha256", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
			}
			if r.URL.Path == "/snapshots/run/truncated" {
				if _, err := w.Write(data[:3]); err != nil {
					t.Error(err)
				}
				return
			}
			if _, err := w.Write(data); err != nil {
				t.Error(err)
			}
		case "/snapshots/run/missing":
			w.WriteHeader(http.StatusNotFound)
			if _, err := io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>"); err != nil {
				t.Error(err)
			}
		case "/snapshots/run/new", "/snapshots/run/existing":
			switch r.Method {
			case http.MethodPut:
				body, err := io.ReadAll(r.Body)
				if err != nil || r.Header.Get("If-None-Match") != "*" || len(body) == 0 {
					t.Errorf("invalid conditional upload: %v", err)
				}
				if r.URL.Path == "/snapshots/run/existing" {
					w.WriteHeader(http.StatusPreconditionFailed)
				}
			case http.MethodGet:
				w.(http.Flusher).Flush()
				if _, err := w.Write(data); err != nil {
					t.Error(err)
				}
			default:
				t.Errorf("unexpected method %q", r.Method)
			}
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("GRAFT_S3_ENDPOINT", server.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	ctx := t.Context()
	store, err := openStore(ctx, "snapshots")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"run/new", "run/existing"} {
		if err := store.put(ctx, key, data); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	if err := store.put(ctx, "run/existing", []byte("different")); err == nil {
		t.Fatal("accepted conflicting object")
	}
	if got, err := store.get(ctx, "run/existing", 8); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("read %q: %v", got, err)
	}
	if got, err := store.get(ctx, "run/existing", 7); err == nil || got != nil {
		t.Fatal("accepted oversized object")
	}
	if got, err := store.get(ctx, "run/sized", 8); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("sized object %q: %v", got, err)
	}
	for _, key := range []string{"run/truncated", "run/corrupt"} {
		if got, err := store.get(ctx, key, 8); err == nil || got != nil {
			t.Errorf("accepted %s", key)
		}
	}
	if got, err := store.get(ctx, "run/sized", 7); err == nil || got != nil {
		t.Fatal("accepted oversized Content-Length")
	}
	if _, err := store.get(ctx, "run/missing", 8); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing object: %v", err)
	}
}

func TestStoreEndpoint(t *testing.T) {
	t.Setenv("AWS_REGION", "us-east-1")
	for _, endpoint := range []string{"http://example.com", "http://127.0.0.1.example.com", "https://user:password@example.com", "https://", "ftp://localhost", "https://example.com?user=secret"} {
		t.Setenv("GRAFT_S3_ENDPOINT", endpoint)
		if _, err := openStore(t.Context(), "snapshots"); err == nil {
			t.Errorf("allowed %q", endpoint)
		}
	}
	for _, endpoint := range []string{"", "https://example.com", "http://[::1]:9000", "http://localhost:9000"} {
		t.Setenv("GRAFT_S3_ENDPOINT", endpoint)
		if _, err := openStore(t.Context(), "snapshots"); err != nil {
			t.Errorf("rejected %q: %v", endpoint, err)
		}
	}
}

func TestSnapshotUploadAfterGap(t *testing.T) {
	var calls []string
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method)
		key := strings.TrimPrefix(r.URL.Path, "/snapshots/run/")
		if r.Method == http.MethodPut {
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing write precondition")
			}
			if key == "0000000000000002.chunk" {
				w.WriteHeader(http.StatusPreconditionFailed)
			}
			return
		}
		if key == "0000000000000001.chunk" {
			w.WriteHeader(http.StatusNotFound)
			if _, err := io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>"); err != nil {
				t.Error(err)
			}
			return
		}
		if _, err := io.WriteString(w, "stored"); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	t.Setenv("GRAFT_S3_ENDPOINT", server.URL)
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	t.Setenv("AWS_REGION", "us-east-1")
	ctx := t.Context()
	s, err := openSnapshot(ctx, "s3://snapshots/run")
	if err != nil {
		t.Fatal(err)
	}
	upload := s.uploader()
	for i := range int64(3) {
		if err := upload(ctx, i, []byte("stored")); err != nil {
			t.Fatal(err)
		}
	}
	if err := upload(ctx, 2, []byte("edited")); err == nil {
		t.Fatal("accepted a conflicting chunk beyond the gap")
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(calls, " "); got != "GET GET PUT PUT GET PUT GET" {
		t.Fatalf("unexpected upload requests: %s", got)
	}
}
