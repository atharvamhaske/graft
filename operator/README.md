# Graft operator

The operator polls its namespace every five seconds. Each immutable GraftMigration owns one Job named from the resource UID. The worker uses the namespace's `graft-connections` Secret. Only grant migration creation to users trusted to copy from the configured source into the configured destination.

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

Edit [example.yaml](example.yaml). By default, pause source writes through successful verification. Each Job runs one worker process with `spec.batchRows` set to 2,000. Set `spec.workers` from 1 to 32 to control concurrent ID ranges inside that process. Keep the worker count and connection URLs unchanged on retry.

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

Failed indicates the Job exhausted its retries. Inspect `status.message` and the worker logs with `kubectl logs job/<status.jobName>`. Fix the cause and create a new resource with a new name and the same spec to resume. Deleting a migration removes its owned Job. PostgreSQL tables and checkpoints persist.
