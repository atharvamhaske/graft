package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
)

// No environment proxy or redirects. Only contact the private controller
// and the local Sprites gateway via explicit URLs.
var privateClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       115 * time.Second,
}

func controllerRun(host, runID string) (trial.Run, error) {
	name, ok := strings.CutSuffix(host, ".internal")
	if !ok || name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || name == "sprite" {
		return nil, errors.New("PILOT_CONTROLLER must be a Fly app .internal hostname")
	}
	var baseline, fork, checkpoint string
	return func(ctx context.Context, phase string) (trial.Evidence, error) {
		var e trial.Evidence
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+host+":8081/"+phase, nil)
		if err != nil {
			return e, err
		}
		req.Header.Set("X-Pilot-Run", runID)
		resp, err := privateClient.Do(req)
		if err != nil {
			return e, err
		}
		defer resp.Body.Close()
		if phase == "abort" {
			if resp.StatusCode != http.StatusNoContent || resp.Header.Get("X-Pilot-Run") != runID {
				return e, fmt.Errorf("fork cleanup unconfirmed (HTTP %d)", resp.StatusCode)
			}
			return e, nil
		}
		if resp.StatusCode != 200 {
			return e, fmt.Errorf("private controller HTTP %d", resp.StatusCode)
		}
		if resp.Header.Get("X-Pilot-Run") != runID {
			return e, errors.New("controller response belongs to a different run")
		}
		if err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e); err != nil {
			return e, err
		}
		if e.Phase != phase || e.Sprite == "" || e.Checkpoint == "" {
			return e, errors.New("missing Sprite evidence")
		}
		switch phase {
		case "checkpoint":
			baseline = e.Sprite
		case "fork":
			if baseline == "" || e.Sprite == baseline {
				return e, errors.New("controller did not return a separate fork")
			}
			fork, checkpoint = e.Sprite, e.Checkpoint
		default:
			if e.Sprite != fork || e.Checkpoint != checkpoint {
				return e, errors.New("controller evidence changed fork or checkpoint")
			}
		}
		return e, nil
	}, nil
}
