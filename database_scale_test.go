package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"flag"
	"math"
	"math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var shardBytes = flag.String("graft.shard-bytes", "", "BSON bytes per indexed FerretDB migration")

func shardRange(index, size int64) (int64, int64, bool) {
	if index < 0 || size <= 0 || size%streamRowBytes != 0 || index >= math.MaxInt64/size {
		return 0, 0, false
	}
	rows := size / streamRowBytes
	return index * rows, (index + 1) * rows, true
}

func TestShardRange(t *testing.T) {
	const size = 10_000_000_000
	var next int64
	for i := range int64(100_000) {
		first, end, ok := shardRange(i, size)
		if !ok || first != next || (end-first)*streamRowBytes != size {
			t.Fatalf("invalid range %d", i)
		}
		next = end
	}
	if next*streamRowBytes != petabyteBytes {
		t.Fatal("incomplete petabyte")
	}
	for _, p := range [][2]int64{{-1, size}, {0, 0}, {1, 1025}, {math.MaxInt64, size}} {
		if _, _, ok := shardRange(p[0], p[1]); ok {
			t.Fatalf("accepted %v", p)
		}
	}
}

// The ID determines every byte, so a second pass can check rows in any order.
func fillShardRow(doc bson.Raw, id int64) {
	var seed [32]byte
	binary.LittleEndian.PutUint64(seed[:], uint64(id))
	copy(doc.Lookup("_id").Value, seed[:8])
	_, payload := doc.Lookup("payload").Binary()
	_, _ = rand.NewChaCha8(seed).Read(payload)
}

func TestDatabaseShard(t *testing.T) {
	if *shardBytes == "" {
		t.Skip("set -graft.shard-bytes")
	}
	target, err := strconv.ParseInt(*shardBytes, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	index, err := strconv.ParseInt(os.Getenv("JOB_COMPLETION_INDEX"), 10, 64)
	first, end, ok := shardRange(index, target)
	if err != nil || !ok {
		t.Fatal("set a nonnegative JOB_COMPLETION_INDEX and a positive shard size divisible by 1024 within int64 capacity")
	}
	if os.Getenv("GRAFT_TEST_DATABASE_URL") == "" || os.Getenv("GRAFT_TEST_FERRETDB_URI") == "" {
		t.Fatal("set both test database connections")
	}
	var elapsed time.Duration
	t.Cleanup(func() {
		if !t.Failed() && !t.Skipped() {
			t.Logf("graft-shard job=%s index=%d verified_bytes=%d rows=%d migration=%s", os.Getenv("GRAFT_BENCH_JOB_UID"), index, target, end-first, elapsed)
		}
	})
	coll, conn := integrationSource(t)
	ctx, stop := signal.NotifyContext(t.Context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	name := coll.Name()
	t.Logf("index=%d collection=%s ids=[%d,%d)", index, name, first, end)
	template := streamDocument(t)
	for id := first; id < end; {
		batch := make([]any, min(1000, end-id))
		for j := range batch {
			raw := bson.Raw(bytes.Clone(template))
			fillShardRow(raw, id)
			batch[j] = raw
			id++
		}
		if _, err := coll.InsertMany(ctx, batch); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	n, size, err := migrate(ctx, "graft_test", name, name)
	if err != nil {
		t.Fatal(err)
	}
	elapsed = time.Since(start)
	table := pgx.Identifier{"public", name}.Sanitize()
	defer func() {
		// Cancelling a streaming query can close its connection.
		if conn.IsClosed() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			db, err := pgx.ConnectConfig(cleanup, conn.Config())
			if err != nil {
				t.Errorf("reconnect for cleanup: %v", err)
				return
			}
			defer closeResource(db.Close)
			conn = db
		}
		cleanupSQL(t, conn, "DROP TABLE "+table)
		if os.Getenv("GRAFT_BATCH_ROWS") != "" {
			cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
		}
	}()
	if n != end-first || size != target {
		t.Fatalf("copied %d rows and %d BSON bytes", n, size)
	}
	rows, err := conn.Query(ctx, "SELECT raw_bson, id FROM "+table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var checked int64
	for rows.Next() {
		raw := bson.Raw(rows.RawValues()[0])
		id, ok := raw.Lookup("_id").Int64OK()
		if !ok || id < first || id >= end {
			t.Fatalf("unexpected ID %d", id)
		}
		fillShardRow(template, id)
		key := rows.RawValues()[1]
		if !bytes.Equal(raw, template) || len(key) != 9 || key[0] != byte(bson.TypeInt64) || binary.LittleEndian.Uint64(key[1:]) != uint64(id) {
			t.Fatalf("BSON differs at ID %d", id)
		}
		checked += int64(len(raw))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if checked != target {
		t.Fatalf("verified %d bytes, expected %d", checked, target)
	}
}
