# Run a Graft Job on kind

For managed migrations, [install the operator with Helm](../docs/helm.md).

From the repository root, build for the local machine's architecture. The build needs Go, Docker and Buildx. Use a new kubeconfig path for the local cluster.

```sh
export KUBECONFIG="$(mktemp -d)/config"
kind create cluster --name graft --kubeconfig "$KUBECONFIG"
./deploy/build.sh
kind load docker-image graft:local --name graft
```

Set `FERRETDB_URI` and `DATABASE_URL` to endpoints reachable from the pod. The databases must already exist. Create the Secret in the Job's namespace.

```sh
printf 'FERRETDB_URI=%s\nDATABASE_URL=%s\n' "$FERRETDB_URI" "$DATABASE_URL" |
  kubectl create secret generic graft-connections --from-env-file=/dev/stdin
```

Edit the arguments in [job.yaml](job.yaml) for your source database, collection, new PostgreSQL table and field mappings. Pause writes through verification. Each invocation creates a separate Job.

```sh
job=$(kubectl create -f deploy/job.yaml -o name)
kubectl wait --for=condition=complete "$job" --timeout=30m
kubectl logs "$job"
```

Replacement pods resume committed batches. If a pod disappears after publication, its replacement checks the completion record and verifies all rows again. Keep the source paused until the Job succeeds. The wait timeout only stops the local wait.

Remove the disposable cluster with `kind delete cluster --name graft` when finished.
