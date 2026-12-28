package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
)

type report struct {
	BundleSHA string           `json:"bundle_sha256,omitempty"`
	ID        string           `json:"run_id"`
	Backend   string           `json:"backend"`
	Started   time.Time        `json:"started"`
	State     string           `json:"state"`
	Matches   *int             `json:"credential_variable_matches"`
	Events    []trial.Evidence `json:"events"`
	Calls     []call           `json:"calls"`
	Decision  string           `json:"recovery_source,omitempty"`
	FileID    string           `json:"box_file_id,omitempty"`
}

func matches(env []string) int {
	count := 0
	for _, item := range env {
		key, value, _ := strings.Cut(item, "=")
		if value == "" {
			continue
		}
		key = strings.ToUpper(key)
		for _, suffix := range []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "CREDENTIALS", "AUTHORIZATION", "APIKEY", "ACCESSKEY", "ACCESSTOKEN"} {
			if key == suffix || strings.HasSuffix(key, "_"+suffix) {
				count++
				break
			}
		}
	}
	return count
}

func (r *report) save() error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(".pilot/"+r.ID+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(".pilot/"+r.ID+".tmp", ".pilot/"+r.ID+".json")
}

func (r *report) rehearse(ctx context.Context, run trial.Run) (err error) {
	if err = os.MkdirAll(".pilot", 0700); err != nil {
		return err
	}
	r.Started = time.Now().UTC()
	r.State = "running"
	count := matches(os.Environ())
	r.Matches = &count
	defer func() {
		if err != nil {
			r.State = "failed"
		}
		err = errors.Join(err, r.save())
	}()
	if err = r.save(); err != nil {
		return err
	}
	var g *gateway
	if r.Backend == "sprite" {
		if count != 0 {
			return errors.New("credential-like variables detected, refusing rehearsal")
		}
		g, err = connectors(func(c call) error { r.Calls = append(r.Calls, c); return r.save() })
		if err != nil {
			return err
		}
	}
	var hashes []byte
	if r.Backend == "sprite" {
		// A gateway rejection or canceled agent can leave the controller waiting for restore.
		defer func() {
			if err == nil || len(r.Events) == 0 || r.Events[len(r.Events)-1].Phase == "verify" {
				return
			}
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
			defer cancel()
			_, abortErr := run(cleanup, "abort")
			err = errors.Join(err, abortErr)
		}()
	}
	err = trial.Rehearse(ctx, run, func(e trial.Evidence) error {
		if e.Phase == "verify" {
			hashes = e.Hashes
			e.Hashes = nil
		}
		if e.Phase == "fault" && (e.Diff == nil || *e.Diff != (trial.Difference{Order: 42, Source: 3, Staged: 4})) {
			return errors.New("missing or unexpected order diff")
		}
		r.Events = append(r.Events, e)
		if err := r.save(); err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(struct {
			Backend string `json:"backend"`
			RunID   string `json:"run_id"`
			trial.Evidence
		}{r.Backend, r.ID, e}); err != nil {
			return err
		}
		if e.Phase == "fault" {
			if g == nil {
				r.Decision = "built-in fixture rule"
			} else {
				decision, err := g.decide(ctx)
				if err != nil {
					return err
				}
				r.Decision = decision
			}
			return r.save()
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.State = "verified"
	data, err := r.bundle(hashes)
	if err != nil {
		return err
	}
	if g != nil {
		if err = g.remember(ctx, r.ID); err != nil {
			return err
		}
		if g.box == "" {
			return nil
		}
		r.FileID, err = g.archive(ctx, r.ID, data)
		if err != nil {
			return fmt.Errorf("archive: %w", err)
		}
		r.State = "archived"
	}
	return nil
}
