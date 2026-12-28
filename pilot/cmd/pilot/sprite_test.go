package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
)

// Exercise both HTTP boundaries without contacting Fly or creating demo reports.
func TestSpriteRehearsal(t *testing.T) {
	for _, item := range os.Environ() {
		if matches([]string{item}) != 0 {
			key, _, _ := strings.Cut(item, "=")
			t.Setenv(key, "")
		}
	}
	t.Setenv("PILOT_BOX_FOLDER", "12")
	t.Setenv("PILOT_BOX_RUNBOOK", "34")
	t.Setenv("PILOT_BOX_METADATA_ROUTE", "box/connection/api")
	t.Setenv("PILOT_BOX_ROUTE", "box/connection/upload")
	t.Setenv("PILOT_PINECONE_ROUTE", "pinecone/connection/indexes/graft-memory")
	const pre = "checkpoint fork fault"
	const approved = pre + " policy recall"
	const recovered = approved + " restore verify"
	const complete = recovered + " remember archive"
	for _, tc := range []struct{ scenario, want string }{
		{"credential-present", ""},
		{"wrong-run", "checkpoint"},
		{"template-as-fork", "checkpoint fork abort"},
		{"wrong-fork", pre + " abort"},
		{"box-denied", pre + " policy abort"},
		{"pinecone-denied", approved + " abort"},
		{"wrong-checkpoint", approved + " restore abort"},
		{"bad-digest", recovered},
		{"upload-denied", complete},
		{"success", complete},
		{"memory-hit", pre + " recall restore verify remember"},
		{"memory-cold", pre + " recall restore verify remember"},
		{"memory-denied", pre + " recall abort"},
		{"memory-cancel", pre + " recall abort"},
		{"memory-partial-box", ""},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if strings.HasPrefix(tc.scenario, "memory-") {
				for _, key := range []string{"PILOT_BOX_METADATA_ROUTE", "PILOT_BOX_ROUTE", "PILOT_BOX_FOLDER", "PILOT_BOX_RUNBOOK"} {
					t.Setenv(key, "")
				}
				if tc.scenario == "memory-partial-box" {
					t.Setenv("PILOT_BOX_FOLDER", "12")
				}
			}
			if tc.scenario == "credential-present" {
				t.Setenv("PINECONE_API_KEY", "fixture")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			previous := privateClient
			t.Cleanup(func() { privateClient = previous })
			var sequence []string
			privateClient = &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Authorization") != "" || req.Header.Get("Api-Key") != "" {
					t.Fatal("credential sent")
				}
				resp := &http.Response{StatusCode: 200, Header: make(http.Header)}
				var body string
				if req.URL.Host == "control.internal:8081" {
					if req.Header.Get("X-Pilot-Run") != "test" {
						t.Fatal("missing run ID")
					}
					resp.Header.Set("X-Pilot-Run", "test")
					if tc.scenario == "wrong-run" {
						resp.Header.Set("X-Pilot-Run", "other")
					}
					phase := strings.TrimPrefix(req.URL.Path, "/")
					sequence = append(sequence, phase)
					e := trial.Evidence{Phase: phase, Sprite: "pilot-run-test", Checkpoint: "v1"}
					switch phase {
					case "abort":
						if req.Context().Err() != nil {
							t.Fatal("cleanup used canceled context")
						}
						resp.StatusCode = http.StatusNoContent
					case "checkpoint":
						e.Sprite = "pilot-template"
						e.Checkpoint = "v12"
					case "fork":
						if tc.scenario == "template-as-fork" {
							e.Sprite = "pilot-template"
						}
					case "fault":
						e.Rows = 1000
						e.Diagnosis = trial.Mismatch
						e.Diff = &trial.Difference{Order: 42, Source: 3, Staged: 4}
						if tc.scenario == "wrong-fork" {
							e.Sprite = "pilot-run-other"
						}
					case "restore":
						if tc.scenario == "wrong-checkpoint" {
							e.Checkpoint = "v12"
						}
					case "verify":
						e.Published = true
						e.Rows = 1000
						e.Hashes = make([]byte, 1000*32)
						e.Digest = fmt.Sprintf("%x", sha256.Sum256(e.Hashes))
						if tc.scenario == "bad-digest" {
							e.Hashes[0]++
						}
					}
					data, err := json.Marshal(e)
					if err != nil {
						t.Fatal(err)
					}
					body = string(data)
				} else {
					if req.URL.Host != "sprite.internal" || req.Header.Get("X-Pilot-Run") != "" {
						t.Fatal("gateway boundary")
					}
					switch req.URL.Path {
					case "/v1/gateway/box/connection/api/files/34":
						sequence = append(sequence, "policy")
						if tc.scenario == "box-denied" {
							resp.StatusCode = 403
						}
						body = `{"id":"34","description":"pilot/v1 orders.qty 3->4 restore_clean_fork require-history"}`
					case "/v1/gateway/pinecone/connection/indexes/graft-memory/namespaces/graft/documents/search":
						sequence = append(sequence, "recall")
						if tc.scenario == "memory-cancel" {
							cancel()
							return nil, ctx.Err()
						}
						if tc.scenario == "pinecone-denied" || tc.scenario == "memory-denied" {
							resp.StatusCode = 403
						}
						body = `{"matches":[{"signature":"` + signature + `","verified":true,"action":"restore_clean_fork"}]}`
						if tc.scenario == "memory-cold" {
							body = `{"matches":[]}`
						}
					case "/v1/gateway/pinecone/connection/indexes/graft-memory/namespaces/graft/documents/upsert":
						var upsert struct {
							Documents []struct {
								Text, Signature, Action string
								Verified                bool
							}
						}
						if req.Header.Get("X-Pinecone-Api-Version") != "2026-10" || json.NewDecoder(req.Body).Decode(&upsert) != nil || len(upsert.Documents) != 1 {
							t.Fatal("invalid document request")
						}
						doc := upsert.Documents[0]
						if doc.Text != signature || doc.Signature != signature || doc.Action != recovery || !doc.Verified {
							t.Fatal("unexpected memory")
						}
						sequence = append(sequence, "remember")
					case "/v1/gateway/box/connection/upload/files/content":
						sequence = append(sequence, "archive")
						file, _, err := req.FormFile("file")
						if err != nil {
							t.Fatal(err)
						}
						defer file.Close()
						data, err := io.ReadAll(file)
						if err != nil {
							t.Fatal(err)
						}
						saved, err := os.ReadFile(".pilot/test.zip")
						if err != nil || !bytes.Equal(data, saved) {
							t.Fatal("upload differs from signed artifact")
						}
						if tc.scenario == "upload-denied" {
							resp.StatusCode = 403
						}
						body = `{"entries":[{"id":"123","name":"graft-test.zip"}]}`
					default:
						t.Fatal(req.URL.Path)
					}
				}
				resp.Body = io.NopCloser(strings.NewReader(body))
				return resp, nil
			})}
			run, err := controllerRun("control.internal", "test")
			if err != nil {
				t.Fatal(err)
			}
			r := report{ID: "test", Backend: "sprite"}
			err = r.rehearse(ctx, run)
			if got := strings.Join(sequence, " "); got != tc.want {
				t.Fatalf("got %q, want %q (%v)", got, tc.want, err)
			}
			if tc.scenario == "memory-hit" || tc.scenario == "memory-cold" {
				want := "verified Pinecone match"
				if tc.scenario == "memory-cold" {
					want = "built-in fixture rule"
				}
				if err != nil || r.Decision != want || r.State != "verified" || r.FileID != "" || len(r.Calls) != 2 {
					t.Fatal("missing memory evidence", err, r.Decision)
				}
				if data, e := os.ReadFile(".pilot/test.zip"); e != nil || len(data) == 0 {
					t.Fatal("missing audit", e)
				}
			} else if tc.scenario == "success" {
				if err != nil || r.State != "archived" || r.FileID != "123" || len(r.Calls) != 4 {
					t.Fatal("missing archive evidence", err)
				}
			} else if err == nil || r.State != "failed" || r.FileID != "" {
				t.Fatal("failure reported as success")
			}
		})
	}
}
