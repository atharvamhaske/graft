<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/brand/horizontal-reversed.svg">
  <img src="assets/brand/horizontal.svg" width="180" alt="Graft">
</picture>

[Website](https://graft-db.pages.dev/) · [Replay a failed migration](https://graft-db.pages.dev/pilot) · [Quickstart](docs/lab.md) · [Documentation](docs/README.md) · [Dashboard routes](#dashboard-routes) · [Install with Helm](docs/helm.md) · [Operator](operator/README.md) · [Benchmarks](#performance)

Graft copies one FerretDB collection into a new PostgreSQL table. It keeps the original BSON and a JSON copy. You choose which fields get SQL columns. Direct copies and S3 restores check every row before the table appears.

## Graft Pilot

[Graft Pilot](pilot/README.md) is the Hack-mas entry. It uses Graft to rehearse a migration on a disposable copy. A trigger changed order 42’s quantity from 3 to 4. Graft blocked publication. After a Sprite restore, all 1,000 orders matched.

[Watch the 54s replay](https://graft-db.pages.dev/evidence/pilot-walkthrough.mp4) · [Explore the run](https://graft-db.pages.dev/pilot#audit) · [Pinecone receipts](site/public/evidence/7a74gb7zcgpimnax.json) · [Run locally](pilot/README.md#reproduce-locally)

[![Pilot dashboard with run history, recovery timings and verification results](assets/pilot-dashboard.png)](https://graft-db.pages.dev/pilot#run)

## How Graft moves data

![Direct copy and S3 snapshot paths](docs/graft.png)

[Edit in Excalidraw](docs/graft.excalidraw) · [Read about recovery](docs/HLD.md)

## Copy a collection

Set `FERRETDB_URI` and `DATABASE_URL`. Pause writes to the collection until the command finishes.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean
```

This copies `shop.orders` to `public.orders_import`. Graft never replaces an existing table. See the [migration guide](docs/migrations.md) for field types and permissions.

## Try it locally

The [Tilt lab](docs/lab.md) starts FerretDB, PostgreSQL and the [Kubernetes operator](operator/README.md) on a disposable kind cluster. It includes four orders, 10 users and 200 todos.

With Tilt running, use the same kubeconfig to [run a sample](docs/lab.md#run-the-samples) or open the [dashboard](#dashboard-routes).

## Migration paths

| Path | When to use it |
|---|---|
| [FerretDB → PostgreSQL](docs/migrations.md#run-the-cli) | Both databases are reachable. Pause writes until verification finishes. |
| [FerretDB → SQL file](docs/migrations.md#export-a-postgresql-script) | Move a paused collection with a script you can inspect and load with `psql`. |
| [Oplog JSON → SQL](docs/migrations.md#replay-an-oplog-file) | Replay an ordered JSON array of inserts, updates and deletes into new tables. |
| [FerretDB → S3](docs/migrations.md#s3-snapshots) | Stage a snapshot while writes are paused. |
| [S3 → PostgreSQL](docs/migrations.md#s3-snapshots) | Restore to an ordinary or partitioned table from the CLI. The [dashboard](docs/dashboard.md#restore-a-snapshot) creates an ordinary table. |

### Copy options

- <a name="resume-a-paused-snapshot"></a>[Resume after a crash](docs/migrations.md#resume-a-paused-snapshot) with batch checkpoints.
- <a name="partitioned-destination"></a>[Partition the table](docs/migrations.md#partitioned-destination) by ID.
- <a name="experimental-online-copy"></a>[Capture changes during a copy](docs/migrations.md#experimental-online-copy) on PostgreSQL-backed FerretDB 1.24. Final verification blocks writes.
- [Split the copy across goroutines](docs/migrations.md#parallel-copy) or [Kubernetes pods](operator/README.md#distributed-copy).

## Dashboard routes

Run `go run ./cmd/dashboard` from the repository root. The default address is [http://127.0.0.1:8080](http://127.0.0.1:8080/). The dashboard uses your kubectl credentials.

| Method | Path | Result |
|---|---|---|
| GET | [`/`](docs/dashboard.md#dashboard-views) | Overview, Migrations, Snapshots, [Recovery](docs/dashboard.md#recover-data) and Retries share one URL. |
| GET | [`/api/overview`](docs/dashboard.md#read-migration-status) | JSON with the context, namespace, migrations, Job times and pod attempts. Check `Error` even on HTTP 200. |
| POST | [`/launch`](docs/dashboard.md#launch-a-sample) | Apply the `orders` or `jsonplaceholder` sample. Redirects to `/?applied=1`. |
| POST | [`/restore`](docs/dashboard.md#restore-a-snapshot) | Request a new table from a completed S3 stage. Redirects to `/?restored=1`. |

GET routes also accept HEAD. The [static files](docs/dashboard.md#static-files) include `/_next/static/*`, `/logo.svg`, `/graft.svg` and `/Geist-LICENSE.txt`.

Both [POST examples](docs/dashboard.md#write-requests) use form data and the exact local origin. A redirect confirms submission. Wait for `Succeeded` before querying the table.

[HTTP errors](docs/dashboard.md#troubleshooting) · [Kubernetes API](docs/dashboard.md#kubernetes-api) · [GraftMigration schema](operator/crd.yaml)

## Performance

One operation copies and verifies one document. These are medians from three runs of 30,000 documents on an Apple M5.

| Verification | Copy workers | Ops/s | Time | Speedup |
|---|---:|---:|---:|---:|
| Sequential | 1 | 10,653 | 2.816 s | 1.00× |
| Pipelined | 1 | 11,076 | 2.709 s | 1.04× |
| Pipelined | 2 | 11,467 | 2.616 s | 1.08× |
| Pipelined | 4 | 12,005 | 2.499 s | 1.13× |
| Pipelined | 8 | 11,843 | 2.533 s | 1.11× |

Sequential verification does each step in order. Pipelining lets Graft prepare the next checks while PostgreSQL runs earlier ones. Four workers were fastest here, about 13% ahead of the sequential run. [Reproduce the benchmark](docs/benchmarks.md#sequential-vs-concurrent-on-apple-m5).

[One2N vs Graft](docs/benchmarks.md#one2n-and-graft-on-identical-events) · [Sling vs Graft](docs/benchmarks.md#graft-and-sling-on-the-same-collection) · [Five-million-order restart](docs/benchmarks.md#five-million-orders-with-a-forced-restart)

[Run the Kubernetes database benchmark](docs/benchmarks.md#run-a-database-benchmark-on-kubernetes) to check real transfers across pods. [Petabyte validation](docs/benchmarks.md#petabyte-validation) covered every chunk key and a partial restore at the final offset. The largest completed synthetic transfer was [64 GiB per pass](docs/benchmarks.md#large-snapshot-stream-on-a-mac).

## Documentation

[Browse all guides](docs/README.md) · [Deploy on premises, GKE or EKS](docs/deployment.md) · [Recover a migration](docs/README.md#recover-a-migration) · [WAL and ACID](docs/HLD.md#wal-and-source-changes) · [Tests and benchmarks](docs/benchmarks.md)

[Brand kit](assets/brand)
