# Migration guide

Run commands from the repository root.

## Run the CLI

Set `FERRETDB_URI` and `DATABASE_URL`. The source account needs permission to list collections, count documents and read them. The destination account must be able to create tables in `public`.

Pause writes until verification finishes. Graft cannot stop writers in this mode. It can miss an edit made after it checks a document.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean price:double
```

Each `FIELD:TYPE` adds a SQL column for a top-level BSON field of the same name.

| BSON field | SQL type |
|---|---|
| String | `text` |
| 32-bit or 64-bit integer | `bigint` |
| Boolean | `boolean` |
| Double | `double` |

Missing fields and explicit nulls become SQL NULL. A type mismatch stops the copy. Without mappings, the table has three columns.

- `id` holds the BSON type byte followed by the encoded ID. Large IDs can exceed PostgreSQL index limits.
- `document` holds canonical Extended JSON.
- `raw_bson` holds the original BSON.

By default, Graft creates the table, streams rows through PostgreSQL COPY and verifies them in one transaction. It counts the paused source while copying, which can use a second FerretDB connection. A failure in either operation cancels the other. Both must finish and the counts must match before verification. A failure before commit rolls back the table. If the connection drops during commit, check the destination before retrying. Graft never replaces a table.

Use a direct connection or session pooling. Each publisher holds a PostgreSQL session advisory lock on the target name. A competing copy gets a busy error. If a checkpoint exists, resume with batching enabled.

Graft rereads the source and checks each ID, the SHA-256 hashes of BSON and JSON, and every mapped value. One goroutine reads and hashes the next batch while another checks the previous batch in SQL. An unbuffered channel limits read-ahead to one batch. A mismatch cancels both tasks and prevents publication.

After the example finishes, query the mapped columns.

```sql
SELECT customer, sum(qty) FROM public.orders_import WHERE paid GROUP BY customer;
```

## Export a PostgreSQL script

Set `FERRETDB_URI` and pause writes until the export succeeds. The source host needs no PostgreSQL destination credentials. Run in an empty private directory with the Graft binary on your path.

```sh
(
  set -eC
  umask 077
  graft --export-sql shop orders orders_import customer:text qty:bigint paid:boolean > orders.sql
  shasum -a 256 orders.sql > orders.sql.sha256
)
```

Move the finished script and checksum securely. The file contains the original data and executable SQL. Only run scripts you trust. On the destination host, configure the usual PostgreSQL connection variables and run both commands together.

```sh
shasum -a 256 -c orders.sql.sha256 && psql -X -f orders.sql
```

The script checks WAL settings, creates a new table in `public`, streams rows through `COPY` and checks the row count before commit. The PostgreSQL role needs permission to create tables in `public` and temporary tables in the database. A duplicate ID, existing table or wrong count aborts the transaction. A truncated file can end before `COMMIT` without a client error, so check the checksum before loading.

This is a point-in-time collection export. It does not read a MongoDB oplog, resume partial imports or compare each loaded row against the source. If the export fails, discard the partial file and start again. Use [S3 snapshots](#s3-snapshots) for restartable transfers across networks.

## Replay an oplog file

Use this mode for an ordered JSON array such as the [One2N exercise input](https://github.com/one2nc/mongo-oplog-to-sql/blob/main/example-input.json). For a live FerretDB collection use [direct copy](#run-the-cli) or [online capture](#experimental-online-copy).

```sh
go run . --oplog-sql < events.json > replay.sql && psql -X -f replay.sql
```

Run against a disposable database first. Each namespace becomes a schema and table. The script can create schemas and requires new tables. Use trusted input, protect the script and discard partial output on failure.

```json
[
  {"ns":"shop.orders","op":"i","o":{"_id":1,"paid":false,"qty":3,"items":[{"sku":"a","units":1}]}},
  {"ns":"shop.orders","op":"u","o2":{"_id":1},"o":{"$v":2,"diff":{"u":{"paid":true},"d":{"qty":false},"sitems":{"a":true,"s0":{"u":{"units":4}}}}}},
  {"ns":"shop.orders","op":"i","o":{"_id":2,"paid":false}},
  {"ns":"shop.orders","op":"d","o":{"_id":2}}
]
```

The example leaves order 1 with `paid=true` and `qty=NULL`. The first item now has four units and still has SKU `a`. Each namespace must start with an insert. The parser adds columns as fields appear, preserves case and keeps numbers as PostgreSQL `numeric`. Strings become `text` and booleans become `boolean`. Arrays, objects and columns first seen as null use `jsonb`. Missing and unset fields become SQL NULL.

Object-valued `_id` columns use compact JSON stored as `text COLLATE "C"`. [MongoDB compares fields in order](https://www.mongodb.com/docs/manual/core/document/#field-order), while [PostgreSQL jsonb discards that order](https://www.postgresql.org/docs/current/datatype-json.html). The IDs `{"a":1,"b":2}` and `{"b":2,"a":1}` therefore select different rows. Graft normalizes whitespace, string escapes and equivalent numbers such as `1.0` and `1`. Regenerate older scripts that stored object IDs as `jsonb` before replaying them into new tables.

Version 2 updates use `i` to insert fields, `u` to set them and `d` to remove them. In the example, `sitems` opens the items array and `s0` changes the object at index zero. Within JSON, removing a key differs from setting it to null. An array update can replace an element (`u0`), shorten the array (`l`) or extend it with nulls between positions.

Updates and deletes must select one row by `_id`. A duplicate ID, missing row or incompatible nested parent aborts the transaction. Replacement updates, incompatible scalar types and command events stop script generation. Keep the original file. Replay has no restart checkpoint.

## S3 snapshots

Use this CLI path when FerretDB and PostgreSQL cannot connect at the same time. Choose a new prefix in an existing private bucket. Configure AWS SDK credentials and region on each host. For an S3-compatible service, set `GRAFT_S3_ENDPOINT` to its HTTPS URL. HTTP is allowed on loopback for local testing.

```sh
# Source host with FERRETDB_URI. Pause writes before starting.
go run . --stage-s3 shop orders s3://my-bucket/shop/orders/run-001

# Destination host with DATABASE_URL. No FerretDB connection required.
go run . --restore-s3 s3://my-bucket/shop/orders/run-001 orders_snapshot customer:text qty:bigint paid:boolean
```

Keep writes paused until staging succeeds. Graft reads in ID order, which can require an expensive sort on FerretDB 1.24. It uploads up to four chunks at once. Each chunk ends with a SHA-256 digest of its BSON documents. Graft aims for 8 MiB per chunk and accepts individual documents up to 16 MiB.

The final manifest records the row and chunk counts and a hash of all chunk digests in order. A retry scans the source again and compares existing chunks byte for byte. After the first missing chunk, Graft skips the [extra read before each upload](benchmarks.md#s3-staging-requests). Every upload still uses `If-None-Match: *`. If another writer already created a chunk, Graft reads it and accepts only identical bytes. A mismatch stops the run. Choose a new prefix if the source changed.

Restore uses one PostgreSQL writer and creates an ordinary table by default. The writer commits each chunk and its checkpoint together in order. Rerun the same command to resume. Graft reads the full snapshot again and checks the ordered digest, BSON, JSON, mapped values and row count. A completed restore verifies the published table on retry.

Each S3 read or upload has a two-minute deadline, including SDK retries and reading the response body. For a slow link, set `GRAFT_S3_TIMEOUT=5m` on the CLI. If a transfer times out, rerun the same command. The deadline resets for each object.

If the object store responds slowly, try `GRAFT_S3_DOWNLOADS=4`. The [download benchmark](benchmarks.md#concurrent-s3-downloads) compares one and four downloads. The default is one and the limit is eight. You can change this setting on retry.

Each downloader can hold one extra chunk during copying and verification. Four downloaders plus the current chunk can hold about 40 MiB of typical BSON payloads or up to 80 MiB with large documents. Allow additional memory for buffers, conversion and PostgreSQL verification. A slow or missing chunk holds up later commits, even if those downloads finished first.

For a large destination, choose the [partition count](#partitioned-destination) when you restore. You can reuse the same snapshot for different tables. Keep the count fixed when retrying the same table. For restores started on older versions, leave `GRAFT_PARTITIONS` unset or set it to 1.

```sh
GRAFT_PARTITIONS=8 go run . --restore-s3 s3://my-bucket/shop/orders/run-001 orders_by_id qty:bigint
```

The [operator](../operator/README.md#s3-snapshots) runs stage and restore as separate single-pod Jobs. Its snapshot API currently requires one ordinary table. Snapshots cannot use live capture or distributed workers.

The store must support [conditional writes](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html). Stage needs object reads, writes and [bucket listing](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html) to distinguish missing keys from permission errors. Restore only needs object reads. Restrict changes and deletions. Checksums cannot authenticate a replacement manifest. Keep the prefix intact through verification and set your own retention policy.

For a live round trip, set both test connection variables and `GRAFT_TEST_S3_URI` to a disposable S3 prefix. Run `go test -race -count=1 -run '^TestSnapshotRoundTrip$' .`. Each run leaves a unique object prefix for inspection.

## Resume a paused snapshot

```sh
GRAFT_BATCH_ROWS=10000 go run . shop orders orders_import customer:text qty:bigint
```

Use one BSON type for all `_id` values. Graft supports ObjectID, string, int32 and int64 for retries. It reads in ascending ID order and commits each batch with its last ID in `public.graft_checkpoints`.

If a batch fails, keep writes paused. Leave the staging table and checkpoint untouched. Rerun with the same source URI, database, collection, destination and mappings. You can change the batch size. Throughput counts newly copied BSON bytes over the full run time, including verification.

Graft checks every row, including earlier batches. It then renames the table and moves the checkpoint to `public.graft_completions` in one transaction. Keep that record while retries are possible. Graft rejects an existing table without a matching record.

### If the connection drops during commit

By default, a retry checks the table's PostgreSQL object ID, migration signature and expected count. It checks the rows again against the paused source. Success reports zero new rows.

For a batched run, you can set a unique `GRAFT_RUN_ID` before starting. Keep it across retries and never reuse it for another migration. Graft records the ID when it renames the table. The first upgrade requires table ownership to add a nullable column to the completion table.

If the process dies after commit, the publisher checks the run ID, signature, table identity, WAL settings and stored row count under a share lock. It rejects an unlogged destination, including an unlogged partition. Keep the destination read-only until you switch clients. The receipt relies on the original verification and cannot detect later edits that preserve the row count.

| Retry after publication | Source access needed |
|---|---|
| Paused copy with the same run ID | Keep the same `FERRETDB_URI` for the signature. The publisher can confirm the receipt while FerretDB is offline. |
| Online copy with the same run ID | The publisher needs the source PostgreSQL backend to check and remove capture objects. It skips the FerretDB wire connection and source recount. |
| Distributed worker with the same run ID | After publication a replacement worker checks the destination receipt without contacting either source service. Keep both connection settings unchanged. The coordinator remains responsible for verification and online cleanup. |
| Copy without a run ID | Graft reads the source again to verify the table. Keep writes paused. |

These shortcuts apply only to a published table. An unfinished copy still needs the source. S3 restores always recheck the snapshot.

## Partitioned destination

Set `GRAFT_PARTITIONS` from 2 to 1,024 to create a PostgreSQL hash-partitioned table on the typed binary ID. The default is one ordinary table. Keep the count identical across processes and retries. This setting is independent of copy workers and ID ranges. Query the published parent normally.

Graft verifies each ID against the partition that owns it. During verification it disables PostgreSQL just-in-time compilation for the rest of that transaction. This avoids repeatedly compiling large plans for short batches. More partitions can still slow down a small copy. [See the restore measurements](benchmarks.md#partitioned-s3-restore).

PostgreSQL [limits each relation to 32 TB with 8 KiB blocks](https://www.postgresql.org/docs/16/limits.html). Size partitions for raw BSON, JSON, mapped columns, TOAST, indexes and growth. Check lock capacity before creating large partition sets. Partitioning does not distribute storage across servers or establish petabyte throughput.

## Parallel copy

```sh
GRAFT_WORKERS=4 GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

The default is one worker. Set 2 to 32 workers with batching to divide an ordered scan of IDs into non-overlapping ranges. Online copies calculate the boundaries in the source PostgreSQL database and return only the split keys. Paused copies scan IDs through FerretDB. Each worker uses a separate source cursor and PostgreSQL connection. Allow one more connection for the coordinator. The extra ID scan and database contention can slow smaller imports. Compare worker counts with the [migration benchmark](benchmarks.md#benchmark-a-verified-migration).

Each worker commits a batch with its own range checkpoint. For parallel progress, sum `copied` in `public.graft_ranges` for the target. Only single-worker copies update the parent count in `public.graft_checkpoints`. Upgrade all processes together before resuming older checkpoints. Resume with the same worker count. Graft reuses the boundaries in `public.graft_ranges`, skips finished ranges and removes the range records when publishing. Verification and online change replay run once after all workers finish.

## Distributed copy

Run one coordinator and one or more worker processes with identical arguments, connection URLs, reader and range count. Set `GRAFT_WORKERS` to the total number of ranges, between 2 and 32. Each worker claims one unfinished range at a time. The number of worker processes can change during recovery. If you set `GRAFT_RUN_ID`, use the same value on every process. A worker with a missing or different ID cannot acknowledge that publication.

```sh
export GRAFT_BATCH_ROWS=2000 GRAFT_WORKERS=12
# Run once
GRAFT_ROLE=coordinator ./graft shop orders orders_import customer:text qty:bigint
# Run in each worker pod
GRAFT_ROLE=worker ./graft shop orders orders_import customer:text qty:bigint
```

Workers wait for the plan and use session advisory locks on the destination. Losing a worker connection releases its range. Another worker resumes from the last committed batch. Workers can finish staging while the coordinator is down. Only the coordinator can reconcile changes, verify and publish. Restart it with the same settings. Worker success alone does not mean the destination is ready.

For Kubernetes, set `spec.workerPods` and `spec.workers` on a [GraftMigration](../operator/README.md#distributed-copy). The operator creates the coordinator and worker Jobs. Omitting `workerPods` keeps the single-process default.

An idle worker first waits between 125 and 250 ms before checking again. The maximum delay doubles up to two seconds and resets when work resumes. This spreads out database requests but can delay a new claim by two seconds. Job restarts use a separate delay.

## Experimental online copy

For FerretDB 1.24 with the PostgreSQL backend, set `GRAFT_SOURCE_PG` to the direct connection URL for the same source database. Use a dedicated connection and the same PostgreSQL role for Graft and all writers. That role needs permission to create tables and functions in public, temporary functions and a trigger on the collection. Test on a disposable copy first. This mode depends on the 1.24 storage layout.

```sh
GRAFT_BATCH_ROWS=2000 go run . shop orders orders_import customer:text qty:bigint
```

Set `GRAFT_READER=postgres` for an experimental direct initial scan. Each worker streams its range over a separate backend connection and reconstructs BSON from FerretDB 1.24 metadata. Unsupported encodings abort the scan. Replay joins distinct changed IDs to the source table and streams the current documents. Full verification always uses the FerretDB wire protocol. Keep the same reader on retries because PostgreSQL can order string IDs differently. The default is `wire`.

Graft installs a trigger that journals changed IDs in the source database. Inserts, updates and deletes incur an extra write and can fail if the journal cannot be written. Keep the collection and its schema intact. Changed IDs must be int32, int64, string or ObjectID.

At cutover, Graft takes PostgreSQL SHARE locks on the collection and its change journal. It checks that both tables are logged and that the trigger still captures every insert, update and delete. These locks block writes through reconciliation, verification and publication. The result is a point-in-time copy. Writes queued behind the lock can commit after it releases and are outside the copy. Stop application writes before cutover if switching databases.

With `GRAFT_BATCH_ROWS`, use a single ID type. The trigger, function and journal persist across failures and keep recording writes while Graft is offline. Monitor source disk use. Resume with the same three connection URLs, target and mappings. Graft resumes the scan after the checkpoint, replays changed IDs including those below the checkpoint, then verifies the final count and contents. The reported rows and bytes cover the current scan only.

If the journal became unlogged or the trigger changed, stop and investigate before retrying. Restoring the settings cannot recover changes that went unrecorded. If you cannot establish that capture stayed intact, pause writes and start a fresh copy to a new target. See the [source recovery test](benchmarks.md#source-journal-recovery).

Successful publication removes the capture objects. If cleanup fails, follow the [commit retry steps](#if-the-connection-drops-during-commit). Never disable or delete capture objects during a migration. An abandoned migration keeps journaling until its trigger, function and table are removed.

Without `GRAFT_BATCH_ROWS`, the copy uses one transaction and a session-scoped trigger. After a hard kill, confirm the session and trigger are gone before removing the orphaned `public.graft_changes_<id>` journal and restarting. Set `GRAFT_TEST_SOURCE_PG` alongside the test connection variables to exercise capture against a disposable PostgreSQL-backed source.

## Wire diagnostics

Set `GRAFT_WIRE_STATS=true` for per-command counts, failures and summed durations at exit. The Go MongoDB driver handles wire framing, pooling and cursor reads. The monitor omits documents and credentials. Concurrent command durations can overlap.

`GRAFT_WIRE_FAILURES=3` opens the circuit after three consecutive network errors or timeouts on monitored read commands. This cancels the run. Successful reads and other command errors reset the streak. A new process starts with a closed circuit. Failures before a command starts are outside this counter. A single failed read can still end the migration sooner. Resume from the last committed checkpoint.
