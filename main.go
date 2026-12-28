package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	if len(os.Args) < 4 || os.Getenv("FERRETDB_URI") == "" || os.Getenv("DATABASE_URL") == "" {
		log.Fatal("set FERRETDB_URI and DATABASE_URL, then run graft DATABASE COLLECTION NEW_TABLE [FIELD:TYPE ...]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := time.Now()
	n, size, err := migrate(ctx, os.Args[1], os.Args[2], os.Args[3], os.Args[4:]...)
	if err != nil {
		log.Fatal(err)
	}
	elapsed := time.Since(start)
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
	client, err := mongo.Connect(options.Client().ApplyURI(os.Getenv("FERRETDB_URI")))
	if err != nil {
		return 0, 0, err
	}
	defer client.Disconnect(context.Background())
	source := client.Database(db)
	names, err := source.ListCollectionNames(ctx, bson.D{{Key: "name", Value: collection}})
	if err != nil {
		return 0, 0, err
	}
	if len(names) != 1 || names[0] != collection {
		return 0, 0, fmt.Errorf("collection %q not found", collection)
	}
	coll := source.Collection(collection)
	expected, err := coll.CountDocuments(ctx, bson.D{})
	if err != nil {
		return 0, 0, err
	}
	cursor, err := coll.Find(ctx, bson.D{})
	if err != nil {
		return 0, 0, err
	}
	defer cursor.Close(context.Background())
	conn, err := pgx.Connect(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		return 0, 0, err
	}
	defer conn.Close(context.Background())
	table := pgx.Identifier{"public", name}
	fields := []string{"id", "document", "raw_bson"}
	definitions := []string{"id bytea PRIMARY KEY", "document json NOT NULL", "raw_bson bytea NOT NULL"}
	for _, col := range cols {
		fields = append(fields, col.name)
		definitions = append(definitions, pgx.Identifier{col.name}.Sanitize()+" "+col.sqlType)
	}
	var count, size int64
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE TABLE "+table.Sanitize()+" ("+strings.Join(definitions, ", ")+")")
		if err != nil {
			return err
		}
		rows := pgx.CopyFromFunc(func() ([]any, error) {
			if !cursor.Next(ctx) {
				return nil, cursor.Err()
			}
			raw := cursor.Current
			row, err := documentRow(raw, cols...)
			size += int64(len(raw))
			return row, err
		})
		count, err = tx.CopyFrom(ctx, table, fields, rows)
		if err != nil {
			return err
		}
		if count != expected {
			return fmt.Errorf("copied %d rows, expected %d", count, expected)
		}
		return nil
	})
	return count, size, err
}

func documentRow(raw bson.Raw, cols ...column) ([]any, error) {
	id, err := raw.LookupErr("_id")
	if err != nil {
		return nil, fmt.Errorf("missing _id: %w", err)
	}
	json, err := bson.MarshalExtJSON(raw, true, false)
	if err != nil {
		return nil, err
	}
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
