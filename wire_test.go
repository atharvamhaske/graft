package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func TestWireBreaker(t *testing.T) {
	t.Setenv("GRAFT_WIRE_FAILURES", "2")
	opts := options.Client()
	w, err := configureWire(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := w.context(t.Context())
	defer w.report()
	read := event.CommandFinishedEvent{CommandName: "find"}
	fail := func() {
		opts.Monitor.Failed(ctx, &event.CommandFailedEvent{CommandFinishedEvent: read, Failure: context.DeadlineExceeded})
	}
	fail()
	opts.Monitor.Succeeded(ctx, &event.CommandSucceededEvent{CommandFinishedEvent: read})
	fail()
	opts.Monitor.Failed(ctx, &event.CommandFailedEvent{CommandFinishedEvent: event.CommandFinishedEvent{CommandName: "insert"}, Failure: context.DeadlineExceeded})
	if ctx.Err() != nil {
		t.Fatal("breaker counted a write or ignored a successful read")
	}
	fail()
	if context.Cause(ctx) != errWireOpen || t.Context().Err() != nil {
		t.Fatal("breaker must cancel only this migration")
	}
}

func TestWireStats(t *testing.T) {
	t.Setenv("GRAFT_WIRE_STATS", "true")
	var buf bytes.Buffer
	previous := slog.Default()
	defer slog.SetDefault(previous)
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	opts := options.Client()
	w, err := configureWire(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := w.context(t.Context())
	if opts.Monitor == nil {
		t.Fatal("missing command monitor")
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			e := event.CommandFinishedEvent{CommandName: "getMore", DatabaseName: "secret", Duration: time.Millisecond}
			opts.Monitor.Failed(ctx, &event.CommandFailedEvent{CommandFinishedEvent: e, Failure: errors.New("secret")})
			opts.Monitor.Succeeded(ctx, &event.CommandSucceededEvent{CommandFinishedEvent: e})
		})
	}
	wg.Wait()
	w.report()
	for _, want := range []string{"command=getMore", "calls=100", "failures=50", "duration=100ms"} {
		if !strings.Contains(buf.String(), want) || strings.Contains(buf.String(), "secret") {
			t.Fatalf("unexpected summary %q", buf.String())
		}
	}
}

func TestWireNonTransient(t *testing.T) {
	t.Setenv("GRAFT_WIRE_FAILURES", "1")
	opts := options.Client()
	w, err := configureWire(opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx := w.context(t.Context())
	defer w.report()
	e := event.CommandFinishedEvent{CommandName: "getMore"}
	opts.Monitor.Failed(ctx, &event.CommandFailedEvent{CommandFinishedEvent: e, Failure: errors.New("invalid command")})
	if ctx.Err() != nil {
		t.Fatal("permanent read failure tripped breaker")
	}
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			opts.Monitor.Failed(ctx, &event.CommandFailedEvent{CommandFinishedEvent: e, Failure: mongo.CommandError{Labels: []string{"NetworkError"}}})
		})
	}
	wg.Wait()
	if context.Cause(ctx) != errWireOpen {
		t.Fatal("network failures did not trip breaker")
	}
}
