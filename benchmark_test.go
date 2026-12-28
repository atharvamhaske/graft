package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var (
	benchGeoNames = flag.String("graft.geonames", "", "path to an extracted GeoNames TSV dump")
	benchRows     = flag.Int64("graft.rows", 10000, "documents per migration")
	benchPayload  = flag.Int("graft.payload", 1024, "base binary payload in bytes")
	benchShape    = flag.String("graft.shape", "fixed", "payload distribution: fixed or mixed")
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
	ctx := b.Context()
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
	benchmarkCopy(b, conn, coll.Name(), *benchRows, "customer:bigint", "paid:boolean")
}

func geoName(line string) (bson.D, error) {
	keys := [...]string{"_id", "name", "ascii_name", "alternate_names", "latitude", "longitude", "feature_class", "feature_code", "country", "cc2", "admin1", "admin2", "admin3", "admin4", "population", "elevation", "dem", "timezone", "modified"}
	fields := strings.Split(line, "\t")
	if len(fields) != len(keys) {
		return nil, fmt.Errorf("got %d fields, want %d", len(fields), len(keys))
	}
	doc := make(bson.D, len(keys))
	for i, key := range keys {
		doc[i] = bson.E{Key: key, Value: fields[i]}
		if key == "_id" || key == "population" {
			n, err := strconv.ParseInt(fields[i], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", key, err)
			}
			doc[i].Value = n
		}
	}
	return doc, nil
}

func BenchmarkGeoNames(b *testing.B) {
	if *benchGeoNames == "" {
		b.Skip("set -graft.geonames to an extracted GeoNames file")
	}
	coll, conn := integrationSource(b)
	rows := seedGeoNames(b.Context(), b, coll)
	benchmarkCopy(b, conn, coll.Name(), rows, "name:text", "country:text", "population:bigint")
}

func seedGeoNames(ctx context.Context, b testing.TB, coll *mongo.Collection) int64 {
	b.Helper()
	file, err := os.Open(*benchGeoNames)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			b.Error(err)
		}
	}()
	scan := bufio.NewScanner(file)
	scan.Buffer(nil, 1<<20)
	var rows int64
	docs := make([]any, 0, 1000)
	batchBytes := 0
	flush := func() {
		if _, err := coll.InsertMany(ctx, docs); err != nil {
			b.Fatal(err)
		}
		clear(docs)
		docs = docs[:0]
		batchBytes = 0
	}
	for scan.Scan() {
		doc, err := geoName(scan.Text())
		if err != nil {
			b.Fatalf("line %d: %v", rows+1, err)
		}
		if len(docs) == cap(docs) || batchBytes+len(scan.Bytes()) > 4<<20 {
			flush()
		}
		docs = append(docs, doc)
		batchBytes += len(scan.Bytes())
		rows++
	}
	if err := scan.Err(); err != nil {
		b.Fatal(err)
	}
	if rows == 0 {
		b.Fatal("empty GeoNames file")
	}
	if len(docs) > 0 {
		flush()
	}
	return rows
}

func benchmarkCopy(b *testing.B, conn *pgx.Conn, name string, rows int64, mappings ...string) {
	ctx := b.Context()
	table := pgx.Identifier{"public", name}.Sanitize()
	b.ReportAllocs()
	var size int64
	for b.Loop() {
		n, bytesRead, err := migrate(ctx, "graft_test", name, name, mappings...)
		b.StopTimer()
		if err != nil {
			b.Fatal(err)
		}
		if n != rows {
			b.Fatalf("copied %d of %d rows", n, rows)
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
	b.ReportMetric(float64(rows)*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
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
	defer cleanupSQL(b, conn, "DROP TABLE "+table.Sanitize())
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
			err = targetSchema{partitions: 1}.verify(ctx, tx, table, coll, cols, initial+changed, nil)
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

func TestGeoName(t *testing.T) {
	line := "3038999\tSoldeu\tSoldeu\tSol'deu,Сольдеу\t42.57688\t1.66769\tP\tPPL\tAD\t\t02\t\t\t\t602\t\t1832\tEurope/Andorra\t2017-11-06"
	doc, err := geoName(line)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc) != 19 || doc[0].Value != int64(3038999) || doc[3].Value != "Sol'deu,Сольдеу" || doc[14].Value != int64(602) || doc[15].Value != "" {
		t.Fatalf("unexpected row %v", doc)
	}
	for _, bad := range []string{"", line + "\textra", "x" + line, strings.Replace(line, "602", "NaN", 1)} {
		if _, err := geoName(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
