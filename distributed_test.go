package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestDistributedSettings(t *testing.T) {
	for _, role := range []string{"other", "worker", "coordinator"} {
		t.Setenv("GRAFT_ROLE", role)
		t.Setenv("GRAFT_WORKERS", "1")
		if _, _, err := migrate(t.Context(), "shop", "orders", "copy"); err == nil || !strings.Contains(err.Error(), "GRAFT_ROLE") {
			t.Fatalf("%q: %v", role, err)
		}
	}
}

func TestDistributedResume(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	name := coll.Name()
	docs := make([]any, 40)
	for i := range docs {
		docs[i] = bson.M{"_id": int64(i), "qty": i}
	}
	if _, err := coll.InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFT_BATCH_ROWS", "3")
	t.Setenv("GRAFT_RUN_ID", name)
	t.Setenv("GRAFT_WORKERS", "4")
	t.Setenv("GRAFT_ROLE", "coordinator")
	if url := os.Getenv("GRAFT_TEST_SOURCE_PG"); url != "" {
		t.Setenv("GRAFT_SOURCE_PG", url)
		t.Setenv("GRAFT_READER", "postgres")
	}
	first, stop := context.WithCancel(ctx)
	defer stop()
	result := make(chan error, 1)
	run := func(ctx context.Context) {
		_, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint")
		result <- err
	}
	go run(first)
	var stage string
	for {
		err := conn.QueryRow(ctx, "SELECT stage FROM public.graft_checkpoints JOIN public.graft_ranges USING(target) WHERE target=$1 LIMIT 1", name).Scan(&stage)
		if err == nil {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("coordinator returned early: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	stop()
	if err := <-result; err == nil {
		t.Fatal("cancelled coordinator succeeded")
	}
	t.Setenv("GRAFT_ROLE", "worker")
	if _, _, err := migrate(ctx, "graft_test", name, name, "qty:text"); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("worker accepted mismatched mapping: %v", err)
	}
	// Disconnect this worker in its second COPY, after one committed batch.
	staging := pgx.Identifier{"public", stage}.Sanitize()
	fail := pgx.Identifier{"public", stage + "_disconnect"}.Sanitize()
	if _, err := conn.Exec(ctx, `CREATE FUNCTION `+fail+`() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN
  PERFORM pg_terminate_backend(pg_backend_pid());
  RETURN NEW;
 END $$;
 CREATE TRIGGER disconnect BEFORE INSERT ON `+staging+`
 FOR EACH ROW WHEN (NEW.qty=4) EXECUTE FUNCTION `+fail+`()`); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, conn, "DROP FUNCTION IF EXISTS "+fail+"() CASCADE")
	var disconnect *pgconn.PgError
	if _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); !errors.As(err, &disconnect) || disconnect.Code != "57P01" {
		t.Fatalf("expected worker disconnect: %v", err)
	}
	if _, err := conn.Exec(ctx, "DROP FUNCTION "+fail+"() CASCADE"); err != nil {
		t.Fatal(err)
	}
	var checkpointOK bool
	if err := conn.QueryRow(ctx, `SELECT copied=3 AND NOT done AND
 (SELECT count(*)=3 AND sum(qty)=3 FROM `+staging+`)
 FROM public.graft_ranges WHERE target=$1 AND part=0`, name).Scan(&checkpointOK); err != nil || !checkpointOK {
		t.Fatalf("failed batch changed staged rows or checkpoint: %v", err)
	}
	owner, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := owner.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	if _, err := owner.Exec(ctx, "SELECT pg_advisory_lock(hashtext($1),0)", stage); err != nil {
		t.Fatal(err)
	}
	// A stalled peer holding the parent row must not block range commits.
	stalled, err := owner.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stalled.Exec(ctx, "SELECT target FROM public.graft_checkpoints WHERE target=$1 FOR UPDATE", name); err != nil {
		t.Fatal(err)
	}
	go run(ctx)
	for {
		var copied int64
		if err := conn.QueryRow(ctx, "SELECT sum(copied) FROM public.graft_ranges WHERE target=$1", name).Scan(&copied); err != nil {
			t.Fatal(err)
		}
		var blocked bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT FROM pg_stat_activity WHERE $1::integer=ANY(pg_blocking_pids(pid)))", int32(owner.PgConn().PID())).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			cancel()
			workerErr := <-result
			t.Fatalf("range commit blocked by parent checkpoint, worker returned %v", workerErr)
		}
		if copied == 33 {
			break
		}
		select {
		case err := <-result:
			t.Fatalf("worker returned early: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if err := owner.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	var hidden bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", "public."+name).Scan(&hidden); err != nil || !hidden {
		t.Fatalf("worker published: %v", err)
	}
	t.Setenv("GRAFT_ROLE", "coordinator")
	run(ctx)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=40 AND sum(qty)=780 FROM "+table).Scan(&ok); err != nil || !ok {
		t.Fatalf("publication: %v", err)
	}
	t.Setenv("GRAFT_ROLE", "worker")
	if n, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); err != nil || n != 0 {
		t.Fatalf("late worker: %d %v", n, err)
	}
	if _, _, err := migrate(ctx, "graft_test", name, name, "qty:text"); err == nil || !strings.Contains(err.Error(), "completion mismatch") {
		t.Fatalf("late worker accepted different mapping: %v", err)
	}
	for _, runID := range []string{"", name + "_other"} {
		t.Setenv("GRAFT_RUN_ID", runID)
		if _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); err == nil || !strings.Contains(err.Error(), "completion mismatch") {
			t.Errorf("late worker accepted run %q: %v", runID, err)
		}
	}
	t.Setenv("GRAFT_RUN_ID", name)
	if err := coll.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	if n, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); err != nil || n != 0 {
		t.Errorf("late worker needed the source after publication: %d %v", n, err)
	}
}

func TestRangePolling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var backoff rangeBackoff
		for _, upper := range []time.Duration{250, 500, 1000, 2000, 2000, 250} {
			if upper == 250 {
				backoff.reset()
			}
			start := time.Now()
			if err := backoff.wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			maxDelay := upper * time.Millisecond
			if d := time.Since(start); d < maxDelay/2 || d > maxDelay {
				t.Fatalf("waited %s, want %s to %s", d, maxDelay/2, maxDelay)
			}
		}
		start := time.Now()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Millisecond, cancel)
		if err := backoff.wait(ctx); err != context.Canceled || time.Since(start) != time.Millisecond {
			t.Fatalf("cancellation took %s, error %v", time.Since(start), err)
		}
	})
}
