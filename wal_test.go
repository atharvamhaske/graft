package main

import (
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestAsyncCommitRejected(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	if _, err := coll.InsertOne(ctx, bson.M{"_id": 1}); err != nil {
		t.Fatal(err)
	}
	dsn, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	q := dsn.Query()
	q.Set("synchronous_commit", "off")
	dsn.RawQuery = q.Encode()
	t.Setenv("DATABASE_URL", dsn.String())
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+pgx.Identifier{"public", name}.Sanitize())
	if _, _, err := migrate(ctx, "graft_test", name, name); err == nil || !strings.Contains(err.Error(), "synchronous_commit") {
		t.Fatalf("unsafe commit allowed: %v", err)
	}
}

func TestUnloggedResumeRejected(t *testing.T) {
	for _, n := range []string{"1", "4"} {
		t.Run(n, func(t *testing.T) { t.Setenv("GRAFT_PARTITIONS", n); testUnloggedResume(t, n != "1") })
	}
}

func testUnloggedResume(t *testing.T, partitioned bool) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_BATCH_ROWS", "1")
	if _, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "qty": 1}, bson.M{"_id": 2, "qty": "bad"}}); err != nil {
		t.Fatal(err)
	}
	run := func() error { _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); return err }
	if err := run(); err == nil || !strings.Contains(err.Error(), "qty") {
		t.Fatal(err)
	}
	var stage string
	if err := conn.QueryRow(ctx, "SELECT stage FROM graft_checkpoints WHERE target=$1", name).Scan(&stage); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", stage}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+pgx.Identifier{"public", name}.Sanitize())
	defer cleanupSQL(t, conn, "DELETE FROM graft_checkpoints WHERE target=$1", name)
	defer cleanupSQL(t, conn, "DELETE FROM graft_completions WHERE target=$1", name)
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": 2}, bson.M{"$set": bson.M{"qty": 2}}); err != nil {
		t.Fatal(err)
	}
	relation := table
	if partitioned {
		if err := conn.QueryRow(ctx, "SELECT relid::text FROM pg_partition_tree($1::regclass) WHERE isleaf LIMIT 1", table).Scan(&relation); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE "+relation+" SET UNLOGGED"); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "WAL") {
		t.Fatalf("unsafe resume: %v", err)
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE "+relation+" SET LOGGED"); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
}

func TestUnloggedPublishedTableRejected(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_BATCH_ROWS", "1")
	t.Setenv("GRAFT_RUN_ID", "same-run")
	if _, err := coll.InsertOne(ctx, bson.M{"_id": 1}); err != nil {
		t.Fatal(err)
	}
	run := func() error { _, _, err := migrate(ctx, "graft_test", name, name); return err }
	if err := run(); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	if _, err := conn.Exec(ctx, "ALTER TABLE "+table+" SET UNLOGGED"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"same-run", ""} {
		t.Setenv("GRAFT_RUN_ID", id)
		if err := run(); err == nil || !strings.Contains(err.Error(), "not a permanent logged table") {
			t.Errorf("run ID %q: %v", id, err)
		}
	}
}
