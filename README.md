<img src="assets/icon.svg" width="64" height="64" alt="">

# Graft

Copy one write-paused FerretDB collection into a new PostgreSQL table.

Set `FERRETDB_URI` and `DATABASE_URL` in the environment. Pause writes before starting and keep them paused through verification. Graft cannot enforce this. Matching counts can miss concurrent updates.

```sh
go run . shop orders orders_import
```

The source needs list, count and read access. The destination needs permission to create tables in `public`. Graft streams rows through PostgreSQL COPY. Table creation, data and the count check share a transaction. A failure before commit rolls back the table. If the connection drops during commit, check the destination before retrying. Existing tables are never replaced.

Each row stores a BSON type byte followed by the encoded ID in `id`, canonical Extended JSON in `document`, and the original wire document in `raw_bson`. Large IDs can exceed PostgreSQL index limits.

```sql
SELECT document ->> 'customer' FROM public.orders_import LIMIT 10;
```

## Checks

```sh
go test ./...
go test -bench=DocumentRow -benchmem
```

Set `GRAFT_TEST_FERRETDB_URI` and `GRAFT_TEST_DATABASE_URL` to disposable databases to include the rollback test. It creates a temporary collection in `graft_test` and deliberately exceeds the PostgreSQL index key limit. The benchmark measures conversion only. The CLI reports end-to-end throughput in source BSON bytes.
