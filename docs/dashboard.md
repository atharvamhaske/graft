# Dashboard and HTTP routes

Run the dashboard from the repository root with the [Tilt lab](lab.md) kubeconfig.

```sh
go run ./cmd/dashboard -context kind-graft-dev -namespace default -port 8080
```

These flags show the defaults. Open [127.0.0.1:8080](http://127.0.0.1:8080/). The Go server runs kubectl with your credentials. Keep it on loopback and check the cluster and namespace before submitting a request.

## Dashboard views

`GET /` opens the dashboard.

The embedded Next.js app has five views at the same URL. Reloading opens Overview.

| View | What you can do |
|---|---|
| Overview | Select a status or transfer path to filter migrations. Switch between duration and pod counts. |
| Migrations | Press `/` to search. Open a row to inspect columns, Jobs and pod attempts. |
| Snapshots | Inspect S3 stages and restores. Start a restore from a successful stage. |
| Recovery | Choose a collection, filter completed snapshots by UTC time and review a restore. |
| Retries | Find runs with failed pod attempts, including runs that later succeeded. |

### Recover data

Open Recovery, choose a source collection and optionally enter a UTC cutoff. Graft initially selects the latest matching stage. Select a different snapshot to see its restore history. Choose Review restore, verify the cluster, namespace and snapshot, then enter a new table name. Start restore opens Snapshots filtered to the new table.

The cutoff uses the Kubernetes Job finish time. It cannot reconstruct intermediate writes or guarantee that an S3 object still exists. PostgreSQL point-in-time recovery (PITR) requires a base backup and archived WAL. This view restores whole Graft snapshots only.

### Static files

The same GET handler serves the Next.js export. It includes `/_next/static/*` for scripts, styles and fonts, `/logo.svg` for the wordmark, `/graft.svg` for the icon and `/Geist-LICENSE.txt` for the font license. Generated filenames can change with each build.

## Read migration status

`GET /api/overview` returns JSON. Both GET routes accept HEAD for headers only.

The dashboard needs permission to list GraftMigrations and Jobs in its namespace. This read-only example prints the phase and name of each migration.

```sh
set -o pipefail
base=http://127.0.0.1:8080
curl -fsS "$base/api/overview" | jq -r '
  if .Error != "" then error(.Error)
  else .Migrations[] | [.Phase, .Name] | @tsv end'
```

Check `Error` even on HTTP 200. If kubectl fails, the dashboard retains the last successful refresh. `Running`, `Pending`, `Failed` and `Succeeded` at the top level count migrations. Inside each migration, `Active`, `Failed` and `Succeeded` count pod attempts across both Jobs.

## Write requests

The examples below use curl and jq. Set `base=http://127.0.0.1:8080` in the same terminal. If you changed the port, use the address printed at startup. Check `Context` and `Namespace` in the [overview](#read-migration-status) before writing.

Both POST routes take URL-encoded form data up to 1,024 bytes. The browser supplies the exact local origin, including the port. A 303 redirect means Kubernetes accepted the request. Wait for the migration to reach `Succeeded` before querying the table.

### Launch a sample

`POST /launch` takes one `sample` value. The dashboard runs `kubectl apply` in its configured namespace. Your account needs permission to get, create and patch GraftMigrations.

| Value | Resource |
|---|---|
| `orders` | [Four orders](../operator/example.yaml) |
| `jsonplaceholder` | [Ten users and 200 todos](../operator/testdata/jsonplaceholder.yaml) |

Use a seeded lab where your account can apply these resources. Success redirects to `/?applied=1`.

```sh
curl -i -H "Origin: $base" --data 'sample=orders' "$base/launch"
```

Applying the same manifest again does not start a second copy. [Read migration status](#read-migration-status) to check the existing run.

### Restore a snapshot

Configure [S3 access](../operator/README.md#s3-snapshots) first. In Snapshots, open a successful stage, select Restore snapshot, enter a new table name and select Start restore.

`POST /restore` creates a GraftMigration in the same namespace. The dashboard fills in the first three fields from the stage you selected.

| Field | Value |
|---|---|
| `stage` | Stage migration name |
| `uid` | Kubernetes UID of that migration |
| `snapshot` | Snapshot name recorded by the stage |
| `table` | New PostgreSQL table name, up to 63 lowercase letters, digits or underscores. A digit or `graft_` prefix is reserved. |

Send each field exactly once in the body and leave the query string empty. Snapshot names start with a letter or digit and contain up to 128 ASCII letters, digits, underscores or hyphens.

This example creates a restore using the [sample stage](../operator/stage.yaml). Choose an unused table. The command reads the UID and snapshot name from the same status response and stops if the stage is missing or incomplete.

```sh
(
  set -eo pipefail
  stage=stage-todos
  table=todos_restored
  form=$(curl -fsS "$base/api/overview" | jq -er --arg stage "$stage" '
    if .Error != "" then error(.Error) else .Migrations[] end
    | select(.Name == $stage and .Phase == "Succeeded" and .Snapshot.Action == "stage")
    | @uri "stage=\(.Name)&uid=\(.UID)&snapshot=\(.Snapshot.Name)"')
  curl -i -H "Origin: $base" --data "$form" --data-urlencode "table=$table" "$base/restore"
)
```

Your account needs permission to list and create GraftMigrations. The server checks that the stage still matches, succeeded and is not being deleted. It rejects tables already named by another migration. Success redirects to `/?restored=1`. The importer checks the underlying snapshot and destination during the Job. A successful stage can outlive its S3 objects.

The restored table contains `id`, `raw_bson` and `document`. For extra SQL columns, use the [restore manifest](../operator/restore.yaml).

## Kubernetes API

The operator lists namespaced GraftMigration resources through Kubernetes. These paths belong to the Kubernetes API server. Use your cluster credentials through kubectl.

| Method | Path | Purpose |
|---|---|---|
| GET | `/apis/graft.atharvamhaske.dev/v1alpha1/graftmigrations` | List or watch migrations across namespaces with cluster-wide access. |
| GET, POST, DELETE | `/apis/graft.atharvamhaske.dev/v1alpha1/namespaces/{namespace}/graftmigrations` | List or watch migrations, create one, or delete a collection of resources. |
| GET, PUT, PATCH, DELETE | `…/graftmigrations/{name}` | Read, update or delete one resource. The spec is immutable. |
| GET, PUT, PATCH | `…/graftmigrations/{name}/status` | Read status. The operator writes updates here. |

For the default lab, compare the phase in the dashboard with the resource in Kubernetes.

```sh
kubectl --context kind-graft-dev -n default get graftmigration orders -o yaml
```

See the [resource schema](../operator/crd.yaml) and [Job inspection guide](../operator/README.md#run-and-inspect).

## Troubleshooting

| HTTP status | Next step |
|---|---|
| 400 | Check the form fields, table name and request size. |
| 403 | Open the exact loopback URL shown at startup. |
| 409 | Refresh the stage and choose an unused destination. |
| 500 | The dashboard could not prepare the restore manifest. Check the server logs. |
| 502 | Check migration status before retrying. Check kubectl permissions and the working directory. |
