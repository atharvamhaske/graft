package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestForkOnlyRestore(t *testing.T) {
	var calls []string
	c := controller{name: "pilot-run-test", org: "test", command: func(_ context.Context, args ...string) ([]byte, error) {
		call := strings.Join(args, " ")
		calls = append(calls, call)
		switch {
		case strings.Contains(call, "create -s pilot-template"):
			return []byte(`{"sprite":"pilot-template","checkpoint":"v12"}`), nil
		case strings.HasSuffix(call, "spend-limit set pilot-run-test 0.50 --json"):
			return []byte(`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":50,"reached":false}}`), nil
		case strings.Contains(call, "create -s pilot-run-test"):
			return []byte(`{"sprite":"pilot-run-test","checkpoint":"v1"}`), nil
		case strings.Contains(call, "restore -s pilot-run-test"):
			return []byte(`{"sprite":"pilot-run-test","checkpoint":"v1"}`), nil
		case strings.Contains(call, "fixture fault"):
			if !strings.Contains(call, " --no-port-forward ") {
				t.Fatal("fixture may forward database ports to controller")
			}
			return []byte(`{"phase":"fault"}`), nil
		}
		return nil, nil
	}}
	for _, step := range []string{"restore", "checkpoint", "fork", "fault", "restore"} {
		r := httptest.NewRequest("POST", "/"+step, nil)
		r.Header.Set("X-Pilot-Run", "fixture")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		if w.Code == 200 && w.Header().Get("X-Pilot-Run") != "fixture" {
			t.Fatal("unbound controller response")
		}
		if len(calls) == 0 && w.Code != 409 || len(calls) > 0 && w.Code != 200 {
			t.Fatalf("%s returned %d", step, w.Code)
		}
	}
	if len(calls) != 6 || !strings.Contains(calls[2], "spend-limit set") || !strings.HasSuffix(calls[5], "restore -s pilot-run-test --yes --json v1") || !strings.Contains(calls[1], "fork pilot-template --checkpoint v12") {
		t.Fatal(calls)
	}
}

func TestUnexpectedRestoreReceiptStopsRetry(t *testing.T) {
	for _, receipt := range []string{"", `{"sprite":"pilot-template","checkpoint":"v1"}`, `{"sprite":"pilot-run-test","checkpoint":"v2"}`} {
		c := controller{next: 3, forked: true, name: "pilot-run-test", checkpoint: "v1", runID: "run", command: func(_ context.Context, args ...string) ([]byte, error) {
			if strings.HasSuffix(strings.Join(args, " "), "destroy pilot-run-test --yes") {
				return nil, nil
			}
			if !strings.Contains(strings.Join(args, " "), "restore -s pilot-run-test") {
				t.Fatal("unexpected command", args)
			}
			return []byte(receipt), nil
		}}
		for _, step := range []struct {
			path   string
			status int
		}{{"/restore", 502}, {"/verify", 409}} {
			r := httptest.NewRequest("POST", step.path, nil)
			r.Header.Set("X-Pilot-Run", "run")
			w := httptest.NewRecorder()
			c.ServeHTTP(w, r)
			if w.Code != step.status {
				t.Fatalf("receipt %q, %s returned %d", receipt, step.path, w.Code)
			}
		}
	}
}

func TestUncappedForkIsDestroyedBeforeWork(t *testing.T) {
	for _, receipt := range []string{
		"",
		`{"sprite":"other","spend_limit":{"amount_cents":50,"reached":false}}`,
		`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":500,"reached":false}}`,
		`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":50,"reached":true}}`,
		`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":50}}`,
	} {
		var commands []string
		c := controller{name: "pilot-run-test", org: "test", checkpoint: "v1", next: 1, command: func(_ context.Context, args ...string) ([]byte, error) {
			commands = append(commands, args[3])
			if args[3] == "spend-limit" {
				return []byte(receipt), nil
			}
			return nil, nil
		}}
		req := httptest.NewRequest("POST", "/fork", nil)
		req.Header.Set("X-Pilot-Run", "test")
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		if w.Code != 502 || c.forked || strings.Join(commands, ",") != "fork,spend-limit,destroy" {
			t.Fatal(receipt, w.Code, commands)
		}
	}
}

func TestAbortOnlyCleansOwnedFork(t *testing.T) {
	var destroys int
	c := controller{next: 3, name: "pilot-run-test", forked: true, runID: "owner", command: func(ctx context.Context, args ...string) ([]byte, error) {
		if ctx.Err() != nil || strings.Join(args[3:], " ") != "destroy pilot-run-test --yes" {
			t.Fatal("unexpected cleanup", args, ctx.Err())
		}
		destroys++
		if destroys == 1 {
			return nil, context.DeadlineExceeded
		}
		return nil, nil
	}}
	for _, step := range []struct {
		id, path         string
		status, attempts int
	}{
		{"other", "/abort", 409, 0},
		{"owner", "/abort", 502, 1},
		{"owner", "/restore", 409, 1},
		{"owner", "/abort", 204, 2},
		{"owner", "/abort", 204, 2},
		{"owner", "/verify", 409, 2},
	} {
		req := httptest.NewRequest("POST", step.path, nil)
		req.Header.Set("X-Pilot-Run", step.id)
		w := httptest.NewRecorder()
		c.ServeHTTP(w, req)
		if w.Code != step.status || destroys != step.attempts || w.Code == 204 && (c.forked || w.Header().Get("X-Pilot-Run") != step.id) {
			t.Fatal(step, w.Code, destroys)
		}
	}
}

func TestExternalLimit(t *testing.T) {
	t.Setenv("PILOT_EXTERNAL_LIMIT", "1")
	for _, confirmed := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		c := controller{name: "pilot-run-test", org: "test", command: func(_ context.Context, args ...string) ([]byte, error) {
			if strings.Join(args[3:], " ") != "spend-limit pilot-run-test --json" {
				t.Fatal("restricted controller tried to change a limit", args)
			}
			if !confirmed {
				cancel()
				return []byte(`{"sprite":"pilot-run-test","spend_limit":null}`), nil
			}
			return []byte(`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":50,"reached":false}}`), nil
		}}
		err := c.limitFork(ctx)
		cancel()
		if (err == nil) != confirmed {
			t.Fatalf("confirmed=%v, err=%v", confirmed, err)
		}
	}
}

func TestExternalLimitGatesForkCheckpoint(t *testing.T) {
	t.Setenv("PILOT_EXTERNAL_LIMIT", "1")
	for _, scenario := range []string{"delayed", "timeout", "read-error"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var reads, checkpoints, deletes int
				c := controller{org: "test", name: "pilot-run-test", checkpoint: "v1", next: 1, runID: "test", command: func(ctx context.Context, args ...string) ([]byte, error) {
					switch strings.Join(args[3:], " ") {
					case "fork pilot-template --checkpoint v1 --name pilot-run-test":
						return nil, nil
					case "spend-limit pilot-run-test --json":
						reads++
						if scenario == "read-error" {
							return nil, context.Canceled
						}
						if scenario == "delayed" && reads == 3 {
							return []byte(`{"sprite":"pilot-run-test","spend_limit":{"amount_cents":50,"reached":false}}`), nil
						}
						return []byte(`{"sprite":"pilot-run-test","spend_limit":null}`), nil
					case "checkpoint create -s pilot-run-test --json --comment Graft Pilot cold baseline":
						checkpoints++
						if reads != 3 || scenario != "delayed" {
							t.Fatal("uncapped fork checkpoint")
						}
						return []byte(`{"sprite":"pilot-run-test","checkpoint":"v2"}`), nil
					case "destroy pilot-run-test --yes":
						deletes++
						return nil, ctx.Err()
					default:
						t.Fatal("unexpected operation", args)
						return nil, nil
					}
				}}
				req := httptest.NewRequest("POST", "/fork", nil)
				req.Header.Set("X-Pilot-Run", "test")
				w := httptest.NewRecorder()
				c.ServeHTTP(w, req)
				if scenario == "delayed" {
					if w.Code != 200 || checkpoints != 1 || deletes != 0 || c.checkpoint != "v2" || time.Since(start) != 4*time.Second {
						t.Fatal(w.Code, checkpoints, deletes, c.checkpoint, time.Since(start))
					}
					return
				}
				if w.Code != 502 || checkpoints != 0 || deletes != 1 || c.forked {
					t.Fatal(w.Code, checkpoints, deletes, c.forked)
				}
				if scenario == "timeout" && time.Since(start) != 45*time.Second {
					t.Fatal(time.Since(start))
				}
			})
		})
	}
}
