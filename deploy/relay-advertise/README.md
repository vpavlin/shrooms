# Running a blind relay that devices can find

A blind relay forwards WireGuard between the devices of a mesh that can't reach
each other directly. It can't read what it forwards: it holds no mesh key and
no identity ([docs/blind-relays.md](../../docs/blind-relays.md) has what an
operator can and can't see). Run with the advertiser beside it, devices that
need a relay find it through Logos Messaging's service discovery, without
anybody configuring it ([ADR-090](../../docs/adr/090-blind-relays-found-through-service-discovery.md)).

## What you need

- A host with a public IP address, not behind NAT: being reachable when the
  devices aren't is the relay's whole job.
- Two ports open from the internet: UDP `51820` for the relay, TCP `9102` for
  the advertiser's libp2p node.
- Docker or Podman with compose, on amd64 or arm64.
- About 500 MB of disk for the advertiser's image (it carries a Logos Core
  session) and a few hundred MB of memory. The relay itself is a few MB.

## Run it

    PUBLIC_IP=203.0.113.10 docker compose up -d

Then check it, from the same host:

    curl -s 127.0.0.1:9103/status

`relay_ok` says the advertiser could use the relay the way a device would, from
outside; `advertising` that it is registered. If `relay_ok` is false, the
`probe_error` says why, usually a port that isn't open. The advertiser
withdraws the advert while the relay fails, and puts it back when it works.

`self_lookups` and `self_found` count how often the advertiser finds its own
record. Don't read them as health: on logos.test today a node finds itself in
about one lookup in five, and other hosts less often (logos-libp2p-module#136).
They are here so we can see that improve as more relays run.

To check from another machine that a device could use your relay:

    docker run --rm ghcr.io/vpavlin/shrooms-relay -probe 203.0.113.10:51820

## What it costs you

The relay forwards encrypted WireGuard; what it carries is up to the devices
using it. `PEER_BYTES_PER_SECOND` (default 2 MB/s per device) caps each one;
`SHROOMS_RELAY_BYTES_PER_SECOND` on the relay caps the total. The advertiser
uses little: a libp2p node in the discovery DHT.

## While it is an experiment

- The advertiser carries a `libp2p_module` built by us
  (`deps/libp2p-module`), not the one in the Logos catalog, which predates the
  service-discovery fixes it needs. It moves to the catalog's when a release
  has them.
- The network is logos.test. `-bootstrap FILE` points it elsewhere.
- Each restart is a new libp2p identity; devices find relays by service, not
  by peer, so nothing needs to persist.
