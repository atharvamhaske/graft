package main

import (
	"flag"
	"math/rand"
	"os"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

var (
	benchRows    = flag.Int64("graft.rows", 10000, "documents per migration")
	benchPayload = flag.Int("graft.payload", 1024, "base binary payload in bytes")
	benchShape   = flag.String("graft.shape", "fixed", "payload distribution: fixed or mixed")
)

func benchmarkDocument(id int64, payload int, mixed bool, rng *rand.Rand) (bson.D, int) {
	if mixed && id%100 == 99 {
		payload *= 16
	}
	data := make([]byte, payload)
	rng.Read(data)
	return bson.D{
		{Key: "_id", Value: id},
		{Key: "customer", Value: id % 1000},
		{Key: "paid", Value: id%3 != 0},
		{Key: "items", Value: bson.A{id, id + 1}},
		{Key: "payload", Value: data},
	}, payload
}

func BenchmarkMigration(b *testing.B) {
	mixed := *benchShape == "mixed"
	if !mixed && *benchShape != "fixed" {
		b.Fatal("graft.shape must be fixed or mixed")
	}
	if *benchRows <= 0 || *benchPayload <= 0 || *benchPayload > 8<<20 || (mixed && *benchPayload > 512<<10) {
		b.Fatal("use positive rows and payload, maximum base payload is 8 MiB fixed or 512 KiB mixed")
	}
	coll, conn := integrationSource(b)
	ctx, name := b.Context(), coll.Name()
	rng := rand.New(rand.NewSource(1))
	for id := int64(0); id < *benchRows; {
		docs := make([]any, 0, 1000)
		size := 0
		for id < *benchRows && len(docs) < cap(docs) && size < 4<<20 {
			doc, payload := benchmarkDocument(id, *benchPayload, mixed, rng)
			size += payload
			docs = append(docs, doc)
			id++
		}
		if _, err := coll.InsertMany(ctx, docs); err != nil {
			b.Fatal(err)
		}
	}
	table := pgx.Identifier{"public", name}.Sanitize()
	b.ReportAllocs()
	var size int64
	for b.Loop() {
		n, bytesRead, err := migrate(ctx, "graft_test", name, name, "customer:bigint", "paid:boolean")
		b.StopTimer()
		if err != nil {
			b.Fatal(err)
		}
		if n != *benchRows {
			b.Fatalf("copied %d of %d rows", n, *benchRows)
		}
		size = bytesRead
		if _, err := conn.Exec(ctx, "DROP TABLE "+table); err != nil {
			b.Fatal(err)
		}
		if os.Getenv("GRAFT_BATCH_ROWS") != "" {
			if _, err := conn.Exec(ctx, "DELETE FROM public.graft_completions WHERE target=$1", name); err != nil {
				b.Fatal(err)
			}
		}
		b.StartTimer()
	}
	b.SetBytes(size)
	b.ReportMetric(float64(*benchRows)*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
	b.ReportMetric(float64(size), "BSON-B/op")
}

func TestBenchmarkWorkload(t *testing.T) {
	first, second := rand.New(rand.NewSource(1)), rand.New(rand.NewSource(1))
	for id := range int64(200) {
		a, size := benchmarkDocument(id, 32, true, first)
		b, _ := benchmarkDocument(id, 32, true, second)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("different documents at ID %d", id)
		}
		want := 32
		if id == 99 || id == 199 {
			want = 512
		}
		raw, err := bson.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		_, data := bson.Raw(raw).Lookup("payload").Binary()
		if size != want || len(data) != want {
			t.Fatalf("ID %d: got %d bytes, want %d", id, len(data), want)
		}
	}
	_, size := benchmarkDocument(99, 32, false, first)
	if size != 32 {
		t.Fatal("fixed workload changed payload size")
	}
}
