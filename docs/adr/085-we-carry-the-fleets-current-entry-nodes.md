# 085. We carry the public fleet's current entry nodes

**Status:** accepted 2026-11-29 by the owner ("please do it and inform other
agents"); built.

## Context

A Delivery node bootstraps from its preset's entry nodes, compiled into
liblogosdelivery, and from what our machines published (ADR-031), which a node
can only use when it starts. On 2026-11-27 the logos.test fleet's keys were
rotated (logos-delivery #4874, #4875): the same six hosts, new peer IDs (and
Kademlia bootstrap nodes on a second port, which are not entry nodes). Our libraries, the desktops' and the
phone's vendored one, carried the old IDs, so every bootstrap dial reached the
right machine and failed its identity check.

By the 28th the vps had 62 delivery peers and every other machine one, the same
one; the phone lost most of the mesh. Tunnels already up kept working; finding a
peer again did not. logos.test has no DNS discovery tree that would have
followed the rotation.

## Decision

- `state.EntryNodesFor(cfg)`: the configured `entry_nodes` first, then the
  current addresses for the node's preset as this repository carries them
  (`internal/state/presetentry.go`, logos.test only), each once. The daemon,
  the phone and `shrooms invite` build their nodes from it; learned addresses
  follow as before.
- The library adds these to the preset's compiled-in list rather than replacing
  it, so the stale ones cost a failed dial each and nothing else.
- Taken from upstream's `networks_config.nim` (master 686d3b78). When the fleet
  rotates again, update the list from there.
- Until a build carries this, a machine can be unblocked with the same six
  addresses in `entry_nodes` in its config and a restart of its daemon.

## Consequences

- Machines and phones built with this find the fleet again whatever their
  library's preset says.
- A second copy of a list that changes: it goes stale at the next rotation like
  the compiled-in one, and nothing tells us. It goes when our library is rebuilt
  against a logos-delivery carrying the current list (the Delivery v0.40
  migration), and a DNS discovery tree for logos.test would end the problem.
