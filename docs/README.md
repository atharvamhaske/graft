# Graft documentation

[Install the operator with Helm](helm.md) on an existing cluster.

Graft copies a FerretDB collection into a new PostgreSQL table. Each row keeps the original BSON and a JSON copy. You can turn selected fields into SQL columns.

## First migration

1. [Start the Tilt lab](lab.md#quick-start-with-tilt). It runs both databases and the operator on kind.
2. [Copy four orders](lab.md#run-the-samples) with `tilt trigger migrate-orders`. Look for four rows in `orders_managed`.
3. [Open the dashboard](lab.md#local-dashboard) and select `orders` to inspect the Job and its pod attempts.

Already have both databases? [Run the Go CLI](migrations.md#run-the-cli) without Kubernetes. Pause source writes until verification finishes.

## Rehearse a failure

[Replay the recorded migration](https://graft-db.pages.dev/pilot) or [run Graft Pilot locally](../pilot/README.md#reproduce-locally). The Docker lab uses disposable volumes. The [Sprite guide](../pilot/SPRITES.md) covers native checkpoints, private networking and Pinecone.

## Choose a migration

| What you have | What to run |
|---|---|
| A collection and a reachable destination | [Direct copy and column mappings](migrations.md#run-the-cli) |
| A destination you can reach only through a SQL script | [Export a collection for psql](migrations.md#export-a-postgresql-script) |
| An ordered file of insert, update and delete events | [Replay an oplog JSON array](migrations.md#replay-an-oplog-file) |
| Two hosts that share a bucket | [Stage and restore through S3](migrations.md#s3-snapshots) |
| A completed S3 stage in Kubernetes | [Restore to a new table](dashboard.md#restore-a-snapshot) |
| A busy FerretDB 1.24 collection on PostgreSQL | [Experimental online copy](migrations.md#experimental-online-copy). Final verification blocks writes. |

## Run on Kubernetes

- [Deploy on premises, GKE or EKS](deployment.md) or [run one Job on kind](../deploy/README.md).
- [Install the operator](../operator/README.md#local-installation) and check the [GraftMigration fields](../operator/crd.yaml).
- [Inspect a Job](../operator/README.md#run-and-inspect) or [check dashboard requests](dashboard.md).
- [Configure a bucket](../operator/README.md#s3-snapshots) and use the [stage](../operator/stage.yaml) and [restore](../operator/restore.yaml) manifests.

## Recover a migration

| Symptom | First check |
|---|---|
| A batch stopped midway | [Resume from the last committed checkpoint](migrations.md#resume-a-paused-snapshot). Keep the source paused. |
| The CLI lost its connection during commit | [Check the destination](migrations.md#if-the-connection-drops-during-commit) before retrying. |
| A pod died after the table appeared | [Check how the operator identifies a committed migration](../operator/README.md#lost-acknowledgement-after-commit). |
| Both database volumes are gone | [Restore from a completed snapshot](benchmarks.md#restore-after-losing-both-database-volumes) into a fresh PostgreSQL instance. |
| A dashboard request failed | [Check the HTTP status](dashboard.md#troubleshooting) and refresh the migration list before submitting again. |

## Measure and scale

[Follow the three Go sessions](lab.md#learn-with-the-three-go-sessions) from oplog replay to worker recovery.

Start with the [sequential and concurrent benchmarks](benchmarks.md#sequential-vs-concurrent-on-apple-m5). Compare [workers in one process](migrations.md#parallel-copy) with [workers across pods](migrations.md#distributed-copy). Use [wire diagnostics](migrations.md#wire-diagnostics) to measure source reads.

- [Test with public data](benchmarks.md#geonames-open-data)
- [Recover a million-row migration](benchmarks.md#one-million-orders-on-kind)
- [Verify five million orders after a restart](benchmarks.md#five-million-orders-with-a-forced-restart)
- [Prepare a cumulative petabyte run](benchmarks.md#plan-a-cumulative-petabyte)
- [Measure S3 restores](benchmarks.md#verified-s3-restore)
- [Measure oplog replay](benchmarks.md#oplog-sql-replay)

## How it works

Follow [one migration](HLD.md#one-migration) from range assignment to publication. See [what PostgreSQL logs](HLD.md#wal-and-source-changes) and [which changes commit together](HLD.md#acid-boundaries).
