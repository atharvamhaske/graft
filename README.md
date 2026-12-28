<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/brand/horizontal-reversed.svg">
  <img src="assets/brand/horizontal.svg" width="180" alt="Graft">
</picture>

[Quickstart](docs/lab.md) · [Migration guide](docs/migrations.md) · [Dashboard routes](#dashboard-routes) · [Kubernetes](operator/README.md) · [Benchmarks](#performance)

Graft copies one FerretDB collection into a new PostgreSQL table. It keeps the original BSON and a JSON copy. You choose which fields get SQL columns. Direct copies and S3 restores check every row before the table appears.

<details>
<summary>How data moves from FerretDB to PostgreSQL</summary>

![Direct copy and S3 snapshot paths](docs/graft.svg)

[Edit in Excalidraw](docs/graft.excalidraw) · [Read about recovery](docs/HLD.md)

</details>

## Copy a collection

Set `FERRETDB_URI` and `DATABASE_URL`. Pause writes to the collection until the command finishes.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean
```

This copies `shop.orders` to `public.orders_import`. Graft never replaces an existing table. See the [migration guide](docs/migrations.md) for field types and permissions.

## Try it locally

The [Tilt lab](docs/lab.md) starts FerretDB, PostgreSQL and the [Kubernetes operator](operator/README.md) on a disposable kind cluster. It includes four orders, 10 users and 200 todos.

With Tilt running, use the same kubeconfig and run `go run ./cmd/dashboard`. Open the [local dashboard](http://127.0.0.1:8080) to start a sample or check a migration.

## Migration paths

| Path | When to use it |
|---|---|
| [FerretDB → PostgreSQL](docs/migrations.md#run-the-cli) | Both databases are reachable. Pause writes until verification finishes. |
| [FerretDB → SQL file](docs/migrations.md#export-a-postgresql-script) | Move a paused collection with a script you can inspect and load with `psql`. |
| [Oplog JSON → SQL](docs/migrations.md#replay-an-oplog-file) | Replay an ordered JSON array of inserts, updates and deletes into new tables. |
| [FerretDB → S3](docs/migrations.md#s3-snapshots) | Stage a snapshot while writes are paused. |
| [S3 → PostgreSQL](docs/dashboard.md#restore-a-snapshot) | Restore a completed snapshot into a new table without connecting to FerretDB. |

### Copy options

- <a name="resume-a-paused-snapshot"></a>[Resume after a crash](docs/migrations.md#resume-a-paused-snapshot) with batch checkpoints.
- <a name="partitioned-destination"></a>[Partition the table](docs/migrations.md#partitioned-destination) by ID.
- <a name="experimental-online-copy"></a>[Capture changes during a copy](docs/migrations.md#experimental-online-copy) on PostgreSQL-backed FerretDB 1.24. Final verification blocks writes.
- [Split the copy across goroutines](docs/migrations.md#parallel-copy) or [Kubernetes pods](operator/README.md#distributed-copy).

## Dashboard routes

| Method | Route | Purpose |
|---|---|---|
| GET | [`/`](http://127.0.0.1:8080/) | Open Overview, Migrations, Snapshots and Retries in one page. |
| GET | [`/api/overview`](http://127.0.0.1:8080/api/overview) | Read migration status, Job times and pod attempts as JSON. |
| POST | [`/launch`](docs/dashboard.md#launch-a-sample) | Apply the orders or JSONPlaceholder sample in the Tilt lab. |
| POST | [`/restore`](docs/dashboard.md#restore-a-snapshot) | Request a new PostgreSQL table from a successful S3 stage. |

The [dashboard guide](docs/dashboard.md) covers form fields, permissions and error responses. Keep the server on loopback. It uses your kubectl credentials.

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

## Documentation

| I want to… | Guides |
|---|---|
| Try Graft | [Tilt lab](docs/lab.md) · [Sample data](operator/README.md#jsonplaceholder-evaluation) · [Single Job on kind](deploy/README.md) |
| Deploy it | [On-premises, GKE and EKS](docs/deployment.md) · [Operator](operator/README.md) · <a name="s3-snapshots"></a>[S3 setup](operator/README.md#s3-snapshots) |
| Understand recovery | [Architecture](docs/HLD.md) · [WAL and ACID](docs/HLD.md#wal-and-source-changes) · [Lost commit acknowledgement](operator/README.md#lost-acknowledgement-after-commit) |
| Test at scale | [Wire diagnostics](docs/migrations.md#wire-diagnostics) · [Benchmarks](docs/benchmarks.md) · [Million-row recovery drill](docs/benchmarks.md#one-million-orders-on-kind) |

[Brand kit](assets/brand)
