package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestDocumentRow(t *testing.T) {
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: int64(7)}, {Key: "tags", Value: bson.A{nil, true}}})
	if err != nil {
		t.Fatal(err)
	}
	row, err := documentRow(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(row[0].([]byte), []byte{18, 7, 0, 0, 0, 0, 0, 0, 0}) || !bytes.Equal(row[2].([]byte), raw) {
		t.Fatal("lost typed identifier or BSON")
	}
	if got := string(row[1].([]byte)); got != `{"_id":{"$numberLong":"7"},"tags":[null,true]}` {
		t.Fatal(got)
	}
}

func TestRollback(t *testing.T) {
	uri, url := os.Getenv("GRAFT_TEST_FERRETDB_URI"), os.Getenv("GRAFT_TEST_DATABASE_URL")
	if uri == "" || url == "" {
		t.Skip("set both GRAFT_TEST connection variables")
	}
	t.Setenv("FERRETDB_URI", uri)
	t.Setenv("DATABASE_URL", url)
	ctx := t.Context()
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Disconnect(ctx)
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	name := "graft_" + bson.NewObjectID().Hex()
	coll := client.Database("graft_test").Collection(name)
	defer coll.Drop(ctx)
	// An incompressible key larger than a PostgreSQL btree entry fails during COPY.
	key := make([]byte, 4096)
	rand.Read(key)
	_, err = coll.InsertMany(ctx, []any{bson.M{"_id": "first"}, bson.M{"_id": hex.EncodeToString(key)}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = migrate(ctx, "graft_test", name, name)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "54000" {
		t.Fatalf("expected index size error, got %v", err)
	}
	var absent bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", "public."+name).Scan(&absent); err != nil || !absent {
		t.Fatalf("rollback failed: %v", err)
	}
}

func BenchmarkDocumentRow(b *testing.B) {
	raw, err := bson.Marshal(bson.M{"_id": int64(1), "payload": string(bytes.Repeat([]byte("a"), 1024))})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := documentRow(raw); err != nil {
			b.Fatal(err)
		}
	}
}
