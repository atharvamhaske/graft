# Rehearsing on Sprites 2

[Run 87f475ebd41a](https://graft-db.pages.dev/pilot#run) used the Fly CLI to checkpoint, fork, inject a fault, restore and verify 1,000 rows on Sprites. The database ran inside the fork. The workstation drove the CLI and signed the audit. This run did not use the private controller, Box or Pinecone.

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

For an automated rehearsal, configure Box, Pinecone and the [Fly private network](https://docs.fly.io/sprites/sprites-2/fly-private-network/) in the same organization first. Keep credentials in Fly. Limit access to the agent. A name prefix also matches longer names, so check the matching Sprites before saving.

Run this read-only check from the workstation with Bash or Zsh and jq. It prints missing provider names without printing account details. Stop on a nonzero exit. No Sprite needs to be running.

```sh
(
  set -eo pipefail
  fly sprites api -o "$ORG" /v1/oauth/connections |
    jq -e 'if (.connections | type) != "array" then error("Missing connector list")
           else (["box","pinecone","fly"] - [.connections[].provider]) as $missing
           | if $missing == [] then "Providers configured"
             else error("Missing providers: " + ($missing | join(", "))) end end'
)
```

The [organization list](https://docs.fly.io/sprites/api/connectors/list-connectors) only confirms configuration. Before seeding the database, check the actual agent grants using the commands below. Only a real gateway request confirms access to the selected file or index.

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

Create the agent with `fly sprites create -o "$ORG" pilot-agent --skip-console --idle-timeout 30s --max-cpus 1 --max-ram-gb 1`. Give only this Sprite access to the [connector gateway](https://docs.fly.io/sprites/sprites-2/connectors/). Authorize Box using the Fly dashboard and allow reads of one runbook file and uploads to a dedicated audit folder. For Pinecone, configure an integrated embedding index with input field `text` and namespace `graft`. Set credentials in the Fly dashboard only.

Check the grants from the workstation after creating the agent.

```sh
fly sprites connectors find -o "$ORG" -s pilot-agent --json box
fly sprites connectors find -o "$ORG" -s pilot-agent --json pinecone
```

An available connector still needs authorization. A restricted connector needs an access policy change. Confirm the granted routes against each provider's API usage example. Configure the following nonsecret settings.

| Setting | Value |
|---|---|
| PILOT_BOX_ROUTE | Gateway path after /v1/gateway/ and before /files/content. It must start with box/ and the connection ID and reach the Box upload host. |
| PILOT_BOX_METADATA_ROUTE | Box gateway path before /files, routed to the metadata host |
| PILOT_BOX_RUNBOOK | Numeric file ID of the Box runbook |
| PILOT_BOX_FOLDER | Numeric ID of the private audit folder |
| PILOT_PINECONE_ROUTE | Gateway path starting with pinecone/ and the connection ID, routed to the index host before /records/namespaces/graft |
| PILOT_CONTROLLER | Controller app hostname ending in .internal |

Never configure a provider authorization header, paste tokens into the shell, or bypass a denied route. If a gateway cannot route the upload or index host, stop and check the connection settings. Pilot reads the Box file description through the metadata route. Set the description to exactly `pilot/v1 orders.qty 3->4 restore_clean_fork` for a first run. This authorizes one clean retry only after the measured order 42 mismatch. Pilot restores the disposable fork and reruns the copy with the corrupting trigger omitted. A different description blocks recovery.

After the first successful run, wait for Pinecone to index the verified action. Set the description to `pilot/v1 orders.qty 3->4 restore_clean_fork require-history` to require a matching, verified record. Search results cannot supply code or change the destination. A gateway failure stops the run. Only the synthetic failure signature, action, verification flag and random run ID go to Pinecone.

Box receives a signed ZIP after verification. Its internal report captures evidence before archiving. The dashboard report additionally includes the ZIP digest and subsequent gateway receipts. The public view redacts connection and runbook IDs.

Upload the agent and register the read-only view. Use a writable directory owned by the Sprite user for both commands.

```sh
fly sprites exec -o "$ORG" -s pilot-agent -- sh -ec 'test "$(id -u)" != 0 && sudo -n install -d -m 750 -o "$(id -u)" -g "$(id -g)" /opt/pilot'
fly sprites file push -o "$ORG" -s pilot-agent bin/linux-amd64/pilot /opt/pilot/pilot
fly sprites exec -o "$ORG" -s pilot-agent -- sudo -n chmod 755 /opt/pilot/pilot
fly sprites services register -o "$ORG" -s pilot-agent http --cwd /opt/pilot --port 8080 -e PILOT_PUBLIC_VIEW=1 -- /opt/pilot/pilot serve
```

Keep the URL private during setup. Only publish the sanitized view once reviewed. The dashboard has no run or restore endpoint.

## Private controller

Create a dedicated Fly app with no public services or public IP. Supply PILOT_ORG and a scoped SPRITE_TOKEN to that Machine alone using Fly secrets. Build Dockerfile.controller from `pilot/` with Linux amd64 and use fly.controller.toml. Connect the agent via the [Fly private network connector](https://docs.fly.io/sprites/sprites-2/fly-private-network/) to only the controller on TCP 8081. The controller trusts the organization's private network. Run it in an isolated network without untrusted peers.

Start exactly one controller Machine per run. For a new app use `fly deploy --ha=false --config fly.controller.toml --app "$CONTROLLER_APP"` to avoid a second Machine. Check the count with `fly machines list --app "$CONTROLLER_APP"` before running the agent. It accepts a single ordered sequence for four minutes and never accepts a user-selected command or target. From the agent's /opt/pilot directory with the settings above, run `./pilot sprite`. The controller checkpoints the cold template, creates a random fork and takes a fresh checkpoint on it. Only this fork is eligible for restore and cleanup. No Fly control token enters either Sprite.

Immediately after forking, the controller sets a $0.50 monthly usage limit on the disposable Sprite. It checks the returned name, amount and limit status before starting database work. A rejected limit triggers cleanup. This limit does not cover creation, other Sprites or the private Machine. Usage estimates may lag.

The controller checks the Sprite name and checkpoint ID in the Fly restore receipt. The fault phase creates a `.pilot-fault` directory after the checkpoint. If it survives the restore, the fixture refuses to start PostgreSQL. Investigate the failed restore and discard the disposable fork. Never delete the marker to force a retry.

Check `fly sprites list -o "$ORG"` after the run. A controller crash or interrupted API response may leave a fork. Confirm its name in the controller logs before removing that specific disposable resource. Stop or destroy unused resources before credit expires.

## Acceptance and recording

1. Show a real run with backend `sprite` and a fresh run ID.
2. Show the fork ID, original checkpoint and failed publication for order 42.
3. Show the recovery decision and successful restore against the fork's own checkpoint.
4. Confirm all 1,000 rows, the ordered BSON digest and a published destination.
5. Show actual gateway responses and open the returned Box file. Compare its ZIP SHA-256 to the dashboard and verify the signature using the README.
6. Show the agent's startup check and /api/env-check. They count variable names only. Independently inspect the deployed file inventory and connector grants. Never display secret values.

Record actual elapsed time. If the run exceeds a minute, label edits or time compression. A public post tagging @flydotio and the submission form should use the verified demo only.
