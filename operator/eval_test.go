package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"testing"
)

func TestJSONPlaceholder(t *testing.T) {
	if os.Getenv("GRAFT_EVAL") != "1" {
		t.Skip("set GRAFT_EVAL=1 after running the example migrations")
	}
	data, err := os.ReadFile("testdata/jsonplaceholder.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixtures map[string][]map[string]any
	if err := json.Unmarshal(data, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"users", "todos"} {
		t.Run(name, func(t *testing.T) {
			expected := fixtures[name]
			if len(expected) == 0 {
				t.Fatal("empty fixture")
			}
			query := `SELECT json_agg(json_build_object('doc',document,'mapped',to_jsonb(t)-'document'-'raw_bson'-'id') ORDER BY _id) FROM public.eval_` + name + ` t`
			cmd := exec.CommandContext(t.Context(), "kubectl", "--context", "kind-graft-dev", "-n", "default", "exec", "deploy/graft-target", "--", "psql", "-U", "postgres", "-Atc", query)
			cmd.Stderr = os.Stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			var rows []struct{ Doc, Mapped map[string]any }
			if err := json.Unmarshal(out, &rows); err != nil {
				t.Fatal(err)
			}
			if len(rows) != len(expected) {
				t.Fatalf("got %d rows, want %d", len(rows), len(expected))
			}
			for i, doc := range expected {
				fields := []string{"name", "username", "email"}
				if name == "todos" {
					fields = []string{"userId", "title", "completed"}
				}
				mapped := map[string]any{"_id": doc["id"]}
				for _, field := range fields {
					mapped[field] = doc[field]
				}
				doc["_id"] = doc["id"]
				for key, v := range doc {
					if n, ok := v.(float64); ok {
						doc[key] = map[string]any{"$numberInt": fmt.Sprint(n)}
					}
				}
				if !reflect.DeepEqual(rows[i].Doc, doc) || !reflect.DeepEqual(rows[i].Mapped, mapped) {
					t.Fatalf("fixture mismatch for %s ID %v", name, mapped["_id"])
				}
			}
		})
	}
}
