package main

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func partitionCount() (int, error) {
	value, ok := os.LookupEnv("GRAFT_PARTITIONS")
	if !ok {
		return 1, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > 1024 {
		return 0, fmt.Errorf("GRAFT_PARTITIONS must be between 1 and 1024")
	}
	return n, nil
}

type targetSchema struct {
	columns    string
	partitions int
}

func (s targetSchema) signatureParts(parts []string) []string {
	// Preserve checkpoints written before partitioning was supported.
	if s.partitions == 1 {
		return parts
	}
	return append(parts, "partitions", strconv.Itoa(s.partitions))
}

func (s targetSchema) create(ctx context.Context, tx pgx.Tx, table pgx.Identifier) error {
	parent := table.Sanitize()
	ddl := "CREATE TABLE " + parent + s.columns
	if s.partitions == 1 {
		_, err := tx.Exec(ctx, ddl)
		return err
	}
	if _, err := tx.Exec(ctx, ddl+" PARTITION BY HASH (id)"); err != nil {
		return err
	}
	// Names stay independent of the parent rename and its 63-byte identifier limit.
	prefix := "graft_part_" + bson.NewObjectID().Hex() + "_"
	var children pgx.Batch
	for i := range s.partitions {
		child := pgx.Identifier{"public", prefix + strconv.Itoa(i)}.Sanitize()
		children.Queue(fmt.Sprintf("CREATE TABLE %s PARTITION OF %s FOR VALUES WITH (MODULUS %d, REMAINDER %d)", child, parent, s.partitions, i))
	}
	return tx.SendBatch(ctx, &children).Close()
}
