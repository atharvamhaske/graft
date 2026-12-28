# Install the Graft operator with Helm

Use this guide when you have FerretDB and PostgreSQL. For a local cluster with sample data, use [Tilt](lab.md) instead. Run only one operator per namespace, including operators installed by Tilt or plain YAML.

The [chart](../deploy/helm/graft-operator) installs a single operator, its service account and namespace permissions. It also installs the cluster-wide GraftMigration definition (CRD) if missing. You supply the images, databases and connection Secret. The dashboard runs [separately](dashboard.md).

## 1. Choose the cluster

Run from the repository root with Helm, kubectl, Go, Docker and Buildx. Check the context before continuing. Use a dedicated namespace. Anyone allowed to create migrations there can run copies with its database credentials.

```sh
kubectl config current-context
kubectl get nodes
kubectl -n kube-system get pods
NS=graft
CHART=deploy/helm/graft-operator
helm lint "$CHART"
```

If your platform team manages CRDs, ask them to apply [operator/crd.yaml](../operator/crd.yaml) first. Add `--skip-crds` to the install command. The release still needs permission to create a Deployment, ServiceAccount, Role and RoleBinding and store Helm release Secrets in the namespace.

## 2. Build both images

Choose one path. Build on the same CPU architecture as your Linux nodes.

### Local kind cluster

Set `KIND_CLUSTER` to the cluster name from `kind get clusters`. Check that the context matches. Use a fresh tag for each build because pods reuse cached images.

```sh
KIND_CLUSTER=graft
TAG=$(git rev-parse --short HEAD)
OPERATOR_IMAGE=graft-operator:$TAG
WORKER_IMAGE=graft:$TAG
./deploy/build.sh "$WORKER_IMAGE"
(cd operator && ./build.sh "$OPERATOR_IMAGE")
kind load docker-image --name "$KIND_CLUSTER" "$OPERATOR_IMAGE" "$WORKER_IMAGE"
```

### GKE, EKS or on-premises

Set `REGISTRY` to a writable registry path such as `registry.example.com/team`. Sign in with Docker. Give nodes pull access to both images. If using pull Secrets, configure both the operator service account and the namespace default account used by Jobs. See [cluster planning](deployment.md).

```sh
TAG=$(git rev-parse HEAD)
OPERATOR_IMAGE=${REGISTRY:?}/graft-operator:$TAG
WORKER_IMAGE=$REGISTRY/graft:$TAG
./deploy/build.sh "$WORKER_IMAGE"
(cd operator && ./build.sh "$OPERATOR_IMAGE")
docker push "$WORKER_IMAGE"
docker push "$OPERATOR_IMAGE"
```

## 3. Install and check access

```sh
helm upgrade --install graft-operator "$CHART" \
  -n "$NS" --create-namespace \
  --set-string operatorImage="${OPERATOR_IMAGE:?}" \
  --set-string workerImage="${WORKER_IMAGE:?}" \
  --wait --timeout 5m
kubectl -n "$NS" rollout status deployment/graft-operator
kubectl -n "$NS" logs deployment/graft-operator --tail=20
kubectl -n "$NS" get graftmigrations
```

An empty list is normal. Check the logs for API timeouts or permission errors even when the pod is Ready. The optional `resources` map in [values.yaml](../deploy/helm/graft-operator/values.yaml) applies to the operator. Use a namespace LimitRange for Job defaults.

## 4. Connect the databases

Use your secret manager in production. For a test, set `FERRETDB_URI` and `DATABASE_URL` in your shell. Use addresses reachable from pods. Keep credentials out of Helm values and Git.

```sh
(
  set -eu
  : "${FERRETDB_URI:?}" "${DATABASE_URL:?}"
  printf 'FERRETDB_URI=%s\nDATABASE_URL=%s\n' "$FERRETDB_URI" "$DATABASE_URL" |
    kubectl -n "$NS" create secret generic graft-connections --from-env-file=/dev/stdin
)
```

If the Secret already exists, verify its keys with `kubectl -n "$NS" describe secret graft-connections`. [Online copy](migrations.md#experimental-online-copy) also needs `GRAFT_SOURCE_PG`. [S3 Jobs](../operator/README.md#s3-snapshots) use separate storage Secrets.

## 5. Run a copy

The [example](../operator/example.yaml) reads `shop.orders` and creates `public.orders_managed`. Adapt a copy of the YAML for your collection and choose an unused table. Pause source writes through verification.

```sh
kubectl -n "$NS" create --dry-run=server -f operator/example.yaml
kubectl -n "$NS" create -f operator/example.yaml
kubectl -n "$NS" wait --for=jsonpath='{.status.phase}'=Succeeded graftmigration/orders --timeout=5m
psql "$DATABASE_URL" -c 'SELECT count(*), sum(qty) FROM public.orders_managed'
```

For the four sample orders expect count 4 and sum 10. A wait timeout leaves the Job running if it is still active. Inspect it before retrying.

```sh
kubectl -n "$NS" describe graftmigration orders
kubectl -n "$NS" get jobs,pods
kubectl -n "$NS" get events --sort-by=.metadata.creationTimestamp
```

For a pending pod, check image pulls and missing Secret keys. For a failed Job, use `kubectl -n "$NS" logs job/JOB_NAME` and follow the [retry guide](../operator/README.md#run-and-inspect). Keep the migration UID and settings for recovery.

## Upgrade, roll back or remove

Finish active migrations first. Helm skips existing CRDs on upgrade. Have the cluster administrator review `kubectl diff -f operator/crd.yaml` and apply compatible changes with `kubectl apply -f operator/crd.yaml`. Build both new images and repeat step 3. Existing Jobs keep their original image.

Check `helm -n "$NS" history graft-operator`. To return to revision 1, if compatible with the installed CRD, run `helm -n "$NS" rollback graft-operator 1 --wait`. This changes the operator and future Jobs. It cannot undo a published SQL table.

Remove the operator with `helm -n "$NS" uninstall graft-operator`. Reconciliation stops. Migration resources, their Jobs, the connection Secret, the CRD and database contents remain. Deleting the CRD would erase migration resources across all namespaces.
