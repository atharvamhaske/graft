package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/event"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

var errWireOpen = errors.New("wire read circuit breaker opened")

type wireStats struct {
	calls, failures int64
	duration        time.Duration
}

type wireMonitor struct {
	stats         map[string]wireStats
	mu            sync.Mutex
	limit, streak int
	cancel        context.CancelCauseFunc
}

func configureWire(opts *options.ClientOptions) (*wireMonitor, error) {
	w := new(wireMonitor)
	if s, ok := os.LookupEnv("GRAFT_WIRE_FAILURES"); ok {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return nil, errors.New("GRAFT_WIRE_FAILURES must be a positive integer")
		}
		w.limit = n
	}
	if s, ok := os.LookupEnv("GRAFT_WIRE_STATS"); ok {
		enabled, err := strconv.ParseBool(s)
		if err != nil {
			return nil, errors.New("GRAFT_WIRE_STATS must be a boolean")
		}
		if enabled {
			w.stats = make(map[string]wireStats)
		}
	}
	if w.limit > 0 || w.stats != nil {
		opts.SetMonitor(&event.CommandMonitor{
			Succeeded: func(_ context.Context, e *event.CommandSucceededEvent) { w.record(e.CommandFinishedEvent, nil) },
			Failed:    func(_ context.Context, e *event.CommandFailedEvent) { w.record(e.CommandFinishedEvent, e.Failure) },
		})
	}
	return w, nil
}

func (w *wireMonitor) context(ctx context.Context) context.Context {
	if w.limit > 0 {
		ctx, w.cancel = context.WithCancelCause(ctx)
	}
	return ctx
}

func (w *wireMonitor) record(e event.CommandFinishedEvent, err error) {
	switch e.CommandName {
	case "find", "getMore", "listCollections", "aggregate", "count":
	default:
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stats != nil {
		m := w.stats[e.CommandName]
		m.calls++
		if err != nil {
			m.failures++
		}
		m.duration += e.Duration
		w.stats[e.CommandName] = m
	}
	if w.limit == 0 || w.streak == w.limit {
		return
	}
	if err == nil || (!mongo.IsNetworkError(err) && !mongo.IsTimeout(err)) {
		w.streak = 0
		return
	}
	w.streak++
	if w.streak == w.limit {
		w.cancel(errWireOpen)
		slog.Warn(errWireOpen.Error(), "consecutive_failures", w.streak)
	}
}

func (w *wireMonitor) report() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for command, m := range w.stats {
		slog.Info("wire reads", "command", command, "calls", m.calls, "failures", m.failures, "duration", m.duration)
	}
	if w.cancel != nil {
		w.cancel(nil)
	}
}
