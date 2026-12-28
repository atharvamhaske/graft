package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
	row, err := newRowEncoder().documentRow(raw)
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

func integrationSource(t testing.TB) (*mongo.Collection, *pgx.Conn) {
	t.Helper()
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
	t.Cleanup(func() {
		if err := client.Disconnect(context.Background()); err != nil {
			t.Error(err)
		}
	})
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	name := "graft_" + bson.NewObjectID().Hex()
	coll := client.Database("graft_test").Collection(name)
	t.Cleanup(func() {
		if err := coll.Drop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return coll, conn
}

func TestRollback(t *testing.T) {
	if os.Getenv("GRAFT_TEST_SOURCE_PG") != "" {
		t.Skip("oversized ID fixture requires SQLite-backed FerretDB, PostgreSQL rejects it on insert")
	}
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	// An incompressible key larger than a PostgreSQL btree entry fails during COPY.
	key := make([]byte, 4096)
	rand.Read(key)
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": "first"}, bson.M{"_id": hex.EncodeToString(key)}})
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

func benchmarkRaw(b *testing.B) bson.Raw {
	raw, err := bson.Marshal(bson.M{"_id": int64(1), "payload": string(bytes.Repeat([]byte("a"), 1024))})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	return raw
}

func BenchmarkDocumentRow(b *testing.B) {
	raw := benchmarkRaw(b)
	encoder := newRowEncoder()
	for b.Loop() {
		if _, err := encoder.documentRow(raw); err != nil {
			b.Fatal(err)
		}
	}
}

func TestMappedRow(t *testing.T) {
	cols, err := parseColumns([]string{"customer:text", "qty:bigint", "paid:boolean", "price:double", "optional:text", "missing:text"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := bson.Marshal(bson.M{"_id": 1, "customer": "Ada", "qty": int32(4), "paid": false, "price": 1.5, "optional": nil})
	if err != nil {
		t.Fatal(err)
	}
	row, err := newRowEncoder().documentRow(raw, cols...)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(row[3:], []any{"Ada", int64(4), false, 1.5, nil, nil}) {
		t.Fatal(row[3:])
	}
}

func TestMappedCopy(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	const large = int64(9007199254740993)
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "order": large, "paid": true, "price": 2.5}, bson.M{"_id": 2, "order": int32(3), "paid": nil, "price": 3.0}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = migrate(ctx, "graft_test", name, name, "order:bigint", "paid:boolean", "price:double")
	if err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	var ok bool
	err = conn.QueryRow(ctx, `SELECT count(*)=2 AND max("order")=9007199254740993 AND min("order")=3 AND count(paid)=1 AND bool_and(paid) AND sum(price)=5.5 FROM `+table).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("unexpected mapped rows: %v", err)
	}
}

func TestMappingMismatchRollsBack(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	_, err := coll.InsertMany(ctx, []any{bson.M{"qty": 1}, bson.M{"qty": 1.5}})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = migrate(ctx, "graft_test", name, name, "qty:bigint")
	if err == nil || !strings.Contains(err.Error(), `field "qty"`) {
		t.Fatalf("expected field error, got %v", err)
	}
	var absent bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", "public."+name).Scan(&absent); err != nil || !absent {
		t.Fatalf("rollback failed: %v", err)
	}
}

func TestInvalidColumns(t *testing.T) {
	for _, specs := range [][]string{{"id:text"}, {"value:text", "value:bigint"}, {"a:text); DROP TABLE orders"}, {"bad\x00name:text"}, {":text"}, {strings.Repeat("a", 64) + ":text"}} {
		if _, err := parseColumns(specs); err == nil {
			t.Errorf("accepted %q", specs)
		}
	}
}

func TestResume(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_BATCH_ROWS", "2")
	_, err := coll.InsertMany(ctx, []any{bson.M{"_id": 3, "qty": "invalid"}, bson.M{"_id": 1, "qty": 10}, bson.M{"_id": 2, "qty": 20}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(spec string) (int64, int64, error) { return migrate(ctx, "graft_test", name, name, spec) }
	if _, _, err := run("qty:bigint"); err == nil {
		t.Fatal("expected invalid third row")
	}
	var copied int64
	var hidden bool
	err = conn.QueryRow(ctx, "SELECT copied,to_regclass($1) IS NULL FROM public.graft_checkpoints WHERE target=$2", "public."+name, name).Scan(&copied, &hidden)
	if err != nil || copied != 2 || !hidden {
		t.Fatalf("checkpoint %d, hidden %v: %v", copied, hidden, err)
	}
	if _, _, err := run("qty:text"); err == nil || !strings.Contains(err.Error(), "checkpoint mismatch") {
		t.Fatalf("changed mapping: %v", err)
	}
	t.Run("unbatched retry", func(t *testing.T) {
		// Restore the parent test's batch size after removing the variable.
		t.Setenv("GRAFT_BATCH_ROWS", "")
		if err := os.Unsetenv("GRAFT_BATCH_ROWS"); err != nil {
			t.Fatal(err)
		}

		if _, _, err := migrate(ctx, "graft_test", name, name); err == nil || !strings.Contains(err.Error(), "checkpoint") {
			t.Fatalf("expected pending checkpoint to prevent publication, got %v", err)
		}
	})
	// Repair only the uncommitted test fixture.
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": 3}, bson.M{"$set": bson.M{"qty": 30}}); err != nil {
		t.Fatal(err)
	}
	var stage string
	if err := conn.QueryRow(ctx, "SELECT stage FROM public.graft_checkpoints WHERE target=$1", name).Scan(&stage); err != nil {
		t.Fatal(err)
	}
	staged := pgx.Identifier{"public", stage}.Sanitize()
	var originalJSON string
	var originalBSON []byte
	if err := conn.QueryRow(ctx, "SELECT document::text,raw_bson FROM "+staged+" WHERE qty=10").Scan(&originalJSON, &originalBSON); err != nil {
		t.Fatal(err)
	}
	for _, damage := range []string{"qty=11", "document='{}'", "raw_bson='\\x00'"} {
		if _, err := conn.Exec(ctx, "UPDATE "+staged+" SET "+damage+" WHERE qty=10"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := run("qty:bigint"); err == nil || !strings.Contains(err.Error(), "verification failed") {
			t.Fatalf("accepted %s: %v", damage, err)
		}
		if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", "public."+name).Scan(&hidden); err != nil || !hidden {
			t.Fatalf("published damaged table: %v", err)
		}
		if _, err := conn.Exec(ctx, "UPDATE "+staged+" SET qty=10,document=$1,raw_bson=$2 WHERE qty IN (10,11)", originalJSON, originalBSON); err != nil {
			t.Fatal(err)
		}
	}
	// Change an already committed source document without changing the count.
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"qty": 99}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("qty:bigint"); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("source drift: %v", err)
	}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"qty": 10}}); err != nil {
		t.Fatal(err)
	}
	n, _, err := run("qty:bigint")
	if err != nil || n != 1 {
		t.Fatalf("resumed %d rows: %v", n, err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	var ok bool
	err = conn.QueryRow(ctx, "SELECT count(*)=3 AND sum(qty)=60 AND NOT EXISTS (SELECT FROM public.graft_checkpoints WHERE target=$1) FROM "+table, name).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("publication failed: %v", err)
	}
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	if n, size, err := run("qty:bigint"); err != nil || n != 0 || size != 0 {
		t.Fatalf("completed retry copied %d rows, %d bytes: %v", n, size, err)
	}
	if _, _, err := run("qty:text"); err == nil {
		t.Fatal("accepted different mapping")
	}
	if _, err := conn.Exec(ctx, "UPDATE "+table+" SET qty=99 WHERE qty=10"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run("qty:bigint"); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("accepted damaged table: %v", err)
	}
	if _, err := conn.Exec(ctx, "UPDATE "+table+" SET qty=10 WHERE qty=99"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "ALTER TABLE "+table+" RENAME TO "+name+"_old; CREATE TABLE "+table+" AS TABLE public."+name+"_old"); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, conn, "DROP TABLE public."+name+"_old")
	if _, _, err := run("qty:bigint"); err == nil {
		t.Fatal("accepted a replacement table")
	}
}

func TestCanonicalRows(t *testing.T) {
	encoder := newRowEncoder()
	for _, value := range []any{
		bson.A{true, nil, "<tag>\n", int64(9007199254740993), bson.DateTime(-1)},
		bson.Binary{Subtype: 0x80, Data: bytes.Repeat([]byte{0, 255}, 8192)},
		bson.D{{Key: "nested", Value: 1.25}},
		"short",
	} {
		raw, err := bson.Marshal(bson.D{{Key: "_id", Value: bson.NewObjectID()}, {Key: "value", Value: value}})
		if err != nil {
			t.Fatal(err)
		}
		want, err := bson.MarshalExtJSON(bson.Raw(raw), true, false)
		if err != nil {
			t.Fatal(err)
		}
		row, err := encoder.documentRow(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(row[1].([]byte), want) {
			t.Fatalf("canonical JSON differs for %T", value)
		}
	}
}

func TestVerificationStopsOnFirstBadBatch(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	docs := make([]any, 3072)
	for i := range docs {
		docs[i] = bson.D{{Key: "_id", Value: int32(i)}}
	}
	if _, err := coll.InsertMany(ctx, docs); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", coll.Name()}
	if _, _, err := migrate(ctx, "graft_test", coll.Name(), coll.Name()); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, conn, "DROP TABLE "+table.Sanitize())
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "UPDATE "+table.Sanitize()+" SET raw_bson=''::bytea"); err != nil {
			return err
		}
		return targetSchema{partitions: 1}.verify(ctx, tx, table, coll, nil, int64(len(docs)), nil)
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch, got %v", err)
	}
	var intact bool
	if err := conn.QueryRow(ctx, "SELECT bool_and(length(raw_bson)>0) FROM "+table.Sanitize()).Scan(&intact); err != nil || !intact {
		t.Fatalf("rollback: %v, %v", intact, err)
	}
}

func BenchmarkDocumentRowParallel(b *testing.B) {
	raw := benchmarkRaw(b)
	b.RunParallel(func(pb *testing.PB) {
		encoder := newRowEncoder()
		for pb.Next() {
			if _, err := encoder.documentRow(raw); err != nil {
				b.Error(err)
				return
			}
		}
	})
}

func TestBusyTarget(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	if _, err := coll.InsertOne(ctx, bson.M{"_id": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock(hashtextextended($1,0))", name); err != nil {
		t.Fatal(err)
	}
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+pgx.Identifier{"public", name}.Sanitize())
	if _, _, err := migrate(ctx, "graft_test", name, name); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("unbatched competitor: %v", err)
	}
	t.Setenv("GRAFT_BATCH_ROWS", "1")
	if _, _, err := migrate(ctx, "graft_test", name, name); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("batched competitor: %v", err)
	}
}

func TestPublishedRunRetry(t *testing.T) {
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_BATCH_ROWS", "2")
	t.Setenv("GRAFT_RUN_ID", "first")
	run := func() error { _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); return err }
	if _, err := coll.InsertOne(ctx, bson.M{"_id": 1, "qty": 3}); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	if _, err := coll.InsertOne(ctx, bson.M{"_id": 2, "qty": 4}); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatalf("retry after source advanced: %v", err)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 1 {
		t.Fatalf("published table changed: %d %v", count, err)
	}
	if err := coll.Drop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := run(); err != nil {
		t.Fatalf("retry after retiring the paused source: %v", err)
	}
	t.Setenv("GRAFT_RUN_ID", "")
	if err := run(); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("retry without a run ID must verify the source: %v", err)
	}
	t.Setenv("GRAFT_RUN_ID", "other")
	if err := run(); err == nil || !strings.Contains(err.Error(), "without a matching run receipt") {
		t.Fatalf("wrong run ID: %v", err)
	}
	t.Setenv("GRAFT_RUN_ID", "first")
	if _, err := conn.Exec(ctx, "TRUNCATE "+table); err != nil {
		t.Fatal(err)
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "expected 1") {
		t.Fatalf("truncated table: %v", err)
	}
}

func cleanupSQL(t testing.TB, conn *pgx.Conn, sql string, args ...any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Errorf("cleanup: %v", err)
	}
}

func TestCopyAndCountFailure(t *testing.T) {
	for _, failing := range []string{"copy", "count"} {
		t.Run(failing, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			started := make(chan struct{})
			stopped := make(chan struct{})
			failure := errors.New(failing + " failed")
			fail := func(ctx context.Context) (int64, error) {
				select {
				case <-started:
					return 0, failure
				case <-ctx.Done():
					return 0, ctx.Err()
				}
			}
			wait := func(ctx context.Context) (int64, error) {
				close(started)
				<-ctx.Done()
				close(stopped)
				return 0, ctx.Err()
			}
			copyRows, countRows := fail, wait
			if failing == "count" {
				copyRows, countRows = wait, fail
			}
			_, _, err := copyAndCount(ctx, copyRows, countRows)
			if !errors.Is(err, failure) || ctx.Err() != nil {
				t.Fatalf("failure=%v, parent=%v", err, ctx.Err())
			}
			select {
			case <-stopped:
			default:
				t.Fatal("returned before the other operation stopped")
			}
		})
	}
}
