# Graft Pilot

[Replay the run](https://graft-db.pages.dev/pilot) · [Pinecone proof](#pinecone-gateway-check) · [Run locally](#reproduce-locally) · [Set up Sprites](SPRITES.md) · [Verify the audit](#verify-an-audit)

Graft Pilot rehearses a FerretDB migration in isolation. It changes one order, checks that [Graft](../README.md) blocks publication, restores a clean checkpoint and verifies the retry.

[![Graft Pilot replay showing the failed copy of order 42](../assets/pilot.png)](https://graft-db.pages.dev/pilot)

## What happened to order 42?

On December 28, 2026, a PostgreSQL trigger changed the staged quantity from 3 to 4. Graft refused to publish the table. Fly restored the disposable fork in 4.061 seconds. The retry matched the original BSON and mapped values for all 1,000 orders.

Choose `Replay run` to step through the recording, or select a phase to inspect it. Playback is condensed. The [raw events](https://graft-db.pages.dev/evidence/87f475ebd41a.json) preserve the measured durations.

The workstation drove the Fly CLI and signed this run. The databases ran on Sprites. The recording predates the private controller and Pinecone integration.

Pilot was built for Fly.io Hack-mas 2026 in this repository. It wraps the [existing Graft engine](https://github.com/atharvamhaske/graft/tree/c5c7a4e93171bd79be40699ec65b3caa33830d7c). Use disposable fixtures only.

## Pinecone gateway check

In a separate [read-only check](evidence/pinecone-check.json), [Pilot](https://github.com/atharvamhaske/graft/commit/dcc822b) ran inside a temporary Sprite and searched `graft-memory` through `sprite.internal`. Pinecone returned HTTP 200 in 484 ms.

Pilot sent no `Api-Key` or `Authorization` header. Its process reported zero nonempty variables with credential-like names. The check does not scan files or other processes. The Sprite was deleted immediately afterward.

[Reproduce the check](SPRITES.md#check-pinecone-from-the-agent) before starting a migration. This receipt covers search only. The private controller, recovery lookup during a fault and write-back after verification still need an end-to-end Sprite run.

## Reproduce locally

With Go 1.27.4, Make and Docker installed, start at the Graft repository root. Run all subsequent commands inside `pilot/`.

```sh
cd pilot
docker pull postgres:16
docker pull ghcr.io/ferretdb/ferretdb:1.24.0
make test
make local
```

Pilot seeds 1,000 orders. It stops FerretDB and PostgreSQL, clones the database volume, and runs four Graft workers. A disposable PostgreSQL trigger changes order 42's quantity from 3 to 4. Pilot checks the actual mismatch, staged quantity and absence of the destination table. Only that failure permits recovery.

A second clone starts from the clean baseline. Pilot reruns Graft and independently checks all 1,000 source and destination BSON hashes and mapped values. The digest covers the concatenated binary SHA-256 row hashes in ID order. Watch for a final `verify` event with `published: true`.

Local events carry `backend: local-docker`. They demonstrate filesystem recovery on Docker volumes. They do not certify a Fly Sprite run. The lab uses loopback ports with no database password, so run it on a trusted workstation. Pilot removes its containers, network and volumes on exit.

## Inspect a run

Run `bin/pilot serve` from the same directory and open [the dashboard](http://127.0.0.1:8080). Follow the latest run or select a saved report from `.pilot/`. Expand phases, pause updates, copy the verified digest, download the selected JSON or check the dashboard process for credential-like variable names. The check never displays values.

To start a real Docker rehearsal from the dashboard, pull the two images above and run the following.

```sh
make build
PILOT_LOCAL_RUNS=1 bin/pilot serve
```

Open [127.0.0.1:8080](http://127.0.0.1:8080) and choose `Run local rehearsal`. Only one dashboard job can run at a time. Public mode disables the launch endpoint even when local runs are enabled. The dashboard cannot start or restore Sprites.

[Sprite deployment and demo](SPRITES.md) covers the private controller, connector grants and what still needs a live test.

## Verify an audit

On the [replay page](https://graft-db.pages.dev/pilot#audit), choose `Verify ZIP` to compare the download with the recorded SHA-256. The local dashboard also lets you change one byte in memory to see a mismatch.

To verify the published run independently, use OpenSSL 3, curl, unzip and shasum. The first check pins the ZIP to this README. The next two verify the Ed25519 signature and every file in the signed manifest.

```sh
(
  set -e
  cd "$(mktemp -d)"
  curl -fsSLo audit.zip https://graft-db.pages.dev/evidence/87f475ebd41a.zip
  echo '468418d7e3ca04911823133b0c73641a23e322203d452fb5f9793fba1b871c50  audit.zip' | shasum -a 256 -c -
  unzip -q audit.zip
  openssl pkeyutl -verify -pubin -inkey public.pem -rawin -in SHA256SUMS -sigfile signature.bin
  shasum -a 256 -c SHA256SUMS
  pwd
)
```

The last line prints the audit directory. From there, rebuild the ordered digest from the binary row hashes with `xxd` and compare it with the final `digest` in `report.json`.

```sh
tail -n +2 rows.csv | cut -d, -f2 | xxd -r -p | shasum -a 256
```

For your own run, use its ZIP and independently saved digest instead of the published pair above.

Each run uses a fresh Ed25519 signing key in memory. The signature protects the manifest. Anyone can replace a whole self-signed ZIP, so retain the separate ZIP digest. The signature alone cannot identify the operator.

The archive includes the report, observed quantity difference, ordered row hashes, an SVG timeline and a SQL quarantine preview that ends in `ROLLBACK`. Pilot uses checkpoint recovery. It never executes the preview SQL.
