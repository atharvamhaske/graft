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

func TestOplogRejectsMalformedDiff(t *testing.T) {
	for _, diff := range []string{
		`{"sx":{}}`, `{"sx":{"a":false,"u1":2}}`, `{"sx":{"a":true,"u01":2}}`,
		`{"sx":{"a":true,"s0":{"u":{"n":1}},"u0":2}}`, `{"sx":{"a":true,"l":1,"u1":2}}`,
		`{"sx":{"a":true,"u999999999":2}}`, `{"sx":{"d":{"bad":true}}}`,
		`{"sx":{"u":{"x":1},"d":{"x":false}}}`, `{"u":{"x":1},"sx":{"u":{"k":1}}}`,
		`{"s_id":{"u":{"k":1}}}`, `{"sx":{"u":{"bad\u0000key":1}}}`,
	} {
		input := `[{"op":"i","ns":"db.t","o":{"_id":1,"x":[]}},{"op":"u","ns":"db.t","o2":{"_id":1},"o":{"$v":2,"diff":` + diff + `}}]`
		var out bytes.Buffer
		if err := oplogSQL(t.Context(), strings.NewReader(input), &out); err == nil || strings.Contains(out.String(), "COMMIT;") {
			t.Errorf("accepted %s", diff)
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
	defer func() {
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	name := "oplog_" + bson.NewObjectID().Hex()
	defer cleanupSQL(t, conn, "DROP SCHEMA IF EXISTS "+name+" CASCADE")
	const events = `[
	{"ns":"db.orders","op":"i","o":{"_id":"a","customer":"O'Brien\n\\.\n","qty":9007199254740993,"paid":false,"items":[{"n":1}],"box":{"keep":1,"old":2,"lines":[{"n":1,"sku":"a"}],"ids":[1,2,3]}}},
	{"ns":"db.orders","op":"i","o":{"_id":"b","qty":2}},
	{"ns":"db.orders","op":"u","o2":{"_id":"a"},"o":{"$v":2,"diff":{"sbox":{"d":{"old":false},"i":{"x,y'":"O'Brien","blank":null},"slines":{"a":true,"s0":{"u":{"n":4}}},"sids":{"a":true,"l":2,"u0":7}},"u":{"paid":true},"d":{"items":false},"i":{"Qty":3}}}},
	{"ns":"db.orders","op":"u","o2":{"_id":"a"},"o":{"$v":2,"diff":{"sbox":{"sids":{"a":true,"u4":9,"u5":10}}}}},
	{"ns":"db.orders","op":"d","o":{"_id":"b"}}
	]`
	run := func(input string) error {
		var script bytes.Buffer
		if err := oplogSQL(ctx, strings.NewReader(strings.ReplaceAll(input, "db.orders", name+".orders")), &script); err != nil {
			t.Fatal(err)
		}
		return runPSQL(t, psql, conn.Config(), script.String())
	}
	for _, change := range []string{
		`{"op":"d","ns":"db.orders","o":{"_id":{"b":2,"a":1}}}`,
		`{"op":"u","ns":"db.orders","o2":{"_id":{"b":2,"a":1}},"o":{"$v":2,"diff":{"u":{"qty":9}}}}`,
	} {
		input := `[{"op":"i","ns":"db.orders","o":{"_id":{"a":1,"b":2},"qty":1}},` + change + `]`
		if err := run(input); err == nil {
			t.Fatal("reordered object selector matched the wrong row")
		}
		var absent bool
		if err := conn.QueryRow(ctx, "SELECT to_regnamespace($1) IS NULL", name).Scan(&absent); err != nil || !absent {
			t.Fatalf("reordered selector left partial data: %v", err)
		}
	}
	if err := run(strings.Replace(events, `"op":"d","o":{"_id":"b"}`, `"op":"d","o":{"_id":"missing"}`, 1)); err == nil {
		t.Fatal("accepted delete of missing ID")
	}
	var hidden bool
	if err := conn.QueryRow(ctx, "SELECT to_regnamespace($1) IS NULL", name).Scan(&hidden); err != nil || !hidden {
		t.Fatalf("partial schema: %v", err)
	}
	for _, bad := range []string{
		`{"sids":{"a":true,"l":8}}`, `{"smissing":{"u":{"field":1}}}`, `{"slines":{"u":{"field":1}}}`, `{"slines":{"a":true,"s1":{"u":{"n":2}}}}`,
	} {
		if err := run(strings.Replace(events, `{"sids":{"a":true,"u4":9,"u5":10}}`, bad, 1)); err == nil {
			t.Fatalf("accepted incompatible path %s", bad)
		}
		if err := conn.QueryRow(ctx, "SELECT to_regnamespace($1) IS NULL", name).Scan(&hidden); err != nil || !hidden {
			t.Fatalf("partial schema after %s: %v", bad, err)
		}
	}
	if err := run(events); err != nil {
		t.Fatal(err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT count(*)=1 AND bool_and(_id='a' AND customer=$1 AND qty=9007199254740993 AND "Qty"=3 AND paid AND items IS NULL
 AND box='{"keep":1,"lines":[{"n":4,"sku":"a"}],"ids":[7,2,null,null,9,10],"x,y''":"O''Brien","blank":null}'::jsonb) FROM `+name+".orders", "O'Brien\n\\.\n").Scan(&ok); err != nil || !ok {
		t.Fatalf("incorrect replay: %v", err)
	}
	if err := run(events); err == nil {
		t.Fatal("replaced existing table")
	}
	const objectIDs = `[
	{"ns":"db.orders_object","op":"i","o":{"_id":{"a":1,"b":{"x":9007199254740993,"y":"Ada"}},"qty":2}},
	{"ns":"db.orders_object","op":"i","o":{"_id":{"a":1,"b":{"y":"Ada","x":9007199254740993}},"qty":3}},
	{"ns":"db.orders_object","op":"i","o":{"_id":{"a":1,"b":{"x":9007199254740992,"y":"Ada"}},"qty":4}},
	{"ns":"db.orders_object","op":"u","o2":{"_id":{ "a":10e-1, "b":{"x":9007199254740993.0,"y":"\u0041da"}}},"o":{"$v":2,"diff":{"u":{"qty":7}}}},
	{"ns":"db.orders_object","op":"d","o":{"_id":{"a":1.0,"b":{"y":"Ada","x":9007199254740993}}}}
	]`
	if err := run(objectIDs); err != nil {
		t.Fatal(err)
	}
	var matched bool
	if err := conn.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(
		(_id='{"a":1,"b":{"x":9007199254740993,"y":"Ada"}}' AND qty=7)
		OR (_id='{"a":1,"b":{"x":9007199254740992,"y":"Ada"}}' AND qty=4)
	) FROM `+name+".orders_object").Scan(&matched); err != nil || !matched {
		t.Fatalf("incorrect object IDs after replay: %v", err)
	}
}

func TestOplogObjectID(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{ "key": [1.20e-2, -0.0, -300, 1E+3, 9007199254740993] }`, `{"key":[12e-3,0,-3e2,1e3,9007199254740993]}`},
		{`{"z":{},"a":"\u0041","b":null}`, `{"z":{},"a":"A","b":null}`},
	} {
		_, key, err := oplogID([]byte(tc.input))
		if err != nil || key != sqlText(tc.want) {
			t.Errorf("ID %s became %s: %v", tc.input, key, err)
		}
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
