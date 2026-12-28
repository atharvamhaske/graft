package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestSnapshotFrames(t *testing.T) {
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: 1}})
	if err != nil {
		t.Fatal(err)
	}
	data := append(bytes.Clone(raw), raw...)
	for range 2 {
		row, err := nextFrame(&data)
		if err != nil || !bytes.Equal(row, raw) {
			t.Fatalf("frame %x: %v", row, err)
		}
	}
	if row, err := nextFrame(&data); err != nil || row != nil {
		t.Fatalf("EOF: %x %v", row, err)
	}
	for _, bad := range [][]byte{{0}, {0, 0, 0, 0}, {255, 255, 255, 255}, raw[:len(raw)-1], {5, 0, 0, 0, 1}} {
		if _, err := nextFrame(&bad); err == nil {
			t.Errorf("accepted corrupt frame")
		}
	}
}

func TestSnapshotPath(t *testing.T) {
	for _, bad := range []string{"bucket/prefix", "s3://bucket", "s3://bucket/", "s3://bucket/a/../b", "s3://user:secret@bucket/prefix", "s3://bucket/a?k=b", "s3://bucket/a//b"} {
		if _, _, err := snapshotPath(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	b, p, err := snapshotPath("s3://bucket/run/one")
	if err != nil || b != "bucket" || p != "run/one" {
		t.Fatal(b, p, err)
	}
}

func TestSnapshotChunkIntegrity(t *testing.T) {
	raw, err := bson.Marshal(bson.D{{Key: "_id", Value: 1}})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	data := append(bytes.Clone(raw), sum[:]...)
	if _, err := checkedChunk(data); err != nil {
		t.Fatal(err)
	}
	data[9] ^= 1
	for _, bad := range [][]byte{nil, data, data[:32], data[1:]} {
		if _, err := checkedChunk(bad); err == nil {
			t.Fatal("accepted invalid chunk")
		}
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	prefix := os.Getenv("GRAFT_TEST_S3_URI")
	if prefix == "" {
		t.Skip("set GRAFT_TEST_S3_URI for a disposable S3 prefix")
	}
	coll, conn := integrationSource(t)
	name, ctx := coll.Name(), t.Context()
	snap, err := openSnapshot(ctx, prefix+"/"+name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := coll.InsertMany(ctx, []any{
		bson.D{{Key: "_id", Value: 1}, {Key: "qty", Value: int64(12)}, {Key: "nested", Value: bson.D{{Key: "city", Value: "Pune"}}}},
		bson.D{{Key: "_id", Value: 2}, {Key: "qty", Value: int64(20)}},
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := snap.stage(ctx, "graft_test", name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := coll.UpdateOne(ctx, bson.M{"_id": 1}, bson.M{"$set": bson.M{"qty": 99}}); err != nil {
		t.Fatal(err)
	}
	if err := snap.stage(ctx, "graft_test", name); err == nil {
		t.Fatal("overwrote snapshot")
	}
	t.Setenv("FERRETDB_URI", "")
	table := pgx.Identifier{"public", name}.Sanitize()
	defer cleanupSQL(t, conn, "DROP TABLE IF EXISTS "+table)
	defer cleanupSQL(t, conn, "DELETE FROM public.graft_completions WHERE target=$1", name)
	for range 2 {
		if err := snap.restore(ctx, name, []string{"qty:bigint"}); err != nil {
			t.Fatal(err)
		}
	}
	var ok bool
	if err := conn.QueryRow(ctx, "SELECT count(*)=2 AND sum(qty)=32 FROM "+table).Scan(&ok); err != nil || !ok {
		t.Fatalf("incorrect snapshot %v", err)
	}
	if _, err := conn.Exec(ctx, "UPDATE "+table+" SET qty=99"); err != nil {
		t.Fatal(err)
	}
	if err := snap.restore(ctx, name, []string{"qty:bigint"}); err == nil {
		t.Fatal("missed changed destination values")
	}
}

func TestSnapshotChunkBoundaries(t *testing.T) {
	prefix := os.Getenv("GRAFT_TEST_S3_URI")
	if prefix == "" {
		t.Skip("set GRAFT_TEST_S3_URI for a disposable S3 prefix")
	}
	ctx := t.Context()
	s, err := openSnapshot(ctx, prefix+"/"+bson.NewObjectID().Hex())
	if err != nil {
		t.Fatal(err)
	}
	var docs []bson.Raw
	for id, size := range []int{64, 5 << 20, 4 << 20, 9 << 20, 128} {
		raw, err := bson.Marshal(bson.D{{Key: "_id", Value: id}, {Key: "payload", Value: make([]byte, size)}})
		if err != nil {
			t.Fatal(err)
		}
		docs = append(docs, raw)
	}
	i := 0
	cur := sourceCursor{next: func(context.Context) (bson.Raw, error) {
		if i == len(docs) {
			return nil, nil
		}
		i++
		return docs[i-1], nil
	}}
	m := manifest{Version: 1, Database: "graft_test", Collection: "boundaries"}
	if err := s.write(ctx, cur, &m, int64(len(docs))); err != nil {
		t.Fatal(err)
	}
	if m.Chunks != 4 {
		t.Fatalf("wrote %d chunks, want 4", m.Chunks)
	}
	chunks, stop := orderedChunks(ctx, 0, m.Chunks, 3, s.chunk)
	defer stop()
	next := snapshotFrames(m, chunks)
	for i, want := range docs {
		got, err := next(ctx)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("document %d differs: %v", i, err)
		}
	}
	if got, err := next(ctx); err != nil || got != nil {
		t.Fatalf("unexpected end of snapshot: %v", err)
	}
}
