package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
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
	if len(os.Args) != 2 || os.Args[1] != "local" {
		return errors.New("usage: pilot local")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	l := lab{id: "pilot-" + rand.Text()[:10]}
	defer func() { err = errors.Join(err, l.close()) }()
	return trial.Rehearse(ctx, l.run, func(e trial.Evidence) error {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Backend string `json:"backend"`
			trial.Evidence
		}{"local-docker", e})
	})
}
