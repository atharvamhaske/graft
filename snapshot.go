package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path"
	"strings"
	"sync/atomic"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/sync/errgroup"
)

const snapshotChunk = 8 << 20
const maxDocument = 16 << 20

type snapshot struct {
	store  *objectStore
	prefix string
}

type manifest struct {
	Version              int
	Database, Collection string
	Rows, Chunks         int64
	SHA256               string
}

func snapshotPath(s string) (string, string, error) {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "s3" || u.Host == "" || u.User != nil || u.Host != u.Hostname() || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Path == "" || u.Path == "/" || path.Clean(u.Path) != u.Path {
		return "", "", fmt.Errorf("expected s3://bucket/unique-prefix")
	}
	return u.Host, strings.TrimPrefix(u.Path, "/"), nil
}

func nextFrame(data *[]byte) (bson.Raw, error) {
	b := *data
	if len(b) == 0 {
		return nil, nil
	}
	if len(b) < 4 {
		return nil, errors.New("truncated BSON header")
	}
	n := int(binary.LittleEndian.Uint32(b))
	if n < 5 || n > maxDocument || n > len(b) {
		return nil, errors.New("invalid BSON frame length")
	}
	raw := bson.Raw(b[:n:n])
	if err := raw.Validate(); err != nil {
		return nil, err
	}
	*data = b[n:]
	return raw, nil
}

func (s snapshot) key(i int64) string { return fmt.Sprintf("%s/%016d.chunk", s.prefix, i) }

// Compare the existing prefix on retries. After the first gap, rely on
// conditional writes and compare any conflicts, including out-of-order chunks.
func (s snapshot) uploader() func(context.Context, int64, []byte) error {
	var gap atomic.Bool
	return func(ctx context.Context, i int64, data []byte) error {
		key := s.key(i)
		if !gap.Load() {
			existing, err := s.store.get(ctx, key, maxDocument+sha256.Size)
			switch {
			case errors.Is(err, os.ErrNotExist):
				gap.Store(true)
			case err != nil:
				return err
			case !bytes.Equal(existing, data):
				return fmt.Errorf("chunk %d changed, use a new snapshot prefix", i)
			default:
				return nil
			}
		}
		return s.store.put(ctx, key, data)
	}
}

func readSnapshot(ctx context.Context, db, collection string, ordered bool, consume func(context.Context, sourceCursor, int64) error) error {
	uri := os.Getenv("FERRETDB_URI")
	if uri == "" || db == "" || collection == "" {
		return errors.New("snapshot requires FERRETDB_URI, database and collection")
	}
	opts := options.Client().ApplyURI(uri)
	wire, err := configureWire(opts)
	if err != nil {
		return err
	}
	ctx = wire.context(ctx)
	defer wire.report()
	client, err := mongo.Connect(opts)
	if err != nil {
		return err
	}
	defer closeResource(client.Disconnect)
	database := client.Database(db)
	names, err := database.ListCollectionNames(ctx, bson.D{{Key: "name", Value: collection}})
	if err != nil {
		return err
	}
	if len(names) != 1 || names[0] != collection {
		return errors.New("snapshot source collection not found")
	}
	coll := database.Collection(collection)
	count, err := coll.CountDocuments(ctx, bson.D{})
	if err != nil {
		return err
	}
	plan := copyPlan{coll: coll}
	if ordered {
		plan.batch = 1
	}
	cursor, err := plan.open(ctx, idRange{})
	if err != nil {
		return err
	}
	defer closeResource(cursor.close)
	return consume(ctx, cursor, count)
}

func (s snapshot) stage(ctx context.Context, db, collection string) error {
	return readSnapshot(ctx, db, collection, true, func(ctx context.Context, cursor sourceCursor, count int64) error {
		m := manifest{Version: 1, Database: db, Collection: collection}
		if err := s.write(ctx, cursor, &m, count); err != nil {
			return err
		}
		log.Printf("staged %d rows in %d chunks, SHA-256 %s", m.Rows, m.Chunks, m.SHA256)
		return nil
	})
}

func (s snapshot) write(ctx context.Context, cursor sourceCursor, m *manifest, count int64) error {
	digest := sha256.New()
	uploads, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	group, work := errgroup.WithContext(uploads)
	group.SetLimit(4)
	upload := s.uploader()
	var chunk []byte
	flush := func() {
		data, i := chunk, m.Chunks
		sum := sha256.Sum256(data)
		digest.Write(sum[:])
		group.Go(func() error { return upload(work, i, append(data, sum[:]...)) })
		m.Chunks++
		chunk = nil
	}
	var readErr error
	for {
		raw, err := cursor.next(work)
		if err != nil || raw == nil {
			readErr = err
			break
		}
		if len(raw) > maxDocument {
			readErr = errors.New("document exceeds 16 MiB")
			break
		}
		if len(chunk) > 0 && len(chunk)+len(raw) > snapshotChunk {
			flush()
		}
		if len(raw) == 0 || m.Rows >= count {
			readErr = errors.New("empty document or unexpected snapshot row")
			break
		}
		if chunk == nil {
			// Include the checksum trailer and avoid allocating 8 MiB for tiny collections.
			capacity := max(snapshotChunk, len(raw))
			if remaining := count - m.Rows; remaining <= int64(capacity/len(raw)) {
				capacity = int(remaining) * len(raw)
			}
			chunk = make([]byte, 0, capacity+sha256.Size)
		}
		chunk = append(chunk, raw...)
		m.Rows++
	}
	if readErr == nil && m.Rows != count {
		readErr = fmt.Errorf("read %d rows, expected %d", m.Rows, count)
	}
	if readErr != nil {
		// Stop outstanding requests and retain whichever side failed first.
		cancel(readErr)
	} else if len(chunk) > 0 {
		flush()
	}
	uploadErr := group.Wait()
	if readErr != nil {
		return context.Cause(work)
	}
	if uploadErr != nil {
		return uploadErr
	}
	m.SHA256 = fmt.Sprintf("%x", digest.Sum(nil))
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.store.put(ctx, s.prefix+"/manifest.json", data)
}

func openSnapshot(ctx context.Context, uri string) (snapshot, error) {
	bucket, prefix, err := snapshotPath(uri)
	if err != nil {
		return snapshot{}, err
	}
	store, err := openStore(ctx, bucket)
	return snapshot{store, prefix}, err
}
