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

// BenchmarkCutover measures replay plus the final verification under the source lock.
func BenchmarkCutover(b *testing.B) {
	b.Run("wire", func(b *testing.B) { benchmarkCutover(b, false) })
	b.Run("postgres", func(b *testing.B) { benchmarkCutover(b, true) })
}

func benchmarkCutover(b *testing.B, direct bool) {
	url := os.Getenv("GRAFT_TEST_SOURCE_PG")
	if url == "" {
		b.Skip("set GRAFT_TEST_SOURCE_PG")
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		b.Fatal(err)
	}
	coll, conn := integrationSource(b)
	ctx, name := b.Context(), coll.Name()
	insert := func(start, end int) {
		for i := start; i < end; {
			docs := make([]any, 0, 512)
			for i < end && len(docs) < cap(docs) {
				docs = append(docs, bson.D{{Key: "_id", Value: int64(i)}, {Key: "qty", Value: i + 1}})
				i++
			}
			if _, err := coll.InsertMany(ctx, docs); err != nil {
				b.Fatal(err)
			}
		}
	}
	const initial, changed = 20000, 4096
	insert(0, initial)
	table := pgx.Identifier{"public", name}
	if _, _, err := migrate(ctx, "graft_test", name, name, "qty:bigint"); err != nil {
		b.Fatal(err)
	}
	defer conn.Exec(ctx, "DROP TABLE "+table.Sanitize())
	c, err := openCapture(ctx, url, "graft_test", name, cfg.User)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := c.close(); err != nil {
			b.Error(err)
		}
	}()
	if err := c.start(ctx, "", captureStart); err != nil {
		b.Fatal(err)
	}
	insert(initial, initial+changed)
	fields := []string{"id", "document", "raw_bson", "qty"}
	cols := []column{{name: "qty", sqlType: "bigint"}}
	plan := copyPlan{direct: direct, changes: c, table: table, coll: coll, fields: fields, cols: cols}
	b.ReportAllocs()
	for b.Loop() {
		tx, err := conn.Begin(ctx)
		if err != nil {
			b.Fatal(err)
		}
		if err = plan.reconcile(ctx, tx); err == nil {
			err = verify(ctx, tx, table, coll, cols, initial+changed, nil)
		}
		if rollback := tx.Rollback(ctx); rollback != nil {
			b.Fatal(rollback)
		}
		if err != nil {
			b.Fatal(err)
		}
		if err := c.lock.Rollback(ctx); err != nil {
			b.Fatal(err)
		}
		c.lock = nil
	}
}
