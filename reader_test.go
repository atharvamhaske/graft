package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestStoredBSON(t *testing.T) {
	for _, data := range []string{
		`{"x":1}`,
		`{"$s":{"$k":["x"],"p":{"x":{"t":"unknown"}}},"x":1}`,
		`{"$s":{"$k":["x"],"p":{"x":{"t":"int"}}},"x":2147483648}`,
		`{"$s":{"$k":["x"],"p":{"x":{"t":"array"}}},"x":[1]}`,
	} {
		if _, err := storedBSON([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestDirectReader(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("set GRAFT_TEST_SOURCE_PG")
	}
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_SOURCE_PG", url)
	t.Setenv("GRAFT_READER", "postgres")
	t.Setenv("GRAFT_BATCH_ROWS", "1")
	t.Setenv("GRAFT_WORKERS", "2")
	for _, id := range []string{"zz", "a", "z", "é", "a'b", "aa"} {
		doc := bson.D{
			{Key: "_id", Value: id},
			{Key: "ordered", Value: bson.D{{Key: "z", Value: int32(-1)}, {Key: "a", Value: int64(9007199254740993)}}},
			{Key: "array", Value: bson.A{
				true, nil, 1.234, bson.DateTime(-1234), bson.Binary{Subtype: 128, Data: []byte("hi")},
				bson.Regex{Pattern: "abc", Options: "i"}, bson.Timestamp{T: 123, I: 4}, bson.NewObjectID(), bson.M{"x": "y"},
			}},
			{Key: "empty", Value: bson.A{}},
		}
		if _, err := coll.InsertOne(ctx, doc); err != nil {
			t.Fatal(err)
		}
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	if n, _, err := migrate(ctx, "graft_test", name, name, "_id:text"); err != nil || n != 6 {
		t.Fatalf("copied %d: %v", n, err)
	}
	want, err := coll.FindOne(ctx, bson.M{"_id": "zz"}).Raw()
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	if err := conn.QueryRow(ctx, "SELECT raw_bson FROM "+table+" WHERE _id='zz'").Scan(&got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wire mismatch: %v", err)
	}
}
