package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const streamRowBytes = 1024
const streamRowsPerChunk = snapshotChunk / streamRowBytes

var streamBytes = flag.Int64("graft.snapshot-bytes", 0, "exact BSON bytes to stream, in multiples of 1024")
var streamGiB = flag.Int64("graft.snapshot-gib", 0, "GiB of generated BSON for the loopback snapshot test")

func streamDocument(t *testing.T) bson.Raw {
	t.Helper()
	document := func(size int) bson.Raw {
		raw, err := bson.Marshal(bson.D{{Key: "_id", Value: int64(0)}, {Key: "payload", Value: make([]byte, size)}})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	return document(streamRowBytes - len(document(0)))
}

func streamObject(template bson.Raw, rows, i int64) []byte {
	first := i * streamRowsPerChunk
	n := min(streamRowsPerChunk, rows-first)
	data := make([]byte, n*streamRowBytes+sha256.Size)
	for j := range n {
		doc := bson.Raw(data[j*streamRowBytes : (j+1)*streamRowBytes])
		copy(doc, template)
		binary.LittleEndian.PutUint64(doc.Lookup("_id").Value, uint64(first+j))
	}
	sum := sha256.Sum256(data[:n*streamRowBytes])
	copy(data[n*streamRowBytes:], sum[:])
	return data
}

// Regenerate each object from its key so disk and RAM do not grow with the dataset.
func TestSnapshotStream(t *testing.T) {
	if *streamGiB == 0 && *streamBytes == 0 {
		t.Skip("set -graft.snapshot-gib or -graft.snapshot-bytes")
	}
	if *streamGiB < 0 || *streamGiB > (1<<63-1)>>30 || *streamBytes < 0 || *streamBytes%streamRowBytes != 0 || (*streamBytes != 0 && *streamGiB != 0) {
		t.Fatal("choose one positive size in GiB or a multiple of 1024 bytes")
	}
	rows := max(*streamGiB<<30, *streamBytes) / streamRowBytes
	chunks := (rows-1)/streamRowsPerChunk + 1
	template := streamDocument(t)
	var uploaded atomic.Int64
	var published atomic.Pointer[manifest]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/snapshots/run/")
		if key == "manifest.json" && r.Method == http.MethodPut {
			var m manifest
			if err := json.NewDecoder(r.Body).Decode(&m); err != nil || m.Rows != rows || m.Chunks != chunks || uploaded.Load() != chunks {
				t.Errorf("invalid or early manifest %+v: %v", m, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			published.Store(&m)
			return
		}
		i, err := strconv.ParseInt(strings.TrimSuffix(key, ".chunk"), 10, 64)
		if err != nil || i < 0 || i >= chunks || key != fmt.Sprintf("%016d.chunk", i) {
			t.Errorf("invalid key %q", key)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet && published.Load() == nil {
			w.WriteHeader(http.StatusNotFound)
			if _, err := io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>"); err != nil {
				t.Error(err)
			}
			return
		}
		data := streamObject(template, rows, i)
		checksum := sha256.Sum256(data)
		if r.Method == http.MethodPut {
			hash := sha256.New()
			n, err := io.Copy(hash, r.Body)
			if err != nil || n != int64(len(data)) || !bytes.Equal(hash.Sum(nil), checksum[:]) {
				t.Errorf("wrong upload for chunk %d (%d bytes): %v", i, n, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uploaded.Add(1)
			return
		}
		w.Header().Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(checksum[:]))
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if _, err := w.Write(data); err != nil {
			t.Error(err)
			return
		}
	}))
	defer server.Close()
	s := testSnapshot(t, server.URL)
	ctx := t.Context()
	var id int64
	doc := bytes.Clone(template)
	value := bson.Raw(doc).Lookup("_id").Value
	cursor := sourceCursor{next: func(ctx context.Context) (bson.Raw, error) {
		if id == rows || ctx.Err() != nil {
			return nil, ctx.Err()
		}
		binary.LittleEndian.PutUint64(value, uint64(id))
		id++
		return doc, nil
	}}
	m := manifest{Version: 1, Database: "shop", Collection: "orders"}
	start := time.Now()
	if err := s.write(ctx, cursor, &m, rows); err != nil {
		t.Fatal(err)
	}
	stage := time.Since(start)
	if got := published.Load(); got == nil || *got != m {
		t.Fatal("published manifest differs")
	}
	t.Logf("staged %d rows in %d chunks in %s, digest %s", rows, chunks, stage, m.SHA256)
	start = time.Now()
	next, stop := orderedChunks(ctx, 0, chunks, 4, s.chunk)
	defer stop()
	frame := snapshotFrames(m, next)
	for i := range rows {
		doc, err := frame(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got, ok := doc.Lookup("_id").Int64OK(); !ok || got != i {
			t.Fatalf("expected ID %d, got %d", i, got)
		}
	}
	if extra, err := frame(ctx); err != nil || extra != nil {
		t.Fatalf("invalid snapshot end: %v", err)
	}
	t.Logf("verified %d rows in %s", rows, time.Since(start))
}
