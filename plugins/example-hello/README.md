# example-hello

Reference plugin for the BetterDesk plugin system. It exercises every
extension point v1 offers:

- a console page (`/plugins/example-hello`) with a sidebar entry under **Tools**,
- console-wide CSS/JS injected through `inject.styles` / `inject.scripts`,
- a dashboard widget injected through `inject.slots`,
- a **Settings → Hello Plugin** tab (`/settings?tab=example-hello`),
- signed `peer_online` / `peer_offline` event hooks,
- a managed backend service (`service.py`) reachable through
  `/api/plugins/example-hello/...` that the page calls for its status.

Contract and manifest reference: [`docs/features/PLUGINS.md`](../../docs/features/PLUGINS.md).

## Try it

1. Copy this directory into the server's plugins directory
   (`<key file dir>/plugins/example-hello`, or `$PLUGINS_DIR/example-hello`).
2. The server starts `python -u service.py` as a managed service on an assigned
   loopback port and waits for `/health`. Python 3.9+ is required; remove the
   `service` block from `plugin.json` to run without it.
3. Restart the server and open the Go console at `/plugins/example-hello`. The
   dashboard widget, the hello page and the settings tab appear for roles with
   `device.view` (the settings tab needs `server.config`).
4. Optional hooks demo: run `python hooks/receiver.py` and watch
   `peer_online` / `peer_offline` events arrive signed.
5. Change the `hooks.secret` in `plugin.json` before using this outside a lab:
   the value shipped here is public and only meant for local testing.
