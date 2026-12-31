# 100. An idle path is renewed at the keepalive's pace

**Status:** proposed (issue #53); built.

## Context

A peer's direct path is trusted for 15 s after its last pong (`PathFresh`)
and renewed every 5 s (`PathRefresh`), whether or not anything uses the
tunnel. Probes go out on the 3 s tick, so a direct peer costs a ping and a
pong each way about every 6 s, all day. On a phone each of those wakes the
radio (issue #53). The pace exists so that a path that dies under traffic is
replaced by the relay within seconds; with no traffic nothing is waiting for
that.

Tailscale, whose 6.5 s trust `PathFresh` was modelled on, stops its
heartbeat when a path has carried nothing for 45 s.

## Decision

A peer whose tunnel carries nothing but its own upkeep for 30 s (`IdleAfter`)
is idle. Its working path is trusted for 45 s (`PathFreshIdle`) and renewed
every 25 s (`PathRefreshIdle`), the pace of WireGuard's keepalive. A renewal
that gets no answer is tried again every tick, so several can be lost before
the path lapses.

- **Idle is read from WireGuard's byte counters** on the probe tick
  (`noteActivity`). A keepalive each way, and a handshake with the keepalive
  that confirms it in the tick where the handshake time moves, are upkeep.
  Anything more is traffic: the smallest packet a person sends through a
  tunnel is larger than two keepalives.
- **Traffic ends it at once.** The path is due on the tick that sees the
  traffic, and keeps the idle trust for 5 s (`PathWake`) while that probe is
  out, so the first packets do not find the path expired and go by the relay.
- **A member relay is idle only when every peer is.** What it carries for
  this node is counted on the peers it carries it to, not on its own tunnel.
- **Every node does this**, not only phones. A phone is woken by its peers'
  probes as much as by its own, and both ends of a tunnel see the same
  traffic, so they go idle together.
- `status` carries the daemon's verdict on each path (`fresh`), and
  `shrooms paths` prints that. It used to judge the pong's age against
  `PathFresh` itself, which is no longer the only limit.

Nothing changes on the wire, and a peer under traffic is treated as before.

## Consequences

- An idle direct peer costs about two probe rounds a minute where it cost
  ten. Measured with two daemons joined by a veth: 5 rounds in 30 s under
  ping, 2 in 60 s idle, on both.
- A path that dies while idle is noticed later: within 45 s, where it was
  15 s (26 s in the same run). One that dies under traffic, as before (13 s).
- The first traffic toward a peer that died while idle waits for the tick to
  see it and for `PathWake`: up to about 8 s before the path is dropped.
  Before, the path would already have been dropped.
- A node built before this renews every 5 s whatever its peer does, and is
  answered. The saving is whole only when both ends have it.
- The keepalives themselves are untouched: 25 s per peer, as before.

## What would change our mind

Tunnels that sit idle and are found dead when used, often enough to notice.
Or WireGuard's keepalive going away for idle peers, which would make this
renewal the only thing holding a NAT mapping open: 25 s would then have to be
checked against the mappings' lifetimes, not chosen to match the keepalive.
