package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestOplogRejectsPartialReplay(t *testing.T) {
	const insert = `{"ns":"shop.orders","op":"i","o":{"_id":"a","qty":2}}`
	for _, tail := range []string{
		`{"ns":"shop.orders","op":"c","o":{}}]`,
		`{"ns":"shop.orders","op":"d","o":{}}]`,
		`{"ns":"shop.orders","op":"i","o":{"_id":"b","qty":"bad"}}]`,
		`{"ns":"shop.orders","op":"u","o":{"$v":2,"diff":{"saddress":{}}},"o2":{"_id":"a"}}]`,
		`{"ns":"shop.orders","op":"u","o":{"$v":2,"diff":{"u":{"_id":123}}},"o2":{"_id":"a"}}]`,
		`{"ns":"shop.orders","op":"i","o":{"_id":1,"_id":2}}]`,
		`{"ns":"shop.orders","op":"i","o":{"_id":"bad\u0000text"}}]`,
		`{"ns":"shop.orders","op":"d","o":{"_id":"a"}}]{}`,
		`{"ns":"shop.orders","op":"d"`,
	} {
		var out bytes.Buffer
		err := oplogSQL(t.Context(), strings.NewReader("["+insert+","+tail), &out)
		if err == nil || strings.HasSuffix(out.String(), "COMMIT;\n") {
			t.Errorf("accepted %s", tail)
		}
	}
}

func TestOplogReplay(t *testing.T) {
	dsn := os.Getenv("GRAFT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set GRAFT_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	psql, err := exec.LookPath("psql")
	if err != nil {
		t.Skip("psql required")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	name := "oplog_" + bson.NewObjectID().Hex()
	defer conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+name+" CASCADE")
	const events = `[
	{"ns":"db.orders","op":"i","o":{"_id":"a","customer":"O'Brien\n\\.\n","qty":9007199254740993,"paid":false,"items":[{"n":1}]}},
	{"ns":"db.orders","op":"i","o":{"_id":"b","qty":2}},
	{"ns":"db.orders","op":"u","o2":{"_id":"a"},"o":{"$v":2,"diff":{"u":{"paid":true},"d":{"items":false},"i":{"Qty":3}}}},
	{"ns":"db.orders","op":"d","o":{"_id":"b"}}
	]`
	run := func(input string) error {
		var script bytes.Buffer
		if err := oplogSQL(ctx, strings.NewReader(strings.ReplaceAll(input, "db.orders", name+".orders")), &script); err != nil {
			t.Fatal(err)
		}
		return runPSQL(t, psql, conn.Config(), script.String())
	}
	if err := run(strings.Replace(events, `"op":"d","o":{"_id":"b"}`, `"op":"d","o":{"_id":"missing"}`, 1)); err == nil {
		t.Fatal("accepted delete of missing ID")
	}
	var hidden bool
	if err := conn.QueryRow(ctx, "SELECT to_regnamespace($1) IS NULL", name).Scan(&hidden); err != nil || !hidden {
		t.Fatalf("partial schema: %v", err)
	}
	if err := run(events); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(_id='a' AND customer=$1 AND qty=9007199254740993 AND "Qty"=3 AND paid AND items IS NULL) FROM `+name+".orders", "O'Brien\n\\.\n").Scan(&ok); err != nil || !ok {
		t.Fatalf("incorrect replay: %v", err)
	}
	if err := run(events); err == nil {
		t.Fatal("replaced existing table")
	}
}

func TestOplogInsertBatches(t *testing.T) {
	var events strings.Builder
	events.WriteByte('[')
	for id := 1; id <= 1001; id++ {
		fmt.Fprintf(&events, `{"op":"i","ns":"a.b","o":{"_id":%d}},`, id)
	}
	events.WriteString(`{"op":"u","ns":"a.b","o":{"$v":2,"diff":{"i":{"flag":true}}},"o2":{"_id":1}},
	{"op":"i","ns":"a.b","o":{"_id":1002}}]`)
	var out bytes.Buffer
	if err := oplogSQL(t.Context(), strings.NewReader(events.String()), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "INSERT INTO") != 3 {
		t.Fatal("wrong insert batch count")
	}
	before, after, ok := strings.Cut(out.String(), "UPDATE ")
	if !ok || !strings.HasSuffix(before, "boolean;\n") || strings.Count(after, "INSERT INTO") != 1 {
		t.Fatal("batch crossed update")
	}
}
