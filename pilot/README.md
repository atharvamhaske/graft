# Graft Pilot

[Explore the recorded Sprite run](https://graft-db.pages.dev/pilot) · [Download the signed audit](https://graft-db.pages.dev/evidence/87f475ebd41a.zip)

A personal agent for rehearsing a FerretDB migration in isolation. It tests whether [Graft](../README.md) catches one corrupted order before publishing, then verifies a clean retry.

Built for Fly.io Hack-mas 2026. Pilot uses the Graft engine from this checkout. The [original engine](https://github.com/atharvamhaske/graft/tree/c5c7a4e93171bd79be40699ec65b3caa33830d7c) predates the event.

Use disposable fixtures only. Never connect the fault injector to a production database.

[Sprite setup](SPRITES.md) uses Pinecone to remember verified recoveries. Download signed audits directly from the dashboard. The recorded run above predates the connector.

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

Choose `Verify ZIP` in the dashboard to compare the archive with the run report using SHA-256. Then choose `Change one byte`. The browser changes a copy in memory and shows its new digest. The stored ZIP stays intact. This checks file integrity. Use the steps below to check the signature.

Download the ZIP from a verified run. Compare its SHA-256 with the value you recorded separately from the dashboard. Extract it into an empty directory and run these commands there with OpenSSL 3.

```sh
openssl pkeyutl -verify -pubin -inkey public.pem -rawin -in SHA256SUMS -sigfile signature.bin
shasum -a 256 -c SHA256SUMS
```

Each run uses a fresh Ed25519 signing key in memory. The signature protects the manifest. Anyone can replace a whole self-signed ZIP, so retain the separate ZIP digest. The signature alone cannot identify the operator.

The archive includes the report, observed quantity difference, ordered row hashes, an SVG timeline and a SQL quarantine preview that ends in `ROLLBACK`. Pilot uses checkpoint recovery. It never executes the preview SQL.
