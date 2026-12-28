package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestCutoverWriter(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("set GRAFT_TEST_SOURCE_PG for PostgreSQL-backed FerretDB")
	}
	coll, conn := integrationSource(t)
	name := coll.Name()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	t.Setenv("GRAFT_SOURCE_PG", url)
	t.Setenv("GRAFT_READER", "postgres")
	t.Setenv("GRAFT_BATCH_ROWS", "2")
	t.Setenv("GRAFT_WORKERS", "1")
	run := func() error {
		_, _, err := migrate(ctx, "graft_test", name, name, "_id:bigint", "population:bigint")
		return err
	}
	var rows int64
	if *benchGeoNames != "" {
		rows = seedGeoNames(ctx, t, coll)
	}
	// Negative IDs sort before the optional GeoNames rows.
	if _, err := coll.InsertMany(ctx, []any{
		bson.M{"_id": int64(-3), "population": 1},
		bson.M{"_id": int64(-2), "population": 2},
		bson.M{"_id": int64(-1), "population": "invalid"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "cannot map BSON") {
		t.Fatalf("expected mapping failure: %v", err)
	}
	var stage string
	var copied int64
	if err := conn.QueryRow(ctx, "SELECT stage,copied FROM public.graft_checkpoints WHERE target=$1", name).Scan(&stage, &copied); err != nil || copied != 2 {
		t.Fatalf("checkpoint %d: %v", copied, err)
	}
	if _, err := coll.DeleteOne(ctx, bson.M{"_id": int64(-3)}); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.UpdateMany(ctx, bson.M{"_id": bson.M{"$lt": int64(0)}}, bson.M{"$set": bson.M{"population": 50}}); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.InsertOne(ctx, bson.M{"_id": int64(-4), "population": 4}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFT_BATCH_ROWS", "2000")
	source, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := source.Close(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	var physical string
	if err := source.QueryRow(ctx, "SELECT _jsonb->>'table' FROM graft_test._ferretdb_database_metadata WHERE _jsonb->>'_id'=$1", name).Scan(&physical); err != nil {
		t.Fatal(err)
	}
	relation := pgx.Identifier{"graft_test", physical}.Sanitize()
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)

	// Allow COPY and replay, but hold verification until the late writer queues.
	gate, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := gate.Rollback(context.Background()); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			t.Error(err)
		}
	}()
	staging := pgx.Identifier{"public", stage}.Sanitize()
	if _, err := gate.Exec(ctx, "LOCK TABLE "+staging+" IN ROW EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	migration := make(chan error, 1)
	wg.Go(func() { migration <- run() })
	waitLock := func(db *pgx.Conn, rel, mode string, granted bool, result <-chan error) {
		t.Helper()
		for {
			var found bool
			err := db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_locks WHERE relation=to_regclass($1) AND mode=$2 AND granted=$3)`, rel, mode, granted).Scan(&found)
			if err != nil {
				t.Fatal(err)
			}
			if found {
				return
			}
			select {
			case err := <-result:
				t.Fatalf("finished before %s on %s: %v", mode, rel, err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitLock(conn, staging, "ShareLock", false, migration)
	waitLock(source, relation, "ShareLock", true, migration)
	late := bson.M{"_id": int64(-5), "population": 5}
	writer := make(chan error, 1)
	start := time.Now()
	var elapsed time.Duration
	wg.Go(func() { _, err := coll.InsertOne(ctx, late); elapsed = time.Since(start); writer <- err })
	waitLock(source, relation, "RowExclusiveLock", false, writer)
	released := time.Now()
	if err := gate.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-migration; err != nil {
		t.Fatal(err)
	}
	if err := <-writer; err != nil {
		t.Fatal(err)
	}
	var ok bool
	err = conn.QueryRow(ctx, `SELECT count(*)=$1 AND array_agg(_id ORDER BY _id) FILTER (WHERE _id<0)=ARRAY[-4,-2,-1]::bigint[]
 AND array_agg(population ORDER BY _id) FILTER (WHERE _id<0)=ARRAY[4,50,50]::bigint[] FROM `+table, rows+3).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("incorrect cutover rows: %v", err)
	}
	if err := coll.FindOne(ctx, late).Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("published %d rows, late insert took %s including %s to observe the queued lock", rows+3, elapsed, released.Sub(start))
}
