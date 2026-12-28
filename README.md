<img src="assets/icon.svg" width="64" height="64" alt="">

# Graft

Migrate a FerretDB collection to a new PostgreSQL table. Graft keeps the original BSON and canonical Extended JSON, maps selected fields to SQL columns and verifies every row before publishing.

[Migration guide](docs/migrations.md) · [Kubernetes operator](operator/README.md) · [Benchmarks](docs/benchmarks.md) · [Architecture](docs/HLD.md) · [Excalidraw](docs/graft.excalidraw)

## Run the CLI

Set `FERRETDB_URI` and `DATABASE_URL`. Pause source writes until verification finishes. This example copies `shop.orders` to `public.orders_import`.

```sh
go run . shop orders orders_import customer:text qty:bigint paid:boolean
```

Graft refuses to replace an existing table. See [field types, permissions and verification](docs/migrations.md#run-the-cli).

## Quick start with Tilt

Install Go, Docker with Buildx, kind, kubectl, OpenSSL and Tilt. Use a dedicated disposable cluster.

```sh
export KUBECONFIG="$(mktemp -d)/config"
kind create cluster --name graft-dev --kubeconfig "$KUBECONFIG"
tilt up
```

In another terminal, run `tilt trigger migrate-orders` for four sample orders or `tilt trigger eval-jsonplaceholder` to check 210 users and todos. See the [local lab](docs/lab.md) for setup, cleanup and learning exercises.

## Local dashboard

With Tilt running, use the same kubeconfig and run `go run ./cmd/dashboard`. Open [the dashboard](http://127.0.0.1:8080) to inspect migrations and launch samples with your kubectl permissions.

Go embeds the Next.js static export. Rebuild UI changes with `(cd cmd/dashboard && npm ci && npm run build)`.

## Migration options

- <a name="resume-a-paused-snapshot"></a>[Resume a paused snapshot](docs/migrations.md#resume-a-paused-snapshot) with transactional batch checkpoints.
- <a name="partitioned-destination"></a>[Partition the destination](docs/migrations.md#partitioned-destination) by ID across up to 1,024 PostgreSQL partitions.
- <a name="experimental-online-copy"></a>[Capture changes during the copy](docs/migrations.md#experimental-online-copy) on FerretDB 1.24 with PostgreSQL. Final verification blocks writes.
- <a name="s3-snapshots"></a>[Stage and restore through S3](docs/migrations.md#s3-snapshots) from the CLI or [separate operator Jobs](operator/README.md#s3-snapshots).
- [Split work across pods](docs/migrations.md#distributed-copy) or [deploy on your own cluster](docs/deployment.md).

## Sequential vs concurrent on Apple M5

On 30,000 mixed documents, sequential copy and verification reached 10,653 documents/s. Four copy workers with pipelined verification reached 12,005 documents/s. These are local medians across three runs per configuration.

[Reproduce the measurements](docs/benchmarks.md#sequential-vs-concurrent-on-apple-m5) · [Run the GeoNames benchmark](docs/benchmarks.md#geonames-open-data) · [Run tests](docs/benchmarks.md#checks)
