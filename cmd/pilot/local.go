package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/atharvamhaske/graft-agent/internal/trial"
)

const postgres = "postgres:16"
const ferret = "ghcr.io/ferretdb/ferretdb:1.24.0"

type lab struct {
	id      string
	cleanup [][]string
}

func docker(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("docker %s: %s", args[0], exit.Stderr)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (l *lab) close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	var result error
	for i := len(l.cleanup) - 1; i >= 0; i-- {
		_, err := docker(ctx, l.cleanup[i]...)
		result = errors.Join(result, err)
	}
	return result
}
func (l *lab) create(ctx context.Context, kind, name string) error {
	if _, err := docker(ctx, kind, "create", name); err != nil {
		return err
	}
	l.cleanup = append(l.cleanup, []string{kind, "rm", name})
	return nil
}
func (l *lab) start(ctx context.Context, name string, args ...string) (string, error) {
	c, err := docker(ctx, append([]string{"run", "--pull=never", "-d", "--name", name, "--network", l.id}, args...)...)
	if err != nil {
		return "", err
	}
	l.cleanup = append(l.cleanup, []string{"rm", "-fv", c})
	return c, nil
}

func (l *lab) run(ctx context.Context, phase string) (trial.Evidence, error) {
	e := trial.Evidence{Phase: phase}
	if phase == "checkpoint" {
		if err := l.create(ctx, "network", l.id); err != nil {
			return e, err
		}
		if err := l.create(ctx, "volume", l.id+"-checkpoint"); err != nil {
			return e, err
		}
	}
	if phase == "fork" || phase == "restore" {
		if err := l.create(ctx, "volume", l.id+"-"+phase); err != nil {
			return e, err
		}
		_, err := docker(ctx, "run", "--rm", "--pull=never", "--network=none", "-v", l.id+"-checkpoint:/baseline:ro", "-v", l.id+"-"+phase+":/clone", postgres, "cp", "-a", "/baseline/.", "/clone/")
		return e, err
	}
	volume, step := map[string]string{"checkpoint": "checkpoint", "fault": "fork", "verify": "restore"}[phase], phase
	if phase == "checkpoint" {
		step = "seed"
	}
	prefix := l.id + "-" + phase
	pg, err := l.start(ctx, prefix+"-pg", "-v", l.id+"-"+volume+":/var/lib/postgresql/data", "-p", "127.0.0.1::5432", "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-e", "POSTGRES_DB=pilot", postgres)
	if err != nil {
		return e, err
	}
	if err = waitReady(ctx, func() bool {
		_, err := docker(ctx, "exec", pg, "pg_isready", "-h", "127.0.0.1", "-U", "postgres")
		return err == nil
	}); err != nil {
		return e, err
	}
	fd, err := l.start(ctx, prefix+"-ferret", "-p", "127.0.0.1::27017", "-e", "FERRETDB_POSTGRESQL_URL=postgres://postgres@"+prefix+"-pg:5432/postgres", "-e", "FERRETDB_TELEMETRY=disable", ferret)
	if err != nil {
		return e, err
	}
	pgaddr, err := docker(ctx, "port", pg, "5432")
	if err != nil {
		return e, err
	}
	addr, err := docker(ctx, "port", fd, "27017")
	if err != nil {
		return e, err
	}
	exe, err := os.Executable()
	if err != nil {
		return e, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "worker"), step)
	cmd.Env = []string{"DATABASE_URL=postgres://postgres@" + pgaddr + "/pilot", "FERRETDB_URI=mongodb://" + addr}
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return e, err
	}
	if err = json.Unmarshal(out, &e); err != nil {
		return e, err
	}
	if e.Phase != step {
		return e, errors.New("worker phase mismatch")
	}
	e.Phase = phase
	if _, err = docker(ctx, "stop", fd); err != nil {
		return e, err
	}
	_, err = docker(ctx, "stop", pg)
	return e, err
}

func waitReady(ctx context.Context, ready func() bool) error {
	for !ready() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return nil
}
