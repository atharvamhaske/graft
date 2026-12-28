# Migration guide

Run commands from the repository root.

## Run the CLI

Set `FERRETDB_URI` and `DATABASE_URL` in the environment. Pause writes before starting and keep them paused through verification. Graft cannot enforce this. The verification scan cannot protect against writes that arrive after it reads a document.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean price:double
```

Optional `FIELD:TYPE` arguments add columns with the same names as top-level BSON fields. Use `text` for strings, `bigint` for 32-bit or 64-bit integers, `boolean` for booleans and `double` for doubles. Missing fields and explicit nulls both produce SQL NULL. A type mismatch aborts the copy. Omit mappings to keep just the three base columns.

The source needs list, count and read access. The destination needs permission to create tables in `public`. Graft streams rows through PostgreSQL COPY. By default, table creation, data and verification share a transaction. A failure before commit rolls back the table. If the connection drops during commit, check the destination before retrying. Existing tables are never replaced. Each publisher holds a PostgreSQL session advisory lock per destination table. Use a direct connection or session pooling. A competing copy fails with a busy error. If a checkpoint remains, resume with batching enabled.

Before publication Graft rereads the source in batches, matches each ID, checks SHA-256 digests of the raw BSON and canonical JSON, and compares each mapped value. A Go producer reads and hashes the next batch while one SQL consumer checks the previous batch in the publishing transaction. An unbuffered channel limits read-ahead to one batch. Either side cancels the other on failure. A mismatch stops publication.

Each row stores a BSON type byte followed by the encoded ID in `id`, canonical Extended JSON in `document`, and the original wire document in `raw_bson`. Large IDs can exceed PostgreSQL index limits.

```sql
SELECT customer, sum(qty) FROM public.orders_import WHERE paid GROUP BY customer;
```

## S3 snapshots

Use this CLI path when FerretDB and PostgreSQL cannot connect at the same time. Choose a new prefix in an existing private bucket. Configure AWS SDK credentials and region on each host. For an S3-compatible service, set `GRAFT_S3_ENDPOINT` to its HTTPS URL. HTTP is allowed on loopback for local testing.

```sh
# Source host with FERRETDB_URI. Pause writes before starting.
go run . --stage-s3 shop orders s3://my-bucket/shop/orders/run-001

# Destination host with DATABASE_URL. No FerretDB connection required.
go run . --restore-s3 s3://my-bucket/shop/orders/run-001 orders_snapshot customer:text qty:bigint paid:boolean
```

Keep writes paused until staging succeeds. The exporter reads in ID order and uploads up to four chunks concurrently. Each chunk contains BSON documents followed by their SHA-256 digest. The target size is 8 MiB, with individual documents up to 16 MiB. A final manifest records the row count, chunk count and digest of the ordered chunk digests. A retry rescans the source and reuses identical chunks. Changed chunks fail. A source-side sort can be expensive on FerretDB 1.24.

Restore uses one PostgreSQL writer and commits each chunk with its checkpoint. Run the same command to resume. Before publishing, it reads the whole snapshot again and checks the ordered digest, raw BSON, canonical JSON, mapped values and row count. Repeating a completed restore verifies the published table. Restore uses an ordinary table, without live capture or distributed workers. The [operator](../operator/README.md#s3-snapshots) supports separate single-pod stage and restore Jobs.

Use a store that honors [conditional writes](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html). Staging needs object read and write access and [bucket listing permission](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html) to distinguish missing keys from access errors. Restore only needs object reads. Restrict mutation and deletion separately. Checksums detect corruption but cannot authenticate a replaced manifest. Keep the prefix intact through verification. Graft leaves object retention to you.

For a live round trip, set both test connection variables and `GRAFT_TEST_S3_URI` to a disposable S3 prefix. Run `go test -race -count=1 -run '^TestSnapshotRoundTrip$' .`. Each run leaves a unique object prefix for inspection.

## Resume a paused snapshot

```sh
GRAFT_BATCH_ROWS=10000 go run . shop orders orders_import customer:text qty:bigint
```

Use a single BSON type for all `_id` values (ObjectID, string, int32 or int64). Graft reads in ascending ID order. Each transaction commits both the staged rows and the last ID in `public.graft_checkpoints`. After a crash, rerun with the same source URI, database, collection, destination and mappings. You may change the batch size. Throughput divides newly copied BSON bytes by elapsed time including verification.

Keep writes paused across retries. Leave the staging table and checkpoint untouched. Graft verifies all rows including previous batches, renames the table and moves the checkpoint to `public.graft_completions` in one transaction. A failed batch leaves prior batches staged for recovery.

If a retry finds the published table, Graft checks its PostgreSQL object ID, migration signature and expected count, then verifies all rows against the paused source. A successful retry reports zero newly copied rows. Existing tables without a matching completion record are refused. Keep the completion record while retries are possible.

For a batched run, set `GRAFT_RUN_ID` to a unique ID that stays the same across retries. Publication stores that ID in the same transaction as the rename. If the pod dies after commit, a retry checks the ID, migration signature, table identity and stored row count under a share lock. It can finish cleanup after new source writes. It acknowledges the snapshot that passed verification at publication. It cannot detect later edits that preserve the destination row count. Keep the destination read-only through handoff and never reuse a run ID. Source access is still required. The first upgrade adds a nullable column to the completion table and requires table ownership.

## Partitioned destination

Set `GRAFT_PARTITIONS` from 2 to 1,024 to create a PostgreSQL hash-partitioned table on the typed binary ID. The default is 1 ordinary table. Keep the count identical across processes and retries. This setting is independent of copy workers and ID ranges. Query the published parent normally.

PostgreSQL [limits each relation to 32 TB with 8 KiB blocks](https://www.postgresql.org/docs/16/limits.html). Size partitions for raw BSON, JSON, mapped columns, TOAST, indexes and growth. Check lock capacity before creating large partition sets. Partitioning does not distribute storage across servers or establish petabyte throughput.

## Parallel copy

```sh
GRAFT_WORKERS=4 GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

The default is one worker. Set 2 to 32 workers with batching to divide an ordered scan of IDs into non-overlapping ranges. Online copies calculate the boundaries in the source PostgreSQL database and return only the split keys. Paused copies scan IDs through FerretDB. Each worker uses a separate source cursor and PostgreSQL connection. Budget for the coordinator connection too. The extra ID scan and database contention can slow smaller imports. Compare worker counts with the [migration benchmark](benchmarks.md#benchmark-a-verified-migration).

Each batch commits its rows and updates only its own range checkpoint. For parallel progress, sum `copied` in `public.graft_ranges` for the target. The parent count in `public.graft_checkpoints` is only maintained by single-worker copies. Upgrade all processes together before resuming older checkpoints. Resume with the same worker count. Graft reuses the boundaries in `public.graft_ranges`, skips finished ranges and removes the range records when publishing. Verification and online change replay run once after all workers finish.

## Distributed copy

Run one coordinator and one or more worker processes with identical arguments, connection URLs, reader and range count. Set `GRAFT_WORKERS` to the total number of ranges (2 to 32). Each worker claims one unfinished range at a time. The number of worker processes can change during recovery.

```sh
export GRAFT_BATCH_ROWS=2000 GRAFT_WORKERS=12
# Run once
GRAFT_ROLE=coordinator ./graft shop orders orders_import customer:text qty:bigint
# Run in each worker pod
GRAFT_ROLE=worker ./graft shop orders orders_import customer:text qty:bigint
```

Workers wait for the plan and use session advisory locks on the destination. Losing a worker connection releases its range. Another worker resumes from the last committed batch. Workers can finish staging while the coordinator is down. Only the coordinator can reconcile changes, verify and publish. Restart it with the same settings. Worker success alone does not mean the destination is ready.

For Kubernetes, set `spec.workerPods` and `spec.workers` on a [GraftMigration](../operator/README.md#distributed-copy). The operator creates the coordinator and worker Jobs. Omitting `workerPods` keeps the single-process default.

Idle range polling waits a random 125–250 ms at first. The ceiling doubles to two seconds and resets on progress. This spreads database requests across waiting pods at the cost of up to two seconds of extra pickup latency. Job restart backoff is separate.

## Experimental online copy

For FerretDB 1.24 with the PostgreSQL backend, set `GRAFT_SOURCE_PG` to the direct connection URL for the same source database. Use a dedicated connection and the same PostgreSQL role for Graft and all writers. That role needs permission to create tables and functions in public, temporary functions and a trigger on the collection. Test on a disposable copy first. This mode depends on the 1.24 storage layout.

```sh
GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

Set `GRAFT_READER=postgres` for an experimental direct initial scan. Each worker streams its range over a separate backend connection and reconstructs BSON from FerretDB 1.24 metadata. Unsupported encodings abort the scan. Replay joins distinct changed IDs to the source table and streams the current documents. Full verification always uses the FerretDB wire protocol. Keep the same reader on retries because PostgreSQL can order string IDs differently. The default is `wire`.

Graft installs a trigger that journals changed IDs in the source database. Inserts, updates and deletes incur an extra write and can fail if the journal cannot be written. Keep the collection and its schema intact. Changed IDs must be int32, int64, string or ObjectID.

During final reconciliation and full verification a PostgreSQL SHARE lock blocks writes to the source collection. The result is a point-in-time copy. Writes queued behind the lock can commit after it releases and are outside the copy. Stop application writes before cutover if switching databases.

With `GRAFT_BATCH_ROWS`, use a single ID type. The trigger, function and journal persist across failures and keep recording writes while Graft is offline. Monitor source disk use. Resume with the same three connection URLs, target and mappings. Graft resumes the scan after the checkpoint, replays changed IDs including those below the checkpoint, then verifies the final count and contents. The reported rows and bytes cover the current scan only.

Successful publication removes the capture objects. If cleanup fails, rerun while the source still matches the published copy. Never disable or delete capture objects during a migration. An abandoned migration keeps journaling until its trigger, function and table are removed.

Without `GRAFT_BATCH_ROWS`, the copy uses one transaction and a session-scoped trigger. After a hard kill, confirm the session and trigger are gone before removing the orphaned `public.graft_changes_<id>` journal and restarting. Set `GRAFT_TEST_SOURCE_PG` alongside the test connection variables to exercise capture against a disposable PostgreSQL-backed source.

## Wire diagnostics

Set `GRAFT_WIRE_STATS=true` for per-command counts, failures and summed durations at exit. The Go MongoDB driver handles wire framing, pooling and cursor reads. The monitor omits documents and credentials. Concurrent command durations can overlap.

`GRAFT_WIRE_FAILURES=3` opens the circuit after three consecutive network errors or timeouts on monitored read commands. This cancels the run. Successful reads and other command errors reset the streak. A new process starts with a closed circuit. Failures before a command starts are outside this counter. A single failed read can still end the migration sooner. Resume from the last committed checkpoint.
