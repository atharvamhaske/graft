package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// Exercise the SDK over loopback, without a live bucket or database.
func BenchmarkSnapshotChunk(b *testing.B) {
	const rows = 1024
	doc := func(payload string) bson.Raw {
		data, err := bson.Marshal(bson.D{{Key: "_id", Value: 1}, {Key: "payload", Value: payload}})
		if err != nil {
			b.Fatal(err)
		}
		return data
	}
	raw := doc(strings.Repeat("a", snapshotChunk/rows-len(doc(""))))
	data := make([]byte, 0, snapshotChunk+sha256.Size)
	for range rows {
		data = append(data, raw...)
	}
	sum := sha256.Sum256(data)
	data = append(data, sum[:]...)
	objectSum := sha256.Sum256(data)
	checksum := base64.StdEncoding.EncodeToString(objectSum[:])
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut:
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				b.Error(err)
			}
		case strings.HasPrefix(r.URL.Path, "/snapshots/stage/"):
			w.WriteHeader(http.StatusNotFound)
			if _, err := io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>"); err != nil {
				b.Error(err)
			}
		default:
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			if _, err := w.Write(data); err != nil {
				b.Error(err)
			}
		}
	}))
	defer server.Close()
	b.Setenv("GRAFT_S3_ENDPOINT", server.URL)
	b.Setenv("AWS_ACCESS_KEY_ID", "test")
	b.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	b.Setenv("AWS_REGION", "us-east-1")
	store, err := openStore(b.Context(), "snapshots")
	if err != nil {
		b.Fatal(err)
	}
	b.Run("read", func(b *testing.B) {
		s := snapshot{store: store, prefix: "read"}
		b.SetBytes(snapshotChunk)
		for b.Loop() {
			if _, err := s.chunk(b.Context(), 0); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("stage", func(b *testing.B) {
		s := snapshot{store: store, prefix: "stage"}
		b.SetBytes(snapshotChunk)
		for b.Loop() {
			m := manifest{Version: 1}
			cursor := sourceCursor{next: func(context.Context) (bson.Raw, error) {
				if m.Rows == rows {
					return nil, nil
				}
				return raw, nil
			}}
			if err := s.write(b.Context(), cursor, &m, rows); err != nil {
				b.Fatal(err)
			}
			if m.Chunks != 1 {
				b.Fatalf("wrote %d chunks", m.Chunks)
			}
		}
	})
}

// BenchmarkSnapshotRestore measures complete restores of a fixed, pre-staged snapshot.
func BenchmarkSnapshotRestore(b *testing.B) {
	uri, dsn := os.Getenv("GRAFT_BENCH_S3_URI"), os.Getenv("GRAFT_TEST_DATABASE_URL")
	if uri == "" || dsn == "" {
		b.Skip("set GRAFT_BENCH_S3_URI and GRAFT_TEST_DATABASE_URL for a disposable benchmark")
	}
	ctx := b.Context()
	s, err := openSnapshot(ctx, uri)
	if err != nil {
		b.Fatal(err)
	}
	b.Setenv("DATABASE_URL", dsn)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := conn.Close(context.Background()); err != nil {
			b.Error(err)
		}
	}()
	name := "bench_" + bson.NewObjectID().Hex()
	table := pgx.Identifier{"public", name}.Sanitize()
	for b.Loop() {
		if err := s.restore(ctx, name, nil); err != nil {
			b.Fatal(err)
		}
		b.StopTimer()
		if _, err := conn.Exec(ctx, "DROP TABLE "+table); err != nil {
			b.Fatal(err)
		}
		if _, err := conn.Exec(ctx, "DELETE FROM public.graft_completions WHERE target=$1", name); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}
