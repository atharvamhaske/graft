package main

import "testing"

func TestFixtureIsolation(t *testing.T) {
	for input, want := range map[string]bool{
		"postgres://postgres@127.0.0.1:5432/pilot":      true,
		"postgres://127.0.0.1:5432/production":          false,
		"postgres://127.0.0.1:5432/pilot?host=external": false,
		"postgres://user:pass@127.0.0.1:5432/pilot":     false,
		"postgres://db.internal:5432/pilot":             false,
		"postgres://127.0.0.1:5432/pilot#other":         false,
	} {
		if local(input, "postgres") != want {
			t.Errorf("unexpected fixture scope for %s", input)
		}
	}
	if local("mongodb://db.internal:27017,127.0.0.1:27017", "mongodb") {
		t.Fatal("accepted remote seed host")
	}
}
