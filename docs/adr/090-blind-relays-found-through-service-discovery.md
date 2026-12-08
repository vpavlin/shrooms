# 090. Blind relays found through service discovery

**Status:** proposed 2026-12-03 by the owner ("if you don't have any relay
configured, you could just discover one through the service discovery");
accepted the same day after the retest below ("we can go ahead with this and
try it and then I'll get some blind relays running"), to be built and measured
with relays run by other people. The advertiser is built (#86, running on the
vps). The device side was built on 2026-12-07: devices name their relay in the
announce, share up to two candidates, and look up in a session of their own.
It ran on the home mesh with the laptop tethered, and is in review. Amends [ADR-034](034-the-admin-names-the-blind-relays.md).

_Numbered 090: 087 (macOS support, #75) is in an open pull request._

## Context

A blind relay ([docs/blind-relays.md](../blind-relays.md)) forwards WireGuard
between a mesh's devices without being a member: it holds no network key and
cannot read what it carries. Today a device finds one in two ways: its own
config (`relay_blind`), or a list the mesh's admin signs (ADR-034). A mesh
with neither has no blind relay, and two devices that can't be dialled, such
as phones behind carrier NAT, can't reach each other.

ADR-034 chose the admin over self-asserted relays because pointing a mesh at a
relay shows that relay every member's traffic tags, timing and volume. It left
self-assertion open "at a lower precedence than anything the admin signs".

Logos has service discovery now (Logos Service Discovery, DISC-NG over a
Kademlia DHT). Delivery nodes advertise `/logos/delivery` and Mix keys with it,
and the RLN allocators are found with it. Asked on 2026-12-03, proteus/anoncomms
reported:

- **There's no app-facing call in liblogosdelivery** or `delivery_module`, and
  none is planned. The API is one level down, in `libp2p_module`:
  `discoStartAdvertising(serviceId, serviceData, advertisement)` and
  `discoLookup(serviceId)`, returning signed peer records (peer id, sequence,
  addresses, services). The node needs `mountKad` and `mountServiceDiscovery`.
  An app runs a libp2p node of its own, as the RLN allocation client does.
- **The limits:** service data is at most 33 bytes, a record at most 1 KiB.
  Advertisements expire after 15 minutes unless renewed.
- **Lookups are not deterministic:** two peers can see different subsets of the
  advertisements. For a sparse service, fewer than about 30 advertisers, both
  usually see all of them.
- **Advertisements are signed but not vetted:** registrars slow one operator
  down by IP similarity, but anyone with varied addresses can advertise relays,
  and an advertisement can name any UDP address, a victim's included. There's no
  RLN or other cost on advertising.
- **On logos.test, lookups work** (checked 2026-12-03 from the laptop): a
  `libp2p_module` node with `mountKad` and `mountServiceDiscovery`, bootstrapped
  from the six logos.test Kademlia nodes on :30304, got 30 distinct signed
  records back from `discoLookup("/logos/delivery")`, the lookup's maximum, a
  fleet node among them. It first failed only on its own outgoing-connection
  limit ("Total outgoing connections limit reached"); with `maxOutConnections`
  at 150 it worked, though `kadWaitBootstrap` still timed out. The RLN
  allocation client's "discovery not joined (0 peers)" may be the same limit.
  Making the plugin the preset default (logos-delivery#4890) is still open.
  **Advertising works too** (2026-12-03): a `libp2p_module` node on the vps
  (`natExplicitIp` 128.140.55.128, TCP 9102) advertised `/shrooms/blind-relay/1`
  with test data, and a lookup from the laptop found it, with the right peer
  id, public address and data, about 7 minutes after advertising began. Until
  then lookups timed out: the registrars' waiting-time admission for a new
  advertiser. A relay therefore needs a few minutes after it starts before
  anyone can find it, and must keep its advertisement up rather than
  re-advertising often.
- **Finding a sparse service is unreliable today.** Over the afternoon of
  2026-12-03, lookups for `/shrooms/blind-relay/1` (one or two advertisers)
  succeeded about 3 times in 40-odd tries, each time some 7 minutes after a
  fresh advertiser started, then timed out again; lookups for `/logos/delivery`
  (many advertisers) answered every time from the same client. An advertiser
  left running for an hour stopped being found at all, and registrars reset its
  registration streams; restarted, it was found again. A signed record of our
  own carrying `/udp/51821` (`createXpr`, advertised as a second service) was
  never found in 25 minutes, but with lookups this unreliable that does not
  show it is refused. proteus/anoncomms, reading the code (2026-12-03):
  - the tests ran on `libp2p_module` 1.1.1, whose nim-libp2p (e111fe4,
    2026-10-06) predates the service-discovery fixes of November (stream leak
    #3540, expired adverts #3476, ticket signatures #3462, read limit #3501),
    and the leak fits an advertiser that works for a while and then gets only
    resets;
  - a lookup for a service with one advertiser walks all 16 buckets, five
    random peers each, because it never reaches the 30 ads that end it early:
    up to ~80 s against a module call budget of ~10 s, and in a DHT this small a
    random sample often misses the one registrar holding the ad. So sparse
    services are slow by design with the defaults;
  - registrars check size, decoding and service id only, not addresses, so a
    record with only a `/udp/` address is accepted.
  To retest before building: a `libp2p_module` on nim-libp2p ≥ 03f3908;
  `discoRegisterInterest` before looking up; lookups in the background with
  retries and a 15-minute cache; `autonat` on for the advertiser (it advertises
  only in Kad server mode); the advertiser's own self-lookup as a check; and a
  watchdog that rebuilds a stalled advertiser and advertises again. This is the
  first thing to settle before building on it.
- **Retested on a current build, still unreliable** (2026-12-03, 12:12–13:13
  UTC): `libp2p_module` 2.0.0 (master 489044b) on nim-libp2p 03f3908, which has
  the fixes above (module master does not build on nim-libp2p master since
  #3561), the vps advertising with `autonat` on, the laptop registering
  interest first, both looking up once a minute. The client found the relay 3
  times in 45, the first 15.5 minutes after advertising started; the
  advertiser found itself 13 times in 45, all between 12:32 and 12:52; neither
  after 12:57. Every hit came back at 9–10 s, the end of the module's lookup
  budget, which `logosctl --timeout` does not extend. What did change: no
  stream resets in the advertiser's log, and the UDP-only signed record was
  found (once), so registrars accept it. `status` said "libp2p not
  responding; call rebuild" on both nodes within two minutes while both
  worked (logos-libp2p-module#134), so a watchdog cannot go by it yet. So a
  device must treat discovery as a background search that mostly fails: keep
  looking, cache what it finds, and never wait on one lookup. Reported as
  logos-libp2p-module#136, with data added to #126 (a node's second service).
  Write-up:
  https://data.vpavlin.xyz/u/PuhtSyA2gy/shrooms-service-discovery-field-notes-2026-12-03.md
- **The record carries the advertiser's libp2p addresses (TCP), not the
  relay's UDP endpoint**, unless we publish a signed record of our own:
  `createXpr` with the relay's `/udp/` address, passed as the `advertisement`.
  Registrars don't check addresses, so that is the way.

## Decision

- **A mesh with no blind relay of its own finds one.** The order of precedence
  is: the device's config, then the admin's signed list (ADR-034), then
  discovered relays. Discovery is used only when the first two give nothing.
  `relay_blind = "none"` still turns blind relays off, and the admin's advice
  gains a switch to forbid discovered relays in a mesh.
- **Relays are found through Logos Messaging's service discovery, not over
  Delivery.** Nothing about relays is published on a Delivery topic. A relay
  registers itself with the discovery DHT under the service id
  `/shrooms/blind-relay/1`, and devices look that service up there:
  its UDP endpoint in the record's addresses, and as the service data a
  version byte and flags (well within the 33 bytes). A relay has no key to
  put there: it is open or asks for a token, and holds no identity
  ([docs/blind-relays.md](../blind-relays.md)). Only an open relay
  advertises, since a device that found a token relay would have no token. `shrooms-relay` has no libp2p, so a small
  libp2p presence beside it advertises for it, which the API allows ("a
  non-empty advertisement is published verbatim"). Only a publicly reachable
  relay advertises: being dialable when the devices aren't is its whole job.
  The first one is ours, on the vps.
- **Automatic, by default: each device names its own relay.** A device that
  can't be dialled (its peers fail to reach it directly) looks up the relays,
  ranks them by `H(device id ‖ relay peer id)`, and uses the first that passes
  the routability check and the MTU probe, keeping the next two as fallbacks.
  It keeps its relay until that relay fails (hysteresis), not merely when a
  later lookup ranks another first. The ranking includes the device, not the
  mesh, on purpose: tunnels spread across the relays there are, because a relay
  limits what it carries for each mesh, and five pairs through five relays get
  more than five through one (the owner, 2026-12-03).
- **Its peers reach it through the relay it named.** A device announces its
  relay in the mesh's own encrypted announcements, beside the endpoints it
  announces today. A peer tunnelling to it goes through that relay, whatever
  its own lookup found. No mesh-wide agreement is needed, and differing DHT
  views can't strand a pair: the receiver's choice decides. This is the only
  part that travels over Delivery, and it's mesh traffic, not discovery.

  How that works with the relay as built (found mapping the code,
  2026-12-03): today no device tells another which blind relay to use; both
  compute the same one from the same list, the config or the admin's advice.
  A discovered relay is not on a shared list, so:
  - a peer that has no direct path to a device that named a relay **registers
    at that relay too**, then tunnels to the device's handle there. It has to:
    the device answers through the same relay to the peer's handle, which
    exists only once the peer is registered;
  - to reach a peer that names no relay, a device uses its own named relay,
    where that peer registers because the device named it. So each device is
    registered at its own relay and at the relays of the peers it needs, and
    the cap on registrations counts those, not a mesh-wide list;
  - only relays that answered the routability challenge are named, and a
    peer runs the challenge itself before it registers, as for any relay;
  - a peer on a build that doesn't read the field ignores it and keeps the
    paths it has (direct, a member relay), so a mixed mesh degrades to
    today's behaviour rather than breaking.
- **Lookups run in the daemon's own Logos Core session,** as ADR-089 means
  the session to be: the daemon starts it, with `libp2p_module` from the same
  pinned build the advertiser uses. A device without one (a phone, a daemon in
  a container) does no lookups and still uses the relays its peers name and
  share. A per-mesh switch, `relay_discover = "only"`, ignores configured,
  advised and member relays on that mesh, for testing discovery where other
  paths exist; it is logged and shown in status.
- **What one device finds, the mesh can use.** A device also announces up to
  two other relays it found and verified, as candidates. A member without a
  relay of its own tries those before waiting on a lookup of its own; it
  still runs the routability check itself. With lookups that mostly fail
  (3 in 45 from a client, above), this is what makes discovery usable: the
  mesh needs one lucky lookup, not one per device. A phone, which runs no
  Logos Core and so cannot look up at all, gets relays only this way.
- **It fits the announce as it is, for the devices that need it.** Every
  announce carrying a credential is padded to 1024 bytes. Measured with the
  framing senders use today (JSON around the JSON body, which base64-encodes
  the body again; `control.emitCompact` is still off), a long name and four
  endpoints with IPv6 come to 875 bytes, and with three relays 975. A
  bootstrap address adds about 150, but only a public Core relay sends one,
  and a public node never needs a discovered relay. (A first estimate here,
  766 bytes and 250 free, measured the compact framing nobody sends yet:
  corrected 2026-12-03.) When an announce is too large, the candidates go
  first, then the bootstrap address, then endpoints as today; the device's
  own named relay goes last of all, because for a device nobody can dial it
  is the only way in. Turning the compact framing on would give back about
  250 bytes.
- **The admin may choose one relay, or a few, for the whole mesh instead.**
  That is ADR-034's signed advice, unchanged, and it takes precedence over
  discovery. What's new is tooling to find candidates: `shrooms admin relay
  discover` looks up `/shrooms/blind-relay/1`, probes what it finds, and lists
  the relays with their address and response time, for `shrooms admin relay
  set` to pick from.
- **A discovered relay is untrusted until it proves itself:** the existing
  routability challenge before any traffic, probes rate-limited and capped per
  lookup, and `shrooms status` naming the relay as discovered, so a user can
  see it.
- **Lookups are a background search, not a call to wait on:** retried on a
  timer while a device needs a relay, results cached for 15 minutes (an
  advert's own lifetime), a known relay kept while it works.
- **Built to be run by others, and measured.** Relays are run by people
  other than us. The relay image stays as it is (static, on scratch, any
  architecture, no state); advertising is a second, optional image run beside
  it (a Logos Core session with `libp2p_module`), so an operator who doesn't
  want to be found, or runs on an architecture Logos Core doesn't ship for,
  runs the relay alone. The advertiser re-advertises on a timer and looks
  itself up as its health check,
  because the module's `status` cannot be trusted for that yet
  (logos-libp2p-module#134). Until a `libp2p_module` with the November
  fixes is in the catalog, the image carries our build of 2.0.0 on
  nim-libp2p 03f3908, and says so. Both sides report numbers: the relay
  whether it advertises and finds itself; `shrooms status` the lookups
  tried, the hits, the time to the first, and the relay in use with where it
  came from (config, admin, own lookup, a peer's candidate). Those decide
  whether this stays.

## Consequences

- A new mesh works through carrier NAT with no setup, provided someone runs a
  relay that advertises. We would run one or two ourselves (the vps), as we do
  today.
- A mesh using a discovered relay shows its metadata to whoever runs it. That
  is the trade ADR-034 avoided. It is the last resort here, visible in status,
  and the admin can forbid it.
- The daemon needs a libp2p node with discovery, beside its Delivery node. Under
  ADR-089 that is `libp2p_module` in the daemon's own Logos Core session. Before
  that, it means linking the Nim libp2p library's `libp2p_ctx_service_disco_*`
  functions, or running a sidecar.
- Discovery answers lookups and takes our advertisements on logos.test today,
  but for a service with few advertisers a lookup mostly fails (above). More
  relays should help; how much is what the measurements are for.
- Relay operators run our build of `libp2p_module` until a release carries
  the fixes: one more thing to update in their image when it does.

## What would change our mind

- Measurements with several relays, run by others, still showing most devices
  without a relay for most of the time they need one.

- Fake relays drowning real ones, such as a DHT where most `/shrooms/blind-relay/1`
  advertisers fail the routability check. That would need a cost on
  advertising, or an allowlist, which brings back ADR-034.
- No stable app-level discovery API from Logos, if the libp2p calls keep
  changing under us (anoncomms-pm #89, the API simplification, is not
  implemented).

## First run on the real network (2026-12-07)

Home mesh, with the device side (branch `relay-discovery-client`) on the
laptop and on scribe, and k11 left on the old build as a control. The vps ran
a test relay on UDP 51830 with `shrooms-relay-advertise` beside it. The laptop
had `mesh.home.relay_discover = "only"` and a Logos Core session of its own.

- The laptop found the relay on its 4th lookup, about 3 minutes after
  starting, and it answered the routability challenge.
- scribe heard it from the laptop's next home announce ("named by laptop").
- With the laptop on USB tethering through the phone (undialable), scribe
  registered at the relay and the tunnel came up through it: 641 KB / 95 KB,
  ping about 63 ms. The relay's own log: 2 devices registered, 233 KB carried.
- k11, on the old build, ignored the named relay and got no handshake, as
  the design expects of a peer that does not read the field; the relay
  dropped the 58 packets the laptop addressed to k11's unregistered handle.

Not yet tried: a phone using a relay its peers share, fail-over when the relay
goes, and several relays.
