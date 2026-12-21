# ADR-091: First join builds on the prepared config

- **Status:** accepted; built
- **Date:** 2026-12-03

## Context

`shrooms prepare` writes a starter config with a placeholder network key so a
machine can be configured (device name, listen port, relay, advertise,
`entry_nodes`, `delivery_port`, `name_servers`) and booted into waiting mode
before it is invited to a mesh.

Previously, `joinHere` constructed the joined config from `state.DefaultConfig()`
instead of reading what was already on disk, and the CLI sent default values
(`hostname`, `51820`) even when `--name` and `--port` were not typed. On
2026-12-03 an Orange Pi prepared with `entry_nodes` pointing at a LAN hub lost
that line on join and sat alone on the public fleet.

## Decision

1. **Build from the prepared config.** `joinHere` loads the existing config
   once through `state.LoadConfigUnvalidated` (falling back to
   `state.DefaultConfig()` only when no file exists, and returning an error if
   a file exists but does not parse). That single load also backs the "already
   has a mesh" guard via `base.Meshes()`, so a pre-rename config on the legacy
   path is never silently overwritten.
2. **Flags override only when typed.** Untyped `--name`, `--port`, and
   `--relay` keep what `prepare` wrote. Explicit `--relay=false` turns off a
   prepared `relay = true`. Changing `--port` without `--advertise` carries the
   new port into any prepared `advertise` entry that used the old port.
3. **Validate before spending the invite.** The merged config is validated with
   a placeholder key before `invite.Redeem` runs, so an invalid prepared config
   (empty `name`, zero `listen_port`, bad `mode`, etc.) fails before consuming
   the inviter's one-time token.
4. **Front-end parity.** Basecamp's `shrooms_core` omits `name` when empty so a
   waiting daemon keeps the prepared name, and sends `mesh` (which both waiting
   and running `/join` handlers accept; the waiting handler also accepts
   `label` for older cores).

## Consequences

- Operators can prepare a node with custom `entry_nodes`, `delivery_port`,
  `name_servers`, `name`, `listen_port`, `advertise`, or `relay` and run a
  plain `shrooms join <TOKEN>` without repeating any of them.
- A broken prepared config is reported immediately rather than after burning an
  invite token.
