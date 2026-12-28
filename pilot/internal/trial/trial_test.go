package trial

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRecoveryGates(t *testing.T) {
	for _, tt := range []struct {
		name  string
		alter func(*Evidence)
		stop  string
	}{
		{"success", func(*Evidence) {}, ""},
		{"published corrupt table", func(e *Evidence) {
			if e.Phase == "fault" {
				e.Published = true
			}
		}, "fault"},
		{"different corruption", func(e *Evidence) { e.Diagnosis = "other" }, "fault"},
		{"missing digest", func(e *Evidence) { e.Digest = "" }, "verify"},
		{"lost rows", func(e *Evidence) {
			if e.Phase == "verify" {
				e.Rows--
			}
		}, "verify"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var steps []string
			err := Rehearse(t.Context(), func(_ context.Context, phase string) (Evidence, error) {
				steps = append(steps, phase)
				e := Evidence{Phase: phase, Rows: 1000}
				if phase == "fault" {
					e.Diagnosis = Mismatch
				}
				if phase == "verify" {
					e.Digest = strings.Repeat("01", 32)
					e.Published = true
				}
				tt.alter(&e)
				return e, nil
			}, func(Evidence) error { return nil })
			if tt.stop == "" {
				if err != nil || strings.Join(steps, ",") != "checkpoint,fork,fault,restore,verify" {
					t.Fatal(steps, err)
				}
			} else if err == nil || steps[len(steps)-1] != tt.stop {
				t.Fatal(steps, err)
			}
		})
	}
}
func TestNoRestoreWithoutEvidence(t *testing.T) {
	lost := errors.New("evidence unavailable")
	err := Rehearse(t.Context(), func(_ context.Context, phase string) (Evidence, error) {
		if phase == "restore" {
			t.Fatal("restored before persisting failure evidence")
		}
		return Evidence{Phase: phase, Rows: 1000, Diagnosis: Mismatch}, nil
	}, func(e Evidence) error {
		if e.Phase == "fault" {
			return lost
		}
		return nil
	})
	if !errors.Is(err, lost) {
		t.Fatal(err)
	}
}
