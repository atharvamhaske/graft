package main

import (
	"os"
	"testing"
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
