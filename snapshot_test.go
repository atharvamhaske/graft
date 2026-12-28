package main

import (
	"bytes"
	"testing"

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
