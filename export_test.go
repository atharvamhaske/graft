package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestSQLExportStopsBeforeCommit(t *testing.T) {
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: 1}, {Key: "note", Value: "invalid\x00text"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		count   int64
		cols    []column
		failure error
	}{
		{"read", 1, nil, io.ErrUnexpectedEOF},
		{"count", 2, nil, nil},
		{"extra", 0, nil, nil},
		{"zero byte", 1, []column{{"note", "text"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := true
			cur := sourceCursor{next: func(context.Context) (bson.Raw, error) {
				if first {
					first = false
					return raw, nil
				}
				return nil, tc.failure
			}}
			var out bytes.Buffer
			err := writeSQL(t.Context(), &out, cur, tc.count, "orders", tc.cols)
			if err == nil || tc.failure != nil && !errors.Is(err, tc.failure) || strings.Contains(out.String(), "COMMIT;") {
				t.Fatalf("unexpected script %q: %v", out.String(), err)
			}
		})
	}
}

func TestSQLExportRoundTrip(t *testing.T) {
	coll, conn := integrationSource(t)
	psql, err := exec.LookPath("psql")
	if err != nil {
		t.Skip("psql required for SQL script test")
	}
	ctx, name := t.Context(), coll.Name()
	const text = "O'Reilly\t☃\n\\.\n\\N\r\n\\x41"
	const qty = int64(9007199254740993)
	if _, err := coll.InsertMany(ctx, []any{
		bson.D{{Key: "_id", Value: int64(1)}, {Key: "note", Value: text}, {Key: "qty", Value: qty}, {Key: "paid", Value: true}, {Key: "price", Value: 1.25}, {Key: "inner", Value: bson.A{nil, 1}}},
		bson.D{{Key: "_id", Value: int64(2)}, {Key: "note", Value: ""}, {Key: "paid", Value: false}},
	}); err != nil {
		t.Fatal(err)
	}
	specs := []string{"note:text", "qty:bigint", "paid:boolean", "price:double"}
	var out bytes.Buffer
	target := name + `"quoted`
	if err := exportSQL(ctx, &out, "graft_test", name, target, specs); err != nil {
		t.Fatal(err)
	}
	run := func(script string) error { return runPSQL(t, psql, conn.Config(), script) }
	table := pgx.Identifier{"public", target}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	script := out.String()
	_, body, ok := strings.Cut(script, "FROM stdin;\n")
	if !ok {
		t.Fatal("missing COPY")
	}
	first, _, _ := strings.Cut(body, "\n")
	if err := run(strings.Replace(script, first+"\n", "", 1)); err == nil {
		t.Fatal("accepted missing row")
	}
	var hidden bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NULL", table).Scan(&hidden); err != nil || !hidden {
		t.Fatalf("partial table published: %v", err)
	}
	if err := run("SET synchronous_commit=off;\n" + script); err == nil {
		t.Fatal("accepted an asynchronous destination")
	}
	if err := run(script); err != nil {
		t.Fatal(err)
	}
	if err := run(script); err == nil {
		t.Fatal("replaced existing table")
	}
	want := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+want)
	if _, _, err := migrate(ctx, "graft_test", name, name, specs...); err != nil {
		t.Fatal(err)
	}
	var equal bool
	err = conn.QueryRow(ctx, "SELECT count(*)=2 AND bool_and((a.raw_bson,a.document::text,a.note,a.qty,a.paid,a.price) IS NOT DISTINCT FROM (b.raw_bson,b.document::text,b.note,b.qty,b.paid,b.price)) FROM "+table+" a FULL JOIN "+want+" b USING(id)").Scan(&equal)
	if err != nil || !equal {
		t.Fatalf("export differs from direct copy: %v", err)
	}
}

func runPSQL(t *testing.T, psql string, cfg *pgx.ConnConfig, script string) error {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), psql, "-X", "-q", "-f", "-")
	cmd.Env = append(os.Environ(), "PGHOST="+cfg.Host, "PGPORT="+strconv.Itoa(int(cfg.Port)), "PGDATABASE="+cfg.Database, "PGUSER="+cfg.User, "PGPASSWORD="+cfg.Password)
	cmd.Stdin = strings.NewReader(script)
	if result, err := cmd.CombinedOutput(); err != nil {
		t.Logf("psql: %s", result)
		return err
	}
	return nil
}
