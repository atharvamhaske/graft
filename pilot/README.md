# Graft Pilot

[Watch the 50-second replay](https://graft-db.pages.dev/evidence/pilot-walkthrough.mp4) · [Interactive replay](https://graft-db.pages.dev/pilot) · [Run locally](#reproduce-locally) · [Sprite setup](SPRITES.md) · [Verify the audit](#verify-an-audit)

Graft Pilot rehearses a FerretDB migration on a disposable copy. It introduces one wrong quantity, checks that Graft blocks publication, restores a clean checkpoint and verifies every row on retry.

Pilot is the Fly.io Hack-mas entry. The [Graft migration engine](https://github.com/atharvamhaske/graft/tree/c5c7a4e93171bd79be40699ec65b3caa33830d7c) predates the event. Never run the fault injector on production data.

[![Graft Pilot dashboard showing the five measured phases](../assets/pilot-dashboard.png)](https://graft-db.pages.dev/pilot#audit)

## What ran on Fly

| Evidence | Result |
|---|---|
| [Recorded migration](https://graft-db.pages.dev/evidence/7a74gb7zcgpimnax.json) | A trigger changed order 42 from 3 to 4. Graft kept the target unpublished. |
| [Recovery](https://graft-db.pages.dev/pilot#run) | Fly restored the fork in 4.775 s. The retry matched all 1,000 rows. |
| [Signed ZIP](https://graft-db.pages.dev/evidence/7a74gb7zcgpimnax.zip) | Includes the quantity difference, row hashes, report, timeline and SQL preview. |
| [Pinecone through the gateway](https://graft-db.pages.dev/pilot#gateway) | Search returned HTTP 200 in 481 ms. Pinecone accepted the write with HTTP 202 in 583 ms. |

The agent reached a private Fly Machine over WireGuard. The workstation set the fork’s spending limit. The controller confirmed the limit before starting the copy.

The search returned no verified match, so Pilot used its built-in rule for order 42. The signed ZIP includes the search. Pilot submitted the recovery to Pinecone after signing, so the write receipt appears only in the final JSON. HTTP 202 confirms acceptance. A later search would be needed to prove recall.

## How it works

![Pilot agent, private controller, disposable database fork, Pinecone and Witness](../docs/pilot.png)

[Edit in Excalidraw](../docs/pilot.excalidraw) · [Deployment guide](SPRITES.md)

1. The controller checkpoints the stopped databases, creates a fork and checkpoints that fork.
2. Four workers copy the orders. Pilot permits one retry only for the expected difference on order 42.
3. The agent looks up a verified recovery in Pinecone. An empty result uses the built-in fixture rule. A gateway error stops recovery.
4. The controller restores the fork. Graft repeats the copy without the trigger. Pilot checks mapped values and BSON hashes before signing the audit.
5. Witness can independently verify the signed files and rebuild the ordered digest without database access.

## Pinecone gateway check

[Inspect the recorded request](https://graft-db.pages.dev/pilot#gateway) or [repeat the search](SPRITES.md#check-pinecone-from-the-agent). Pilot sent neither an API key nor an Authorization header. Its process reported zero nonempty variables with credential-like names. This scan covers only that process’s environment names.

### HTTP cassettes

On an authorized Sprite, set `PILOT_PINECONE_ROUTE` as described in the setup guide. Recording makes one real search and uses provider quota. Choose a new file outside the dashboard’s `.pilot/` directory.

```sh
bin/pilot record search.json
bin/pilot replay search.json
```

Replay uses an offline HTTP transport. It checks the method, path, API version and request digest before passing the recorded response to the same decision logic. The cassette retains only recognized signature and action values and verification flags. It omits credentials, connection IDs and document text. A replay is never evidence of live access. The earlier search receipt contains no response body and cannot serve as a cassette.

## Practice a recovery

[Try the two exercises](https://graft-db.pages.dev/pilot#practice). Decide whether to publish when the quantity changes on order 42. Then see what happens to the ZIP checksum when one byte changes. Both exercises run in your browser using recorded evidence.

## Reproduce locally

With Go 1.27.4, Make and Docker installed, start at the Graft repository root. Run all subsequent commands inside `pilot/`.

```sh
cd pilot
docker pull postgres:16
docker pull ghcr.io/ferretdb/ferretdb:1.24.0
make test
make local
```

Look for `verify` with `published: true`. Docker clones local volumes for recovery. The lab uses passwordless loopback connections on a trusted workstation and removes its containers, network and volumes on exit.

### Trace a rehearsal

Capture the five phases in the Pilot process. Child processes such as Graft have separate runtimes. Pilot refuses to overwrite an existing trace. Keep traces private.

```sh
dir=$(mktemp -d)
PILOT_TRACE="$dir/run.trace" bin/pilot local
gofunc inspect "$dir/run.trace" > "$dir/run.json"
go tool trace "$dir/run.trace"
```

[GoFunc](https://github.com/atharvamhaske/gofunc) exports the events as JSON. In Go’s trace viewer, open the `pilot.rehearsal` task to inspect each phase.

## Inspect a run

Run `bin/pilot serve` from the same directory and open [the dashboard](http://127.0.0.1:8080). Follow the latest run or select a saved report from `.pilot/`. Expand phases, pause updates, copy the verified digest, download the selected JSON or check the dashboard process for credential-like variable names. The check never displays values.

Select a phase to open its evidence. Switch between seconds and share of measured time. The [Prometheus endpoint](http://127.0.0.1:8080/metrics) exposes per-run gauges for phase duration, gateway requests, errors and cumulative gateway latency. Use `/metrics?run=<id>` to select a saved run. The timings exclude unmeasured work between phases.

To start a real Docker rehearsal from the dashboard, pull the two images above and run the following.

```sh
make build
PILOT_LOCAL_RUNS=1 bin/pilot serve
```

Open [127.0.0.1:8080](http://127.0.0.1:8080) and choose `Run local rehearsal`. Only one dashboard job can run at a time. Public mode disables the launch endpoint even when local runs are enabled. The dashboard cannot start or restore Sprites.

[Sprite deployment and demo](SPRITES.md) covers the private controller, connector grants and what still needs a live test.

## Verify an audit

From `pilot/`, check the recorded ZIP against the report in this checkout.

```sh
make build
run=../site/public/evidence/7a74gb7zcgpimnax
bin/pilot witness "$run.zip" "$run.json"
```

Witness checks the ZIP digest, Ed25519 signature, five manifest entries and all 1,000 ordered row hashes. It reads the archive in memory without extracting it. Trust the report source independently of the ZIP.

### GitHub and GitLab

On a separate Sprite with read-only repository access, Witness can read a report from `site/public/evidence/<run-id>.json` at a pinned commit. Supply the ZIP locally. The GitLab example requires a mirror containing that commit. Witness verified the published ZIP against the report fetched directly from GitHub at the commit below. Both Sprite gateway paths have local HTTP tests only.

```sh
rev=0e04292070b128820d868ec020c64ccc57f80d2d
bin/pilot witness 7a74gb7zcgpimnax.zip "github/${GITHUB_CONNECTION_ID:?}" atharvamhaske/graft "$rev"
bin/pilot witness 7a74gb7zcgpimnax.zip "gitlab/${GITLAB_CONNECTION_ID:?}" "${GITLAB_PROJECT:?}" "$rev"
```

### Record a verified audit in WorkOS

This optional command sends one [WorkOS Audit Logs event](https://workos.com/docs/reference/audit-logs/event/create) after Witness checks the ZIP against an independently trusted report. The target ID is the ZIP’s SHA-256 digest. No order data leaves Pilot. Repeating the command for the same organization and ZIP sends the same idempotency key.

1. In WorkOS staging, configure event `audit.verified` version 1 with actor type `service` and target type `audit`.
2. In Fly, create a [Custom API connector](https://docs.fly.io/sprites/concepts/connectors) with a unique name such as `graft-workos-staging`. Set the base URL to `https://api.workos.com` and let Fly attach the WorkOS staging key as a Bearer token in the Authorization header. Keep that key off the Sprite. Restrict access to the verifying Sprite and `POST /audit_logs/events`.
3. On that Sprite, run `sprite-env connectors find api.workos.com`. Check the granted gateway URL ends in `/custom_api/<connection-id>` and points to your WorkOS connector. Set `WORKOS_CONNECTION_ID` to that ID and `WORKOS_ORG_ID` to the staging organization's ID. Confirm the gateway forwards `Idempotency-Key` before relying on retry deduplication.
4. From the Pilot directory, run the export only when you intend to write an event. Provider charges may apply.

```sh
export PILOT_WORKOS_ROUTE="custom_api/${WORKOS_CONNECTION_ID:?}"
export PILOT_WORKOS_ORG="${WORKOS_ORG_ID:?}"
run=../site/public/evidence/7a74gb7zcgpimnax
bin/pilot workos "$run.zip" "$run.json"
```

Look for `workos_confirmed` set to `true` after the redacted HTTP receipt. The command has local HTTP tests only. The public rehearsal did not use WorkOS.

### Optional spoken verdict

On a Sprite with a Deepgram connection, set `PILOT_DEEPGRAM_ROUTE` to `deepgram/<connection-id>` and run `bin/pilot brief audit.zip report.json verdict.mp3`. Witness checks the audit before sending a fixed summary for speech synthesis. This path has fixture tests only. Live requests may cost money.

### Manual verification

On the [replay page](https://graft-db.pages.dev/pilot#audit), choose `Verify ZIP` to compare the download with the recorded SHA-256. Supported browsers also check the Ed25519 signature and all five file hashes, then combine the 1,000 ordered row hashes and compare the digest with the report. Choose `Change a byte` to test a copy in memory.

To verify the published run independently, use OpenSSL 3, curl, unzip and shasum. The first check pins the ZIP to this README. The next two verify the Ed25519 signature and every file in the signed manifest.

```sh
(
  set -e
  cd "$(mktemp -d)"
  curl -fsSLo audit.zip https://graft-db.pages.dev/evidence/7a74gb7zcgpimnax.zip
  echo 'd4dd761d1629c65fb8765f63a97ec6af7e8a313c5e89659baabc0edb2f8389ba  audit.zip' | shasum -a 256 -c -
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
