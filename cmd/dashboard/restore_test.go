package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestRestore(t *testing.T) {
	const origin = "http://127.0.0.1:8080"
	const valid = "stage=backup&uid=ab12-3456&snapshot=jan-01&table=copy_1"
	const stage = `{"metadata":{"name":"backup","uid":"ab12-3456"},"spec":{"snapshot":{"action":"stage","name":"jan-01"},"database":"shop","collection":"todos"},"status":{"phase":"Succeeded"}}`
	for _, tc := range []struct {
		name, form, item string
		code             int
	}{
		{"created", valid, stage, 303},
		{"replaced", valid, strings.Replace(stage, "ab12", "ab13", 1), 409},
		{"changed snapshot", valid, strings.Replace(stage, "jan-01", "feb-01", 1), 409},
		{"not staged", valid, strings.Replace(stage, "stage", "restore", 1), 409},
		{"unfinished", valid, strings.Replace(stage, "Succeeded", "Running", 1), 409},
		{"deleting", valid, strings.Replace(stage, `"uid"`, `"deletionTimestamp":"2026-01-01T12:00:00Z","uid"`, 1), 409},
		{"table used", valid, stage + `,{"spec":{"table":"copy_1"}}`, 409},
		{"missing", valid, "", 409},
		{"malformed", valid + ";", stage, 400},
		{"duplicate", valid + "&uid=ab12-3456", stage, 400},
		{"extra", valid + "&mappings=token:text", stage, 400},
		{"metadata", strings.Replace(valid, "copy_1", "graft_completions", 1), stage, 400},
		{"invalid table", valid + "%3B", stage, 400},
		{"oversized", valid + strings.Repeat("x", 64), stage, 400},
		{"wrong origin", valid, stage, 403},
		{"read failure", valid, stage, 502},
		{"create failure", valid, stage, 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			d := dashboard{contextName: "lab", namespace: "demo", run: func(ctx context.Context, input []byte, args ...string) ([]byte, error) {
				calls++
				switch strings.Join(args, " ") {
				case "--context lab --namespace demo get graftmigrations -o json":
					if tc.name == "read failure" {
						return nil, errors.New("sensitive token")
					}
					return []byte(`{"items":[` + tc.item + `]}`), nil
				case "--context lab --namespace demo create -f -":
					var got, want any
					if err := json.Unmarshal(input, &got); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal([]byte(`{"apiVersion":"graft.atharvamhaske.dev/v1alpha1","kind":"GraftMigration","metadata":{"name":"restore-copy-1-job"},"spec":{"table":"copy_1","snapshot":{"action":"restore","name":"jan-01"}}}`), &want); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("unexpected restore %s", input)
					}
					if tc.name == "create failure" {
						return nil, errors.New("sensitive token")
					}
					return nil, nil
				default:
					t.Fatalf("unexpected kubectl command %v", args)
					return nil, nil
				}
			}}
			r := httptest.NewRequest(http.MethodPost, origin+"/restore", strings.NewReader(tc.form))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if tc.name != "wrong origin" {
				r.Header.Set("Origin", origin)
			}
			w := httptest.NewRecorder()
			d.handler("127.0.0.1:8080").ServeHTTP(w, r)
			wantCalls := 1
			if tc.code == 400 || tc.code == 403 {
				wantCalls = 0
			}
			if tc.code == 303 || tc.name == "create failure" {
				wantCalls = 2
			}
			if w.Code != tc.code || calls != wantCalls || strings.Contains(w.Body.String(), "sensitive") {
				t.Fatalf("got %d calls=%d body=%q", w.Code, calls, w.Body.String())
			}
			if tc.code == 303 && w.Header().Get("Location") != "/?restored=1" {
				t.Fatal(w.Header())
			}
		})
	}
}
