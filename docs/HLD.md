# How Graft works

Graft copies a FerretDB collection to a new PostgreSQL table. Each row holds the original BSON, canonical Extended JSON, a binary ID with its BSON type and any SQL columns you choose. Readers can use the final table name only after Graft checks every row.

![Graft control plane, data copy and publication](graft.png)

Download the [editable drawing](graft.excalidraw) and open it in [Excalidraw](https://excalidraw.com).

## One migration

The [operator](../operator/main.go) creates one Job per GraftMigration by default. Set `workerPods` to run a coordinator Job and a separate worker Job. You cannot change a migration's spec after creation.

1. The [coordinator](../main.go) locks the destination name, checks the migration settings and creates a staging table. For online copies, it starts recording changes before workers can claim ID ranges.
2. Each [worker](../distributed.go) locks a range and reads its last committed ID. It reads documents through FerretDB by default. The optional [direct reader](../reader.go) rebuilds BSON from FerretDB 1.24 storage metadata in PostgreSQL.
3. PostgreSQL commits each batch and its range checkpoint together. Other ranges can progress independently. If the worker disconnects, PostgreSQL releases the lock and another worker can continue.
4. For online copies, the coordinator takes a `SHARE` lock on the source collection and replays changed IDs. It holds the lock through verification and publication. For offline copies, you must keep writes paused.
5. The coordinator reads the source again through FerretDB. It checks row counts, typed IDs, SHA-256 hashes of BSON and JSON, and every mapped field.
6. In one destination transaction, the coordinator renames the staging table, records completion and removes checkpoints. It then releases the source lock and removes the change journal, trigger and function.

## Offline transfer through S3

The [exporter](../snapshot.go) reads a paused collection and writes a manifest after every conditional upload succeeds. The [restorer](../restore.go) checks each chunk before copying it. One transaction saves the rows and the next chunk number. A second pass checks the whole snapshot before publication. The hosts only need access to the same object store.

In a local SeaweedFS 4.57 test, an interrupted export reused its first chunk. We stopped the restore at 149,796 rows and damaged the second chunk. Graft refused to advance the checkpoint. After repair, the restore published one million distinct IDs. A join against a direct import found no differences in BSON or mapped fields.

## WAL and source changes

PostgreSQL uses [write-ahead logging](https://www.postgresql.org/docs/16/wal-intro.html) to recover committed changes after a crash. [Graft checks](../wal.go) that writing sessions use synchronous commits and logged tables. It rejects `wal_level=minimal` and requires `fsync` and `full_page_writes`. Graft leaves [cluster settings](https://www.postgresql.org/docs/16/runtime-config-wal.html) unchanged. Other applications must configure durable writes themselves.

The [source trigger](../capture.go) records each changed ID in the writer's transaction. Replay removes the old row from staging and fetches the current document. Repeated edits produce one final row. Deleted documents stay absent.

Wire replay requests up to 512 IDs at a time through FerretDB. Direct replay joins distinct storage keys to the source table in PostgreSQL. Both paths check the result through FerretDB. Graft takes a point-in-time copy. It does not decode WAL or keep an ordered history of edits.

## ACID boundaries

| Property | What Graft checks or commits | Limit |
|---|---|---|
| Atomicity | A batch commits with its checkpoint. Publication commits separately. | An interrupted copy can leave staging data. |
| Consistency | Graft checks primary keys, mapped types and the full copy. | You must check any other application rules. |
| Isolation | One publisher owns the target. Each range has one owner. Online verification blocks source writes. | The databases have separate transactions. Queued writes can commit after the copy. |
| Durability | PostgreSQL WAL protects committed batches and checkpoints. | Storage must honor flushes. Volume loss requires replicas or backups. |

## Failure and scale

[Resume](migrations.md#resume-a-paused-snapshot) with the same source, target, mappings, reader, partitions and range count. Keep the capture objects intact. A stalled session can hold a range until PostgreSQL detects the disconnect. Watch open transactions, journal growth, WAL volume and free disk space.

After a forced shutdown, PostgreSQL recovered 2,680 staged rows. Graft copied the remaining 47,320 and verified 50,000 unique IDs. In a three-node kind cluster on one Mac, Graft verified 250,000 rows after a worker node stopped. These tests used local storage. We have yet to measure petabyte transfers or scaling across independent hosts.

Online verification blocks writes for the entire final scan. [Measure that delay](benchmarks.md#online-cutover-benchmark) with representative data before switching clients.

## Failure checks

On disposable PostgreSQL 16 instances, Graft refused each of `fsync=off`, `full_page_writes=off`, `synchronous_commit=off` and `wal_level=minimal` before creating a public table. These tests check the settings. They cannot prove that disks survive a power failure.

For exported SQL files, compare a trusted SHA-256 digest after transfer. In a local test, `rsync -a` skipped a one-byte edit with unchanged size and timestamp. `rsync -ac` detected and repaired it. File checksums and PostgreSQL commit durability solve different problems.

To check a failed restore, run these commands from the repository root.

```sh
go test -race -count=100 -timeout=60s -run '^TestRestoreWriterFailure$' .
go test -trace=/tmp/graft-restore.trace -count=100 -run '^TestRestoreWriterFailure$' .
```

The test makes the writer fail while downloads are active. It checks that they stop before restore returns. We used the [gofunc.xyz MCP server](https://gofunc.xyz/mcp) locally with its `inspect` tool on the trace to review channel and synchronization waits. You can also open the trace with `go tool trace /tmp/graft-restore.trace`.
