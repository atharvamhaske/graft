package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime/trace"
	"strings"
	"syscall"
	"time"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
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
	if len(os.Args) == 4 && os.Args[1] == "workos" {
		return workOS(ctx, os.Args[2], os.Args[3], os.Stdout)
	}
	if len(os.Args) == 5 && os.Args[1] == "brief" {
		return brief(ctx, os.Args[2], os.Args[3], os.Args[4])
	}
	if len(os.Args) > 1 && os.Args[1] == "witness" {
		return witness(ctx, os.Args[2:])
	}
	if len(os.Args) == 3 {
		switch os.Args[1] {
		case "record":
			return recordSearch(ctx, os.Args[2], os.Environ(), os.Stdout)
		case "replay":
			return replaySearch(ctx, os.Args[2], os.Stdout)
		}
	}
	if len(os.Args) != 2 {
		return errors.New("usage: pilot local|sprite|serve|check|record FILE|replay FILE|witness|workos ZIP REPORT.json|brief ZIP REPORT OUTPUT.mp3")
	}
	mode := os.Args[1]
	if mode == "check" {
		return checkGateway(ctx, os.Environ(), os.Stdout)
	}
	if mode == "serve" {
		return serve(ctx)
	}
	if path := os.Getenv("PILOT_TRACE"); path != "" && (mode == "local" || mode == "sprite") {
		var f *os.File
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, f.Close()) }()
		if err = trace.Start(f); err != nil {
			return err
		}
		defer trace.Stop()
	}
	return launch(ctx, mode)
}

func launch(ctx context.Context, mode string) (err error) {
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
	r := report{ID: runID, Backend: mode}
	return r.rehearse(ctx, run)
}
