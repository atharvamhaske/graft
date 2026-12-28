# Local Kubernetes lab

## Quick start with Tilt

Install Go, Docker with Buildx, kind, kubectl, OpenSSL and Tilt. From the repository root, use a dedicated local cluster.

```sh
export KUBECONFIG="$(mktemp -d)/config"
kind create cluster --name graft-dev --kubeconfig "$KUBECONFIG"
tilt up
```

For an existing `graft-dev` cluster, use `kind export kubeconfig --name graft-dev --kubeconfig "$KUBECONFIG"` in place of the create command. Keep the same kubeconfig for subsequent commands.

Tilt builds the Go importer, operator and seeder, generates a local Secret, installs the CRD and starts FerretDB 1.24 with separate PostgreSQL 16 source and target databases. Local ports are 27018 for FerretDB and 5433 for PostgreSQL. In Tilt, trigger `migrate-orders` or run `tilt trigger migrate-orders` in a second terminal. Expect four rows from `orders_managed`. Triggering again displays the same completed migration. For distributed jobs see the [operator guide](../operator/README.md).

The seed job also loads 10 users and 200 todos from the [pinned JSONPlaceholder fixture](../operator/testdata/jsonplaceholder.json) into FerretDB. It checks each document and fails if an existing ID has different data. No dataset download is required.

Run `tilt trigger eval-jsonplaceholder` after startup to migrate both collections and check every PostgreSQL row against the fixture. Subsequent triggers recheck the completed tables. Use a fresh lab for a new migration.

Stop Tilt with Ctrl+C. Run `tilt down` to remove the stack, including the cluster-wide CRD and all GraftMigration resources. Database storage is disposable and lost on pod replacement. Use this cluster only for the lab.

## Local dashboard

With Tilt running, use the same kubeconfig from the repository root and run `go run ./cmd/dashboard`. Open [the console](http://127.0.0.1:8080). Search migrations, expand a run for Job and pod details, or enable ten-second refresh. Run sample applies the orders or JSONPlaceholder manifests with your kubectl permissions. The console binds to loopback. Keep it local and use the disposable cluster for sample launches.

The Go binary embeds a Next.js static export. After changing the UI, rebuild with `(cd cmd/dashboard && npm ci && npm run build)`.

## How the copy works

One worker reads a collection in ID order. With four workers, each gets a different section. Each saves its place after a batch commits. Sharing a busy disk can limit the speedup. All workers must finish before one coordinator checks the whole copy and makes it visible.

For a learning exercise, use the [Go TDD series](https://www.youtube.com/playlist?list=PLMrAF6rR54XqjzAAHFyEVvq-1TpFe4A5w) alongside [One2N’s oplog exercise](https://one2n.io/go-bootcamp/go-projects/mongodb-oplog-to-sql-parser/mongodb-oplog-to-sql-parser-exercise). Trace a field update from BSON to SQL in the exercise. In Graft, follow the changed ID through [capture and replay](../capture.go) to see how multiple edits become one final row.
