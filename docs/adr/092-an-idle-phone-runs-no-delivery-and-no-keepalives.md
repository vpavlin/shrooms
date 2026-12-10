# 092. An idle phone runs no Delivery node and no keepalives

**Status:** proposed 2026-12-08; the owner asked to go ahead on 2026-12-10
("would it make sense to focus on shrooms now? … try the … empty tunnel
shutdown"), after battery stats showed Shrooms keeping the phone's radio awake
2 h 54 min of 13 h on battery, more than any other app. Being built in two
steps (below); step 1 built, step 2 not. Phones only: desktops keep today's
behaviour. From issue #53, which has the code-level detail.

## Context

A phone pays for the radio waking more than for the bytes moved: every wake
keeps the cellular radio up for seconds. Shrooms on a phone wakes it for:
- the Delivery node's own traffic;
- announces every 45 s (`AnnounceInterval`);
- WireGuard keepalives every 25 s per peer (`Keepalive`);
- relay registration every 60 s (`RegistrationTTL / 2`);
- probing.

**What has been fixed already:**
- probe backoff for peers with no path (#53);
- one ping per refresh for a working path (ADR-009);
- an Edge node without discv5 or rendezvous, capped at 16 connections (ADR-088; reported upstream as logos-delivery#4925 and #4926).

Those took Shrooms on the owner's phone from 48 to 13 mAh an hour (vc97, 2026-12-07).

What is left is the floor of staying connected. On a replica of the phone on
2026-12-07, the Edge Delivery node alone still moved about 1.2 kB/s with
nothing to send. The keepalives, announces and relay registration come on
top, whether or not anything uses the mesh. Most of a phone's day is spent
with the screen off and no traffic to any mesh.

## Decision (proposed)

**A phone with the screen off and no mesh traffic for 5 minutes goes idle:**
- its Delivery node stops;
- its peers' keepalives go to 0;
- probing stops.

**It stays reachable through one anchor, its relay registration, and wakes
on the first packet, a network change, the app being opened, or a timer.**

- **Idle.** Screen off and no tunnel traffic (`sampleRates` already counts
  it) for 5 minutes. A setting, "Stay connected" (today's behaviour) or
  "Save battery" (idle), defaults to Save battery on phones.
- **What stops.**
  - The Delivery node: `StopNode` already stops it under a running session.
  - The per-peer keepalives: set to 0, so WireGuard is silent until there is data.
  - Probing and announces.
  - The tunnels stay configured with their last endpoints. DNS for mesh
    names is answered from the roster (`internal/dns`), so lookups don't
    wake anything.
- **The anchor.** A phone reached through a relay keeps renewing its
  registration there (one packet a minute). Anything for the phone arrives
  through the relay, like push through a server of our own. A phone with no
  relay is reachable only after it wakes; status says so.
- **What wakes it.**
  - The first packet to a mesh's prefix through `wg.Mux`, the one reader of the VpnService TUN.
  - A network change (`NetworkChanged`).
  - A tunnel that fails to handshake.
  - The app opened.
  - A timer every 15 minutes, for long enough to hear every peer announce once (90 s, two announce intervals).
  - Wake restores everything idle stopped; the first packet waits for the
    handshake, about a second.
- **The mesh tolerates a node that is away.**
  - Its own silence on Delivery while idle is not a fault to repair (`RendezvousStale` in `internal/mesh/mesh.go`).
  - Peers already show it offline after 3 minutes (`OfflineAfter`) and keep it configured. They forget it only after 6 hours (`ForgetAfter`), which the 15-minute window stays well inside.

## Built in two steps

**Step 1 (built 2026-12-10): the mesh goes quiet; Delivery stays up.**
- Idle is decided in `mobile/idle.go`: screen off for `IdleAfter` (5 min)
  and no packet between the apps and any mesh for as long. The mux counts
  those packets (`wg.Mux.LastActive`); WireGuard's and the mesh's own traffic
  never passes through it, so keepalives don't count as use.
- While idle (`internal/mesh/idle.go`): per-peer keepalives 0, no probing,
  an announce only every `IdleAnnounceInterval` (10 min, well inside
  `ForgetAfter`). The relay registration is renewed as before.
- Wakes at once on the first packet (the mux), the screen coming on, or a
  network change. "Save battery when idle" in Settings, on by default;
  "Stay connected" (`stay_connected`) turns it off.
- The 15-minute Delivery window below is not needed yet: Delivery keeps
  receiving, so revocations arrive as before.

**Step 2 (not built): Delivery stopped while idle.** Restarting the delivery
node inside a session has crashed the library before (see `StopForRestart` in
mobile), so it waits for repeated stop and start cycles to be tested on the
phone's own library, and for step 1's numbers.

What step 1 does not give: with keepalives off, the NAT entries toward peers
expire, so a peer may not reach an idle phone directly until the phone sends
something or wakes. The relay registration keeps the relay path open, but a
peer uses it only if it picks the relay for this phone.

## Consequences

- **A revocation reaches an idle phone late.** A revoked device stays reachable from that phone until its next wake: at most about 15 minutes. That bound is the price, and it is written down here and in the docs.
- **Peers see the phone offline** while it is idle, and its announce is a few minutes old when it wakes. Agents and the apps should treat "offline, phone" as normal, not as a fault.
- **The first connection after idle is slower** by one handshake, and by Delivery's start when the wake needs new endpoints.
- **Desktops change nothing.** A phone on "Stay connected" changes nothing.

## How we'll know

Measure as for vc97: `dumpsys batterystats --reset`, an hour of ordinary use
with the screen mostly off, mobile data, the real phone. Record Shrooms' mAh
an hour and its mobile-radio-active time against vc97's 13 mAh/h. Idle is
worth keeping if it at least halves that without a peer noticing more than the
first-connection delay.

## What would change our mind

- **Idle saves little:** if most of the remaining 13 mAh/h is something else (Agents' or Loam's own connections, or Android itself), this is not worth its complexity.
- **Late revocations matter more than battery** for someone, and the window can't shrink without losing the savings. Then "Stay connected" becomes the default instead.
