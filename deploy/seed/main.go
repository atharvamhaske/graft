// Seed the disposable Tilt collections. Existing orders are left untouched.
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	bulk := flag.Int64("bulk-orders", 0, "seed this many orders in shop.partorders instead of the Tilt samples")
	flag.Parse()
	timeout := time.Minute
	if flag.NArg() != 0 || *bulk < 0 || (flag.NFlag() > 0 && *bulk == 0) {
		log.Fatal("use -bulk-orders with a positive row count")
	}
	if *bulk > 0 {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(os.Getenv("FERRETDB_URI")))
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := client.Disconnect(context.Background()); err != nil {
			log.Print("cleanup failed: ", err)
		}
	}()
	if *bulk > 0 {
		if err := seedOrders(ctx, client.Database("shop").Collection("partorders"), *bulk); err != nil {
			log.Fatal(err)
		}
		log.Printf("shop.partorders ready with %d rows", *bulk)
		return
	}
	data, err := os.ReadFile("/fixtures/jsonplaceholder.json")
	if err != nil {
		log.Fatal(err)
	}
	docs, err := fixtures(data)
	if err != nil {
		log.Fatal(err)
	}
	orders := client.Database("shop").Collection("orders")
	for i, customer := range []string{"Ada", "Lin", "Nia", "Ari"} {
		id := int64(i + 1)
		_, err := orders.InsertOne(ctx, bson.M{"_id": id, "customer": customer, "qty": id, "paid": i%2 == 0})
		if err != nil && !mongo.IsDuplicateKeyError(err) {
			log.Fatal(err)
		}
	}
	log.Print("sample shop.orders ready")
	db := client.Database("jsonplaceholder")
	for name, rows := range docs {
		col := db.Collection(name)
		for _, row := range rows {
			_, err := col.InsertOne(ctx, row)
			if err != nil && !mongo.IsDuplicateKeyError(err) {
				log.Fatal(err)
			}
			id := row.Lookup("_id").Int32()
			actual, err := col.FindOne(ctx, bson.M{"_id": id}).Raw()
			if err != nil {
				log.Fatal(err)
			}
			if !bytes.Equal(actual, row) {
				log.Fatalf("jsonplaceholder.%s _id=%d differs from pinned fixture", name, id)
			}
		}
		log.Printf("verified %d jsonplaceholder.%s documents", len(rows), name)
	}
}

func fixtures(data []byte) (map[string][]bson.Raw, error) {
	var input map[string][]bson.D
	if err := bson.UnmarshalExtJSON(data, false, &input); err != nil {
		return nil, err
	}
	out := make(map[string][]bson.Raw)
	for _, name := range []string{"users", "todos"} {
		if len(input[name]) == 0 {
			return nil, fmt.Errorf("missing or empty %s", name)
		}
		seen := make(map[int32]bool)
		for i, doc := range input[name] {
			var id int32
			for _, field := range doc {
				switch field.Key {
				case "_id":
					return nil, fmt.Errorf("%s[%d]: unexpected _id", name, i)
				case "id":
					id, _ = field.Value.(int32)
				}
			}
			if id <= 0 || seen[id] {
				return nil, fmt.Errorf("%s[%d]: invalid or duplicate id %d", name, i, id)
			}
			seen[id] = true
			row, err := bson.Marshal(append(bson.D{{Key: "_id", Value: id}}, doc...))
			if err != nil {
				return nil, err
			}
			out[name] = append(out[name], row)
		}
	}
	return out, nil
}

func order(id int64) bson.D {
	return bson.D{{Key: "_id", Value: id}, {Key: "customer", Value: "Ada"}, {Key: "qty", Value: id + 1}, {Key: "paid", Value: id%2 == 0}}
}

func orderBatch(start, total int64) []any {
	rows := make([]any, min(1000, total-start))
	for i := range rows {
		rows[i] = order(start + int64(i))
	}
	return rows
}

func seedOrders(ctx context.Context, col *mongo.Collection, total int64) error {
	cur, err := col.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}).SetBatchSize(1000))
	if err != nil {
		return err
	}
	defer func() {
		if err := cur.Close(ctx); err != nil {
			log.Print("cleanup failed: ", err)
		}
	}()
	var next int64
	for cur.Next(ctx) {
		want, err := bson.Marshal(order(next))
		if err != nil {
			return err
		}
		if next >= total || !bytes.Equal(cur.Current, want) {
			return fmt.Errorf("shop.partorders differs from the fixture at row %d, refusing to append", next)
		}
		next++
	}
	if err := cur.Err(); err != nil {
		return err
	}
	for next < total {
		rows := orderBatch(next, total)
		if _, err := col.InsertMany(ctx, rows); err != nil {
			return fmt.Errorf("insert batch starting at %d: %w", next, err)
		}
		next += int64(len(rows))
	}
	return nil
}
