// Seed the disposable Tilt collection once. Existing orders are left untouched.
package main

import (
	"context"
	"log"
	"os"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := mongo.Connect(options.Client().ApplyURI(os.Getenv("FERRETDB_URI")))
	if err != nil {
		log.Fatal(err)
	}
	defer client.Disconnect(context.Background())
	orders := client.Database("shop").Collection("orders")
	for i, customer := range []string{"Ada", "Lin", "Nia", "Ari"} {
		id := int64(i + 1)
		_, err := orders.InsertOne(ctx, bson.M{"_id": id, "customer": customer, "qty": id, "paid": i%2 == 0})
		if err != nil && !mongo.IsDuplicateKeyError(err) {
			log.Fatal(err)
		}
	}
	log.Print("sample shop.orders ready")
}
