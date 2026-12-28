# Tests and benchmarks

Run commands from the repository root.

## Checks

```sh
go test ./...
go test -bench=DocumentRow -benchmem
```

The DocumentRow benchmark measures BSON conversion only. For database tests, use disposable databases. The tests create collections in `graft_test` and tables in `public`.

| Variable | Connection |
|---|---|
| `GRAFT_TEST_FERRETDB_URI` | FerretDB source |
| `GRAFT_TEST_DATABASE_URL` | PostgreSQL destination |
| `GRAFT_TEST_SOURCE_PG` | FerretDB's PostgreSQL backend for online tests and the direct reader |

Set the first two variables for mapped copy, rollback and restart tests. The oversized-ID rollback test needs a SQLite-backed FerretDB source.

For `TestDistributedResume`, connect directly to PostgreSQL. This test deliberately disconnects a worker during COPY. In a kind run, `kubectl port-forward` dropped the whole tunnel after the reset. We also saw a busy target on a forwarded connection. The test passed 15 times inside the cluster and 10 times with the race detector against direct Docker endpoints.

### SQL export check

With the two database test URLs set and `psql` installed, run `go test -count=1 -v -run '^TestSQLExport' .`. The round trip compares binary IDs, raw BSON, canonical JSON and mapped values against a direct copy. It also tests a missing row, asynchronous commits and an existing destination table.

In a separate local run, 100,000 orders produced a 24,467,624-byte script. Export took 5.35 seconds and the Go process peaked at 22.2 MiB resident memory. PostgreSQL 16 loaded the script in 0.21 seconds. A separate full join found 100,000 unique IDs and zero differences. Ending the script after 50,000 rows left no table. The timings exclude that comparison.

## Benchmark a verified migration

With both test connection variables set, run one migration per iteration against disposable databases.

```sh
GRAFT_BATCH_ROWS=2000 go test -run '^$' -bench '^BenchmarkMigration$' \
  -benchtime=1x -benchmem -graft.rows=100000 -graft.payload=1024 -graft.shape=mixed
```

The generator uses a fixed seed and inserts in bounded batches. `fixed` uses the specified binary payload size for every document. `mixed` makes every hundredth payload 16 times larger. Allow space for both databases, indexes and transaction logs. For long runs set an appropriate `-timeout`.

The timer covers connection setup, copying, checkpoints and verification. It excludes loading and cleanup. MB/s counts source BSON bytes. B/op counts all bytes Go allocates during one migration. It cannot tell you peak memory use. Use `-benchtime=3x` for three copies of the same dataset.

### GeoNames open data

[GeoNames](https://www.geonames.org/) publishes [tab-separated files](https://download.geonames.org/export/dump/) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

The benchmark loads all 19 fields into a temporary FerretDB collection. Each batch ends after 1,000 records or 4 MiB of input, whichever comes first. The GeoNames ID becomes `_id`. Both the ID and population use int64. The other fields stay as text. Graft maps name, country and population to SQL columns.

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

### Source journal recovery

We interrupted a local FerretDB 1.24 copy after 50,000 rows had committed in batches of 2,000. The next order had a string in its integer quantity field. The final table stayed hidden.

While Graft was stopped, we updated 1,200 orders, deleted 200, fixed the invalid quantity and inserted one ID below the checkpoint. We killed a backend process in the disposable source PostgreSQL 16 instance. PostgreSQL restarted its workers and replayed WAL. All 1,402 journal entries survived.

Graft resumed with the direct reader and verified through FerretDB. A full join against a fresh wire copy found 49,802 rows and zero differences in IDs, BSON, JSON text or quantities. Graft removed the checkpoint and journal. This exercise covered a process crash on local storage. It did not simulate volume loss.

With all three [test connections](#checks) set, run `go test -race -count=1 -run '^Test(CaptureDriftAtCutover|ResumeCapture|CutoverWriter)$' .` to check trigger changes, an unlogged journal, retries and queued writes. These tests leave PostgreSQL running.

### What happens to writes during cutover?

Graft locks the source while it checks the copy and publishes the table. An insert queued behind that lock took 22.85 seconds in a local run with 238,155 rows. That measures one client's wait and insert, including 12 ms of test setup. The insert reached FerretDB after publication, so the new table did not contain it.

For a final move, pause writers and drain outstanding requests before cutover. Point them at the new database before resuming. To repeat the test with the three connections above, run `go test -run '^TestCutoverWriter$' -count=1 -v -args -graft.geonames=/path/to/cities500.txt`.

## Graft and Sling on the same collection

Both CLIs read the same paused `shop.partorders` collection through FerretDB 1.24 and created fresh tables on PostgreSQL 16.16. The source and destination ran on separate PostgreSQL instances on the Apple M5 lab machine. Each run copied 100,000 orders. The [Go comparison test](../deploy/seed/compare_test.go) alternates which CLI runs first in each pair.

| CLI | Four runs in seconds | Median seconds | Rows/s at median time |
|---|---|---:|---:|
| Sling 1.6.10 | 3.842, 4.108, 4.593, 6.309 | 4.350 | 22,986 |
| Graft `8433915` | 7.179, 8.449, 8.332, 7.943 | 8.138 | 12,289 |

The timer includes process startup and stops when the CLI exits. [Sling 1.6.10](https://github.com/slingdata-io/sling-cli/releases/tag/v1.6.10) ran a full refresh with flattened fields. Graft used its default single transaction and mapped the same fields. It also wrote raw BSON, canonical Extended JSON and a typed primary key, then reread the source to verify the destination. These timings compare the two workflows. They do not isolate reader speed.

After every run the test checks the row count, distinct IDs, ID range, customer, quantity and payment flag. It then drops its generated target. Checks and cleanup are outside the timer.

To reproduce, put Sling on your PATH, set both [test database URLs](#checks) and start with an empty disposable `shop.partorders` collection. The test passes both URLs to each CLI. Use test credentials only.

```sh
lab=$(mktemp -d)
go build -o "$lab/graft" .
FERRETDB_URI="${GRAFT_TEST_FERRETDB_URI:?}" go run ./deploy/seed -bulk-orders=100000
PATH="$lab:$PATH" go test -count=1 -v -timeout=5m -run '^TestCompareOrders$' \
  ./deploy/seed -graft.compare-orders=100000
```

## Counting during a paused copy

With the 100,000 orders above, Graft used to finish counting before starting COPY. The default single-transaction path now overlaps those operations. It still reads the source again to verify the result. Batched and online migrations keep their original count timing.

| Graft build | Three runs in seconds | Median | Documents/s at median |
|---|---|---:|---:|
| Count first (`7dbb627`) | 7.755, 7.805, 7.941 | 7.805 s | 12,813 |
| Count during COPY (`3a2d76a`) | 7.244, 6.487, 6.278 | 6.487 s | 15,415 |

We alternated which build ran first in each pair on the M5. These are CLI-reported migration times. Each output matched a reference table in a full join on typed ID, comparing BSON, JSON text and all four mapped fields. The two source operations can compete for CPU and bandwidth, so measure on your own source.

Use the seeded collection above, set `FERRETDB_URI` and `DATABASE_URL`, leave batching and online capture unset and choose a fresh table for each run.

```sh
GRAFT_WIRE_STATS=true ./graft shop partorders orders_trial _id:bigint customer:text qty:bigint paid:boolean
```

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

Each row shows the median of three independent runs. Sequential uses `62e9659` with one copy worker and serial verification. Pipelined uses `9b7804c` with concurrent hashing and SQL checks. Compare the two one-worker rows to isolate verification, then compare pipelined rows to see how copy workers scale.

Four workers had the highest median, just 1.4% ahead of eight. Treat these as local measurements. The database CPU budget and payload distribution affect the result. A separate four-worker trial with 120,000 mixed documents and 8 KiB base payloads verified 1.14 GB in 49.27 s (23.17 MB/s).

Reproduce from the repository root with all three test connection variables pointing to disposable databases. The commands build both measured revisions in temporary directories.

```sh
(
  set -e
  lab=$(mktemp -d)
  mkdir "$lab/seq" "$lab/par"
  git archive 62e9659 | tar -x -C "$lab/seq"
  git archive 9b7804c | tar -x -C "$lab/par"
  (cd "$lab/seq" && go test -c -o "$lab/seq.test" .)
  (cd "$lab/par" && go test -c -o "$lab/par.test" .)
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

## Distributed worker recovery

With the [disposable test databases](#checks), run `go test -race -count=1 -run '^TestDistributedResume$' .`. The test installs a trigger on its staging table that terminates the inserting session during the second batch. It checks that only the first three rows and their checkpoint survived, then hands the range to another worker. Run with and without `GRAFT_TEST_SOURCE_PG` to cover both readers.

In a separate CLI run, two workers copied 60,000 orders across eight ranges into four partitions. After publication we stopped FerretDB and its PostgreSQL backend. A replacement worker with the original run ID acknowledged the receipt and copied zero rows. A different run ID failed. The independent checker matched all 60,000 rows.

## One million orders on kind

In a fresh [Tilt lab](lab.md), use the lab kubeconfig and keep source writes paused. Run from the repository root. The seeder checks existing rows before adding missing batches. It refuses a different fixture.

```sh
(
  set -eu
  test "$(kubectl config current-context)" = kind-graft-dev
  uri=$(kubectl get secret graft-connections -o go-template='{{.data.FERRETDB_URI | base64decode}}')
  FERRETDB_URI=$(printf '%s' "$uri" | sed 's/ferretdb:27017/127.0.0.1:27018/') \
    go run ./deploy/seed -bulk-orders 1000000
  kubectl create -f deploy/million.yaml
  kubectl wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/million --timeout=10m
  sed 's/name: million/name: recovery-million/;s/partitioned_orders/recovered_orders/' deploy/million.yaml | kubectl create -f -
)
```

The second migration uses the same 24 ranges, three worker pods and 64 destination partitions. To test recovery, interrupt one worker during copying and the coordinator after staging. Select only pods belonging to the second migration's Jobs. In the lab, use `kubectl delete pod POD_NAME --grace-period=1` for each interruption. Check progress in the target with `kubectl exec -it deploy/graft-target -- psql -U postgres`.

```sql
select sum(copied), count(*) filter (where done) as finished_ranges,
       to_regclass('public.recovered_orders') as published
from graft_ranges where target='recovered_orders';
```

Wait for `recovery-million` to succeed. Compare both tables in the same SQL session.

```sql
select count(*) as compared,
 count(*) filter (where a.id is null or b.id is null or
 (a.raw_bson,a.document::text,a._id,a.customer,a.qty,a.paid) is distinct from
 (b.raw_bson,b.document::text,b._id,b.customer,b.qty,b.paid)) as mismatches
from partitioned_orders a full join recovered_orders b using (id);
```

In one local trial, we interrupted a worker after observing 46,000 committed rows and the coordinator after all 24 ranges finished. The table stayed hidden until verification. Kubernetes recorded one failed attempt for each Job. The coordinator Job finished in 73 seconds including retry time. All 1,000,000 rows matched, with 56 MB of raw BSON. This tests pod replacement on one node. It does not cover losing the node or its storage.

## Five million orders with a forced restart

Use disposable PostgreSQL 16 databases and FerretDB 1.24 with its PostgreSQL backend. Set the three [test URLs](#checks) and keep writes paused so the generated fixture stays unchanged.

```sh
export FERRETDB_URI="${GRAFT_TEST_FERRETDB_URI:?}" DATABASE_URL="${GRAFT_TEST_DATABASE_URL:?}"
export GRAFT_SOURCE_PG="${GRAFT_TEST_SOURCE_PG:?}" GRAFT_READER=postgres
export GRAFT_WORKERS=4 GRAFT_PARTITIONS=32 GRAFT_BATCH_ROWS=5000 GRAFT_WIRE_STATS=true
go run ./deploy/seed -bulk-orders 5000000
go build -o ./graft .
./graft shop partorders orders _id:bigint customer:text qty:bigint paid:boolean
```

For the recovery drill, interrupt only this importer during copying. Check the committed ranges in the destination, then rerun the identical import command. A hard process kill tests abrupt failure. Ctrl+C requests a graceful stop.

```sql
SELECT part, copied, done, to_regclass('public.orders') AS published
FROM public.graft_ranges WHERE target='orders' ORDER BY part;
```

After publication, run the [independent fixture check](../deploy/seed/verify_test.go). It sorts rows by the mapped order number and regenerates each expected order. PostgreSQL may use temporary disk for the sort. The Go client checks one row at a time.

```sh
go test -v -count=1 -timeout=15m -run '^TestMigratedOrders$' ./deploy/seed \
  -args -graft.table=orders -graft.orders=5000000
```

On an Apple M5, Graft at `9bf4f1c` copied five million orders with 280 MB of raw BSON. FerretDB 1.24 and two PostgreSQL 16 instances shared a two-CPU Docker VM. We killed the importer after 1,030,000 committed rows. PostgreSQL still hid the target and retained four checkpoints.

| Step | Observed time |
|---|---:|
| Seed five million orders | 97.28 s |
| Start to interruption | About 12 s |
| Resume 3,970,000 rows, verify all five million and publish | 186.94 s |
| Separate fixture check | 7.42 s |

The resumed Go process peaked at 27.5 MiB resident memory. The 32 destination partitions including indexes used 1.37 GB. The independent check found no missing, duplicate or altered orders. The final table contained 2,500,000 paid orders and a quantity sum of 12,500,002,500,000. No range or parent checkpoints remained.

During the retry, the source held a write-blocking lock for at least 159 seconds. We sampled the transaction age once a second while the lock was granted. The importer made 20,000 `getMore` requests during verification. This single run used small documents and local storage.

## Restore after losing both database volumes

The [Go recovery test](../volume_loss_test.go) uses a new namespace on kind. It deletes only the database deployments it creates there. Their data lives on temporary `emptyDir` volumes. Keep the bucket outside those pods.

Use a kind cluster with kubectl access to create and delete namespaces, workloads, Services and Secrets, forward pod ports and run `pg_isready` inside the destination pod. Configure [S3 access](migrations.md#s3-snapshots) on the machine running Go. Use a disposable prefix. The test removes its namespace and leaves the snapshot under a unique prefix for inspection.

```sh
export GRAFT_TEST_KIND_CONTEXT=kind-graft-dev
export GRAFT_TEST_S3_URI=s3://my-test-bucket/recovery
go test -race -count=1 -timeout=15m -v -run '^TestKindVolumeLoss$' .
```

1. Seed 200,000 FerretDB orders. Copy them directly into PostgreSQL and hash a binary export ordered by ID.
2. Stage the same paused collection to S3. Delete FerretDB and both PostgreSQL deployments. Wait until no pods remain in the test namespace.
3. Start only the destination. Check that its PostgreSQL system identifier changed and that it has neither the orders table nor a checkpoint table.
4. Restore into eight partitions with four downloaders. Compare the row count and the SHA-256 digest of the ordered IDs, raw BSON, JSON text and mapped quantities.

The local run used FerretDB 1.24, PostgreSQL 16 and SeaweedFS on the same Mac. All 200,000 rows matched. This tests recovery from a completed snapshot after temporary volume loss. It does not cover losing the object store, the host or changes made after staging.

## Petabyte validation

One decimal petabyte is 1,000,000,000,000,000 bytes. These tests cover the address range and failure handling. We have not copied a full petabyte between databases.

| Test on the Apple M5 | What passed |
|---|---|
| [Full key range](../petabyte_test.go) | Four downloader goroutines delivered 119,209,290 consecutive keys in order, including a restart at chunk 524,289. The test took 65.23 s and peaked at 22.1 MiB resident memory. It moved keys only, so the time says nothing about payload throughput. |
| [Final chunk](../petabyte_test.go) | With a simulated prefix of 976,562,495,488 rows, the real restore path fetched the last 4,620,288 bytes of BSON through a local S3 fixture. PostgreSQL committed 4,512 rows and advanced the checkpoint. Graft detected the missing prefix and refused publication. |
| [Full stream](#large-snapshot-stream-on-a-mac) | The largest completed loopback transfer was 64 GiB of generated BSON per pass. |
| [Partitioned database](../partition.go) | PostgreSQL 16.16 accepted all 1,024 hash partitions with default lock settings. A 100,000-order copy populated every partition with 64 to 133 rows. The independent checker matched all rows. This measures layout capacity on a small dataset. |

Run from the repository root. Set `GRAFT_TEST_DATABASE_URL` to a disposable PostgreSQL database for the tail test. Without it, Go skips that test.

```sh
go test -timeout=15m -count=1 -v -run '^TestPetabytePlan$' . -graft.petabyte
GRAFT_TEST_DATABASE_URL="${GRAFT_TEST_DATABASE_URL:?}" go test -race -count=1 -v -run '^TestPetabyteTail$' .
```

For a full synthetic stream, the following command generates one petabyte, sends it through the local HTTP fixture, then reads and checks another petabyte. It can occupy a machine for days. The fixture regenerates objects on demand and does not persist them. Start with `-graft.snapshot-bytes=1078362112` to exercise the same partial final chunk.

```sh
go test -timeout=0 -count=1 -v -run '^TestSnapshotStream$' . -graft.snapshot-bytes=1000000000000000
```

A production claim still requires a persisted source, an independent object store and a PostgreSQL target sized for the raw data, JSON, indexes and WAL. Record verified bytes, wall time, failed attempts, recovered checkpoints and the independent destination comparison. Do not extrapolate throughput from the key walk.

## Run a database benchmark on Kubernetes

The [indexed Job](../deploy/scale.yaml) runs two pods at a time. Each index owns a different range of integer IDs. The [Go test](../database_scale_test.go) writes 1,024-byte BSON documents to FerretDB, runs Graft and reads every PostgreSQL row back. It regenerates each payload from its ID and checks the primary key, BSON bytes and total size.

Use disposable databases and a namespace with the [graft-connections Secret](../deploy/README.md). The source must allow collection creation and deletion in `graft_test`. The destination must allow table creation and deletion in `public`. On kind, build the test binary for the node architecture. Keep this image separate from the importer.

```sh
build=$(mktemp -d)
CGO_ENABLED=0 GOOS=linux go test -c -trimpath -o "$build/graft" .
docker build --load -f deploy/Dockerfile -t graft-scale:local "$build"
kind load docker-image graft-scale:local --name graft-dev
job=$(kubectl create -f deploy/scale.yaml -o name)
kubectl wait --for=condition=complete "$job" --timeout=15m
kubectl get "$job" -o json > "$build/job.json"
kubectl logs -l "job-name=${job#*/}" --tail=-1 |
  go run ./deploy/scalecheck "$build/job.json"
```

The default covers 64 MiB. Expect completed indexes `0-3` and `16777216` verified bytes per index. Count each successful index once. Use Job start and completion times for end-to-end throughput. The per-pod migration timer excludes seeding, independent verification and cleanup.

On kind with FerretDB 1.24 and PostgreSQL 16, we raised each shard to 64 MiB and deleted the pod for index 0 during its run. Kubernetes recorded one failed attempt and replaced it. All four indexes finished in 48 seconds, covering 262,144 unique IDs and 268,435,456 verified BSON bytes. The replacement regenerated the same range in a fresh collection. The original benchmark left a source collection behind. After adding SIGTERM handling, we repeated the deletion during a 64 MiB shard. The retry passed and the aborted attempt left no new collection. A hard kill or an expired grace period can still bypass cleanup.

### Local storage pilot

One 1 GiB shard on kind verified 1,048,576 rows. Migration took 145.67 seconds. The Job finished in 189 seconds including seeding, independent checks and cleanup. To repeat it, set both `completions` and `parallelism` to 1 and use `-graft.shard-bytes=1073741824`.

We sampled `pg_database_size(current_database())` about every three seconds. Peak growth above baseline was 1.64 GiB in the FerretDB backend and 2.80 GiB in the target. Each PostgreSQL instance also grew its WAL directory by 576 MiB, measured with `pg_ls_waldir()`. These samples can miss short peaks. A 16 KiB log-checking test overlapped the end of the run. Allow extra disk for WAL retention and concurrent attempts.

### Plan a cumulative petabyte

The [scale patch](../deploy/scale-petabyte.patch.yaml) prepares 100,000 indexed migrations of 10,000,000,000 BSON bytes each. That covers 976,562,500,000 different IDs in total. Each successful pod deletes its data. The run would measure cumulative traffic across independent tables. It cannot establish the capacity of a single petabyte table.

The Job starts suspended. Each index has two retries. If one index exhausts them, Kubernetes stops the Job. The default parallelism is two. Kubernetes 1.35 accepted the full plan in a server dry run. The full workload has not run.

Build the benchmark image above for your nodes and push it to your registry. Set `BENCH_IMAGE` to the image with its registry digest and `BENCH_NS` to a disposable namespace with the benchmark Secret. These commands render and validate both plans without creating either Job.

```sh
set -e
plans=$(mktemp -d)
kubectl patch --local -f deploy/scale.yaml \
  --patch-file deploy/scale-petabyte.patch.yaml -o yaml > "$plans/base.yaml"
kubectl set image --local -f "$plans/base.yaml" \
  benchmark="${BENCH_IMAGE:?}" -o yaml > "$plans/full.yaml"
kubectl patch --local -f "$plans/full.yaml" \
  -p '{"spec":{"completions":1,"parallelism":1}}' -o yaml > "$plans/pilot.yaml"
for plan in pilot full; do
  kubectl -n "${BENCH_NS:?}" create --dry-run=server -f "$plans/$plan.yaml"
done
```

On the dedicated cluster, start with one 10 GB shard. Check both databases, free disk, WAL retention and elapsed time before choosing parallelism and a pod timeout for the full run. A dry run cannot check the Secret contents, image pull or available capacity.

```sh
job=$(kubectl -n "$BENCH_NS" create -f "$plans/pilot.yaml" -o name)
kubectl -n "$BENCH_NS" patch "$job" -p '{"spec":{"suspend":false}}'
kubectl -n "$BENCH_NS" get "$job" -o jsonpath='{.metadata.uid}{" "}{.status}'
```

After the pilot passes, use the same commands with `full.yaml` on the provisioned cluster. Archive logs throughout the run. Keep the Job UID, image digest, failed attempts, start and completion times. Require `Complete=True`, no failed indexes and `completedIndexes=0-99999`. Export the benchmark container logs as plain text, one message per line, to `shards.log`. Keep only this Job's logs. Pods can disappear before the run finishes.

```sh
kubectl -n "$BENCH_NS" get "$job" -o json > "$plans/job.json"
go run ./deploy/scalecheck "$plans/job.json" < shards.log
```

[Scalecheck](../deploy/scalecheck/main.go) checks completion, Job UID, index coverage, row counts and byte totals. It counts repeated results once. For the full plan, require `indexes=100000 verified_bytes=1000000000000000 rows=976562500000`. We tested the checker with four live indexes and separately with 100,000 synthetic records. Discard the isolated databases after the run.

## Large snapshot stream on a Mac

Use [TestSnapshotStream](../snapshot_stream_test.go) to exercise the S3 client with more data than fits in memory. Run from the repository root. The size is in GiB of BSON per pass.

```sh
lab=$(mktemp -d)
go test -c -o "$lab/stream" .
/usr/bin/time -l "$lab/stream" -test.v -test.run '^TestSnapshotStream$' \
  -test.timeout=15m -graft.snapshot-gib=64
```

The test generates 1 KiB documents with sequential 64-bit IDs and a zero-filled payload. Four upload workers send 8 MiB chunks to a local HTTP server through the AWS SDK. The server checks each upload against bytes generated from its object key, then discards it. After publication, four downloads read regenerated chunks. Graft checks each chunk, the order of every ID and the final manifest digest.

On an Apple M5 with 16 GiB RAM and Go 1.27.4, one 64 GiB run at `db718df` staged 67,108,864 documents in 8,192 chunks in 34.53 seconds. Reading and verifying them took 34.99 seconds. Peak resident memory for the client and server together was 178.8 MiB. The ordered SHA-256 digest was `53f8a602386da3b844f2871b4d2f27c466f361842541a50548b54b27478fd1b2`.

This exercises the snapshot format and transfer code over loopback. It excludes database I/O, persistent object storage and cloud network latency. Use the [volume recovery test](#restore-after-losing-both-database-volumes) to check a persisted restore.

### Reusing verified chunk digests

The downloader hashes each chunk and compares it with the stored checksum. The verifier now feeds that computed digest into the manifest check in chunk order. This saves one full hash per chunk during verification. Graft still downloads each chunk again after copying.

On the M5, we ran the stream test above with `-graft.snapshot-gib=4` three times per build, alternating which build ran first in each pair. Median read and verification time fell from 2.282 seconds at `9d69845` to 1.997 seconds at `5f35c91`. All six runs produced the same digest. This measures loopback verification only.

We also swapped two intact chunks in a three-chunk SeaweedFS snapshot. Both checksums passed individually. Graft rejected the order, kept 320,000 rows in staging and left the target hidden. After restoring the original objects, Graft resumed at chunk 3, verified all rows and published. The [independent checker](../deploy/seed/verify_test.go) matched every typed ID, BSON document, JSON value and mapped column. Run `go test -race -run '^TestSnapshotRejectsReorderedChunks$' .` for the in-memory order check.

## S3 chunk memory

Run `go test -run '^$' -bench '^BenchmarkSnapshotChunk$' -benchmem -count=3`. The benchmark sends one 8 MiB chunk through the AWS SDK to a local HTTP test server. Staging packs 1,024 fixed-size documents and writes the manifest. Reading fetches one object with a known length and checks its digest.

| Operation | Allocated MB before | Allocated MB after | Time before | Time after |
|---|---:|---:|---:|---:|
| Stage | 45.172 | 8.625 | 13.48 ms | 10.95 ms |
| Read | 17.121 | 8.442 | 7.11 ms | 6.65 ms |

These are Apple M5 medians from three runs at `94af222` and `93c35ed`. Allocated MB counts all Go allocations per operation, including the test server. Peak memory, network speed and database work require separate measurements.

To test failed exports without a bucket, run this from the repository root.

```sh
go test -race -count=100 -timeout=90s -run '^TestSnapshot(SourceFailureCancelsUpload|ShortReadSkipsFinalChunk|UploadAfterGap)$' .
```

The tests disconnect the source while an S3 request is stalled, end a scan before the expected row count and retry uploads across a gap. A failed scan cancels pending requests and leaves no new manifest. Completed chunks can remain for a retry.

For a real round trip, set the FerretDB and destination test URLs above. Set `GRAFT_TEST_S3_URI` to a disposable S3 prefix with read and write access. Run `go test -count=1 -v -run '^TestSnapshot(RoundTrip|ChunkBoundaries)$'`. The tests leave objects under unique prefixes. Use a bucket lifecycle rule to expire them.

## S3 staging requests

We staged 96,000 orders from FerretDB 1.24 to SeaweedFS on an Apple M5. Each fresh prefix received 13 chunks of BSON and one manifest. A local Go proxy counted requests and optionally delayed each GET and PUT by 150 ms. Each row shows three runs with alternating builds.

| Delay per request | Build | GETs per run | PUTs per run | Median staging time |
|---|---|---:|---:|---:|
| None | `fce3af2` | 13 | 14 | 4.746 s |
| None | `07de965` | 1 | 14 | 4.502 s |
| 150 ms | `fce3af2` | 13 | 14 | 5.414 s |
| 150 ms | `07de965` | 2 | 14 | 5.022 s |

Up to four readers can check for existing chunks before the first missing key returns. Further uploads use conditional writes. The time ranges overlapped, so the clearest gain was fewer requests.

All 12 runs produced the same ordered digest. We staged one prefix again, restored it and compared every ID, BSON document, JSON value and mapped quantity with the previous build's restore. All rows matched. In a separate run, we placed different bytes at chunk 12 in an otherwise empty prefix. Graft refused the conflict, preserved the object and wrote no manifest.

Run `go test -race -run '^TestSnapshotUploadAfterGap$' .` to check the request sequence with a local HTTP server.

## Verified S3 restore

Set `GRAFT_BENCH_S3_URI` to an existing [staged snapshot](migrations.md#s3-snapshots) and `GRAFT_TEST_DATABASE_URL` to a disposable PostgreSQL database. The benchmark reads the snapshot twice, verifies the destination and publishes it. It drops its generated table and removes the receipt outside the timer.

```sh
go test -run '^$' -bench '^BenchmarkSnapshotRestore$' -benchtime=1x -count=7 -benchmem
```

On an Apple M5, local Linux arm64 containers shared two CPUs. SeaweedFS served 80,000 synthetic orders over HTTPS in 11 chunks (89.2 MB of BSON). PostgreSQL 16 stored the ID, JSON and original BSON. We alternated the builds and ran seven restores each after a warm-up.

| Download strategy | Median time | Verified docs/s | Range |
|---|---:|---:|---:|
| Wait for each commit | 2.749 s | 29,103 | 2.402–3.255 s |
| Read one chunk ahead | 2.565 s | 31,185 | 2.417–3.417 s |

The median improved by 7% in documents per second. The run times overlap. Measure against your own network, storage and row sizes before sizing a deployment.

We killed a restore process after 7,523 rows had committed. The target remained hidden. The retry resumed at chunk 1 and published 80,000 unique IDs with no checkpoint left. To test a missing middle chunk separately, set `GRAFT_TEST_S3_URI` to a disposable writable prefix and run `go test -v -count=1 -run '^TestRestoreMissingChunkResume$'` with the same test database.

### Concurrent S3 downloads

We also stalled the second of three downloads after the HTTP headers arrived. With SeaweedFS, eight PostgreSQL partitions and `GRAFT_S3_TIMEOUT=1s`, Graft stopped with one row committed and the target hidden. On retry it copied chunks 1 and 2, then read all three chunks for verification. PostgreSQL held three unique IDs and no checkpoint. Run `go test -race -run '^TestStalledObjectTransfer$' .` to check the upload and download deadlines locally.

Try four downloads when the restore spends time waiting for the object store. Keep one when memory is tight. The writer commits chunks in order, and verification reads the snapshot again in the same order.

On an Apple M5, we staged 96,000 orders from FerretDB 1.24 to local SeaweedFS. Each order had an integer ID, a quantity and a 1 KiB string. The snapshot held 102,336,000 BSON bytes in 13 chunks. We ran the restore CLI against PostgreSQL 16, mapping `qty:bigint`. For the delayed runs a local Go proxy waited 150 ms before forwarding each chunk GET. This simulates latency only.

| Connection | Downloads | Median time | Verified docs/s | Median peak RSS |
|---|---|---:|---:|---:|
| Local | Previous build (`35bad45`) | 1.24 s | 77,419 | 78.9 MiB |
| Local | 1 | 1.18 s | 81,356 | 79.2 MiB |
| Local | 4 | 1.09 s | 88,073 | 127.7 MiB |
| Delayed | Previous build (`35bad45`) | 4.76 s | 20,168 | 61.9 MiB |
| Delayed | 1 | 4.37 s | 21,968 | 61.9 MiB |
| Delayed | 4 | 1.72 s | 55,814 | 100.4 MiB |

Each row summarizes three runs. The previous build downloaded ahead only during copying. The current build also downloads ahead during verification. We measured elapsed time and peak resident memory with macOS `/usr/bin/time -l`. A separate full join against the previous build's restore found zero differences across all 18 runs in IDs, BSON, JSON text and quantity.

To compare download counts on your own snapshot, use the test variables from [Verified S3 restore](#verified-s3-restore). The Go benchmark omits CLI startup and column mappings.

```sh
for n in 1 4; do
  GRAFT_S3_DOWNLOADS=$n go test -run '^$' -bench '^BenchmarkSnapshotRestore$' -benchtime=1x -count=3
done
```

### Partitioned S3 restore

Use partitions when a single PostgreSQL table would grow too large. The ordinary table was fastest for this local sample. Graft still uses one writer for the whole restore.

On an Apple M5, we staged 250,000 orders from FerretDB 1.24 into two SeaweedFS objects plus a manifest. The orders contained 14 MB of BSON. Each timed CLI run created a fresh PostgreSQL 16.16 table, copied the data, verified every row and published the result. We alternated layouts and builds.

| Destination | Three runs (s) | Median (s) | Verified docs/s |
|---|---:|---:|---:|
| Ordinary table | 1.307, 1.855, 1.286 | 1.307 | 191,278 |
| 8 partitions | 1.575, 1.791, 1.817 | 1.791 | 139,587 |
| 128 partitions | 3.134, 2.640, 2.004 | 2.640 | 94,697 |
| 128 partitions before query change (`a39a483`) | 17.819, 13.558, 14.061 | 14.061 | 17,780 |

The old query checked a batch of IDs against every partition. The new query lets PostgreSQL look up each ID in its own partition and skips just-in-time compilation during verification. Outside the timer, a full join against an ordinary restore from `fbd4d0b` found zero differences in IDs, BSON, JSON text or mapped quantities across all 12 runs.

To repeat on disposable databases, set `FERRETDB_URI`, `DATABASE_URL` and the [S3 settings](migrations.md#s3-snapshots). Use a fresh bucket prefix and table names for each experiment.

```sh
go build -o ./graft .
go run ./deploy/seed -bulk-orders 250000
./graft --stage-s3 shop partorders "${GRAFT_BENCH_S3_URI:?}"
for n in 1 8 128; do
  time GRAFT_PARTITIONS=$n ./graft --restore-s3 "$GRAFT_BENCH_S3_URI" "orders_$n" qty:bigint
done
```

## Oplog SQL replay

Run `go test -v -count=1 -run '^TestOplog' .` with `psql` installed and `GRAFT_TEST_DATABASE_URL` pointing to a disposable PostgreSQL database. The [CLI example](migrations.md#replay-an-oplog-file) covers inserts, updates, unsets and deletes.

The [One2N sample](https://github.com/one2nc/mongo-oplog-to-sql/blob/main/example-input.json) had 16 events and left six students and seven employees. The sample updates `Age` while keeping `age` intact. We compared all 13 rows with the source events, including nested arrays and objects.

For the throughput test, we generated one million inserts into `bench.orders`. For each integer `i` from 0 through 999,999, the document had `_id=i`, `qty=i+1` and `paid=true` for even IDs. Each script ran three times with `psql -Xq -f` inside a PostgreSQL 16 container on the Apple M5. Each run used an empty target schema.

| Version | Script size | PostgreSQL times | Median inserts/s |
|---|---:|---|---:|
| One statement per event (`e565b23`) | 81.28 MB | 18.76, 21.81, 11.99 s | 53,305 |
| Grouped inserts (`f3e6f67`) | 24.34 MB | 2.97, 2.73, 2.47 s | 366,300 |

These timings exclude parsing, file transfer and comparison. All runs produced one million distinct IDs and a quantity sum of 500,000,500,000. A full join of the first pair found zero differences. Generating the grouped script took 1.33 seconds in one run and peaked at 21.5 MiB resident memory.

Graft groups up to 1,000 adjacent inserts with matching columns. It starts a new batch when another row would push the combined value lists over 1 MiB. A large individual row stays intact. A schema change, update, delete or different insert shape ends the batch. Interleaved workloads may see much smaller gains.

### One2N and Graft on identical events

We built the [One2N Go reference CLI](https://github.com/one2nc/mongo-oplog-to-sql/tree/6e85931107adca97aca11fb6574b807b937bf505) without modifications and ran its default concurrent file mode. Each CLI read the same 100,000 inserts into `bench.orders`. Each generated script ran against an empty schema on PostgreSQL 16.16. We checked all IDs and fields after loading.

| Build | Matching rows in three runs | Median generation | Median SQL replay |
|---|---|---:|---:|
| One2N `6e85931` | 99,902 / 99,925 / 99,935 | 0.18 s | 1.66 s, incomplete |
| Graft `e565b23`, individual inserts | 100,000 / 100,000 / 100,000 | 0.14 s | 2.16 s |
| Graft `d4eb35e`, grouped inserts | 100,000 / 100,000 / 100,000 | 0.14 s | 0.38 s |

One2N returned success in all three runs, but each output file was missing trailing inserts. Those times do not represent completed migrations. This observation applies to the tested file mode and revision. It does not measure One2N's live database writer.

To reproduce, generate one JSON array with this Go loop. Use a buffered writer `w` and flush it after the loop.

```go
fmt.Fprintln(w, "[")
for i := range 100000 {
    if i > 0 {
        fmt.Fprintln(w, ",")
    }
    fmt.Fprintf(w, `{"ns":"bench.orders","op":"i","o":{"_id":"%024x","customer":"Ada","qty":%d,"paid":%t}}`, i, i+1, i%2 == 0)
}
fmt.Fprintln(w, "]")
```

Build One2N with `go build -o ref ./cmd/oplog-parser` in its checkout. Use an empty `.env`, an `out` directory and a fresh filename each time because the writer appends. Run `./ref -f orders.json -o run.sql` and `./graft --oplog-sql < orders.json > graft.sql`. We redirected diagnostic output away from the terminal. Run `psql -Xq -v ON_ERROR_STOP=1 -1 -f out/bench_run.sql` for One2N. Omit `-1` for Graft because its script includes a transaction. Use a fresh destination for each script. Timing started after copying each file into the database container and excluded this check.

```sql
SELECT count(*) FILTER (WHERE customer='Ada' AND paid=(i%2=0) AND qty=i+1) AS matching,
       (SELECT count(*) FROM bench.orders) AS loaded
FROM generate_series(0,99999) i
LEFT JOIN bench.orders o ON o._id=lpad(to_hex(i),24,'0');
```

For a live FerretDB collection, use the [Sling comparison](#graft-and-sling-on-the-same-collection). It includes database reads, writes and CLI startup, so its timings are separate from oplog replay.

### Nested updates

We captured 108 updates from a MongoDB 8 replica set. After each update, we compared the PostgreSQL 16 row with the document read from MongoDB. All 108 matched, including edits inside arrays, sparse writes and nested field removals.

For a separate test, we inserted an array containing 0 through 19,999, changed index 10,000 to -1 and set index 20,001 to 30. We checked all 20,002 positions, including the null at index 20,000.

| PostgreSQL replay on Apple M5 | Three runs (ms) | Median (ms) |
|---|---:|---:|
| Read each index separately (`6d7d99e`) | 1,469 / 1,394 / 1,347 | 1,394 |
| Read the array once | 58 / 66 / 63 | 63 |

Each run includes starting psql, creating the table, inserting the row, applying the update, reading the result and rolling back. It excludes script generation. PostgreSQL still rewrites the array, so the cost depends on its size.
