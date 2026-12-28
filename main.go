package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"golang.org/x/sync/errgroup"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 && os.Args[1] == "--oplog-sql" {
		if len(os.Args) != 2 {
			log.Fatal("usage: graft --oplog-sql < events.json > replay.sql")
		}
		if err := oplogSQL(ctx, os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--export-sql" {
		if len(os.Args) < 5 {
			log.Fatal("usage: graft --export-sql DATABASE COLLECTION NEW_TABLE [FIELD:TYPE ...]")
		}
		if err := exportSQL(ctx, os.Stdout, os.Args[2], os.Args[3], os.Args[4], os.Args[5:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--stage-s3" {
		if len(os.Args) != 5 {
			log.Fatal("usage: graft --stage-s3 DATABASE COLLECTION s3://bucket/prefix")
		}
		snap, err := openSnapshot(ctx, os.Args[4])
		if err != nil {
			log.Fatal(err)
		}
		if err := snap.stage(ctx, os.Args[2], os.Args[3]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--restore-s3" {
		if len(os.Args) < 4 || os.Getenv("DATABASE_URL") == "" {
			log.Fatal("set DATABASE_URL and run graft --restore-s3 s3://bucket/prefix NEW_TABLE [FIELD:TYPE ...]")
		}
		snap, err := openSnapshot(ctx, os.Args[2])
		if err != nil {
			log.Fatal(err)
		}
		if err := snap.restore(ctx, os.Args[3], os.Args[4:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) < 4 || os.Getenv("FERRETDB_URI") == "" || os.Getenv("DATABASE_URL") == "" {
		log.Fatal("set FERRETDB_URI and DATABASE_URL, then run graft DATABASE COLLECTION NEW_TABLE [FIELD:TYPE ...]")
	}
	start := time.Now()
	n, size, err := migrate(ctx, os.Args[1], os.Args[2], os.Args[3], os.Args[4:]...)
	if err != nil {
		log.Fatal(err)
	}
	elapsed := time.Since(start)
	if os.Getenv("GRAFT_ROLE") == "coordinator" {
		fmt.Printf("verified %d destination rows in %s\n", n, elapsed)
		return
	}
	fmt.Printf("%d rows, %d BSON bytes in %s (%.2f MiB/s)\n", n, size, elapsed, float64(size)/(1<<20)/elapsed.Seconds())
}

func migrate(ctx context.Context, db, collection, name string, specs ...string) (int64, int64, error) {
	if db == "" || collection == "" || !validIdentifier(name) {
		return 0, 0, fmt.Errorf("invalid database, collection or table name")
	}
	cols, err := parseColumns(specs)
	if err != nil {
		return 0, 0, err
	}
	partitions, err := partitionCount()
	if err != nil {
		return 0, 0, err
	}
	var batch int64
	if value, ok := os.LookupEnv("GRAFT_BATCH_ROWS"); ok {
		batch, err = strconv.ParseInt(value, 10, 64)
		if err != nil || batch <= 0 {
			return 0, 0, fmt.Errorf("GRAFT_BATCH_ROWS must be a positive integer")
		}
	}
	workers := 1
	if value, ok := os.LookupEnv("GRAFT_WORKERS"); ok {
		workers, err = strconv.Atoi(value)
		if err != nil || workers < 1 || workers > 32 {
			return 0, 0, fmt.Errorf("GRAFT_WORKERS must be between 1 and 32")
		}
		if workers > 1 && batch == 0 {
			return 0, 0, fmt.Errorf("parallel copy requires GRAFT_BATCH_ROWS")
		}
	}
	runID := os.Getenv("GRAFT_RUN_ID")
	if runID != "" && (batch == 0 || !validIdentifier(runID)) {
		return 0, 0, fmt.Errorf("GRAFT_RUN_ID requires batching and a nonblank ID of at most 63 bytes")
	}
	role := os.Getenv("GRAFT_ROLE")
	if role != "" && ((role != "coordinator" && role != "worker") || workers < 2) {
		return 0, 0, fmt.Errorf("GRAFT_ROLE requires coordinator or worker and at least two ranges via GRAFT_WORKERS")
	}
	liveURL := os.Getenv("GRAFT_SOURCE_PG")
	reader := os.Getenv("GRAFT_READER")
	direct := reader == "postgres"
	if reader != "" && reader != "wire" && !direct {
		return 0, 0, fmt.Errorf("GRAFT_READER must be wire or postgres")
	}
	if direct && liveURL == "" {
		return 0, 0, fmt.Errorf("postgres reader requires GRAFT_SOURCE_PG")
	}
	clientOptions := options.Client().ApplyURI(os.Getenv("FERRETDB_URI"))
	if liveURL != "" && (clientOptions.Auth == nil || clientOptions.Auth.Username == "") {
		return 0, 0, fmt.Errorf("live capture requires the FerretDB backend role in FERRETDB_URI")
	}
	wire, err := configureWire(clientOptions)
	if err != nil {
		return 0, 0, err
	}
	ctx = wire.context(ctx)
	defer wire.report()
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return 0, 0, err
	}
	defer closeResource(conn.Close)
	var metadata []string
	if batch > 0 {
		metadata = []string{"public.graft_checkpoints", "public.graft_completions", "public.graft_ranges"}
	}
	if err := requireWAL(ctx, conn, metadata...); err != nil {
		return 0, 0, err
	}
	if role != "worker" {
		if err := reserveTarget(ctx, conn, name, batch > 0); err != nil {
			return 0, 0, err
		}
	}
	table := pgx.Identifier{"public", name}
	var checkReceipt bool
	if runID != "" {
		if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", table.Sanitize()).Scan(&checkReceipt); err != nil {
			return 0, 0, err
		}
	}
	var coll *mongo.Collection
	if !checkReceipt {
		client, err := mongo.Connect(clientOptions)
		if err != nil {
			return 0, 0, err
		}
		defer closeResource(client.Disconnect)
		source := client.Database(db)
		names, err := source.ListCollectionNames(ctx, bson.D{{Key: "name", Value: collection}})
		if err != nil {
			return 0, 0, err
		}
		if len(names) != 1 || names[0] != collection {
			return 0, 0, fmt.Errorf("collection %q not found", collection)
		}
		coll = source.Collection(collection)
	}
	var expected int64
	var changes *capture
	if liveURL != "" && (!checkReceipt || role != "worker") {
		changes, err = openCapture(ctx, liveURL, db, collection, clientOptions.Auth.Username)
		if err != nil {
			return 0, 0, err
		}
		defer func() {
			if changes == nil {
				return
			}
			if err := changes.close(); err != nil {
				log.Printf("capture cleanup failed for %s: %v", changes.journal, err)
			}
		}()
		if !checkReceipt && role != "worker" {
			expected, err = changes.count(ctx)
		}
	} else if batch > 0 && !checkReceipt && role != "worker" {
		expected, err = coll.CountDocuments(ctx, bson.D{})
	}
	if err != nil {
		return 0, 0, err
	}
	fields, schema := copySchema(cols, partitions)
	plan := copyPlan{direct: direct, changes: changes, coll: coll, fields: fields, cols: cols, batch: batch}
	var single idRange
	var ranges []idRange
	var copied int64
	var idKind bson.Type
	var durableID string
	if batch > 0 {
		parts := append([]string{os.Getenv("FERRETDB_URI"), db, collection}, specs...)
		if liveURL != "" {
			parts = append(parts, "live", liveURL, os.Getenv("DATABASE_URL"), name)
		}
		if workers > 1 {
			parts = append(parts, "workers", strconv.Itoa(workers))
		}
		if direct {
			parts = append(parts, "postgres")
		}
		if role != "" {
			parts = append(parts, "distributed")
		}
		parts = schema.signatureParts(parts)
		signature := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
		if role == "worker" {
			if checkReceipt {
				published, err := workerPublished(ctx, conn, name, signature[:], runID)
				if err != nil {
					return 0, 0, err
				}
				if !published {
					return 0, 0, fmt.Errorf("worker target %q disappeared", name)
				}
				return 0, 0, nil
			}
			return plan.work(ctx, conn, name, signature[:], runID)
		}
		if liveURL != "" {
			durableID = fmt.Sprintf("%x", signature[:16])
		}
		var stage pgx.Identifier
		var n int64
		var key bson.RawValue
		if !checkReceipt {
			stage, n, key, err = checkpoint(ctx, conn, name, schema, signature[:], expected, liveURL != "")
			if err != nil {
				return 0, 0, err
			}
		}
		if stage == nil {
			err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
				if runID == "" {
					return schema.verify(ctx, tx, table, coll, cols, expected, signature[:])
				}
				if err := lockLoggedTable(ctx, tx, table); err != nil {
					return err
				}
				err := tx.QueryRow(ctx, `SELECT expected FROM public.graft_completions
 WHERE target=$1 AND relation=to_regclass($2) AND signature=$3 AND run_id=$4`, name, table.Sanitize(), signature[:], runID).Scan(&expected)
				if err == pgx.ErrNoRows {
					return fmt.Errorf("target %q exists without a matching run receipt", name)
				}
				if err != nil {
					return err
				}
				return schema.verifyCount(ctx, tx, table, expected)
			})
			if err == nil && durableID != "" {
				e := changes.start(ctx, durableID, captureCleanup)
				if e != nil {
					return 0, 0, e
				}
				err = changes.close()
				changes = nil
			}
			if err == nil {
				log.Printf("confirmed previously published table %q (%d rows)", name, expected)
				if role == "coordinator" {
					return expected, 0, nil
				}
			}
			return 0, 0, err
		}
		table, copied, idKind = stage, n, key.Type
		if err := requireWAL(ctx, conn, table.Sanitize()); err != nil {
			return 0, 0, err
		}

		if workers > 1 {
			ranges, err = loadRanges(ctx, conn, name)
			if err != nil {
				return 0, 0, err
			}
			copied = 0
			for i, r := range ranges {
				if r.number != i || r.copied < 0 {
					return 0, 0, fmt.Errorf("invalid checkpoint for range %d", i)
				}
				copied += r.copied
			}
			// Older importers also updated the parent count. It can lag after an upgrade.
			if len(ranges) > workers || copied < n {
				return 0, 0, fmt.Errorf("inconsistent range checkpoints for %q", name)
			}
		} else if copied > 0 {
			single = idRange{copied: copied, last: append([]byte{byte(key.Type)}, key.Value...)}
		}
	}
	if changes != nil {
		mode := captureStart
		if copied > 0 || len(ranges) > 0 {
			mode = captureResume
		}
		if err := changes.start(ctx, durableID, mode); err != nil {
			return 0, 0, err
		}
	}
	plan.table = table
	var count, size int64
	var scan batchScan
	if workers > 1 && len(ranges) == 0 {
		ranges, err = plan.rangePlan(ctx, conn, name, workers, expected)
		if err != nil {
			return 0, 0, err
		}
	}
	if role == "coordinator" {
		copied, err = waitRanges(ctx, conn, name, len(ranges))
		if err != nil {
			return 0, 0, err
		}
	} else if workers > 1 {
		count, size, err = plan.parallel(ctx, conn, name, ranges)
		if err != nil {
			return 0, 0, err
		}
	} else {
		cursor, err := plan.open(ctx, single)
		if err != nil {
			return 0, 0, err
		}
		defer closeResource(cursor.close)
		scan = batchScan{cursor: cursor, encoder: newRowEncoder(), kind: idKind}
	}
	done := false
	for !done {
		err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
			if batch == 0 {
				if err := schema.create(ctx, tx, table); err != nil {
					return err
				}
			}
			var key []byte
			done = true
			if batch == 0 && changes == nil {
				n, total, err := copyAndCount(ctx, func(work context.Context) (int64, error) {
					n, _, err := scan.copy(work, tx, plan)
					return n, err
				}, func(work context.Context) (int64, error) {
					return coll.CountDocuments(work, bson.D{})
				})
				if err != nil {
					return err
				}
				count, expected, size = n, total, scan.size
			} else if workers == 1 {
				n, last, err := scan.copy(ctx, tx, plan)
				if err != nil {
					return err
				}
				count += n
				size, key, done = scan.size, last, scan.done
			}
			if changes != nil && done {
				if err := plan.reconcile(ctx, tx); err != nil {
					return err
				}
				expected, err = changes.count(ctx)
				if err != nil {
					return err
				}
			} else if changes == nil && (copied+count > expected || (done && copied+count != expected)) {
				return fmt.Errorf("copied %d rows, expected %d", copied+count, expected)
			}
			if done {
				if err := schema.verify(ctx, tx, table, coll, cols, expected, nil); err != nil {
					return fmt.Errorf("verification failed: %w", err)
				}
				if changes != nil {
					if batch == 0 {
						count = expected
					}
					// Fail if the source session lost the cutover lock during verification.
					if _, err := changes.lock.Exec(ctx, "SELECT 1"); err != nil {
						return err
					}
				}
				if batch > 0 {
					return publish(ctx, tx, table, name, expected)
				}
				return nil
			}
			tag, err := tx.Exec(ctx, "UPDATE public.graft_checkpoints SET copied=$2,last_id=$3 WHERE target=$1", name, copied+count, key)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return fmt.Errorf("checkpoint missing")
			}
			return nil
		})
		if err != nil {
			return 0, 0, err
		}
	}
	if changes != nil {
		changes.keep = false
		err := changes.close()
		changes = nil
		if err != nil {
			return count, size, fmt.Errorf("destination published but capture cleanup failed: %w", err)
		}
	}
	if role == "coordinator" {
		return expected, 0, nil
	}
	return count, size, nil
}

type rowEncoder struct {
	buf bytes.Buffer
	enc *bson.Encoder
}

func copySchema(cols []column, partitions int) ([]string, targetSchema) {
	fields := []string{"id", "document", "raw_bson"}
	definitions := []string{"id bytea PRIMARY KEY", "document json NOT NULL", "raw_bson bytea NOT NULL"}
	for _, col := range cols {
		fields = append(fields, col.name)
		definitions = append(definitions, pgx.Identifier{col.name}.Sanitize()+" "+col.sqlType)
	}
	schema := targetSchema{columns: " (" + strings.Join(definitions, ", ") + ")", partitions: partitions}
	return fields, schema
}

func newRowEncoder() *rowEncoder {
	e := new(rowEncoder)
	e.enc = bson.NewEncoder(bson.NewExtJSONValueWriter(&e.buf, true, false))
	return e
}

// The returned JSON aliases the encoder buffer until the next call.
func (e *rowEncoder) documentRow(raw bson.Raw, cols ...column) ([]any, error) {
	id, err := raw.LookupErr("_id")
	if err != nil {
		return nil, fmt.Errorf("missing _id: %w", err)
	}
	e.buf.Reset()
	if err := e.enc.Encode(raw); err != nil {
		return nil, err
	}
	json := bytes.TrimSuffix(e.buf.Bytes(), []byte("\n"))
	row := make([]any, 3, 3+len(cols))
	row[0], row[1], row[2] = append([]byte{byte(id.Type)}, id.Value...), json, []byte(raw)
	for _, col := range cols {
		value, err := col.convert(raw.Lookup(col.name))
		if err != nil {
			return nil, err
		}
		row = append(row, value)
	}
	return row, nil
}

type column struct {
	name, sqlType string
}

func validIdentifier(name string) bool {
	return strings.TrimSpace(name) != "" && len(name) <= 63 && utf8.ValidString(name) && !strings.ContainsRune(name, 0)
}

func parseColumns(specs []string) ([]column, error) {
	seen := map[string]bool{"id": true, "document": true, "raw_bson": true}
	cols := make([]column, 0, len(specs))
	for _, spec := range specs {
		name, kind, _ := strings.Cut(spec, ":")
		if !validIdentifier(name) || seen[name] {
			return nil, fmt.Errorf("invalid or duplicate column %q", name)
		}
		switch kind {
		case "text", "bigint", "boolean":
		case "double":
			kind = "double precision"
		default:
			return nil, fmt.Errorf("unsupported type for %q: use text, bigint, boolean or double", name)
		}
		seen[name] = true
		cols = append(cols, column{name, kind})
	}
	return cols, nil
}

func (c column) convert(v bson.RawValue) (any, error) {
	if v.Type == 0 || v.Type == bson.TypeNull {
		return nil, nil
	}
	switch c.sqlType {
	case "text":
		if s, ok := v.StringValueOK(); ok {
			return s, nil
		}
	case "boolean":
		if b, ok := v.BooleanOK(); ok {
			return b, nil
		}
	case "bigint":
		if n, ok := v.Int32OK(); ok {
			return int64(n), nil
		}
		if n, ok := v.Int64OK(); ok {
			return n, nil
		}
	case "double precision":
		if f, ok := v.DoubleOK(); ok {
			return f, nil
		}
	}
	return nil, fmt.Errorf("field %q: cannot map BSON %s to %s", c.name, v.Type, c.sqlType)
}

func reserveTarget(ctx context.Context, conn *pgx.Conn, name string, batched bool) error {
	switch name {
	case "graft_checkpoints", "graft_completions", "graft_ranges":
		return fmt.Errorf("reserved target %q", name)
	}
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended($1,0))", name).Scan(&locked); err != nil {
		return err
	}
	if !locked {
		return fmt.Errorf("target %q is busy", name)
	}
	if batched {
		return nil
	}
	var present bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.graft_checkpoints') IS NOT NULL").Scan(&present); err != nil {
		return err
	}
	if present {
		var pending bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS(SELECT FROM public.graft_checkpoints WHERE target=$1)", name).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return fmt.Errorf("target %q has a pending checkpoint, resume with GRAFT_BATCH_ROWS", name)
		}
	}
	return nil
}

func checkpoint(ctx context.Context, conn *pgx.Conn, name string, schema targetSchema, signature []byte, expected int64, live bool) (pgx.Identifier, int64, bson.RawValue, error) {
	var stage string
	var copied int64
	var last bson.RawValue
	var exists bool
	err := pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", pgx.Identifier{"public", name}.Sanitize()).Scan(&exists)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.graft_completions (
 target text PRIMARY KEY, relation oid NOT NULL, signature bytea NOT NULL, expected bigint NOT NULL, run_id text)`)
		if err != nil {
			return err
		}
		var hasRunID bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_attribute WHERE attrelid='public.graft_completions'::regclass AND attname='run_id' AND NOT attisdropped)`).Scan(&hasRunID)
		if err == nil && !hasRunID {
			_, err = tx.Exec(ctx, `ALTER TABLE public.graft_completions ADD COLUMN IF NOT EXISTS run_id text`)
		}
		if err != nil || exists {
			return err
		}
		_, err = tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.graft_checkpoints (
 target text PRIMARY KEY, stage text UNIQUE NOT NULL, signature bytea NOT NULL,
 expected bigint NOT NULL, copied bigint NOT NULL DEFAULT 0, last_id bytea)`)
		if err != nil {
			return err
		}
		var key []byte
		var matches bool
		err = tx.QueryRow(ctx, `SELECT stage,copied,last_id,signature=$2 AND (expected=$3 OR $4)
 FROM public.graft_checkpoints WHERE target=$1`, name, signature, expected, live).Scan(&stage, &copied, &key, &matches)
		if err == pgx.ErrNoRows {
			stage = "graft_stage_" + bson.NewObjectID().Hex()
			if err = schema.create(ctx, tx, pgx.Identifier{"public", stage}); err != nil {
				return err
			}
			_, err = tx.Exec(ctx, "INSERT INTO public.graft_checkpoints(target,stage,signature,expected) VALUES($1,$2,$3,$4)", name, stage, signature, expected)
			return err
		}
		if err != nil {
			return err
		}
		if !matches || !strings.HasPrefix(stage, "graft_stage_") || !validIdentifier(stage) {
			return fmt.Errorf("checkpoint mismatch for %q: check source, count and mappings", name)
		}
		if copied > 0 {
			if len(key) == 0 {
				return fmt.Errorf("missing checkpoint key")
			}
			last = bson.RawValue{Type: bson.Type(key[0]), Value: key[1:]}
			return last.Validate()
		}
		return nil
	})
	if exists {
		return nil, 0, last, err
	}
	return pgx.Identifier{"public", stage}, copied, last, err
}

func (schema targetSchema) verifyCount(ctx context.Context, tx pgx.Tx, table pgx.Identifier, expected int64) error {
	if schema.partitions > 1 {
		var leaves int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM pg_partition_tree($1::regclass) WHERE level=1 AND isleaf", table.Sanitize()).Scan(&leaves); err != nil {
			return err
		}
		if leaves != schema.partitions {
			return fmt.Errorf("found %d partitions, expected %d", leaves, schema.partitions)
		}
	}
	var actual int64
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table.Sanitize()).Scan(&actual); err != nil {
		return err
	}
	if actual != expected {
		return fmt.Errorf("staged %d rows, expected %d", actual, expected)
	}
	return nil
}

func lockLoggedTable(ctx context.Context, tx pgx.Tx, table pgx.Identifier) error {
	if _, err := tx.Exec(ctx, "LOCK TABLE "+table.Sanitize()+" IN SHARE MODE"); err != nil {
		return err
	}
	return requireWAL(ctx, tx.Conn(), table.Sanitize())
}

func (schema targetSchema) lockAndCheck(ctx context.Context, tx pgx.Tx, table pgx.Identifier, expected int64, signature []byte) error {
	if err := lockLoggedTable(ctx, tx, table); err != nil {
		return err
	}
	if signature != nil {
		var matches bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM public.graft_completions
 WHERE target=$1 AND relation=to_regclass($2) AND signature=$3 AND expected=$4)`, table[1], table.Sanitize(), signature, expected).Scan(&matches)
		if err != nil {
			return err
		}
		if !matches {
			return fmt.Errorf("target %q exists without a matching completion record", table[1])
		}
	}
	return schema.verifyCount(ctx, tx, table, expected)
}

func (schema targetSchema) verify(ctx context.Context, tx pgx.Tx, table pgx.Identifier, coll *mongo.Collection, cols []column, expected int64, signature []byte) error {
	if err := schema.lockAndCheck(ctx, tx, table, expected, signature); err != nil {
		return err
	}
	cursor, err := coll.Find(ctx, bson.D{})
	if err != nil {
		return err
	}
	defer closeResource(cursor.Close)
	return verifyStream(ctx, tx, table, cols, expected, func(ctx context.Context) (bson.Raw, error) {
		if !cursor.Next(ctx) {
			return nil, cursor.Err()
		}
		return cursor.Current, nil
	})
}

func verifyStream(ctx context.Context, tx pgx.Tx, table pgx.Identifier, cols []column, expected int64, next func(context.Context) (bson.Raw, error)) error {
	query := "SELECT id,sha256(convert_to(document::text,'UTF8')) AS document,sha256(raw_bson) AS raw_bson"
	for _, col := range cols {
		query += "," + pgx.Identifier{col.name}.Sanitize()
	}
	var partitioned bool
	if err := tx.QueryRow(ctx, "SELECT relkind='p' FROM pg_catalog.pg_class WHERE oid=to_regclass($1)", table.Sanitize()).Scan(&partitioned); err != nil {
		return err
	}
	query += " FROM " + table.Sanitize()
	if partitioned {
		// Compiling a plan per partition can dominate these short lookups.
		if _, err := tx.Exec(ctx, "SET LOCAL jit=off"); err != nil {
			return err
		}
		// Keep the lookup correlated so PostgreSQL can prune partitions per ID.
		query = "SELECT matched.* FROM unnest($1::bytea[]) AS keys(lookup_id) CROSS JOIN LATERAL (" + query + " AS destination WHERE id=keys.lookup_id OFFSET 0) AS matched"
	} else {
		query += " WHERE id=ANY($1::bytea[])"
	}
	// Overlap source reads and hashing with one transaction-bound SQL consumer.
	type checks struct {
		keys    [][]byte
		pending map[string][]any
	}
	batches := make(chan checks)
	group, ctx := errgroup.WithContext(ctx)
	group.Go(func() error {
		defer close(batches)
		encoder := newRowEncoder()
		for {
			keys := make([][]byte, 0, 1024)
			pending := make(map[string][]any, cap(keys))
			size := 0
			for len(keys) < cap(keys) && size < 4<<20 {
				raw, err := next(ctx)
				if err != nil {
					return err
				}
				if raw == nil {
					break
				}
				row, err := encoder.documentRow(raw, cols...)
				if err != nil {
					return err
				}
				key := row[0].([]byte)
				jsonHash := sha256.Sum256(row[1].([]byte))
				rawHash := sha256.Sum256(raw)
				row[1], row[2] = jsonHash[:], rawHash[:]
				keys = append(keys, key)
				pending[string(key)] = row
				size += len(raw)
			}
			if len(keys) == 0 {
				return nil
			}
			select {
			case batches <- checks{keys, pending}:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	})
	var checked int64
	group.Go(func() error {
		for batch := range batches {
			rows, err := tx.Query(ctx, query, batch.keys)
			if err != nil {
				return err
			}
			if err := verifyRows(rows, batch.pending, cols); err != nil {
				return err
			}
			checked += int64(len(batch.keys))
		}
		return ctx.Err()
	})
	if err := group.Wait(); err != nil {
		return err
	}
	if checked != expected {
		return fmt.Errorf("verified %d rows, expected %d", checked, expected)
	}
	return nil
}

func verifyRows(rows pgx.Rows, pending map[string][]any, cols []column) error {
	defer rows.Close()
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return err
		}
		key := string(values[0].([]byte))
		want, ok := pending[key]
		if !ok {
			return fmt.Errorf("unexpected destination ID")
		}
		for i := 1; i <= 2; i++ {
			if !bytes.Equal(want[i].([]byte), values[i].([]byte)) {
				return fmt.Errorf("%s checksum mismatch for ID %x", rows.FieldDescriptions()[i].Name, key)
			}
		}
		for i, col := range cols {
			a, b := want[i+3], values[i+3]
			if a == b {
				continue
			}
			if x, ok := a.(float64); ok && math.IsNaN(x) {
				if y, ok := b.(float64); ok && math.IsNaN(y) {
					continue
				}
			}
			return fmt.Errorf("column %q mismatch for ID %x", col.name, key)
		}
		delete(pending, key)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(pending) > 0 {
		return fmt.Errorf("%d missing destination rows", len(pending))
	}
	return nil
}

func publish(ctx context.Context, tx pgx.Tx, table pgx.Identifier, name string, expected int64) error {
	if _, err := tx.Exec(ctx, "ALTER TABLE "+table.Sanitize()+" RENAME TO "+pgx.Identifier{name}.Sanitize()); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `WITH published AS (
 DELETE FROM public.graft_checkpoints WHERE target=$1 AND stage=$2
 RETURNING target,signature)
 INSERT INTO public.graft_completions(target,relation,signature,expected,run_id)
 SELECT target,to_regclass($3),signature,$4,$5 FROM published
 ON CONFLICT (target) DO UPDATE SET relation=excluded.relation,signature=excluded.signature,expected=excluded.expected,run_id=excluded.run_id`, name, table[1], pgx.Identifier{"public", name}.Sanitize(), expected, os.Getenv("GRAFT_RUN_ID"))
	if err == nil && tag.RowsAffected() != 1 {
		return fmt.Errorf("missing publication checkpoint for %q", name)
	}
	return err
}

type batchScan struct {
	cursor  sourceCursor
	encoder *rowEncoder
	kind    bson.Type
	done    bool
	size    int64
}

// A paused, single-transaction copy needs the exact count only before verification.
func copyAndCount(ctx context.Context, copyRows, countRows func(context.Context) (int64, error)) (int64, int64, error) {
	group, work := errgroup.WithContext(ctx)
	var copied, expected int64
	group.Go(func() error {
		var err error
		expected, err = countRows(work)
		return err
	})
	group.Go(func() error {
		var err error
		copied, err = copyRows(work)
		return err
	})
	err := group.Wait()
	return copied, expected, err
}

func (s *batchScan) copy(ctx context.Context, tx pgx.Tx, p copyPlan) (int64, []byte, error) {
	var rowsRead int64
	var key []byte
	rows := pgx.CopyFromFunc(func() ([]any, error) {
		if p.batch > 0 && rowsRead == p.batch {
			return nil, nil
		}
		raw, err := s.cursor.next(ctx)
		if err != nil {
			return nil, err
		}
		if raw == nil {
			s.done = true
			return nil, nil
		}
		row, err := s.encoder.documentRow(raw, p.cols...)
		if err != nil {
			return nil, err
		}
		if p.batch > 0 {
			key = row[0].([]byte)
			idType := bson.Type(key[0])
			switch idType {
			case bson.TypeObjectID, bson.TypeInt32, bson.TypeInt64, bson.TypeString:
			default:
				return nil, fmt.Errorf("unsupported resumable _id type %s", idType)
			}
			if s.kind != 0 && idType != s.kind {
				return nil, fmt.Errorf("resumable copy requires a single _id type")
			}
			s.kind = idType
		}
		rowsRead++
		s.size += int64(len(raw))
		return row, nil
	})
	n, err := tx.CopyFrom(ctx, p.table, p.fields, rows)
	return n, key, err
}

// Cleanup failures cannot change a committed migration's outcome.
func closeResource(closeFn func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reportCleanup(closeFn(ctx))
}

func reportCleanup(err error) {
	if err != nil {
		log.Printf("resource cleanup failed: %v", err)
	}
}
