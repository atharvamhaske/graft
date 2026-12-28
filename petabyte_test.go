package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

const petabyteBytes int64 = 1_000_000_000_000_000

var petabytePlan = flag.Bool("graft.petabyte", false, "walk every 8 MiB chunk key for a decimal petabyte without transferring payloads")

// Pass only object keys through the real downloader lanes. No payload I/O is timed here.
func TestPetabytePlan(t *testing.T) {
	if !*petabytePlan {
		t.Skip("set -graft.petabyte to check the full address range")
	}
	const total = petabyteBytes
	const chunks = (total + snapshotChunk - 1) / snapshotChunk
	const rowBytes = streamRowBytes
	const interrupt = (1<<32)/(snapshotChunk/rowBytes) + 1
	s := snapshot{prefix: "orders"}
	var next, covered int64
	read := func(_ context.Context, i int64) (verifiedChunk, error) {
		return verifiedChunk{data: []byte(s.key(i))}, nil
	}
	failure := errors.New("simulated checkpoint interruption")
	write := func(i int64, key []byte) error {
		if i != next {
			t.Fatalf("got chunk %d, expected %d", i, next)
		}
		n, ok := strings.CutPrefix(string(key), "orders/")
		if !ok || len(n) != 22 || !strings.HasSuffix(n, ".chunk") {
			t.Fatalf("invalid snapshot key %q", key)
		}
		parsed, err := strconv.ParseInt(n[:16], 10, 64)
		if err != nil || parsed != next {
			t.Fatalf("wrong key at %d: %q", next, key)
		}
		covered += min(snapshotChunk, total-covered)
		next++
		return nil
	}
	err := restoreChunks(t.Context(), 0, chunks, 4, read, func(i int64, data []byte) error {
		if i == interrupt {
			return failure
		}
		return write(i, data)
	})
	if !errors.Is(err, failure) || next != interrupt || covered/rowBytes <= 1<<32 {
		t.Fatalf("interruption at %d: %v", next, err)
	}
	kind, value, err := bson.MarshalValue(next)
	if err != nil {
		t.Fatal(err)
	}
	resume, ok := (bson.RawValue{Type: kind, Value: value}).Int64OK()
	if !ok || resume != next {
		t.Fatal("lost checkpoint")
	}
	if err := restoreChunks(t.Context(), resume, chunks, 4, read, write); err != nil {
		t.Fatal(err)
	}
	if covered != total || next != chunks {
		t.Fatalf("covered %d logical bytes in %d chunks", covered, next)
	}
	t.Logf("checked %d consecutive keys through %s, resumed at %d, logical bytes %d, payload bytes transferred 0", next, s.key(next-1), resume, covered)
}

// Simulate the prefix only. The last partial chunk goes through the SDK, COPY and checkpoint transaction.
func TestPetabyteTail(t *testing.T) {
	dsn := os.Getenv("GRAFT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set GRAFT_TEST_DATABASE_URL for the sparse restore test")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(conn.Close)
	t.Setenv("DATABASE_URL", dsn)
	t.Setenv("GRAFT_PARTITIONS", "1")
	t.Setenv("GRAFT_S3_DOWNLOADS", "1")
	const rows = petabyteBytes / streamRowBytes
	const last = (rows - 1) / streamRowsPerChunk
	const first = last * streamRowsPerChunk
	m := manifest{Version: 1, Database: "shop", Collection: "orders", Rows: rows, Chunks: last + 1, SHA256: strings.Repeat("0", 64)}
	tail := streamObject(streamDocument(t), rows, last)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/snapshots/run/manifest.json":
			if err := json.NewEncoder(w).Encode(m); err != nil {
				t.Error(err)
			}
		case "/snapshots/run/0000000000000000.chunk":
			w.WriteHeader(http.StatusNotFound)
			if _, err := w.Write([]byte("<Error><Code>NoSuchKey</Code></Error>")); err != nil {
				t.Error(err)
			}
		case "/snapshots/run/0000000119209289.chunk":
			if _, err := w.Write(tail); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected download %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	s := testSnapshot(t, server.URL)
	name := "tail_" + bson.NewObjectID().Hex()
	run := func() error { return s.restore(ctx, name, []string{"_id:bigint"}) }
	if err := run(); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing first chunk: %v", err)
	}
	var stage string
	kind, key, err := bson.MarshalValue(int64(last))
	if err != nil {
		t.Fatal(err)
	}
	err = conn.QueryRow(ctx, `UPDATE public.graft_checkpoints SET copied=$2,last_id=$3 WHERE target=$1 RETURNING stage`, name, first, append([]byte{byte(kind)}, key...)).Scan(&stage)
	if err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", stage}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_checkpoints WHERE target=$1", name)
	if err := run(); err == nil || !strings.Contains(err.Error(), "staged 4512 rows, expected 976562500000") {
		t.Fatalf("expected incomplete restore: %v", err)
	}
	var ok bool
	err = conn.QueryRow(ctx, `SELECT copied=$2 AND to_regclass($1) IS NULL AND
 NOT EXISTS(SELECT FROM public.graft_completions WHERE target=$1)
 AND (SELECT count(*)=$2-$3 AND min(_id)=$3 AND max(_id)=$2-1 AND count(DISTINCT _id)=count(*) AND bool_and(octet_length(raw_bson)=1024) FROM `+table+`)
 FROM public.graft_checkpoints WHERE target=$1`, name, rows, first).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("invalid final checkpoint or partial publication: %v", err)
	}
}
