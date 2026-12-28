package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestRestoreReadAhead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan int64, 4)
	read := func(ctx context.Context, i int64) ([]byte, error) {
		started <- i
		return []byte{byte(i)}, nil
	}
	var committed []int64
	err := restoreChunks(ctx, 2, 6, read, func(i int64, chunk []byte) error {
		if i == 2 {
			for _, want := range []int64{2, 3} {
				select {
				case n := <-started:
					if n != want {
						return errors.New("unexpected read order")
					}
				case <-ctx.Done():
					return errors.New("next read did not start while writing")
				}
			}
		}
		if chunk[0] != byte(i) {
			return errors.New("chunk out of order")
		}
		committed = append(committed, i)
		return nil
	})
	if err != nil || !slices.Equal(committed, []int64{2, 3, 4, 5}) {
		t.Fatalf("committed %v: %v", committed, err)
	}
}

func TestRestoreWriterFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	stopped := make(chan struct{})
	failure := errors.New("checkpoint failed")
	read := func(ctx context.Context, i int64) ([]byte, error) {
		if i == 0 {
			return []byte{1}, nil
		}
		close(started)
		defer close(stopped)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	err := restoreChunks(ctx, 0, 3, read, func(int64, []byte) error {
		select {
		case <-started:
			return failure
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if !errors.Is(err, failure) {
		t.Fatalf("lost checkpoint error: %v", err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("restore returned before the download stopped")
	}
}

func TestRestoreDownloadFailure(t *testing.T) {
	failure := errors.New("missing chunk")
	read := func(_ context.Context, i int64) ([]byte, error) {
		if i == 3 {
			return nil, failure
		}
		return []byte{1}, nil
	}
	var committed []int64
	err := restoreChunks(t.Context(), 2, 5, read, func(i int64, _ []byte) error {
		committed = append(committed, i)
		return nil
	})
	if !errors.Is(err, failure) || !slices.Equal(committed, []int64{2}) {
		t.Fatalf("committed %v: %v", committed, err)
	}
}

func TestRestoreMissingChunkResume(t *testing.T) {
	for _, count := range []int{1, 8} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			t.Setenv("GRAFT_PARTITIONS", strconv.Itoa(count))
			checkRestoreResume(t, count)
		})
	}
}

func checkRestoreResume(t *testing.T, count int) {
	t.Helper()
	prefix, dsn := os.Getenv("GRAFT_TEST_S3_URI"), os.Getenv("GRAFT_TEST_DATABASE_URL")
	if prefix == "" || dsn == "" {
		t.Skip("set GRAFT_TEST_S3_URI and GRAFT_TEST_DATABASE_URL for a disposable restore")
	}
	ctx := t.Context()
	name := "resume_" + bson.NewObjectID().Hex()
	s, err := openSnapshot(ctx, prefix+"/"+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASE_URL", dsn)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	table := pgx.Identifier{"public", name}.Sanitize()
	defer conn.Exec(ctx, "DROP TABLE IF EXISTS "+table)
	defer conn.Exec(ctx, "DELETE FROM public.graft_completions WHERE target=$1", name)

	// Withhold the middle chunk until after the first restore fails.
	hash := sha256.New()
	var missing []byte
	for i := range int64(3) {
		raw, err := bson.Marshal(bson.D{{Key: "_id", Value: i}, {Key: "qty", Value: i + 1}})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		hash.Write(sum[:])
		data := append(raw, sum[:]...)
		if i == 1 {
			missing = data
			continue
		}
		if err := s.upload(ctx, i, data); err != nil {
			t.Fatal(err)
		}
	}
	m := manifest{Version: 1, Database: "graft_test", Collection: name, Rows: 3, Chunks: 3, SHA256: hex.EncodeToString(hash.Sum(nil))}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.put(ctx, s.prefix+"/manifest.json", data); err != nil {
		t.Fatal(err)
	}
	cols := []string{"qty:bigint"}
	if err := s.restore(ctx, name, cols); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing chunk, got %v", err)
	}
	var stage string
	var copied int64
	var hidden bool
	if err := conn.QueryRow(ctx, "SELECT stage,copied,to_regclass($2) IS NULL FROM public.graft_checkpoints WHERE target=$1", name, table).Scan(&stage, &copied, &hidden); err != nil {
		t.Fatal(err)
	}
	if !hidden || copied != 1 {
		t.Fatalf("hidden=%v copied=%d", hidden, copied)
	}
	var first bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=1 AND min(qty)=1 FROM "+pgx.Identifier{"public", stage}.Sanitize()).Scan(&first); err != nil || !first {
		t.Fatalf("unexpected staging contents: %v", err)
	}
	checkLayout := func(relation string) {
		t.Helper()
		var ok bool
		err := conn.QueryRow(ctx, `SELECT CASE WHEN $2::int=1 THEN relkind='r' ELSE relkind='p' AND
   (SELECT count(*) FROM pg_partition_tree(oid) WHERE isleaf)=$2::int END
   FROM pg_class WHERE oid=to_regclass($1)`, relation, count).Scan(&ok)
		if err != nil || !ok {
			t.Fatalf("expected %d partition(s) in %s: %v", count, relation, err)
		}
	}
	checkLayout(pgx.Identifier{"public", stage}.Sanitize())
	t.Setenv("GRAFT_PARTITIONS", "4")
	if err := s.restore(ctx, name, cols); err == nil || !strings.Contains(err.Error(), "checkpoint mismatch") {
		t.Fatalf("changed layout on resume: %v", err)
	}
	t.Setenv("GRAFT_PARTITIONS", strconv.Itoa(count))
	if err := s.upload(ctx, 1, missing); err != nil {
		t.Fatal(err)
	}
	if err := s.restore(ctx, name, cols); err != nil {
		t.Fatal(err)
	}
	checkLayout(table)
	if err := s.restore(ctx, name, cols); err != nil {
		t.Fatalf("published retry: %v", err)
	}
	t.Setenv("GRAFT_PARTITIONS", "4")
	if err := s.restore(ctx, name, cols); err == nil || !strings.Contains(err.Error(), "matching completion record") {
		t.Fatalf("changed layout after publication: %v", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=3 AND sum(qty)=6 AND NOT EXISTS (SELECT FROM public.graft_checkpoints WHERE target=$1) FROM "+table, name).Scan(&ok); err != nil || !ok {
		t.Fatalf("invalid resumed copy: %v", err)
	}
}
