<img src="assets/icon.svg" width="64" height="64" alt="">

# Graft

[High-level design and ACID guarantees](docs/HLD.md) · [Editable Excalidraw architecture](docs/graft.excalidraw)

Copy one FerretDB collection into a new PostgreSQL table. The default mode requires paused writes.

[Self-hosting, GKE, EKS and storage](docs/deployment.md)

## How the copy works

One worker reads a collection in order, like one person copying a book. With four workers, each gets a different section. Each saves its place after a batch commits. Sharing a busy disk can limit the speedup. All workers must finish before one coordinator checks the whole copy and makes it visible.

For a learning exercise, use the [Go TDD series](https://www.youtube.com/playlist?list=PLMrAF6rR54XqjzAAHFyEVvq-1TpFe4A5w) alongside [One2N’s oplog exercise](https://one2n.io/go-bootcamp/go-projects/mongodb-oplog-to-sql-parser/mongodb-oplog-to-sql-parser-exercise). Trace a field update from BSON to SQL in the exercise. In Graft, follow the changed ID through [capture and replay](capture.go) to see how multiple edits become one final row.

## Quick start with Tilt

Install Go, Docker with Buildx, kind, kubectl, OpenSSL and Tilt. From this directory, use a dedicated local cluster.

```sh
export KUBECONFIG="$(mktemp -d)/config"
kind create cluster --name graft-dev --kubeconfig "$KUBECONFIG"
tilt up
```

For an existing `graft-dev` cluster, use `kind export kubeconfig --name graft-dev --kubeconfig "$KUBECONFIG"` in place of the create command. Keep the same kubeconfig for subsequent commands.

Tilt builds the Go importer, operator and seeder, generates a local Secret, installs the CRD and starts FerretDB 1.24 with separate PostgreSQL 16 source and target databases. Local ports are 27018 for FerretDB and 5433 for PostgreSQL. In Tilt, trigger `migrate-orders` or run `tilt trigger migrate-orders` in a second terminal. Expect four rows from `orders_managed`. Triggering again displays the same completed migration. For distributed jobs see the [operator guide](operator/README.md).

The seed job also loads 10 users and 200 todos from the [pinned JSONPlaceholder fixture](operator/testdata/jsonplaceholder.json) into FerretDB. It checks each document and fails if an existing ID has different data. No dataset download is required.

Run `tilt trigger eval-jsonplaceholder` after startup to migrate both collections and check every PostgreSQL row against the fixture. Subsequent triggers recheck the completed tables. Use a fresh lab for a new migration.

Stop Tilt with Ctrl+C. Run `tilt down` to remove the stack, including the cluster-wide CRD and all GraftMigration resources. Database storage is disposable and lost on pod replacement. Use this cluster only for the lab.

## Local dashboard

With Tilt running, use the same kubeconfig from the repository root and run `go run ./cmd/dashboard`. Open [the console](http://127.0.0.1:8080). Search migrations, expand a run for Job and pod details, or enable ten-second refresh. Run sample applies the orders or JSONPlaceholder manifests with your kubectl permissions. The console binds to loopback. Keep it local and use the disposable cluster for sample launches.

The Go binary embeds compiled Tailwind CSS. After changing utility classes, rebuild with `(cd cmd/dashboard && npm ci && npm run build)`.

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
go run . --restore-s3 s3://my-bucket/shop/orders/run-001 orders_snapshot   customer:text qty:bigint paid:boolean
```

Keep writes paused until staging succeeds. The exporter reads in ID order and uploads up to four chunks concurrently. Each chunk contains BSON documents followed by their SHA-256 digest. The target size is 8 MiB, with individual documents up to 16 MiB. A final manifest records the row count, chunk count and digest of the ordered chunk digests. A retry rescans the source and reuses identical chunks. Changed chunks fail. A source-side sort can be expensive on FerretDB 1.24.

Restore uses one PostgreSQL writer and commits each chunk with its checkpoint. Run the same command to resume. Before publishing, it reads the whole snapshot again and checks the ordered digest, raw BSON, canonical JSON, mapped values and row count. Repeating a completed restore verifies the published table. This path uses an ordinary table and has no live capture, distributed workers or operator integration.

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

The default is one worker. Set 2 to 32 workers with batching to divide an ordered scan of IDs into non-overlapping ranges. Online copies calculate the boundaries in the source PostgreSQL database and return only the split keys. Paused copies scan IDs through FerretDB. Each worker uses a separate source cursor and PostgreSQL connection. Budget for the coordinator connection too. The extra ID scan and database contention can slow smaller imports. Compare worker counts with the migration benchmark below.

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

For Kubernetes, set `spec.workerPods` and `spec.workers` on a [GraftMigration](operator/README.md#distributed-copy). The operator creates the coordinator and worker Jobs. Omitting `workerPods` keeps the single-process default.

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

Idle range polling waits a random 125–250 ms at first. The ceiling doubles to two seconds and resets on progress. This spreads database requests across waiting pods at the cost of up to two seconds of extra pickup latency. Job restart backoff is separate.

## Wire diagnostics

Set `GRAFT_WIRE_STATS=true` for per-command counts, failures and summed durations at exit. The Go MongoDB driver handles wire framing, pooling and cursor reads. The monitor omits documents and credentials. Concurrent command durations can overlap.

`GRAFT_WIRE_FAILURES=3` opens the circuit after three consecutive network errors or timeouts on monitored read commands. This cancels the run. Successful reads and other command errors reset the streak. A new process starts with a closed circuit. Failures before a command starts are outside this counter. A single failed read can still end the migration sooner. Resume from the last committed checkpoint.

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

### GeoNames open data

Use a tab-separated [GeoNames dump](https://download.geonames.org/export/dump/) from [GeoNames](https://www.geonames.org/) ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)). The Go benchmark streams all 19 fields into a temporary FerretDB collection in batches of up to 1,000 records or 4 MiB of input, whichever comes first. It converts the GeoNames ID to BSON `_id` and population to int64, keeps other fields as text, and maps name, country and population to SQL columns. Loading and cleanup are outside the timer.

With all three test connection variables set to disposable databases, run the following in the repository root.

```sh
(
  set -e
  lab=$(mktemp -d)
  curl -fL https://download.geonames.org/export/dump/cities500.zip -o "$lab/cities500.zip"
  unzip -p "$lab/cities500.zip" cities500.txt > "$lab/cities500.txt"
  shasum -a 256 "$lab/cities500.txt"
  export GRAFT_SOURCE_PG="${GRAFT_TEST_SOURCE_PG:?}" GRAFT_READER=postgres GRAFT_BATCH_ROWS=2000
  for w in 1 4 4 1; do
    echo "Copy workers $w"
    GRAFT_WORKERS=$w go test -run '^$' -bench '^BenchmarkGeoNames$' -benchtime=1x \
      -benchmem -timeout=20m -graft.geonames="$lab/cities500.txt"
  done
)
```

The upstream dump changes daily. Keep the extracted file for repeat runs. For a larger trial, point `-graft.geonames` at the extracted `allCountries.txt` and increase the timeout and database capacity.

On the Apple M5 setup below, the two runs per worker count each verified 238,152 rows (103,993,314 BSON bytes). Both modes used pipelined verification. The second pair ran in reverse order with an additional seed batch byte limit outside the timer. The extracted file had SHA-256 `53a0e73dad7fc373981a9b4544a12aa434638857d0d2786a3a0d075650ddc16f`.

| Copy workers | Trial times (s) | Mean documents/s | Mean MB/s |
|---:|---:|---:|---:|
| 1 | 27.76, 28.11 | 8,526 | 3.73 |
| 4 | 26.23, 25.91 | 9,135 | 3.99 |

Four workers processed about 7% more documents per second in this small sample. The entire collection still passes through the final wire check.

### Online cutover benchmark

With all three test connection variables set, run `go test -run '^$' -bench '^BenchmarkCutover$' -benchtime=3x -benchmem`. The benchmark seeds 20,000 documents and journals 4,096 inserts. Each iteration acquires the source lock, replays changes, verifies all 24,096 rows over the wire and rolls back for reuse. It excludes the initial copy and publication.

On the Apple M5 setup below, wire replay averaged 3.316 s and direct replay averaged 0.482 s. Cumulative Go allocations rose from 51.2 to 56.8 MB per iteration. These results depend on the change volume, collection size and document shape.

## Sequential vs concurrent on Apple M5

The Go client ran natively on a 10-core Apple M5 with 16 GiB RAM, macOS 27.3 and Go 1.27.4 arm64. FerretDB 1.24.0 and two PostgreSQL 16.16 instances shared a local Docker VM with 2 CPUs and 8 GiB RAM.

Each trial migrated 30,000 documents (38,058,000 BSON bytes) using the direct reader, 2,000-row checkpoints and full wire verification. The seeded mixed workload uses 1 KiB payloads with every hundredth at 16 KiB. Each operation below is one verified document. Go's benchmark output counts a whole migration as one operation.

| Verification | Copy workers | Seconds | Docs/s | MB/s | Speedup | Allocated B/doc | Allocs/doc |
|---|---:|---:|---:|---:|---:|---:|---:|
| Sequential | 1 | 2.816 | 10,653 | 13.51 | 1.00× | 33,053 | 207.0 |
| Pipelined | 1 | 2.709 | 11,076 | 14.05 | 1.04× | 32,956 | 207.0 |
| Pipelined | 2 | 2.616 | 11,467 | 14.55 | 1.08× | 33,100 | 207.3 |
| Pipelined | 4 | 2.499 | 12,005 | 15.23 | 1.13× | 33,024 | 207.2 |
| Pipelined | 8 | 2.533 | 11,843 | 15.02 | 1.11× | 32,905 | 207.0 |

Medians of three independent runs per configuration. Sequential uses `62e9659` with one copy worker and serial verification. Pipelined uses `9b7804c` with concurrent hashing and SQL checks. Compare the two one-worker rows to isolate verification, then compare pipelined rows to see how copy workers scale.

Four workers had the highest median, just 1.4% ahead of eight. Treat these as local measurements. The database CPU budget and payload distribution affect the result. A separate four-worker trial with 120,000 mixed documents and 8 KiB base payloads verified 1.14 GB in 49.27 s (23.17 MB/s).

Reproduce from the repository root with all three test connection variables pointing to disposable databases. The first build uses a temporary snapshot of the sequential revision.

```sh
(
  set -e
  lab=$(mktemp -d)
  git archive 62e9659 | tar -x -C "$lab"
  (cd "$lab" && go test -c -o "$lab/seq.test" .)
  go test -c -o "$lab/par.test" .
  export GRAFT_SOURCE_PG="${GRAFT_TEST_SOURCE_PG:?}" GRAFT_READER=postgres GRAFT_BATCH_ROWS=2000
  for w in 0 1 2 4 8 8 4 2 1 0 2 4 8 0 1; do
    bin=par
    if [ "$w" = 0 ]; then bin=seq; w=1; fi
    echo "$bin workers=$w"
    GRAFT_WORKERS=$w "$lab/$bin.test" -test.run '^$' -test.bench '^BenchmarkMigration$' \
      -test.benchtime=1x -test.benchmem -graft.rows=30000 -graft.payload=1024 -graft.shape=mixed
  done
)
```

### In-memory BSON conversion

Run `go test -run '^$' -bench '^BenchmarkDocumentRow' -benchmem -count=3`. Each operation converts one document containing a 1 KiB string. The parallel benchmark uses one encoder per goroutine. These medians exclude database I/O and verification.

| Mode | ns/op | Approx. ops/s | MB/s | B/op | Allocs/op |
|---|---:|---:|---:|---:|---:|
| Sequential | 1,160 | 862,000 | 910.12 | 3,114 | 29 |
| Parallel (10 logical CPUs) | 804.6 | 1,243,000 | 1,312.49 | 3,115 | 29 |
