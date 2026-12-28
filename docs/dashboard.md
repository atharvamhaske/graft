# Dashboard and HTTP routes

Run the dashboard from the repository root with the [Tilt lab](lab.md) kubeconfig.

```sh
go run ./cmd/dashboard -context kind-graft-dev -namespace default -port 8080
```

These flags show the defaults. Open [127.0.0.1:8080](http://127.0.0.1:8080/). The Go server runs kubectl with your credentials. Keep it on loopback and check the cluster and namespace before submitting a request.

## GET /

The embedded Next.js app has four views at the same URL. Reloading opens Overview.

| View | What you can do |
|---|---|
| Overview | Switch between duration and pod counts. Select a transfer path to filter runs. |
| Migrations | Press `/` to search. Open a row to inspect columns, Jobs and pod attempts. |
| Snapshots | Inspect S3 stages and restores. Start a restore from a successful stage. |
| Retries | Find runs with failed pod attempts, including runs that later succeeded. |

The server also serves the exported assets under `/_next/`, the wordmark at `/logo.svg` and the icon at `/graft.svg`.

## GET /api/overview

The dashboard needs permission to list GraftMigrations and Jobs in its namespace. This read-only example prints the phase and name of each migration.

```sh
curl -fsS http://127.0.0.1:8080/api/overview | jq -r '
  if .Error != "" then error(.Error)
  else .Migrations[] | [.Phase, .Name] | @tsv end'
```

Check `Error` even on HTTP 200. If kubectl fails, the dashboard retains the last successful refresh. `Running`, `Pending`, `Failed` and `Succeeded` at the top level count migrations. Inside each migration, `Active`, `Failed` and `Succeeded` count pod attempts across both Jobs.

## Write requests

Both POST routes take URL-encoded form data up to 1,024 bytes. The browser supplies the exact local origin, including the port. A 303 redirect means Kubernetes accepted the request. Wait for the migration to reach `Succeeded` before querying the table.

### Launch a sample

`POST /launch` takes one `sample` value. Run sample applies the selected manifest with kubectl in the configured namespace.

| Value | Resource |
|---|---|
| `orders` | [Four orders](../operator/example.yaml) |
| `jsonplaceholder` | [Ten users and 200 todos](../operator/testdata/jsonplaceholder.yaml) |

Use a seeded lab where your account can apply these resources. Success redirects to `/?applied=1`.

### Restore a snapshot

Configure [S3 access](../operator/README.md#s3-snapshots) first. In Snapshots, open a successful stage, select Restore snapshot, enter a new table name and select Start restore.

`POST /restore` creates a GraftMigration in the same namespace. The dashboard fills in the first three fields from the stage you selected.

| Field | Value |
|---|---|
| `stage` | Stage migration name |
| `uid` | Kubernetes UID of that migration |
| `snapshot` | Snapshot name recorded by the stage |
| `table` | New PostgreSQL table name, up to 63 lowercase letters, digits or underscores. A digit or `graft_` prefix is reserved. |

The server checks that the stage still matches, succeeded and is not being deleted. It rejects tables already named by another migration. Success redirects to `/?restored=1`. The importer checks the underlying snapshot and destination during the Job. A successful stage can outlive its S3 objects.

The restored table contains `id`, `raw_bson` and `document`. For extra SQL columns, use the [restore manifest](../operator/restore.yaml).

## Troubleshooting

| HTTP status | Next step |
|---|---|
| 400 | Check the form fields, table name and request size. |
| 403 | Open the exact loopback URL shown at startup. |
| 409 | Refresh the stage and choose an unused destination. |
| 502 | Check migration status before retrying. Check kubectl permissions and the working directory. |
