# Graft Pilot

A personal agent for rehearsing a FerretDB migration in isolation. It tests whether [Graft](https://github.com/atharvamhaske/graft) catches one corrupted order before publishing, then verifies a clean retry.

Built for Fly.io Hack-mas 2026. Pilot is a separate project. The migration engine predates the event and is pinned to [c5c7a4e](https://github.com/atharvamhaske/graft/tree/c5c7a4e93171bd79be40699ec65b3caa33830d7c).

Use disposable fixtures only. Never connect the fault injector to a production database.
