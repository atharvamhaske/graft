package main

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestParallelResume(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_BATCH_ROWS", "2")
	t.Setenv("GRAFT_WORKERS", "3")
	docs := make([]any, 15)
	for i := range docs {
		docs[i] = bson.M{"_id": int64(i*100 - 500), "qty": i}
	}
	docs[4] = bson.M{"_id": int64(-100), "qty": "bad"}
	if _, err := coll.InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	run := func() (int64, int64, error) { return migrate(ctx, "graft_test", name, name, "qty:bigint") }
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "qty") {
		t.Fatalf("expected mapping failure: %v", err)
	}
	var ranges int
	var copied int64
	if err := conn.QueryRow(ctx, "SELECT count(*),sum(copied) FROM public.graft_ranges WHERE target=$1", name).Scan(&ranges, &copied); err != nil || ranges != 3 || copied < 4 {
		t.Fatalf("%d ranges, %d copied: %v", ranges, copied, err)
	}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": int64(-100)}, bson.M{"$set": bson.M{"qty": 4}}); err != nil {
		t.Fatal(err)
	}
	n, _, err := run()
	if err != nil || n+copied != 15 {
		t.Fatalf("copied %d after %d: %v", n, copied, err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=15 AND sum(qty)=105 AND NOT EXISTS(SELECT FROM public.graft_ranges WHERE target=$1) FROM "+table, name).Scan(&ok); err != nil || !ok {
		t.Fatalf("invalid published result: %v", err)
	}
}

func TestWorkerLimit(t *testing.T) {
	for _, value := range []string{"0", "-1", "33", "bad"} {
		t.Setenv("GRAFT_WORKERS", value)
		t.Setenv("FERRETDB_URI", "invalid")
		if _, _, err := migrate(t.Context(), "shop", "orders", "orders"); err == nil || !strings.Contains(err.Error(), "GRAFT_WORKERS") {
			t.Fatal(value, err)
		}
	}
}

func TestParallelBoundaries(t *testing.T) {
	t.Run("cursor", func(t *testing.T) { t.Setenv("GRAFT_SOURCE_PG", ""); checkBoundaries(t) })
	if url := os.Getenv("GRAFT_TEST_SOURCE_PG"); url != "" {
		t.Run("backend", func(t *testing.T) { t.Setenv("GRAFT_SOURCE_PG", url); checkBoundaries(t) })
	}
}
func checkBoundaries(t *testing.T) {
	for kind, ids := range map[string][]any{
		"strings":   {"a", "a1", "aa", "z"},
		"objectIDs": {bson.NewObjectID(), bson.NewObjectID(), bson.NewObjectID()},
		"single":    {int32(-1)},
	} {
		t.Run(kind, func(t *testing.T) {
			coll, conn := integrationSource(t)
			ctx, name := t.Context(), coll.Name()
			t.Setenv("GRAFT_BATCH_ROWS", "1")
			t.Setenv("GRAFT_WORKERS", "4")
			for _, id := range ids {
				if _, err := coll.InsertOne(ctx, bson.M{"_id": id}); err != nil {
					t.Fatal(err)
				}
			}
			n, _, err := migrate(ctx, "graft_test", name, name)
			if err != nil || n != int64(len(ids)) {
				t.Fatalf("copied %d: %v", n, err)
			}
			defer cleanupSQL(t, conn, "DROP TABLE "+pgx.Identifier{"public", name}.Sanitize())
			defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
		})
	}
}

func TestBackendRanges(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("requires the PostgreSQL backend")
	}
	coll, _ := integrationSource(t)
	ctx := t.Context()
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{-9223372036854775808, -8, 0, 5, 9007199254740993, 9223372036854775807}
	for _, id := range ids {
		if _, err := coll.InsertOne(ctx, bson.M{"_id": id}); err != nil {
			t.Fatal(err)
		}
	}
	c, err := openCapture(ctx, url, "graft_test", coll.Name(), cfg.User)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.close(); err != nil {
			t.Error(err)
		}
	}()
	parts, err := c.backendRanges(ctx, 3, 2, false)
	if err != nil || len(parts) != 3 {
		t.Fatalf("ranges: %v, %v", parts, err)
	}
	for i, r := range parts {
		filter, err := r.filter()
		if err != nil {
			t.Fatal(err)
		}
		n, err := coll.CountDocuments(ctx, filter)
		if err != nil || n != 2 {
			t.Fatalf("range %d: count=%d err=%v", i, n, err)
		}
		if i > 0 {
			key := bson.RawValue{Type: bson.Type(r.lower[0]), Value: r.lower[1:]}
			if key.Int64() != ids[2*i] {
				t.Fatalf("wrong boundary %v", key)
			}
		}
	}
	if _, err := coll.InsertOne(ctx, bson.M{"_id": "mixed"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.backendRanges(ctx, 3, 2, false); err == nil {
		t.Fatal("accepted mixed IDs")
	}
}
