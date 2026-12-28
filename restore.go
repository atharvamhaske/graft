package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// Carry the digest computed by the downloader into ordered verification.
type verifiedChunk struct {
	data []byte
	sum  [sha256.Size]byte
}

func checkedChunk(data []byte) (verifiedChunk, error) {
	if len(data) <= sha256.Size {
		return verifiedChunk{}, errors.New("truncated snapshot chunk")
	}
	raw := data[:len(data)-sha256.Size]
	digest := sha256.Sum256(raw)
	if !bytes.Equal(digest[:], data[len(raw):]) {
		return verifiedChunk{}, errors.New("snapshot checksum mismatch")
	}
	return verifiedChunk{data: raw, sum: digest}, nil
}

func (s snapshot) chunk(ctx context.Context, i int64) (verifiedChunk, error) {
	data, err := s.store.get(ctx, s.key(i), maxDocument+sha256.Size)
	if err != nil {
		return verifiedChunk{}, err
	}
	chunk, err := checkedChunk(data)
	if err != nil {
		return verifiedChunk{}, fmt.Errorf("chunk %d: %w", i, err)
	}
	return chunk, nil
}

// Re-read every chunk, including those checkpointed by a previous process.
func snapshotFrames(m manifest, next func(context.Context) (verifiedChunk, error)) func(context.Context) (bson.Raw, error) {
	digest := sha256.New()
	var data []byte
	var i int64
	return func(ctx context.Context) (bson.Raw, error) {
		if len(data) == 0 {
			if i == m.Chunks {
				if hex.EncodeToString(digest.Sum(nil)) != m.SHA256 {
					return nil, errors.New("ordered snapshot digest mismatch")
				}
				return nil, nil
			}
			chunk, err := next(ctx)
			if err != nil {
				return nil, err
			}
			digest.Write(chunk.sum[:])
			data = chunk.data
			i++
		}
		return nextFrame(&data)
	}
}

// Each downloader owns every nth chunk. Unbuffered sends bound read-ahead
// to one chunk per downloader, even when the first request stalls.
func orderedChunks(ctx context.Context, start, end int64, downloads int, read func(context.Context, int64) (verifiedChunk, error)) (func(context.Context) (verifiedChunk, error), func()) {
	type result struct {
		data verifiedChunk
		err  error
	}
	work, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	width := min(int64(downloads), end-start)
	lanes := make([]chan result, width)
	for j := range lanes {
		lane := make(chan result)
		lanes[j] = lane
		wg.Go(func() {
			for i := start + int64(j); work.Err() == nil; i += width {
				data, err := read(work, i)
				select {
				case lane <- result{data, err}:
				case <-work.Done():
					return
				}
				if err != nil || end-i <= width {
					return
				}
			}
		})
	}
	i := start
	next := func(ctx context.Context) (verifiedChunk, error) {
		if i == end {
			return verifiedChunk{}, nil
		}
		select {
		case <-ctx.Done():
			return verifiedChunk{}, ctx.Err()
		case <-work.Done():
			return verifiedChunk{}, work.Err()
		case chunk := <-lanes[(i-start)%width]:
			if chunk.err != nil {
				return verifiedChunk{}, fmt.Errorf("download chunk %d: %w", i, chunk.err)
			}
			i++
			return chunk.data, nil
		}
	}
	return next, func() { cancel(); wg.Wait() }
}

func restoreChunks(ctx context.Context, start, end int64, downloads int, read func(context.Context, int64) (verifiedChunk, error), write func(int64, []byte) error) error {
	next, stop := orderedChunks(ctx, start, end, downloads, read)
	defer stop()
	for i := start; i < end; i++ {
		chunk, err := next(ctx)
		if err != nil {
			return err
		}
		if err := write(i, chunk.data); err != nil {
			return fmt.Errorf("restore chunk %d: %w", i, err)
		}
	}
	return ctx.Err()
}

func (s snapshot) restore(ctx context.Context, name string, specs []string) error {
	if !validIdentifier(name) {
		return errors.New("invalid destination table")
	}
	cols, err := parseColumns(specs)
	if err != nil {
		return err
	}
	partitions, err := partitionCount()
	if err != nil {
		return err
	}
	downloads := 1
	if value, ok := os.LookupEnv("GRAFT_S3_DOWNLOADS"); ok {
		downloads, err = strconv.Atoi(value)
		if err != nil || downloads < 1 || downloads > 8 {
			return errors.New("GRAFT_S3_DOWNLOADS must be between 1 and 8")
		}
	}
	fields, schema := copySchema(cols, partitions)
	data, err := s.store.get(ctx, s.prefix+"/manifest.json", 64<<10)
	if err != nil {
		return fmt.Errorf("read completed snapshot: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || m.Version != 1 || m.Database == "" || m.Collection == "" || m.Chunks < 0 || m.Rows < m.Chunks || (m.Rows == 0) != (m.Chunks == 0) {
		return errors.New("invalid snapshot manifest")
	}
	parts := []string{"s3-restore-v1", s.store.bucket, s.prefix, string(data)}
	parts = schema.signatureParts(append(parts, specs...))
	signature := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return err
	}
	defer closeResource(conn.Close)
	if err := requireWAL(ctx, conn, "public.graft_checkpoints", "public.graft_completions"); err != nil {
		return err
	}
	if err := reserveTarget(ctx, conn, name, true); err != nil {
		return err
	}
	table, copied, key, err := checkpoint(ctx, conn, name, schema, signature[:], m.Rows, false)
	if err != nil {
		return err
	}
	published := table == nil
	if published {
		table = pgx.Identifier{"public", name}
	}
	if err := requireWAL(ctx, conn, table.Sanitize()); err != nil {
		return err
	}
	if !published {
		var start int64
		if copied > 0 {
			var ok bool
			start, ok = key.Int64OK()
			if !ok || start < 1 || start > m.Chunks || copied > m.Rows {
				return errors.New("invalid snapshot checkpoint")
			}
			log.Printf("resuming at chunk %d with %d staged rows", start, copied)
		}
		plan := copyPlan{table: table, fields: fields, cols: cols}
		err = restoreChunks(ctx, start, m.Chunks, downloads, s.chunk, func(i int64, chunk []byte) error {
			return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				scan := batchScan{encoder: newRowEncoder(), cursor: sourceCursor{next: func(context.Context) (bson.Raw, error) { return nextFrame(&chunk) }}}
				n, _, err := scan.copy(ctx, tx, plan)
				if err != nil {
					return err
				}
				if n <= 0 || n > m.Rows-copied {
					return errors.New("snapshot row count mismatch")
				}
				kind, value, err := bson.MarshalValue(i + 1)
				if err != nil {
					return err
				}
				tag, err := tx.Exec(ctx, "UPDATE public.graft_checkpoints SET copied=copied+$1,last_id=$2 WHERE target=$3 AND stage=$4 AND copied=$5", n, append([]byte{byte(kind)}, value...), name, table[1], copied)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 1 {
					return errors.New("snapshot checkpoint changed")
				}
				copied += n
				return nil
			})
		})
		if err != nil {
			return err
		}
	}
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var receipt []byte
		if published {
			receipt = signature[:]
		}
		if err := schema.lockAndCheck(ctx, tx, table, m.Rows, receipt); err != nil {
			return err
		}
		next, stop := orderedChunks(ctx, 0, m.Chunks, downloads, s.chunk)
		defer stop()
		if err := verifyStream(ctx, tx, table, cols, m.Rows, snapshotFrames(m, next)); err != nil {
			return err
		}
		if published {
			return nil
		}
		return publish(ctx, tx, table, name, m.Rows)
	})
	if err == nil {
		log.Printf("verified %d snapshot rows in %q", m.Rows, name)
	}
	return err
}
