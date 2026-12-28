<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/brand/horizontal-reversed.svg">
  <img src="assets/brand/horizontal.svg" width="180" alt="Graft">
</picture>

Graft copies one FerretDB collection into a new PostgreSQL table. It keeps the original BSON and a JSON copy. You choose which fields get SQL columns. Graft checks every row before the table appears.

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

## Copy options

- <a name="resume-a-paused-snapshot"></a>[Resume after a crash](docs/migrations.md#resume-a-paused-snapshot) with batch checkpoints.
- <a name="partitioned-destination"></a>[Partition the table](docs/migrations.md#partitioned-destination) by ID.
- <a name="experimental-online-copy"></a>[Capture changes during a copy](docs/migrations.md#experimental-online-copy) on PostgreSQL-backed FerretDB 1.24. Final verification blocks writes.
- <a name="s3-snapshots"></a>[Transfer a snapshot through S3](docs/migrations.md#s3-snapshots) when the databases run on separate networks.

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

[Deployment guide](docs/deployment.md) · [Brand kit](assets/brand)
