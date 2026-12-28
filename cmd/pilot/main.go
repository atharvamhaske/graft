package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/atharvamhaske/graft-agent/internal/trial"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := execute(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func execute(ctx context.Context) (err error) {
	if len(os.Args) != 2 {
		return errors.New("usage: pilot local|sprite")
	}
	mode := os.Args[1]
	runID := strings.ToLower(rand.Text()[:16])
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	var run trial.Run
	switch mode {
	case "local":
		l := lab{id: "pilot-" + runID}
		defer func() { err = errors.Join(err, l.close()) }()
		run = l.run
		mode = "local-docker"
	case "sprite":
		run, err = controllerRun(os.Getenv("PILOT_CONTROLLER"), runID)
		if err != nil {
			return err
		}
	default:
		return errors.New("unknown mode")
	}
	return trial.Rehearse(ctx, run, func(e trial.Evidence) error {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Backend string `json:"backend"`
			RunID   string `json:"run_id"`
			trial.Evidence
		}{mode, runID, e})
	})
}
