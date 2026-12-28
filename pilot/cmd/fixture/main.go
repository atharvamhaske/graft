// fixture starts both databases only for the duration of a worker phase.
// A successful exit leaves a cold PostgreSQL data directory for checkpointing.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: fixture seed|fault|verify")
		os.Exit(2)
	}
	if err := phase(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func phase(step string) (err error) {
	if step != "seed" && step != "fault" && step != "verify" {
		return errors.New("unsupported phase")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	if err = os.Chdir(dir); err != nil {
		return err
	}
	if err = checkBaseline(step); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	run := func(name string, args ...string) error {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		return cmd.Run()
	}
	if step == "seed" {
		if err = run("initdb", "-D", "data", "-U", "postgres", "-A", "trust", "--no-locale", "-E", "UTF8"); err != nil {
			return err
		}
	}
	if err = run("pg_ctl", "-D", "data", "-l", "postgres.log", "-o", "-p 55432 -h 127.0.0.1 -k "+dir, "-w", "start"); err != nil {
		return err
	}
	defer func() {
		stop := exec.Command("pg_ctl", "-D", "data", "-w", "stop", "-m", "fast")
		stop.Stderr = os.Stderr
		err = errors.Join(err, stop.Run())
	}()
	if step == "seed" {
		if err = run("createdb", "-h", "127.0.0.1", "-p", "55432", "-U", "postgres", "pilot"); err != nil {
			return err
		}
	}
	fd := exec.CommandContext(ctx, "./ferretdb", "--listen-addr=127.0.0.1:57017", "--postgresql-url=postgres://postgres@127.0.0.1:55432/postgres", "--telemetry=disable")
	fd.Stderr = os.Stderr
	if err = fd.Start(); err != nil {
		return err
	}
	defer func() {
		if stopErr := fd.Process.Signal(syscall.SIGTERM); stopErr != nil {
			err = errors.Join(err, stopErr)
		}
		err = errors.Join(err, fd.Wait())
	}()
	worker := exec.CommandContext(ctx, "./worker", step)
	worker.Env = []string{"DATABASE_URL=postgres://postgres@127.0.0.1:55432/pilot", "FERRETDB_URI=mongodb://127.0.0.1:57017"}
	worker.Stdout, worker.Stderr = os.Stdout, os.Stderr
	return worker.Run()
}

// This directory exists only in the dirty fork. A restore must remove it.
func checkBaseline(step string) error {
	const marker = ".pilot-fault"
	if step == "fault" {
		return os.Mkdir(marker, 0700)
	}
	_, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("fault marker present, refusing to start databases")
}
