package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var (
	ordersTable = flag.String("graft.table", "", "public table containing the migrated bulk orders")
	ordersCount = flag.Int64("graft.orders", 0, "expected number of bulk orders")
)

// Regenerate the fixture one row at a time, independently of the importer.
func TestMigratedOrders(t *testing.T) {
	if *ordersTable == "" && *ordersCount == 0 {
		t.Skip("set -graft.table and -graft.orders to check a completed bulk copy")
	}
	url := os.Getenv("GRAFT_TEST_DATABASE_URL")
	if url == "" || *ordersCount <= 0 || strings.TrimSpace(*ordersTable) == "" || len(*ordersTable) > 63 || strings.IndexByte(*ordersTable, 0) >= 0 {
		t.Fatal("set GRAFT_TEST_DATABASE_URL, a valid -graft.table and a positive -graft.orders")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	table := pgx.Identifier{"public", *ordersTable}.Sanitize()
	rows, err := conn.Query(ctx, "SELECT id,raw_bson,document::text,_id,customer,qty,paid FROM "+table+" ORDER BY _id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var n int64
	for rows.Next() {
		var key, raw, document []byte
		var id, qty int64
		var customer string
		var paid bool
		if err := rows.Scan(&key, &raw, &document, &id, &customer, &qty, &paid); err != nil {
			t.Fatal(err)
		}
		if n >= *ordersCount || id != n || customer != "Ada" || qty != n+1 || paid != (n%2 == 0) {
			t.Fatalf("unexpected mapped columns at order %d (got ID %d)", n, id)
		}
		if len(key) != 9 || key[0] != byte(bson.TypeInt64) || binary.LittleEndian.Uint64(key[1:]) != uint64(n) {
			t.Fatalf("incorrect typed ID at order %d", n)
		}
		want := order(n)
		expected, err := bson.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(raw, expected) {
			t.Fatalf("BSON differs at order %d", n)
		}
		expectedJSON, err := bson.MarshalExtJSON(want, true, false)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(document, expectedJSON) {
			t.Fatalf("JSON differs at order %d", n)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != *ordersCount {
		t.Fatalf("checked %d orders, expected %d", n, *ordersCount)
	}
	t.Logf("checked %d orders in %s", n, table)
}
