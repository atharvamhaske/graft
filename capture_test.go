package main

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestCapture(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("set GRAFT_TEST_SOURCE_PG to the disposable FerretDB backend")
	}
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	oid := bson.NewObjectID()
	if _, err := coll.InsertMany(ctx, []any{bson.M{"_id": int32(1), "qty": 1}, bson.M{"_id": "gone", "qty": 2}, bson.M{"_id": oid, "qty": 3}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GRAFT_SOURCE_PG", "")
	if _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}
	defer conn.Exec(ctx, "DROP TABLE "+table.Sanitize())
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	c, err := startCapture(ctx, url, "graft_test", name, cfg.User)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.close(); err != nil {
			t.Error(err)
		}
	}()
	for _, id := range []any{int32(1), oid, oid} {
		if _, err := coll.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$inc": bson.M{"qty": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := coll.DeleteOne(ctx, bson.M{"_id": "gone"}); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.InsertOne(ctx, bson.M{"_id": int64(9007199254740993), "qty": 7}); err != nil {
		t.Fatal(err)
	}
	cols, err := parseColumns([]string{"qty:bigint"})
	if err != nil {
		t.Fatal(err)
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := c.reconcile(ctx, tx, table, coll, []string{"id", "document", "raw_bson", "qty"}, cols); err != nil {
			return err
		}
		return verify(ctx, tx, table, coll, cols, 3, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=3 AND sum(qty)=14 FROM "+table.Sanitize()).Scan(&ok); err != nil || !ok {
		t.Fatalf("replay: %v", err)
	}
}
