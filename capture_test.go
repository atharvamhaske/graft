package main

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestCapture(t *testing.T) {
	t.Run("wire", func(t *testing.T) { testCapture(t, false) })
	t.Run("postgres", func(t *testing.T) { testCapture(t, true) })
}

func testCapture(t *testing.T, direct bool) {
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
	defer cleanupSQL(t, conn, "DROP TABLE "+table.Sanitize())
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	c, err := openCapture(ctx, url, "graft_test", name, cfg.User)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.close(); err != nil {
			t.Error(err)
		}
	}()
	if n, err := c.count(ctx); err != nil || n != 3 {
		t.Fatalf("backend count: %d, %v", n, err)
	}
	if err := c.start(ctx, "", captureStart); err != nil {
		t.Fatal(err)
	}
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
	expected, sum := int64(3), int64(14)
	if direct {
		// Reuse an integer ID at a different width, then cross the deletion batch boundary.
		if _, err := coll.DeleteOne(ctx, bson.M{"_id": int32(1)}); err != nil {
			t.Fatal(err)
		}
		extra := []any{bson.M{"_id": int64(1), "qty": 2}}
		for i := range 513 {
			extra = append(extra, bson.M{"_id": "item's " + strconv.Itoa(i), "qty": 1})
		}
		if _, err := coll.InsertMany(ctx, extra); err != nil {
			t.Fatal(err)
		}
		expected += 513
		sum += 513
	}
	cols, err := parseColumns([]string{"qty:bigint"})
	if err != nil {
		t.Fatal(err)
	}
	plan := copyPlan{direct: direct, changes: c, table: table, coll: coll, fields: []string{"id", "document", "raw_bson", "qty"}, cols: cols}
	if direct {
		plan.coll = nil
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if err := plan.reconcile(ctx, tx); err != nil {
			return err
		}
		return targetSchema{partitions: 1}.verify(ctx, tx, table, coll, cols, expected, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=$1 AND sum(qty)=$2 FROM "+table.Sanitize(), expected, sum).Scan(&ok); err != nil || !ok {
		t.Fatalf("replay: %v", err)
	}
}

func TestResumeCapture(t *testing.T) {
	for _, reader := range []string{"wire", "postgres"} {
		t.Run(reader, func(t *testing.T) {
			t.Setenv("GRAFT_READER", reader)
			testResumeCapture(t)
		})
	}
}

func testResumeCapture(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("set GRAFT_TEST_SOURCE_PG for PostgreSQL-backed FerretDB")
	}
	coll, conn := integrationSource(t)
	ctx, name := t.Context(), coll.Name()
	t.Setenv("GRAFT_SOURCE_PG", url)
	t.Setenv("GRAFT_BATCH_ROWS", "2")
	run := func() (int64, int64, error) { return migrate(ctx, "graft_test", name, name, "qty:bigint") }
	if _, err := coll.InsertMany(ctx, []any{bson.M{"_id": 1, "qty": 10}, bson.M{"_id": 2, "qty": 20}, bson.M{"_id": 3, "qty": "invalid"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(); err == nil {
		t.Fatal("expected third row to fail")
	}
	var copied int64
	if err := conn.QueryRow(ctx, "SELECT copied FROM public.graft_checkpoints WHERE target=$1", name).Scan(&copied); err != nil || copied != 2 {
		t.Fatalf("checkpoint %d: %v", copied, err)
	}
	source, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := source.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	var physical, trigger string
	if err := source.QueryRow(ctx, `SELECT m._jsonb->>'table', t.tgname
 FROM graft_test._ferretdb_database_metadata m JOIN pg_trigger t
 ON t.tgrelid=to_regclass(format('graft_test.%I',m._jsonb->>'table'))
 WHERE m._jsonb->>'_id'=$1 AND starts_with(t.tgname,'graft_changes_')`, name).Scan(&physical, &trigger); err != nil {
		t.Fatal(err)
	}
	alter := "ALTER TABLE " + pgx.Identifier{"graft_test", physical}.Sanitize()
	quoted := pgx.Identifier{trigger}.Sanitize()
	if _, err := source.Exec(ctx, alter+" DISABLE TRIGGER "+quoted); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "inconsistent capture") {
		t.Fatalf("disabled trigger: %v", err)
	}
	if _, err := source.Exec(ctx, alter+" ENABLE TRIGGER "+quoted); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.DeleteOne(ctx, bson.M{"_id": 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.UpdateMany(ctx, bson.M{}, bson.M{"$set": bson.M{"qty": 50}}); err != nil {
		t.Fatal(err)
	}
	if _, err := coll.InsertMany(ctx, []any{bson.M{"_id": 0, "qty": 5}, bson.M{"_id": 4, "qty": 7}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(); err != nil {
		t.Fatal(err)
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=4 AND sum(qty)=112 FROM "+table).Scan(&ok); err != nil || !ok {
		t.Fatalf("incorrect replay: %v", err)
	}
	if err := source.QueryRow(ctx, "SELECT to_regclass($1) IS NULL AND to_regprocedure($2) IS NULL AND NOT EXISTS(SELECT FROM pg_trigger WHERE tgname=$3)", "public."+trigger, "public."+trigger+"()", trigger).Scan(&ok); err != nil || !ok {
		t.Fatalf("cleanup: %v", err)
	}
	if n, _, err := run(); err != nil || n != 0 {
		t.Fatalf("completed retry: %d rows, %v", n, err)
	}
}

func TestCaptureDriftAtCutover(t *testing.T) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		t.Skip("set GRAFT_TEST_SOURCE_PG for PostgreSQL-backed FerretDB")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range []string{"unlogged journal", "disabled trigger", "partial trigger"} {
		t.Run(problem, func(t *testing.T) {
			coll, conn := integrationSource(t)
			ctx := t.Context()
			if _, err := coll.InsertOne(ctx, bson.M{"_id": 1}); err != nil {
				t.Fatal(err)
			}
			c, err := openCapture(ctx, url, "graft_test", coll.Name(), cfg.User)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				c.keep = false
				if err := c.close(); err != nil {
					t.Error(err)
				}
			}()
			id := bson.NewObjectID().Hex()
			if err := c.start(ctx, id, captureStart); err != nil {
				t.Fatal(err)
			}
			trigger := pgx.Identifier{"graft_changes_" + id}.Sanitize()
			var ddl string
			want := "inconsistent capture"
			switch problem {
			case "unlogged journal":
				ddl = "ALTER TABLE " + c.journal + " SET UNLOGGED"
				want = "not a permanent logged table"
			case "disabled trigger":
				ddl = "ALTER TABLE " + c.source + " DISABLE TRIGGER " + trigger
			case "partial trigger":
				ddl = "CREATE OR REPLACE TRIGGER " + trigger + " AFTER INSERT ON " + c.source + " FOR EACH ROW EXECUTE FUNCTION " + c.function + "()"
			}
			if _, err := c.conn.Exec(ctx, ddl); err != nil {
				t.Fatal(err)
			}
			plan := copyPlan{changes: c}
			err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error { return plan.reconcile(ctx, tx) })
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %s at cutover, got %v", want, err)
			}
		})
	}
}
