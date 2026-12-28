# Rehearsing on Sprites 2

[Run 87f475ebd41a](https://graft-db.pages.dev/pilot#run) used the Fly CLI to checkpoint, fork, inject a fault, restore and verify 1,000 rows on Sprites. The database ran inside the fork. The workstation drove the CLI and signed the audit. It predates the private controller and Pinecone integration. [Verify the signed report](README.md#verify-an-audit) without starting a Sprite.

Run workstation commands from the `pilot/` directory of the Graft checkout.

## Check access first

Check the personal organization from an authenticated workstation.

```sh
export ORG=personal
fly billing show -o "$ORG"
fly billing credits -o "$ORG"
fly sprites list -o "$ORG"
```

Check the active plan and remaining allowance in the Fly dashboard. Purchased credit and included usage are separate. Adding a card to Developer does not put the organization on Free. On the [Free plan](https://docs.fly.io/about/free-plan), exceeding the monthly allowance with a card triggers a switch to Developer and charges for the full month. The allowance is not a spending cap. Stop if access is restricted or the rehearsal could exceed the approved credit.

Pilot needs all three Free plan Sprite slots for the template, agent and temporary fork. Wait for any previous fork to finish deleting before starting the next run.

## Check connections before starting compute

For an automated rehearsal, configure Pinecone and the [Fly private network](https://docs.fly.io/sprites/sprites-2/fly-private-network/) in the same organization first. Keep credentials in Fly. Limit access to the agent. A name prefix also matches longer names, so check the matching Sprites before saving.

Run this read-only check from the workstation with Bash or Zsh and jq. It prints missing provider names without printing account details. Stop on a nonzero exit. No Sprite needs to be running.

```sh
(
  set -eo pipefail
  fly sprites api -o "$ORG" /v1/oauth/connections |
    jq -e 'if (.connections | type) != "array" then error("Missing connector list")
           else (["pinecone","fly"] - [.connections[].provider]) as $missing
           | if $missing == [] then "Providers configured"
             else error("Missing providers: " + ($missing | join(", "))) end end'
)
```

The [organization list](https://docs.fly.io/sprites/api/connectors/list-connectors) only confirms configuration. Before seeding the database, check the actual agent grants using the commands below. Only a real gateway request confirms access to the selected index.

## Prepare the template

Set ORG to the authorized Sprites organization slug. Run `make linux` for Linux amd64. Verify the Sprite architecture before pushing binaries. Create the template with `fly sprites create -o "$ORG" pilot-template --skip-console --idle-timeout 30s --max-cpus 2 --max-ram-gb 2`. On that Sprite, install PostgreSQL 18 and the Linux [FerretDB 1.24.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.24.0) executable matching that architecture. Create `/opt/pilot` with the command below before installing FerretDB. Run the fixture as the unprivileged Sprite user. Put `initdb`, `pg_ctl` and `createdb` on the noninteractive PATH, and put FerretDB at `/opt/pilot/ferretdb`. Reserve ports 55432 and 57017 for Pilot. Keep this Sprite private, with no connector grants or automations.

From the workstation, prepare the template directory. The default Sprite user needs passwordless sudo for directory setup and permissions on [root-owned uploads](https://docs.fly.io/sprites/sprites-2/troubleshooting).

```sh
fly sprites exec -o "$ORG" -s pilot-template -- sh -ec 'test "$(id -u)" != 0 && sudo -n install -d -m 750 -o "$(id -u)" -g "$(id -g)" /opt/pilot'
```

After installing FerretDB, check the database tools and seed the template without forwarding database ports to the workstation.

```sh
fly sprites exec -o "$ORG" -s pilot-template -- sh -ec 'command -v initdb && command -v pg_ctl && command -v createdb'
tar -czf - -C bin/linux-amd64 graft worker fixture | fly sprites exec -o "$ORG" -s pilot-template --no-port-forward --stdin -- tar -xzf - -C /opt/pilot
fly sprites exec -o "$ORG" -s pilot-template -- sudo -n chmod 755 /opt/pilot/fixture /opt/pilot/ferretdb /opt/pilot/graft /opt/pilot/worker
fly sprites exec -o "$ORG" -s pilot-template --no-port-forward -- /opt/pilot/fixture seed
```

Confirm 1,000 fixture rows and a clean exit. Each phase stops FerretDB and PostgreSQL before returning. Never put external databases behind this test. Restoring the fork only resets files inside that Sprite.

## Set up the agent

Create the agent with `fly sprites create -o "$ORG" pilot-agent --skip-console --idle-timeout 30s --max-cpus 1 --max-ram-gb 1`. Give only this Sprite access to the [connector gateway](https://docs.fly.io/sprites/sprites-2/connectors/). Create a Pinecone document index named `graft-memory` with a dense embedding on the string field `text`. Pilot uses the [Documents API](https://docs.pinecone.io/guides/get-started/quickstart) and the `graft` namespace. Set credentials in the Fly dashboard only.

Check the grants from the workstation after creating the agent.

```sh
fly sprites connectors find -o "$ORG" -s pilot-agent --json pinecone
```

An available connector still needs authorization. A restricted connector needs an access policy change. Confirm the granted routes against each provider's API usage example. Configure the following nonsecret settings.

| Setting | Value |
|---|---|
| PILOT_PINECONE_ROUTE | `pinecone/<connection-id>/indexes/graft-memory` from the Fly gateway example, without a leading slash |
| PILOT_CONTROLLER | Controller app hostname ending in .internal |

Keep provider keys in Fly. Leave all four `PILOT_BOX_*` settings unset for Pinecone alone. Partial Box settings stop the run.

Pilot checks that order 42 changed from 3 to 4 before it queries Pinecone. On an empty search it allows one clean retry for that exact fixture. A later match must have the same signature and a verified recovery action to count as history. A gateway error stops the run. After verification, Pilot saves the synthetic signature, action, verification flag and random run ID in Pinecone. Download the signed ZIP from the dashboard before deleting the agent.

## Check Pinecone from the agent

Stream the binary into a new file owned by the Sprite user. Check its digest before installing it. Run these commands from `pilot/` in Bash or Zsh.

```sh
fly sprites exec -o "$ORG" -s pilot-agent -- sh -ec 'test "$(id -u)" != 0 && sudo -n install -d -m 750 -o "$(id -u)" -g "$(id -g)" /opt/pilot'
set -o pipefail
digest=$(shasum -a 256 bin/linux-amd64/pilot | cut -d' ' -f1)
gzip -c bin/linux-amd64/pilot | fly sprites exec -o "$ORG" -s pilot-agent --stdin --no-port-forward -- sh -ec '
  test "$(id -u)" != 0
  umask 077
  tmp=$(mktemp /opt/pilot/.upload.XXXXXX)
  trap "rm -f $tmp" EXIT
  gzip -dc >"$tmp"
  echo "$1  $tmp" | sha256sum -c -
  chmod 700 "$tmp"
  mv -f "$tmp" /opt/pilot/pilot
' sh "$digest"
```

Before starting the controller, run a read-only search from the agent with the route set on your workstation.

```sh
fly sprites exec -o "$ORG" -s pilot-agent --no-stdin --no-port-forward -- env "PILOT_PINECONE_ROUTE=$PILOT_PINECONE_ROUTE" /opt/pilot/pilot check
```

This wakes the Sprite and uses Pinecone search quota. It creates no fork and writes no records. Look for `ok: true`, a successful HTTP status and both credential header flags set to false. The environment check counts credential-like names with nonempty values in the current process only. An empty search can pass. This proves read access only.

[See a successful search receipt](evidence/pinecone-check.json). For a check-only run, delete the disposable Sprite when finished. Skip the remaining steps.

## Serve the dashboard

```sh
fly sprites services register -o "$ORG" -s pilot-agent http --cwd /opt/pilot --port 8080 -e PILOT_PUBLIC_VIEW=1 -- /opt/pilot/pilot serve
```

Keep the URL private during setup. Only publish the sanitized view once reviewed. The dashboard has no run or restore endpoint.

## Private controller

Create a dedicated Fly app with no public services or public IP. Supply PILOT_ORG and a scoped SPRITE_TOKEN to that Machine alone using Fly secrets. Build Dockerfile.controller from `pilot/` with Linux amd64 and use fly.controller.toml. Connect the agent via the [Fly private network connector](https://docs.fly.io/sprites/sprites-2/fly-private-network/) to only the controller on TCP 8081. The controller trusts the organization's private network. Run it in an isolated network without untrusted peers.

Start exactly one controller Machine per run. For a new app use `fly deploy --ha=false --config fly.controller.toml --app "$CONTROLLER_APP"` to avoid a second Machine. Check the count with `fly machines list --app "$CONTROLLER_APP"` before running the agent. It accepts a single ordered sequence for four minutes and never accepts a user-selected command or target. Prepare the workstation limit check below first. From the agent's /opt/pilot directory with the settings above, run `./pilot sprite`. The controller checkpoints the cold template, creates a random fork and takes a fresh checkpoint on it. Only this fork is eligible for restore and cleanup. No Fly control token enters either Sprite.

### Confirm the fork limit

Fly [restricts spending limit changes](https://docs.fly.io/sprites/api/2026-12-01/sprites/update-a-sprite) to organization admins and unrestricted tokens. The scoped controller in the [private checkpoint run](evidence/private-controller.json) could create a fork but could not set its limit. It deleted the fork before any data moved.

The supplied Machine config sets `PILOT_EXTERNAL_LIMIT=1`. Keep the controller token restricted. Before starting the rehearsal, follow `fly logs -a "$CONTROLLER_APP"` on the workstation. When the controller logs `waiting for workstation spending limit`, confirm the new fork belongs to this run. Use the admin login on the workstation to set its limit within 45 seconds.

```sh
fly sprites spend-limit set -o "$ORG" "${FORK_NAME:?use the exact new pilot-run name from the log}" 0.50 --json
```

The controller checks the fork name, amount and limit status every two seconds. It proceeds only with an unused or partially used $0.50 limit. A timeout or read error triggers cleanup. This path has local tests only. The limit excludes creation, other Sprites and the private Machine. Usage estimates may lag.

The controller checks the Sprite name and checkpoint ID in the Fly restore receipt. The fault phase creates a `.pilot-fault` directory after the checkpoint. If it survives the restore, the fixture refuses to start PostgreSQL. Investigate the failed restore and discard the disposable fork. Never delete the marker to force a retry.

If the agent stops between checkpoint and verification, it requests cleanup from the controller with the same run ID. The controller rejects further migration steps and deletes only its disposable fork. If deletion fails, controller shutdown retries it. On SIGINT or SIGTERM the controller stops accepting requests, waits up to two minutes for active requests and tries to delete the fork. Fly’s 180-second shutdown window is best effort.

Check `fly sprites list -o "$ORG"` after the run. A controller crash or interrupted API response may leave a fork. Confirm its name in the controller logs before removing that specific disposable resource. Stop or destroy unused resources before credit expires.

## Acceptance and recording

1. Show a real run with backend `sprite` and a fresh run ID. The published `sprite-cli` replay cannot demonstrate private networking or gateway access.
2. Show the fork ID, original checkpoint and failed publication for order 42.
3. Show the recovery decision and successful restore against the fork's own checkpoint.
4. Confirm all 1,000 rows, the ordered BSON digest and a published destination.
5. Show actual gateway responses and download the signed audit. Compare its ZIP SHA-256 to the dashboard and verify the signature using the README.
6. Show the agent's startup check and /api/env-check. They count variable names only. Independently inspect the deployed file inventory and connector grants. Never display secret values.

Record actual elapsed time. If the run exceeds a minute, label edits or time compression. A public post tagging @flydotio and the submission form should use the verified demo only.
