// The controller runs outside Sprites. Only the private Fly network may reach it.
// One launch permits one rehearsal of the fixed, pre-seeded template.
package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/atharvamhaske/graft/pilot/internal/trial"
)

const template = "pilot-template"

type controller struct {
	mu                           sync.Mutex
	org, name, checkpoint, runID string
	next                         int
	forked                       bool
	command                      func(context.Context, ...string) ([]byte, error)
}

func main() {
	ip := net.ParseIP(os.Getenv("FLY_PRIVATE_IP"))
	org := os.Getenv("PILOT_ORG")
	if ip == nil || !ip.IsPrivate() || ip.To4() != nil || org == "" {
		log.Fatal("expected a Fly private IPv6 address and PILOT_ORG")
	}
	c := controller{org: org, name: "pilot-run-" + strings.ToLower(rand.Text()[:12]), command: func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "fly", args...).Output()
	}}
	s := &http.Server{Addr: net.JoinHostPort(ip.String(), "8081"), Handler: &c, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 2 * time.Minute}
	listener, err := net.Listen("tcp6", s.Addr)
	if err != nil {
		log.Fatal(err)
	}
	defer c.close()
	stop, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	lifetime, expire := context.WithTimeout(stop, 4*time.Minute)
	defer expire()
	served := make(chan error, 1)
	go func() { served <- s.Serve(listener) }()
	select {
	case err := <-served:
		log.Printf("controller stopped: %v", err)
	case <-lifetime.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := s.Shutdown(ctx); err != nil {
			log.Printf("draining controller: %v", err)
		}
	}
}

func (c *controller) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.destroyForkLocked()
}

func (c *controller) destroyForkLocked() {
	if !c.forked {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := c.fly(ctx, "destroy", c.name, "--yes"); err != nil {
		log.Printf("cleanup required for %s: %v", c.name, err)
		return
	}
	c.forked = false
}
func (c *controller) fly(ctx context.Context, args ...string) ([]byte, error) {
	return c.command(ctx, append([]string{"sprites", "-o", c.org}, args...)...)
}

func (c *controller) limitFork(ctx context.Context) error {
	const cents = 50
	if os.Getenv("PILOT_EXTERNAL_LIMIT") == "1" {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		log.Printf("waiting for workstation spending limit on %s", c.name)
		for {
			data, err := c.fly(ctx, "spend-limit", c.name, "--json")
			if err != nil {
				return fmt.Errorf("read fork spend limit: %w", err)
			}
			if validLimit(data, c.name, cents) {
				return nil
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for fork spending limit: %w", ctx.Err())
			case <-time.After(2 * time.Second):
			}
		}
	}
	data, err := c.fly(ctx, "spend-limit", "set", c.name, fmt.Sprintf("%d.%02d", cents/100, cents%100), "--json")
	if err != nil {
		return fmt.Errorf("set fork spend limit: %w", err)
	}
	if !validLimit(data, c.name, cents) {
		return errors.New("missing or unusable fork spend limit")
	}
	return nil
}

func validLimit(data []byte, name string, cents int) bool {
	var receipt struct {
		Sprite string
		Limit  struct {
			Amount  int   `json:"amount_cents"`
			Reached *bool `json:"reached"`
		} `json:"spend_limit"`
	}
	return json.Unmarshal(data, &receipt) == nil && receipt.Sprite == name &&
		receipt.Limit.Amount == cents && receipt.Limit.Reached != nil && !*receipt.Limit.Reached
}

func (c *controller) snapshot(ctx context.Context, name string) (string, error) {
	b, err := c.fly(ctx, "checkpoint", "create", "-s", name, "--json", "--comment", "Graft Pilot cold baseline")
	if err != nil {
		return "", err
	}
	return checkpointID(b, name)
}

func checkpointID(b []byte, name string) (string, error) {
	var cp struct{ Sprite, Checkpoint string }
	if json.Unmarshal(b, &cp) != nil || cp.Sprite != name || cp.Checkpoint == "" || strings.HasPrefix(cp.Checkpoint, "-") {
		return "", errors.New("missing checkpoint receipt")
	}
	return cp.Checkpoint, nil
}

func (c *controller) phase(ctx context.Context, step string) (trial.Evidence, error) {
	e := trial.Evidence{Phase: step, Sprite: c.name}
	var err error
	switch step {
	case "checkpoint":
		e.Sprite = template
		c.checkpoint, err = c.snapshot(ctx, template)
	case "fork":
		if _, err = c.fly(ctx, "fork", template, "--checkpoint", c.checkpoint, "--name", c.name); err == nil {
			c.forked = true
			log.Printf("created disposable fork %s", c.name)
			if err = c.limitFork(ctx); err != nil {
				return e, err
			}
			// Restore only a checkpoint created on this fork.
			c.checkpoint, err = c.snapshot(ctx, c.name)
		}
	case "restore":
		if !c.forked || c.name == template || c.checkpoint == "" {
			return e, errors.New("restore requires a disposable fork checkpoint")
		}
		data, restoreErr := c.fly(ctx, "restore", "-s", c.name, "--yes", "--json", c.checkpoint)
		if restoreErr != nil {
			return e, restoreErr
		}
		id, receiptErr := checkpointID(data, c.name)
		if receiptErr != nil || id != c.checkpoint {
			return e, errors.New("restore receipt does not match the fork checkpoint")
		}
	case "fault", "verify":
		var data []byte
		data, err = c.fly(ctx, "exec", "--no-stdin", "--no-port-forward", "-s", c.name, "--", "/opt/pilot/fixture", step)
		if err == nil {
			err = json.Unmarshal(data, &e)
		}
		if err == nil && e.Phase != step {
			err = errors.New("unexpected worker output")
		}
		e.Sprite = c.name
	default:
		return e, errors.New("unknown phase")
	}
	e.Checkpoint = c.checkpoint
	return e, err
}

func (c *controller) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.Header.Get("X-Pilot-Run") == "" || r.ContentLength != 0 {
		http.Error(w, "expected a run ID and empty POST", 400)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	steps := []string{"checkpoint", "fork", "fault", "restore", "verify"}
	if c.runID != "" && c.runID != r.Header.Get("X-Pilot-Run") {
		http.Error(w, "unexpected run", http.StatusConflict)
		return
	}
	if r.URL.Path == "/abort" && c.runID != "" {
		c.next = len(steps)
		c.destroyForkLocked()
		if c.forked {
			http.Error(w, "fork cleanup failed", http.StatusBadGateway)
			return
		}
		w.Header().Set("X-Pilot-Run", c.runID)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if c.next >= len(steps) || r.URL.Path != "/"+steps[c.next] {
		http.Error(w, "unexpected phase or run", 409)
		return
	}
	c.runID = r.Header.Get("X-Pilot-Run")
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	e, err := c.phase(ctx, steps[c.next])
	if err != nil {
		log.Print(fmt.Errorf("%s: %w", steps[c.next], err))
		c.next = len(steps)
		c.destroyForkLocked()
		http.Error(w, "controller phase failed", 502)
		return
	}
	c.next++
	w.Header().Set("X-Pilot-Run", c.runID)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(e)
	if c.next == len(steps) {
		go c.close()
	}
}
