<img src="assets/icon.svg" width="64" height="64" alt="">

# Graft

Copy one FerretDB collection into a new PostgreSQL table. The default mode requires paused writes.

Set `FERRETDB_URI` and `DATABASE_URL` in the environment. Pause writes before starting and keep them paused through verification. Graft cannot enforce this. The verification scan cannot protect against writes that arrive after it reads a document.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean price:double
```

Optional `FIELD:TYPE` arguments add columns with the same names as top-level BSON fields. Use `text` for strings, `bigint` for 32-bit or 64-bit integers, `boolean` for booleans and `double` for doubles. Missing fields and explicit nulls both produce SQL NULL. A type mismatch aborts the copy. Omit mappings to keep just the three base columns.

The source needs list, count and read access. The destination needs permission to create tables in `public`. Graft streams rows through PostgreSQL COPY. By default, table creation, data and verification share a transaction. A failure before commit rolls back the table. If the connection drops during commit, check the destination before retrying. Existing tables are never replaced.

Before publication Graft rereads the source in batches, matches each ID, checks SHA-256 digests of the raw BSON and canonical JSON, and compares each mapped value. A Go producer reads and hashes the next batch while one SQL consumer checks the previous batch in the publishing transaction. An unbuffered channel limits read-ahead to one batch. Either side cancels the other on failure. A mismatch stops publication.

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

## Parallel copy

```sh
GRAFT_WORKERS=4 GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

The default is one worker. Set 2 to 32 workers with batching to divide an ordered scan of IDs into non-overlapping ranges. Online copies calculate the boundaries in the source PostgreSQL database and return only the split keys. Paused copies scan IDs through FerretDB. Each worker uses a separate source cursor and PostgreSQL connection. Budget for the coordinator connection too. The extra ID scan and database contention can slow smaller imports. Compare worker counts with the migration benchmark below.

Each batch commits its rows and range checkpoint together. Resume with the same worker count. Graft reuses the boundaries in `public.graft_ranges`, skips finished ranges and removes the range records when publishing. Verification and online change replay run once after all workers finish.

## Experimental online copy

For FerretDB 1.24 with the PostgreSQL backend, set `GRAFT_SOURCE_PG` to the direct connection URL for the same source database. Use a dedicated connection and the same PostgreSQL role for Graft and all writers. That role needs permission to create tables and functions in public, temporary functions and a trigger on the collection. Test on a disposable copy first. This mode depends on the 1.24 storage layout.

```sh
GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

Set `GRAFT_READER=postgres` for an experimental direct initial scan. Each worker streams its range over a separate backend connection and reconstructs BSON from FerretDB 1.24 metadata. Unsupported encodings abort the scan. Replay and full verification still use the FerretDB wire protocol. Keep the same reader on retries because PostgreSQL can order string IDs differently. The default is `wire`.

Graft installs a trigger that journals changed IDs in the source database. Inserts, updates and deletes incur an extra write and can fail if the journal cannot be written. Keep the collection and its schema intact. Changed IDs must be int32, int64, string or ObjectID.

During final reconciliation and full verification a PostgreSQL SHARE lock blocks writes to the source collection. The result is a point-in-time copy. Writes queued behind the lock can commit after it releases and are outside the copy. Stop application writes before cutover if switching databases.

With `GRAFT_BATCH_ROWS`, use a single ID type. The trigger, function and journal persist across failures and keep recording writes while Graft is offline. Monitor source disk use. Resume with the same three connection URLs, target and mappings. Graft resumes the scan after the checkpoint, replays changed IDs including those below the checkpoint, then verifies the final count and contents. The reported rows and bytes cover the current scan only.

Successful publication removes the capture objects. If cleanup fails, rerun while the source still matches the published copy. Never disable or delete capture objects during a migration. An abandoned migration keeps journaling until its trigger, function and table are removed.

Without `GRAFT_BATCH_ROWS`, the copy uses one transaction and a session-scoped trigger. After a hard kill, confirm the session and trigger are gone before removing the orphaned `public.graft_changes_<id>` journal and restarting. Set `GRAFT_TEST_SOURCE_PG` alongside the test connection variables to exercise capture against a disposable PostgreSQL-backed source.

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

To measure worker scaling on a disposable FerretDB 1.24 PostgreSQL backend, set all three test connection variables and run the same seeded workload at each worker count.

```sh
for workers in 1 2 4 8; do
  echo "workers=$workers"
  GRAFT_SOURCE_PG="${GRAFT_TEST_SOURCE_PG:?}" GRAFT_READER=postgres \
    GRAFT_WORKERS=$workers GRAFT_BATCH_ROWS=2000 \
    go test -run '^$' -bench '^BenchmarkMigration$' -benchtime=3x -benchmem \
      -timeout=30m -graft.rows=120000 -graft.payload=8192 -graft.shape=mixed || break
done
```
