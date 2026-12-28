<img src="assets/icon.svg" width="64" height="64" alt="">

# Graft

Copy one write-paused FerretDB collection into a new PostgreSQL table.

Set `FERRETDB_URI` and `DATABASE_URL` in the environment. Pause writes before starting and keep them paused through verification. Graft cannot enforce this. The verification scan cannot protect against writes that arrive after it reads a document.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean price:double
```

Optional `FIELD:TYPE` arguments add columns with the same names as top-level BSON fields. Use `text` for strings, `bigint` for 32-bit or 64-bit integers, `boolean` for booleans and `double` for doubles. Missing fields and explicit nulls both produce SQL NULL. A type mismatch aborts the copy. Omit mappings to keep just the three base columns.

The source needs list, count and read access. The destination needs permission to create tables in `public`. Graft streams rows through PostgreSQL COPY. By default, table creation, data and verification share a transaction. A failure before commit rolls back the table. If the connection drops during commit, check the destination before retrying. Existing tables are never replaced.

Before publication Graft rereads the source in batches, matches each ID, checks SHA-256 digests of the raw BSON and canonical JSON, and compares each mapped value. This adds a full source read and PostgreSQL lookups. A mismatch stops publication.

Each row stores a BSON type byte followed by the encoded ID in `id`, canonical Extended JSON in `document`, and the original wire document in `raw_bson`. Large IDs can exceed PostgreSQL index limits.

```sql
SELECT customer, sum(qty) FROM public.orders_import WHERE paid GROUP BY customer;
```

## Resume a paused snapshot

```sh
GRAFT_BATCH_ROWS=10000 go run . shop orders orders_import customer:text qty:bigint
```

Use a single BSON type for all `_id` values (ObjectID, string, int32 or int64). Graft reads in ascending ID order. Each transaction commits both the staged rows and the last ID in `public.graft_checkpoints`. After a crash, rerun with the same source URI, database, collection, destination and mappings. You may change the batch size. Throughput divides newly copied BSON bytes by elapsed time including verification.

Keep writes paused across retries. Leave the staging table and checkpoint untouched. Graft verifies all rows including previous batches, renames the table and moves the checkpoint to `public.graft_completions` in one transaction. A failed batch leaves prior batches staged for recovery.

If a retry finds the published table, Graft checks its PostgreSQL object ID, migration signature and expected count, then verifies all rows against the paused source. A successful retry reports zero newly copied rows. Existing tables without a matching completion record are refused. Keep the completion record while retries are possible.

## Checks

```sh
go test ./...
go test -bench=DocumentRow -benchmem
```

Set `GRAFT_TEST_FERRETDB_URI` and `GRAFT_TEST_DATABASE_URL` to disposable databases to include the mapped copy, rollback and restart tests. They create temporary collections in `graft_test` and tables in `public`. The DocumentRow benchmark measures conversion only.

## Benchmark a verified migration

With both test connection variables set, run one migration per iteration against disposable databases.

```sh
GRAFT_BATCH_ROWS=2000 go test -run '^$' -bench '^BenchmarkMigration$' \
  -benchtime=1x -benchmem -graft.rows=100000 -graft.payload=1024 -graft.shape=mixed
```

The generator uses a fixed seed and inserts in bounded batches. `fixed` uses the specified binary payload size for every document. `mixed` makes every hundredth payload 16 times larger. Allow space for both databases, indexes and transaction logs. For long runs set an appropriate `-timeout`.

Timing includes connection setup, copying, checkpointing and verification. It excludes seeding and cleanup. MB/s uses source BSON bytes. B/op measures cumulative Go allocations per migration, not peak memory. Use `-benchtime=3x` to repeat against the same dataset.
