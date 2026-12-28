# Deploy Graft on Kubernetes

Start with the [Tilt lab](lab.md#quick-start-with-tilt) on kind. Its databases are disposable. For a persistent deployment, run Graft near an existing FerretDB source and PostgreSQL destination. The operator creates migration Jobs. You manage databases, backups, credentials and networking. The cloud paths below are deployment guidance. Testing so far used local infrastructure.

## Choose a cluster

| Environment | Capacity plan | Tradeoff |
|---|---|---|
| On-premises | Reserve nodes for the coordinator and workers. Use a private registry and test database recovery on independent storage. | Predictable capacity, with hardware and failover managed by your team. |
| GKE Standard | Use a bounded [autoscaling node pool](https://docs.cloud.google.com/kubernetes-engine/docs/how-to/cluster-autoscaler) with access to your images and database endpoints. | Idle nodes can scale down. Provisioning adds startup time. |
| EKS | Use [EKS Auto Mode, Karpenter or Cluster Autoscaler](https://docs.aws.amazon.com/eks/latest/userguide/autoscaling.html). Check subnet IP capacity and registry access. | Elastic compute adds networking and scheduling dependencies. |

Keep database traffic private and use verified TLS. Measure cross-zone throughput and transfer costs. Check that both the operator and worker pods can pull their images. Match the build host architecture to the Linux nodes when using the supplied scripts.

## Install the operator

From the repository root, publish both images from the same revision to your registry. Set `OPERATOR_IMAGE` and `WORKER_IMAGE` to the corresponding immutable registry references. Set `CTX` to the intended kubeconfig context. Have a cluster administrator review the cluster-wide CRD before installation.

```sh
(
  set -eu
  : "${CTX:?}" "${OPERATOR_IMAGE:?}" "${WORKER_IMAGE:?}"
  kubectl --context "$CTX" create namespace graft
  kubectl --context "$CTX" apply -f operator/crd.yaml
  kubectl --context "$CTX" wait --for=condition=Established crd/graftmigrations.graft.atharvamhaske.dev
  awk -v op="$OPERATOR_IMAGE" -v worker="$WORKER_IMAGE" '
    $2 == "graft-operator:local" { print "          image: " op; next }
    $2 == "graft:local" { print "              value: " worker; next }
    { print }
  ' operator/operator.yaml | kubectl --context "$CTX" -n graft apply -f -
  kubectl --context "$CTX" -n graft rollout status deployment/graft-operator
)
```

This assumes a new namespace. Provision the `graft-connections` Secret there using your secret manager. Include `FERRETDB_URI` and `DATABASE_URL`. Restrict migration creation to trusted users. For [experimental online mode](migrations.md#experimental-online-copy), also supply `GRAFT_SOURCE_PG` and validate trigger permissions on a FerretDB 1.24 PostgreSQL backend.

Adapt [example.yaml](../operator/example.yaml) to a test collection and unused destination table. In default mode, pause writes before creating the migration and keep them paused through success.

```sh
kubectl --context "${CTX:?}" -n graft create --dry-run=server -f operator/example.yaml
kubectl --context "${CTX:?}" -n graft create -f operator/example.yaml
kubectl --context "${CTX:?}" -n graft get graftmigrations -w
```

## Scale a migration

1. Start with one worker. Measure verified rows/s, CPU, memory, database connections, WAL growth, disk latency and time spent blocking writers at cutover. Use [namespace defaults](https://kubernetes.io/docs/concepts/policy/limit-range/) for resource requests when the Job has none.
2. Try `workers: 12` and `workerPods: 3` under `spec`. This gives three pods twelve ranges to share. Node autoscaling supplies capacity for pending pods. It does not change Graft's concurrency. Increase pods only while throughput improves, up to the range count of at most 32.
3. Size `partitions` independently for [destination storage](migrations.md#partitioned-destination). All partitions share one PostgreSQL destination. Budget for BSON, JSON, indexes, WAL and the source change journal. The final online verification scans the source under a write-blocking lock.
4. Test a worker interruption on a disposable copy. Follow the [retry procedure](../operator/README.md#run-and-inspect) after a failed Job. Keep ranges, partitions, mappings and reader fixed. Confirm the final row count and application queries before switching clients.

## S3 and recovery

The [S3 snapshot CLI](migrations.md#s3-snapshots) stages paused collections and restores them independently. PostgreSQL holds restore checkpoints. The [operator](../operator/README.md#s3-snapshots) supports separate stage and restore Jobs with independent credentials. For self-managed PostgreSQL, a separate backup process such as [pgBackRest](https://pgbackrest.org/configuration.html) can store base backups and archived WAL in S3. For managed databases, check the provider's restore options. Keep backup credentials separate from Graft.

Test [point-in-time recovery](https://www.postgresql.org/docs/16/continuous-archiving.html) on isolated infrastructure. Longer retention increases storage cost. Remote restores depend on bandwidth and WAL replay time. Each database recovers independently. After a restore, verify source and destination consistency before reusing migration state.
