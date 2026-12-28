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

Edit [example.yaml](example.yaml) and pause source writes. The default batch size is 2,000 rows. Set `spec.batchRows` to override it.

```sh
kubectl create -f example.yaml
kubectl get graftmigrations -w
```

Keep writes paused until Succeeded. Failed indicates the Job exhausted its retries. Inspect `status.message` and the worker logs with `kubectl logs job/<status.jobName>`. Fix the cause and create a new resource with a new name and the same spec to resume. Deleting a migration removes its owned Job. PostgreSQL tables and checkpoints persist.
