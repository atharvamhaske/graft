// Package trial defines the one permitted recovery for a disposable rehearsal.
package trial

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime/trace"
	"time"
)

const Mismatch = `column "qty" mismatch for ID 102a000000`

type Difference struct {
	Order  int `json:"order"`
	Source int `json:"source_qty"`
	Staged int `json:"staged_qty"`
}

type Evidence struct {
	Diff       *Difference `json:"diff,omitempty"`
	Hashes     []byte      `json:"row_hashes,omitempty"`
	Sprite     string      `json:"sprite,omitempty"`
	Checkpoint string      `json:"checkpoint,omitempty"`
	Phase      string      `json:"phase"`
	Rows       int         `json:"rows,omitempty"`
	Published  bool        `json:"published"`
	Diagnosis  string      `json:"diagnosis,omitempty"`
	Digest     string      `json:"digest,omitempty"`
	Millis     int64       `json:"elapsed_ms"`
}

type Run func(context.Context, string) (Evidence, error)
type Record func(Evidence) error

func Rehearse(ctx context.Context, run Run, record Record) error {
	ctx, task := trace.NewTask(ctx, "pilot.rehearsal")
	defer task.End()
	for _, phase := range []string{"checkpoint", "fork", "fault", "restore", "verify"} {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		region := trace.StartRegion(ctx, "pilot."+phase)
		event, err := run(ctx, phase)
		region.End()
		if err != nil {
			return fmt.Errorf("%s: %w", phase, err)
		}
		if event.Phase != phase {
			return errors.New("stale evidence")
		}
		switch phase {
		case "fault":
			if event.Rows != 1000 || event.Published || event.Diagnosis != Mismatch {
				return errors.New("unexpected result, refusing automatic restore")
			}
		case "verify":
			hash, err := hex.DecodeString(event.Digest)
			if err != nil || len(hash) != 32 || event.Rows != 1000 || !event.Published || event.Diagnosis != "" {
				return errors.New("recovery could not be verified")
			}
		default:
			event.Millis = time.Since(start).Milliseconds()
		}
		if err := record(event); err != nil {
			return err
		}
	}
	return nil
}
