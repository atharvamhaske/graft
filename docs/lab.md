# Local Kubernetes lab

Tilt installs its own operator. For an existing cluster, see [Helm installation](helm.md).

## Quick start with Tilt

Install Go, Docker with Buildx, kind, kubectl, OpenSSL and Tilt. Run these commands from the repository root in a dedicated lab. Replacing a database pod erases its data.

```sh
export KUBECONFIG="$(mktemp -d)/config"
kind create cluster --name graft-dev --kubeconfig "$KUBECONFIG"
echo "$KUBECONFIG"
tilt up
```

If `graft-dev` already exists, replace the create command with `kind export kubeconfig --name graft-dev --kubeconfig "$KUBECONFIG"`.

Tilt builds the Go importer, operator and seeder. It creates a local Secret and installs the GraftMigration resource definition. FerretDB 1.24 uses one PostgreSQL 16 database for storage. Graft copies data into a separate PostgreSQL 16 database.

| Local port | Service |
|---|---|
| 27018 | FerretDB |
| 5433 | Destination PostgreSQL |

## Run the samples

In a second terminal, set `KUBECONFIG` to the path printed above. Wait for the seed Job to finish, then run either command.

```sh
tilt trigger migrate-orders
tilt trigger eval-jsonplaceholder
```

The first command prints four rows from `orders_managed`. The second copies 10 users and 200 todos, then checks each SQL row against the [bundled JSONPlaceholder data](../operator/testdata/jsonplaceholder.json). The seeder refuses to overwrite an existing ID with different data.

Repeating a command checks or displays the existing tables. Start a fresh lab to repeat the migration.

## Local dashboard

Run `go run ./cmd/dashboard` from the repository root with the same kubeconfig. Open the [dashboard](http://127.0.0.1:8080) to check migration status and Job details. Launching a sample applies its Kubernetes manifest with your kubectl permissions. Keep the dashboard on loopback and use the lab cluster for samples.

![Graft dashboard showing ten migrations on kind](../assets/dashboard.png)

Select a migration to see its Jobs, pod attempts and column mappings. A successful migration can have failed pods when a retry finishes the work. Run history uses Kubernetes Job times, including retries.

Go embeds the Next.js static export. After editing the UI, run `(cd cmd/dashboard && npm ci && npm run build)` and restart the dashboard.

### Restore a snapshot

Configure [S3 access](../operator/README.md#s3-snapshots) first. Tilt alone does not provide an object store. Under Snapshots, open a successful S3 stage, select Restore snapshot, enter a new table name and select Start restore. Wait for the new migration to succeed before querying the table.

The dashboard checks the stage UID and snapshot name, then creates a migration in the displayed cluster and namespace. The operator needs the original snapshot to still exist in its configured bucket. The new table contains `id`, `raw_bson` and `document`. To add mapped columns, use the [restore manifest](../operator/restore.yaml).

## Follow a field update

Use the [Go TDD series](https://www.youtube.com/playlist?list=PLMrAF6rR54XqjzAAHFyEVvq-1TpFe4A5w) alongside [One2N's oplog exercise](https://one2n.io/go-bootcamp/go-projects/mongodb-oplog-to-sql-parser/mongodb-oplog-to-sql-parser-exercise). Trace an update from BSON to SQL. Then follow the ID through [Graft's replay code](../capture.go). What happens if the same field changes twice before Graft reads it?

To try [distributed copies](../operator/README.md#distributed-copy), split the collection into ID ranges. Each worker saves its place after a batch commits. Workers that share a busy disk may slow each other down. The coordinator checks the whole copy after the last worker finishes.

## Remove the lab

Stop Tilt with Ctrl+C. Run `tilt down` only on the disposable cluster. It removes the stack, the cluster-wide resource definition and every GraftMigration.
