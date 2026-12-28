package main

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

const unsafeWALCases = ` WHEN NOT current_setting('fsync')::boolean THEN 'fsync=off'
 WHEN NOT current_setting('full_page_writes')::boolean THEN 'full_page_writes=off'
 WHEN current_setting('synchronous_commit')='off' THEN 'synchronous_commit=off'
 WHEN current_setting('wal_level')='minimal' THEN 'wal_level=minimal'
`

// Check the session that will commit the writes. Other clients can have different settings.
func requireWAL(ctx context.Context, conn *pgx.Conn, relations ...string) error {
	var problem string
	err := conn.QueryRow(ctx, `SELECT CASE
`+unsafeWALCases+` ELSE coalesce((SELECT name || ' is not a permanent logged table'
   FROM unnest($1::text[]) AS names(name)
   JOIN pg_catalog.pg_class c ON c.oid=to_regclass(name)
   WHERE c.relpersistence <> 'p' OR c.relkind NOT IN ('r','p')
      OR (c.relkind='p' AND EXISTS (
        SELECT FROM pg_partition_tree(c.oid) t JOIN pg_catalog.pg_class leaf ON leaf.oid=t.relid
        WHERE leaf.relpersistence <> 'p' OR leaf.relkind NOT IN ('r','p')))
   LIMIT 1),'')
 END`, relations).Scan(&problem)
	if err != nil {
		return fmt.Errorf("check PostgreSQL WAL: %w", err)
	}
	if problem != "" {
		return fmt.Errorf("unsafe PostgreSQL WAL configuration: %s", problem)
	}
	return nil
}
