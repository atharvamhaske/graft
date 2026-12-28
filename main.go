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
	if len(os.Args) != 4 || os.Getenv("FERRETDB_URI") == "" || os.Getenv("DATABASE_URL") == "" {
		log.Fatal("set FERRETDB_URI and DATABASE_URL, then run graft DATABASE COLLECTION NEW_TABLE")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	start := time.Now()
	n, size, err := migrate(ctx, os.Args[1], os.Args[2], os.Args[3])
	if err != nil {
		log.Fatal(err)
	}
	elapsed := time.Since(start)
	fmt.Printf("%d rows, %d BSON bytes in %s (%.2f MiB/s)\n", n, size, elapsed, float64(size)/(1<<20)/elapsed.Seconds())
}

func migrate(ctx context.Context, db, collection, name string) (int64, int64, error) {
	if db == "" || collection == "" || strings.TrimSpace(name) == "" || len(name) > 63 || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return 0, 0, fmt.Errorf("invalid database, collection or table name")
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
	var count, size int64
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE TABLE "+table.Sanitize()+" (id bytea PRIMARY KEY, document json NOT NULL, raw_bson bytea NOT NULL)")
		if err != nil {
			return err
		}
		rows := pgx.CopyFromFunc(func() ([]any, error) {
			if !cursor.Next(ctx) {
				return nil, cursor.Err()
			}
			raw := cursor.Current
			row, err := documentRow(raw)
			size += int64(len(raw))
			return row, err
		})
		count, err = tx.CopyFrom(ctx, table, []string{"id", "document", "raw_bson"}, rows)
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

func documentRow(raw bson.Raw) ([]any, error) {
	id, err := raw.LookupErr("_id")
	if err != nil {
		return nil, fmt.Errorf("missing _id: %w", err)
	}
	json, err := bson.MarshalExtJSON(raw, true, false)
	if err != nil {
		return nil, err
	}
	return []any{append([]byte{byte(id.Type)}, id.Value...), json, []byte(raw)}, nil
}
