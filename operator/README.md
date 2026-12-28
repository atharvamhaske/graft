# Graft operator

The operator polls its namespace every five seconds. Each immutable GraftMigration owns its Jobs, named from the resource UID. The worker uses the namespace's `graft-connections` Secret. Only grant migration creation to users trusted to copy from the configured source into the configured destination.

## Local installation

Follow the [Job setup](../deploy/README.md) through Secret creation. Use the same kubeconfig and namespace. From this directory run

```sh
./build.sh
kind load docker-image graft-operator:local --name graft
kubectl apply -f crd.yaml
kubectl wait --for=condition=Established crd/graftmigrations.graft.atharvamhaske.dev
kubectl apply -f operator.yaml
kubectl rollout status deployment/graft-operator
```

Edit [example.yaml](example.yaml). For a paused copy, stop writes through successful verification. By default one Job runs one importer process with `spec.batchRows` set to 2,000. Set `spec.workers` from 1 to 32 to control concurrent ID ranges inside that process. Keep the worker count and connection URLs unchanged on retry.

## S3 snapshots

Install the updated CRD and operator with importer `3da2850` or newer. Stage and restore are separate single-pod Jobs. The source and destination can be in different clusters. Keep source writes paused through staging. Each restore checkpoints by chunk and rechecks the entire snapshot before publication.

Create the appropriate namespace Secrets using your secret manager. Keep the bucket, endpoint and credentials out of migration resources.

| Action | Key in `graft-connections` | S3 Secret | Access |
|---|---|---|---|
| Stage | `FERRETDB_URI` | `graft-s3-stage` | Read, conditional write and bucket listing |
| Restore | `DATABASE_URL` | `graft-s3-restore` | Read only |

Both S3 Secrets need `GRAFT_S3_ROOT` (for example `s3://my-bucket/snapshots`, no trailing slash), `AWS_REGION`, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`. Optional keys are `AWS_SESSION_TOKEN` and `GRAFT_S3_ENDPOINT` for a compatible HTTPS service. For private TLS, mount trust by creating the `graft-s3-ca` ConfigMap with a PEM certificate under `ca.crt`. Restrict who can edit this ConfigMap and the Secrets. Missing required keys can leave a pod pending.

For the seeded Tilt data, run these commands from this directory after configuring storage.

```sh
kubectl create -f stage.yaml
kubectl wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/stage-todos --timeout=5m
kubectl create -f restore.yaml
kubectl wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/restore-todos --timeout=5m
```

Use the same snapshot name and storage root for both steps. Choose a fresh name for changed data. Deleting a resource leaves its objects and PostgreSQL data intact. For another run, choose new resource names and a new destination table. See [snapshot integrity and retries](../README.md#s3-snapshots).

## Distributed copy

Add these fields under `spec` to run one coordinator and three worker pods across twelve ranges.

```yaml
  workers: 12
  workerPods: 3
```

Use an importer image with distributed roles (commit `37fa834` or later). Set `workers` from 2 to 32 and `workerPods` from 1 to the range count. Omit `workerPods` for a single process. Keep the range count fixed when resuming. The pod count may change.

Kubernetes prefers to spread workers of the same migration across hostnames. This is a preference, so workers can share a host when capacity is limited. A frozen node can hold database locks until PostgreSQL detects a lost session. Test connection and idle transaction timeouts against your workload.

The coordinator Job in `status.jobName` plans ranges, verifies and publishes. The parallel Job in `status.workerJobName` claims ranges using PostgreSQL session locks. A disconnected worker releases its range for another pod to resume. The worker Job shares a retry budget of twice the requested pod count. The coordinator retains two retries. Worker completion alone cannot mark a migration successful.

## Destination storage

Set `spec.partitions` to 2 through 1,024 for a [hash-partitioned PostgreSQL target](../README.md#partitioned-destination). The default of 1 creates an ordinary table. Keep this setting fixed across retries. It controls destination storage independently of source ranges and pod count. Use an importer built from `4768936` or later.

## Online capture

For PostgreSQL-backed FerretDB 1.24 only, review the [source permissions and cutover limits](../README.md#experimental-online-copy). Add `GRAFT_SOURCE_PG` to the same Secret with a direct URL for the source backend. Set these fields under `spec` to enable parallel online copying.

```yaml
  workers: 4
  online: true
```

Add `reader: postgres` under `spec` to stream the initial ranges directly from PostgreSQL. This requires `online: true`. The default reader is `wire`. Verification always reads through FerretDB. Keep the reader unchanged across retries.

Only online Jobs receive the source PostgreSQL URL. They install a trigger and journal on the source. Both persist across failed attempts and deletion of the Kubernetes resource. Monitor source storage until publication and cleanup. Final verification blocks writes. Stop application writes before switching databases.

## Run and inspect

```sh
kubectl create -f example.yaml
kubectl get graftmigrations -w
```

If a Job exhausts its retries before publication, the operator stops the unfinished peer and reports Failed. Inspect `status.message` and the failed Job logs with `kubectl logs -l job-name=<job-name> --prefix`. Fix the cause and create a new resource with a new name and the same spec to resume. Deleting a migration removes its owned Jobs. PostgreSQL tables and checkpoints persist.

## Lost acknowledgement after commit

Use importer `2bc35f0` or newer. Each Job receives the migration UID as `GRAFT_RUN_ID`. A replacement pod for the same resource can acknowledge an already committed table even after the source changes. The [receipt checks and limitations](../README.md#resume-a-paused-snapshot) apply to these retries. A new resource has a different UID and cannot claim that publication. Jobs created before upgrading retain their original environment.

Jobs use `restartPolicy: Never` and bounded Kubernetes backoff. Failed pods remain available for logs. If the retry budget runs out, inspect the receipt before deciding whether to resume. The following read-only example uses psql with a target name.

```sql
\set target orders_managed
SELECT target, run_id, expected, relation::regclass
FROM public.graft_completions WHERE target = :'target';
```

Compare the run ID with `kubectl get graftmigration orders -o jsonpath='{.metadata.uid}'`. Keep the published table and completion record intact. A missing receipt alone does not prove a rollback.

## JSONPlaceholder evaluation

The [fixture](testdata/jsonplaceholder.json) contains the users and todos from [typicode's pinned data.json](https://github.com/typicode/jsonplaceholder/blob/7ae4432ac3f60e7226a899c25e04826207d07098/data.json) under the [MIT license](testdata/JSONPlaceholder.LICENSE). Each source document retains its original fields and uses the integer `id` as BSON int32 `_id`.

With the fixture loaded into the `jsonplaceholder` database in the Tilt cluster, run these commands from `operator/` using its kubeconfig.

```sh
kubectl --context kind-graft-dev -n default apply -f testdata/jsonplaceholder.yaml
kubectl --context kind-graft-dev -n default wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/eval-users graftmigration/eval-todos --timeout=2m
GRAFT_EVAL=1 go test -count=1 -run '^TestJSONPlaceholder$' -v
```

The evaluation compares every canonical JSON document and mapped SQL column to the local fixture. Users exercise nested objects. Todos exercise distributed copy, boolean fields and eight destination partitions. Repeat the Go test to check existing results without creating more migrations.
