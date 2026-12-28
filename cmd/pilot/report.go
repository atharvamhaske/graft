package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atharvamhaske/graft-agent/internal/trial"
)

type report struct {
	BundleSHA string           `json:"bundle_sha256,omitempty"`
	ID        string           `json:"run_id"`
	Backend   string           `json:"backend"`
	Started   time.Time        `json:"started"`
	State     string           `json:"state"`
	Matches   int              `json:"credential_variable_matches"`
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
		for _, suffix := range []string{"_KEY", "_TOKEN", "_SECRET", "_PASSWORD", "_CREDENTIALS", "_ACCESS_TOKEN", "_AUTHORIZATION"} {
			if strings.HasSuffix(strings.ToUpper(key), suffix) {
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
	r.Matches = matches(os.Environ())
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
		if r.Matches != 0 {
			return errors.New("credential-like variables detected, refusing rehearsal")
		}
		g, err = connectors(func(c call) error { r.Calls = append(r.Calls, c); return r.save() })
		if err != nil {
			return err
		}
	}
	var hashes []byte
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
			r.Decision = "built-in fixture rule"
			if g != nil && g.pine != "" {
				found, err := g.recall(ctx)
				if err != nil {
					return err
				}
				if found {
					r.Decision = "verified Pinecone match"
				}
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
	if g != nil && g.pine != "" {
		if err = g.remember(ctx, r.ID); err != nil {
			return err
		}
	}
	if g != nil {
		r.FileID, err = g.archive(ctx, r.ID, data)
		if err != nil {
			return fmt.Errorf("archive: %w", err)
		}
		r.State = "archived"
	}
	return nil
}
