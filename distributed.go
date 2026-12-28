package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type rangeBackoff struct{ ceiling time.Duration }

func (b *rangeBackoff) reset() { b.ceiling = 0 }

func (b *rangeBackoff) wait(ctx context.Context) error {
	b.ceiling = min(max(2*b.ceiling, 250*time.Millisecond), 2*time.Second)
	delay := b.ceiling/2 + rand.N(b.ceiling/2)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

func waitRanges(ctx context.Context, conn *pgx.Conn, target string, planned int) (int64, error) {
	var backoff rangeBackoff
	var previous int64
	var completed int
	for {
		var copied int64
		var done int
		var consistent bool
		err := conn.QueryRow(ctx, `SELECT coalesce(sum(copied),0),count(*) FILTER (WHERE done),count(*)=$2
 FROM public.graft_ranges WHERE target=$1`, target, planned).Scan(&copied, &done, &consistent)
		if err != nil {
			return 0, err
		}
		if !consistent {
			return 0, fmt.Errorf("inconsistent range checkpoints for %q", target)
		}
		if done == planned {
			return copied, nil
		}
		if copied != previous || done != completed {
			backoff.reset()
			previous, completed = copied, done
		}
		if err := backoff.wait(ctx); err != nil {
			return 0, err
		}
	}
}

func (p copyPlan) work(ctx context.Context, conn *pgx.Conn, target string, signature []byte, runID string) (int64, int64, error) {
	var count, size int64
	var backoff rangeBackoff
	var pending int
	for {
		stage, parts, finished, err := pendingRanges(ctx, conn, target, signature, runID)
		if err != nil || finished {
			return count, size, err
		}
		if len(parts) != pending {
			backoff.reset()
			pending = len(parts)
		}
		claimed := false
		for _, part := range parts {
			var locked bool
			if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtext($1),$2)", stage, part).Scan(&locked); err != nil {
				return count, size, err
			}
			if !locked {
				continue
			}
			// Read progress after claiming. Another session may have committed between listing and locking.
			r := idRange{number: int(part)}
			err := conn.QueryRow(ctx, `SELECT r.lower_id,r.upper_id,r.last_id,r.copied
 FROM public.graft_ranges r JOIN public.graft_checkpoints c USING(target)
 WHERE target=$1 AND part=$2 AND c.stage=$3 AND NOT r.done`, target, part, stage).Scan(&r.lower, &r.upper, &r.last, &r.copied)
			if err == nil {
				p.table = pgx.Identifier{"public", stage}
				if err := p.copyRange(ctx, conn, target, &r); err != nil {
					return count, size, err
				}
				count += r.rows
				size += r.size
				claimed = true
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return count, size, err
			}
			if _, err := conn.Exec(ctx, "SELECT pg_advisory_unlock(hashtext($1),$2)", stage, part); err != nil {
				return count, size, err
			}
			if claimed {
				break
			}
		}
		if claimed {
			backoff.reset()
		} else {
			if err := backoff.wait(ctx); err != nil {
				return count, size, err
			}
		}
	}
}

func pendingRanges(ctx context.Context, conn *pgx.Conn, target string, signature []byte, runID string) (string, []int32, bool, error) {
	var ready bool
	err := conn.QueryRow(ctx, `SELECT to_regclass('public.graft_ranges') IS NOT NULL`).Scan(&ready)
	if err != nil || !ready {
		return "", nil, false, err
	}
	var stage string
	var matches bool
	var parts []int32
	var planned int
	err = conn.QueryRow(ctx, `SELECT c.stage,c.signature=$2,count(r.part),
 array_agg(r.part ORDER BY r.part) FILTER (WHERE NOT r.done)
 FROM public.graft_checkpoints c LEFT JOIN public.graft_ranges r USING(target)
 WHERE target=$1 GROUP BY c.target`, target, signature).Scan(&stage, &matches, &planned, &parts)
	if errors.Is(err, pgx.ErrNoRows) {
		published, err := workerPublished(ctx, conn, target, signature, runID)
		return "", nil, published, err
	}
	if err != nil {
		return "", nil, false, err
	}
	if !matches || !strings.HasPrefix(stage, "graft_stage_") || !validIdentifier(stage) {
		return "", nil, false, fmt.Errorf("worker checkpoint mismatch for %q", target)
	}
	return stage, parts, planned > 0 && len(parts) == 0, nil
}

// A finished worker never publishes. It only confirms the coordinator's receipt.
func workerPublished(ctx context.Context, conn *pgx.Conn, target string, signature []byte, runID string) (bool, error) {
	var published, valid bool
	err := conn.QueryRow(ctx, `SELECT to_regclass($3) IS NOT NULL, EXISTS(SELECT FROM public.graft_completions
 WHERE target=$1 AND signature=$2 AND relation=to_regclass($3) AND coalesce(run_id,'')=$4)`, target, signature, pgx.Identifier{"public", target}.Sanitize(), runID).Scan(&published, &valid)
	if err == nil && published && !valid {
		return false, fmt.Errorf("worker completion mismatch for %q", target)
	}
	return valid, err
}
