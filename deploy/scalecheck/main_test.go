package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	var j job
	if err := json.Unmarshal([]byte(`{
 "metadata":{"uid":"run"},
 "spec":{"completionMode":"Indexed","completions":2,"template":{"spec":{"containers":[{"name":"benchmark","args":["-graft.shard-bytes=10000000000"]}]}}},
 "status":{"conditions":[{"type":"Complete","status":"True"}]}}`), &j); err != nil {
		t.Fatal(err)
	}
	const first = "test: graft-shard job=run index=0 verified_bytes=10000000000 rows=9765625 migration=1s\n"
	second := strings.Replace(first, "index=0", "index=1", 1)
	valid := second + first + second
	if got, err := check(j, strings.NewReader(valid)); err != nil || got != 20_000_000_000 {
		t.Fatalf("got %d: %v", got, err)
	}
	for _, input := range []string{first + first, valid + strings.Replace(first, "run", "other", 1), valid + strings.Replace(first, "index=0", "index=2", 1), valid + strings.Replace(first, "9765625", "1", 1), valid + strings.Replace(first, "10000000000", "1024", 1), valid + "graft-shard job=run"} {
		if _, err := check(j, strings.NewReader(input)); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	j.Status.Conditions = nil
	if _, err := check(j, strings.NewReader(valid)); err == nil {
		t.Fatal("accepted an unfinished Job")
	}
}
