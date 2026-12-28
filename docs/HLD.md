# Graft high-level design

Graft copies one FerretDB collection into a new PostgreSQL table. Each row retains the raw BSON, canonical Extended JSON, a typed binary ID and any requested SQL columns. The target name becomes visible only after successful verification.

![Graft control plane, data copy and publication](graft.svg)

[Edit the drawing in Excalidraw](graft.excalidraw) by downloading the file and opening it at [excalidraw.com](https://excalidraw.com).

## One migration

1. The [Go operator](../operator/main.go) turns an immutable GraftMigration into a coordinator Job and a parallel worker Job when `workerPods` is set. The default runs the importer in one process.
2. The [coordinator](../main.go) holds the destination advisory lock. It checks the migration signature, creates a staging table and plans ordered ID ranges. In online mode it installs the source journal before exposing ranges to workers.
3. Each [worker](../distributed.go) locks one range, rereads its last committed ID and streams documents. The default path uses FerretDB. The optional [direct reader](../reader.go) reconstructs BSON from FerretDB 1.24 PostgreSQL metadata.
4. A destination transaction commits COPY and that range's checkpoint together. Other ranges can advance independently. A replacement worker resumes after the last committed ID once PostgreSQL releases the session lock.
5. In online mode the coordinator takes a SHARE lock on the source collection, replays changed IDs and holds the lock through verification and publication. In paused mode the caller must keep writes stopped. Verification reads through FerretDB, comparing counts, typed IDs, SHA-256 digests of BSON and JSON, and all mapped values.
6. The coordinator renames the stage, records completion and removes checkpoints in one destination transaction. It releases the source lock and cleans up capture objects. Only the coordinator reports publication.

## Offline transfer through S3

The [exporter](../snapshot.go) reads a paused collection through FerretDB and publishes a manifest after all conditional uploads succeed. The [restorer](../restore.go) checks each chunk before COPY. Its checkpoint stores the next chunk number in the same transaction as the rows. A second pass verifies the full snapshot before atomic publication. The two hosts share object storage and need no direct connection.

In a local SeaweedFS 4.57 test, a one-million-row export reused its first chunk after interruption. A restore interrupted at 149,796 rows rejected a damaged second chunk without advancing its checkpoint. After repair it published one million distinct IDs. A full join against the direct import found no mismatched raw BSON or mapped fields.

## WAL and source changes

PostgreSQL [write-ahead logging](https://www.postgresql.org/docs/16/wal-intro.html) protects committed database changes during crash recovery. Graft uses permanent tables and checks writing sessions in [wal.go](../wal.go). It rejects disabled fsync, disabled full-page writes, asynchronous commit, minimal WAL level and unlogged migration tables. Review [PostgreSQL WAL settings](https://www.postgresql.org/docs/16/runtime-config-wal.html) before deploying. Graft does not alter cluster settings.

The [source trigger](../capture.go) records changed IDs in the writer's transaction. Replay deletes staged versions and fetches current documents, so repeated changes collapse and deleted IDs stay absent. Wire replay queries groups of up to 512 IDs through FerretDB. Direct replay joins distinct storage keys to the physical collection in PostgreSQL after deleting old typed IDs from staging. Both paths retain the independent wire comparison. This journal serves point-in-time migration. It does not decode PostgreSQL WAL or preserve an ordered history of operations. Source writers must also use durable settings. Graft cannot enforce those settings on other applications.

## ACID boundaries

| Property | Mechanism | Boundary |
|---|---|---|
| Atomicity | A batch and its checkpoint commit together. Publication is a separate atomic transaction. | A failed copy can leave durable staging data. |
| Consistency | Primary keys, typed mappings, replay and complete source comparison gate publication. | Application constraints beyond the selected mappings remain the caller's responsibility. |
| Isolation | One publisher per target, one owner per range, and a source lock for online cutover. | There is no cross-database transaction. Writes queued behind the lock can commit after the snapshot. |
| Durability | PostgreSQL WAL, synchronous commits and durable checkpoints survive process loss. | Storage must honor flushes. Volume loss requires replicas or backups. |

## Failure and scale

Restart with the same source, target, mappings, reader and range count. Keep capture objects intact. A lost commit acknowledgement requires checking the completion record and reverifying the destination. A frozen session can hold a range until the database detects the disconnect. Monitor open transactions, journal growth, WAL volume, disk space and cutover duration.

A forced PostgreSQL shutdown during a 50,000-row test recovered 2,680 staged rows. The retry copied 47,320 more and verified 50,000 unique IDs. A separate three-node kind worker test on one Mac verified 250,000 rows after a node stopped. These tests cover recovery on local storage. Petabyte throughput and independent-host scalability remain unverified.

The final wire scan blocks online writers for the duration of verification. Measure this window with representative data before cutover. See [benchmarks](benchmarks.md#benchmark-a-verified-migration) and [operator configuration](../operator/README.md).
