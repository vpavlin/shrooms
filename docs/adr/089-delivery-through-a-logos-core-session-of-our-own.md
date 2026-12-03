# 089. Delivery through a Logos Core session of our own

**Status:** proposed 2026-12-03 by the owner ("separate delivery and use logos
way"); nothing built. The work is tracked in issue #78.

_Numbered 089: 087 (macOS support, #75) and 088 (phones on v0.41, #77) are in
open pull requests._

## Context

The daemon links liblogosdelivery itself, through cgo in `internal/waku`, and
every move of Delivery has meant rebundling it:

- v0.40 changed the C ABI to typed CBOR calls, so the Go binding was rewritten
  and put behind a build tag (ADR-071);
- the library ships in our own release (deps-v4), with TinyCBOR headers, and
  the image needed `libgomp1`;
- a key rotation in the public fleet left the compiled-in entry nodes stale,
  and we carry the current ones ourselves (ADR-085).

RLN crossed the other way. `rln_module` is a Logos Core module, so the daemon's
proofs come from it in a logosctl session beside the daemon, through
`shrooms-rln-helper` and the library's plugin (ADR-086, stage 2). That is glue
of its own: a helper on the host, logosctl's argument coercion, and a crash
in the library when replies came from many threads.

Logos runs its pieces as modules in a Logos Core session: Delivery as
`delivery_module`, which bridges to `rln_module` in-process, Storage as
`storage_module`, a blockchain node likewise.

## Decision

- **The boundary moves from RLN to the whole of Delivery.** On desktops the
  daemon runs Delivery as `delivery_module` in a Logos Core session, and stops
  linking the library. Newer Delivery then comes as a newer module; RLN is the
  module's own business, and `rln_helper` and `shrooms-rln-helper` go away.
- **A session of our own, never Basecamp's.** A laptop may run no Basecamp,
  several, or close them, and the mesh must not notice. The session is a
  system service started at boot, under an unprivileged user; only the daemon,
  which owns WireGuard, routes and DNS, keeps root.
- **Shrooms stays a daemon, not a module.** It needs root, must be up before
  anyone logs in, and must outlive a restart of any module or of Logos Core
  itself.
- **Behind the existing seam.** The daemon reaches Delivery through
  `internal/waku`'s `Node` (create, start, subscribe, send, events). The
  session becomes a second backend there, chosen in the config. The linked
  library stays the default and the fallback until the session has run on the
  fleet.
- **The same boundary later for Storage** (Shrooms Backup ships logos-storage
  itself today) and, if one is ever needed, a blockchain node.
- **Phones keep the library in-process:** Android has no Logos Core runtime
  (ADR-088).

## What has to exist first

- **A client for the session.** Delivery is a stream (subscriptions, sends,
  thousands of received messages), so the daemon needs a long-lived connection
  with events, not a `logosctl call` per request. logosctl's TCP protocol
  (token handshake, `capability_module` first) is documented only for its own
  client. The Logos Core team is to be asked which they will support: a
  documented wire protocol a Go client can speak, or a C/C++ client library
  called through cgo.
- **Everything the daemon sets, through the module:** node key (ADR-031),
  TCP and discv5 ports, entry nodes (ADR-085), name servers, the metrics
  endpoint, mode, preset, cluster.
- **Older CPUs:** `delivery_module` needs `rln_module`, and with it
  `rln_lez_module`, whose official build crashes without ADX. Our 6.3.1-shrooms.1
  on the LAN repo loads there until logos-blockchain-rapidsnark#19 and the
  bumps after it land; the team is to be asked for those.
- **The session as a service:** its unit and user, logosctl in or beside the
  daemon's image (the AppImage needs FUSE or extracting), and a daemon that
  reconnects and resubscribes when the session restarts.

## Consequences

- No more binding rewrites or library releases of our own for desktops;
  Delivery's version is the module's.
- Two ways to run Delivery remain: the session on desktops, the library on
  phones.
- More moving parts on a desktop: a session, its modules' processes, and a
  connection between them and the daemon. To be measured on scribe against the
  linked library (send and receive latency, memory and CPU, restarts, a stop
  that never completes, as Basecamp's did on 2026-12-02) before it becomes the
  default.
- Delivery's bugs and release pace become the module's. `delivery_module` was
  pinned to old versions for months; the fallback to the linked library is
  what keeps that from stopping the mesh.

## What would change our mind

- No supported way to drive a session from another program: a client built on
  an undocumented protocol would break with every logosctl release.
- The session costing the daemon a reliability it has today, such as Delivery
  failing to recover after a network change, or a restart losing
  subscriptions, in the measurements on scribe.
