package main

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestPartitionCount(t *testing.T) {
	for _, value := range []string{"0", "-1", "1025", "two"} {
		t.Setenv("GRAFT_PARTITIONS", value)
		t.Setenv("FERRETDB_URI", "invalid")
		if _, _, err := migrate(t.Context(), "shop", "orders", "orders"); err == nil || !strings.Contains(err.Error(), "GRAFT_PARTITIONS") {
			t.Fatalf("accepted %q: %v", value, err)
		}
		if err := (snapshot{}).restore(t.Context(), "orders", nil); err == nil || !strings.Contains(err.Error(), "GRAFT_PARTITIONS") {
			t.Fatalf("restore accepted %q: %v", value, err)
		}
	}
}

func TestPartitionedTarget(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	docs := make([]any, 512)
	for i := range docs {
		docs[i] = bson.M{"_id": i, "qty": i}
	}
	if _, err := coll.InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFT_PARTITIONS", "8")
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	run := func() (int64, int64, error) { return migrate(ctx, "graft_test", name, name, "qty:bigint") }
	check := func() {
		t.Helper()
		var ok bool
		if err := conn.QueryRow(ctx, "SELECT count(*)=512 AND sum(qty)=130816 AND count(distinct tableoid)=8 FROM "+table).Scan(&ok); err != nil || !ok {
			t.Fatalf("partition contents: %v", err)
		}
	}
	if _, _, err := run(); err != nil {
		t.Fatal(err)
	}
	check()
	if _, err := conn.Exec(ctx, "DROP TABLE "+table); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFT_WORKERS", "3")
	t.Setenv("GRAFT_BATCH_ROWS", "25")
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	if _, _, err := run(); err != nil {
		t.Fatal(err)
	}
	check()
	if n, _, err := run(); err != nil || n != 0 {
		t.Fatalf("completion retry: %d %v", n, err)
	}
	if _, err := conn.Exec(ctx, "UPDATE "+table+" SET qty=-1 WHERE qty=42"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), `column "qty" mismatch`) {
		t.Fatalf("expected mapped value mismatch: %v", err)
	}
	t.Setenv("GRAFT_PARTITIONS", "4")
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "matching completion record") {
		t.Fatalf("changed partition count: %v", err)
	}
}
