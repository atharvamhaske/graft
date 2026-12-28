package main

import (
	"os"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestPinnedFixtures(t *testing.T) {
	data, err := os.ReadFile("../../operator/testdata/jsonplaceholder.json")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := fixtures(data)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"users": 10, "todos": 200} {
		if len(docs[name]) != want {
			t.Fatalf("%s: got %d documents", name, len(docs[name]))
		}
		for i, doc := range docs[name] {
			if doc.Lookup("_id").Int32() != int32(i+1) || doc.Lookup("id").Int32() != int32(i+1) {
				t.Fatalf("%s: invalid id at %d", name, i)
			}
		}
	}
	if docs["users"][0].Lookup("address", "geo", "lat").StringValue() != "-37.3159" {
		t.Fatal("missing nested latitude")
	}
}

func TestInvalidFixtures(t *testing.T) {
	for _, input := range []string{`{}`, `{"users":[{}],"todos":[{"id":1}]}`, `{"users":[{"id":1},{"id":1}],"todos":[{"id":1}]}`, `{"users":[{"id":1}],"todos":[{"id":"2"}]}`} {
		if _, err := fixtures([]byte(input)); err == nil {
			t.Errorf("accepted %s", input)
		}
	}
}

func TestOrderBatch(t *testing.T) {
	rows := orderBatch(999_998, 1_000_000)
	if len(rows) != 2 {
		t.Fatalf("last batch has %d rows", len(rows))
	}
	for i, row := range rows {
		id := int64(999_998 + i)
		data, err := bson.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		doc := bson.Raw(data)
		if len(data) != 56 || doc.Lookup("_id").Int64() != id || doc.Lookup("qty").Int64() != id+1 ||
			doc.Lookup("paid").Boolean() != (i == 0) || doc.Lookup("customer").StringValue() != "Ada" {
			t.Fatalf("unexpected order %s", doc)
		}
	}
	if n := len(orderBatch(0, 1_000_000)); n != 1000 {
		t.Fatalf("first batch has %d rows", n)
	}
}
