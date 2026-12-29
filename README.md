# Shrooms 🍄

<img src="assets/logo.png" alt="Shrooms" width="128" align="right">

**The mycelial mesh VPN.** Nodes find each other through the network's own
gossip and move data directly between one another. No coordination server, no
account, no vendor in the path.

Yes, it is a mushroom pun. Deal with it.

> **This is an experiment, and there are no guarantees of any kind.**
>
> It works, it is used daily, and it has never been audited by anybody
> independent. WireGuard carries the traffic and is well reviewed; everything
> around it — discovery, membership, path selection, relays — was written here
> and has been read only by the people who wrote it. A
> [security review](docs/security-review-2026-08.md) in August 2026 found seven
> issues in a fortnight-old feature, two of them after that same review had
> declared the area fixed.
>
> If you want a mesh VPN with the same objection to coordination servers and a
> longer track record, look at
> [**nostr-vpn**](https://github.com/mmalmi/nostr-vpn). It is further along as a
> product: more platforms, iOS included, and a real release cadence. We compare
> the two honestly in [docs/comparison.md](docs/comparison.md), including where
> they are ahead. As far as we know neither project has had a public security
> audit — that is a reason to be careful with both, not a point in our favour.

Discovery and signalling run over **Logos Delivery**, a censorship-resistant
pub/sub transport from the Logos stack. **WireGuard** carries the traffic —
the real thing, in userspace, not something WireGuard-shaped. Delivery is used
only to find each other: cold start, roaming, and repair. Once a tunnel exists
it sustains itself, so there is nothing to keep running and nothing to pay for.

Addresses are derived from device keys, so there is no allocation, no
conflicts, and nothing to coordinate. Every node holds the full roster and none
of them is authoritative.

**Status: working over the real internet**, on Linux and Android, daily:

```console
$ ssh root@vps.home.mesh                        # names come from the mesh, not DNS
$ curl http://ha.lan.jimmy-crib.home.mesh:8123  # a LAN device that never joined
$ ping fd3b:ffe9:f81:6f18:41e:c574:c529:5bbf
4 packets transmitted, 4 received, 0% packet loss
rtt min/avg/max/mdev = 31.883/63.188/94.992/25.589 ms
```

## Get started

| | |
|---|---|
| **[Quick start](https://shrooms.vpavlin.xyz/start.html)** | A Linux laptop and an Android phone on one mesh in five minutes: one command, one app, one invite. |
| **[Shrooms in one page](https://shrooms.vpavlin.xyz/in-one-page.html)** | What it is, how it works, what it protects and what it does not — the page to send somebody. |
| **[On the desktop](https://shrooms.vpavlin.xyz/basecamp.html)** | The Logos Basecamp app: graph, peers, services, settings, and Keycard-signed invites. |
| **[Shrooms Agents](https://shrooms.vpavlin.xyz/agents-start.html)** | Your Claude Code, pi or OpenCode sessions on your own machines, from your phone, in ten minutes. [One page](https://shrooms.vpavlin.xyz/agents-in-one-page.html). |

<p>
<img src="site/shots/window-basecamp-mesh.png" alt="Shrooms in Logos Basecamp: the mesh as a graph, peers with traffic, services" width="49%">
<img src="site/shots/agents-session.png" alt="Shrooms Agents: sessions on three machines and a permission prompt" width="49%">
</p>

The short version:

```console
$ curl -fsSLO https://raw.githubusercontent.com/vpavlin/shrooms/master/scripts/install.sh
$ sudo bash install.sh init --mesh home --name laptop    # the first machine
$ sudo shrooms invite                                    # scan the QR with the Android app
```

Android: add `https://apps.vpavlin.xyz/fdroid/repo` to F-Droid and install
**Shrooms** (and **Shrooms Agents**). Basecamp: add
`https://apps.vpavlin.xyz/basecamp/logos-repo.json` and install **Shrooms**.

---

## What Shrooms is not

Every mesh VPN README claims to be decentralised. Here is where the seams
actually are, because a promise you cannot keep is worse than one you never
made.

**It is not relay-free.** Two nodes behind hostile NAT sometimes cannot reach
each other however well you punch — carrier-grade NAT that rewrites the port
per destination makes it impossible, not merely hard. Shrooms relays through
**a node you already run**, chosen automatically from its own announcement
([ADR-012](docs/adr/012-relay-hosting.md)). The difference from a DERP-style
service is not that no relay exists; it is that yours is a peer you own, and
nobody else's machine is ever in the path. Claiming "no relay" would be a lie
told by a project that had not yet met a real phone.

**Rendezvous is somebody else's infrastructure.** Discovery rides a public
Logos fleet on a shard shared with other applications. That is a dependency
and a metadata surface: the shard is visible, and the crowd on it is the only
cover there is. Your *traffic* never touches it — tunnels keep working with
the fleet unreachable — but "no third party anywhere" would be false.

**The network key is still a shared secret.** Membership itself is now an
admin-signed credential that expires and can be revoked
([ADR-018](docs/adr/018-credentials-instead-of-a-shared-key.md), built), so
removing a device no longer means rotating for everyone. But the network key
still derives the rendezvous topics, the announce payload key and the pairwise
PSKs, so leaking it still exposes the control plane.
[ADR-020](docs/adr/020-membership-is-a-seam.md) explains why the rewrite that
would remove it is deliberately not built.

**It is a prototype**, used daily by its author and nobody else. See
[Status](#status) for exactly what is proven and what is not, and
[SECURITY.md](SECURITY.md) for what is deliberately deferred.

**There is no new protocol here.** WireGuard carries the traffic, path
selection is ICE's idea, reflexive addresses are STUN's, relays are the TURN
pattern. What is unusual is a component that is *absent* rather than one that
is new: nobody runs a coordination service, and the machine holding the
authority is not the machine that is always on.
[docs/comparison.md](docs/comparison.md) sets this against Tailscale, Nebula,
ZeroTier and Yggdrasil, including where Shrooms loses.

**Migrating from `logos-vpn`?** Nothing breaks. The daemon prefers
`/etc/shrooms` and `/var/lib/shrooms` but keeps using the pre-rename paths when
only those exist — which matters, because `/var/lib/logos-vpn` holds the device
identity, and losing it gives a node a new overlay address and makes it a
stranger to every peer. Move the files when convenient:

```console
$ sudo systemctl stop shrooms
$ sudo mv /etc/logos-vpn /etc/shrooms && sudo mv /var/lib/logos-vpn /var/lib/shrooms
$ sudo systemctl start shrooms
```

The Android application id is `xyz.vpavlin.shrooms` (Shrooms Agents:
`xyz.vpavlin.shrooms.agents`). An install from before the rename, as
`dev.logos.vpn`, is a different app to Android, so moving over is an uninstall
and a rejoin rather than an update.

---


## How it works

```
   ┌──────────┐        ┌──────────┐        ┌──────────┐
   │   home   │        │  office  │        │  laptop  │
   └────┬─────┘        └────┬─────┘        └────┬─────┘
        │                   │                   │
        │  ═════ WireGuard, direct where NAT allows ═════
        │                   │                   │
        └─────────┬─────────┴─────────┬─────────┘
                  │                   │
            ┌─────┴─────┐      ┌──────┴───────┐
            │    VPS    │      │  logos.test  │
            │   relay   │◀────▶│  rendezvous  │
            └───────────┘      └──────────────┘
```

Three planes, deliberately separate:

- **Data** — userspace WireGuard, direct peer-to-peer where NAT allows.
- **Rendezvous** — Logos Delivery pub/sub, used intermittently: cold start, network
  change, partition repair.
- **Steady state** — WireGuard relearns a peer's endpoint from any
  authenticated packet, so a node that roams and sends first needs no signalling
  at all.

Two properties fall out of that:

**No IPAM.** Your overlay address is derived from your device key inside a
prefix derived from the network key, so every node computes every other node's
address locally. No allocation, no conflicts, no split-brain.

**No coordination server.** Every node holds the full roster, assembled from the
announce stream. `shrooms status` is a real control plane with nothing
authoritative behind it.

---

## Prerequisites

### On the machine you build from

| | |
|---|---|
| Go 1.26+ (`go.mod`) | with cgo enabled and a C toolchain (`build-essential`) |
| Docker | only if you deploy to a remote host |
| `liblogosdelivery` | see below — there is no canonical distribution |
| `/dev/net/tun` | to run a node locally |
| `CAP_NET_ADMIN` | i.e. `sudo`, to create the TUN device |

### On any node

| | |
|---|---|
| Linux | x86-64 or arm64 (the image, and the portable package below). Android is built and in daily use; iOS is out of scope |
| glibc ≥ 2.38 | Ubuntu 24.04+ works, **Debian 12 does not** (2.36). Irrelevant if you deploy the container |
| `/dev/net/tun` | **verify this on a cheap VPS** — OpenVZ/LXC hosts often disable it. Insist on KVM |
| 1 UDP port | default 51820, **inbound**. At least one end of every pair needs it; a host firewall that drops it is the commonest reason two nodes see each other and never connect |

If a firewall is running, open it — on laptops too, not only servers:

```console
$ sudo ufw allow 51820/udp                                   # Ubuntu, Debian
$ sudo firewall-cmd --add-port=51820/udp --permanent          # Fedora, RHEL
$ sudo firewall-cmd --reload
```

Without it a node still reaches others and nothing reaches it. Both ends then
announce addresses, show each other as online, and every handshake fails —
which looks like almost anything except a closed port. `install.sh` prints the
right command for whichever firewall it finds running.

A firewall that also filters what arrives over the mesh (the mesh interface in
firewalld's `public` zone, with ports opened one by one) must let in the ports
Shrooms serves there, on the mesh addresses `shrooms status` lists: **9181/tcp**
for the clipboard (ADR-083), and 9180/tcp for metrics and 7387/tcp for Shrooms
Agents where they are used. Without 9181, clips sent to that machine wait and
their sender reads "did not answer":

```console
$ sudo firewall-cmd --permanent --add-rich-rule='rule family=ipv6 destination address=<overlay>/128 port port=9181 protocol=tcp accept'
$ sudo firewall-cmd --reload
$ sudo ufw allow in on shrooms0 to any port 9181 proto tcp      # or, with ufw
```

**Resource use is negligible.** A measured Core-mode node acting as a relay sits
at **~20 MiB RSS and 1–2% of one core**. Any VPS tier will do; what matters is
bandwidth allowance and latency, since relayed traffic takes a detour through
the node.

### Getting liblogosdelivery

```console
$ make deps-release      # download a prebuilt copy — works anywhere
```

That is the one you want. The other two exist for completeness:

```console
$ make deps-basecamp HDR=/path/to/liblogosdelivery.h   # reuse a local Logos Basecamp install
$ make deps                                            # build from source in a container
```

liblogosdelivery has no canonical distribution, so `make deps-release`
(`scripts/fetch-lib.sh`) downloads one from
[this repo's releases](https://github.com/vpavlin/shrooms/releases/tag/deps-v5)
(Apache-2.0 OR MIT) for amd64 or arm64, and refuses it unless it matches its
sha256 in `deps/CHECKSUMS`. That copy is logos-delivery v0.41.0 built from
source, with one patch: an RLN reply from a thread Nim did not create no longer
crashes (upstream logos-delivery#4903, ADR-086). It is built by the same
`docker/build-lib.Dockerfile` that `make deps` runs. Building it yourself takes
tens of minutes; set `GITHUB_TOKEN`, since GitHub refuses the build's burst of
anonymous clones.

---

## Setting up a mesh, from scratch

This is the full sequence for a VPS plus your laptop. The VPS creates the mesh
and relays; the laptop joins.

### 1. Build

```console
$ git clone https://github.com/vpavlin/shrooms
$ cd shrooms

$ make deps-release

$ make shrooms
$ make test-unit          # optional, ~5s
```

### 2. Bring up the first node

Two ways. **If the machine can build** — Ubuntu 24.04+, Fedora, anything with
glibc ≥ 2.38 — the simplest path is to build there directly, with no docker and
nothing to ship:

```console
$ git clone https://github.com/vpavlin/shrooms && cd shrooms
$ make deps-release && make shrooms
$ sudo make install                       # binary, libraries, systemd unit
$ sudo shrooms init --mesh home --relay --name vps
$ sudo systemctl enable --now shrooms
```

`make install` relinks the binary with an rpath pointing at
`/usr/local/lib/shrooms`, so it keeps working after you delete the checkout.
To run it in the foreground instead, skip the install and use
`sudo ./bin/shrooms daemon -v`. `sudo make uninstall` reverses it, and
[`make purge`](#8-removing-it-again) goes further and leaves the machine as it
was before.

**Neither a toolchain nor a container runtime there?** Build the portable
package here and copy it over: a binary, its library and installers, for
amd64 (`make dist`, into `dist/`) or arm64 (`make dist-arm64`, into
`dist-arm64/`, cross-compiled). It needs glibc 2.38+ and `ip` (iproute2) on
the target, and carries the agent too:

```console
$ make dist-arm64 && scp -r dist-arm64 tablet:shrooms-dist
$ ssh tablet 'sudo ./shrooms-dist/install.sh'          # then join, as below
$ ssh tablet 'sudo ./shrooms-dist/install-agent.sh'    # agents on the mesh, optional
```

**Otherwise, push from your machine** with `deploy.sh`, which builds a container
image and ships it over ssh:

### 2b. Deploy remotely

`--init` creates the mesh and `--relay` makes it forward for peers that cannot
reach each other directly.

```console
$ ./scripts/deploy.sh root@VPS_IP --init --relay --name vps
```

**You almost certainly do not need `--advertise`.** A node announces the
addresses peers *actually observed* it at, learned from their replies to its own
probes, and those come first in what it advertises. So a VPS with a public IP, a
home server behind a port-forwarding router, and a cloud instance that sees
`10.x` all end up announcing something dialable without being told anything.

It exists for the case reflexive discovery cannot cover: when the address peers
must dial is not the one your traffic appears to come from. A router that
rewrites the source port gives an observed port that is not the forwarded one,
and no amount of watching can discover the right answer — it has to be stated:

```console
$ ./scripts/deploy.sh root@HOST --init --relay --name home \
    --advertise 203.0.113.4:51820
```

It also saves the first announce interval, since a node has nothing reflexive to
advertise until a peer has answered it once.

`init` tells you which case you are in: if the machine has no globally routable
address it says so, and otherwise stays quiet.

This checks the host, builds and ships a container image, writes
`/etc/shrooms/config.toml`, and starts it. **Copy the network key it prints** —
it is the only secret, and until the security roadmap's phase 1 lands it is a
permanent bearer credential.

Open the port:

```console
$ ssh root@VPS_IP 'ufw allow 51820/udp'    # or your firewall's equivalent
```

### 3. Join from your laptop

On the machine that is already a member — with its daemon running, since that is
what holds the invite open — ask it to admit one device. It prints a token and
waits:

```console
$ shrooms invite
Invite valid for 15m0s. On the joining device:

  shrooms join BEGUZ-N4WOX-PYMTR-CYKWT-QBYSX-U

Waiting...
```

Then run that here, while the other machine is still waiting:

```console
$ sudo ./bin/shrooms join BEGUZ-N4WOX-PYMTR-CYKWT-QBYSX-U --name laptop
$ sudo ./bin/shrooms daemon -v
```

If a daemon is already running on this machine and has not joined anything, the
join goes through it and it brings the mesh up itself — no second command, no
restart. That is what a freshly installed machine looks like: the unit is
enabled, the daemon waits, and `join` is the only thing you run.

`shrooms join <TOKEN>` is the only way in; the network-key form was
removed on 2026-08-27. What to
use when nothing is running on the other end.

Leave that running (or `sudo make install` and use systemd here too). On first start it generates a device identity, derives its
overlay address, connects to the fleet, and announces itself.

### 4. Check it works

```console
$ sudo ./bin/shrooms status
network  fd48:d107:3fce::/48          peers 1 (1 up)
self     laptop  fd48:d107:3fce:2b84:226b:ac:f2c3:9f30

NAME  OVERLAY IP                              ANNOUNCE  TUNNEL  ENDPOINT            RX/TX
vps   fd48:d107:3fce:a332:855c:1059:8060:59d7 online    up      203.0.113.4:51820   1.2K/900

$ ping fd48:d107:3fce:a332:855c:1059:8060:59d7
```

Expect discovery in 15–25 s from cold (most of it the messaging node joining the
fleet) and a handshake shortly after.

### 5. What to look at

```console
$ sudo ./bin/shrooms paths
reflexive addresses (as peers observe us):
  203.0.113.9:41001
```

**This is the most informative single output.** One address means
endpoint-independent NAT, so direct connections between NATed peers should work.
Several means endpoint-dependent (symmetric) NAT, punching will not work, and
traffic falls back to the relay — which is exactly why the relay exists.

`status` separates **ANNOUNCE** (seen on the gossip bus) from **TUNNEL**
(WireGuard handshake completed). If a peer is online but has no handshake, the
problem is traversal, not discovery. A relayed peer shows a `relay:…` endpoint.

### 5b. Stop needing sudo to look at it

The daemon needs `CAP_NET_ADMIN`, so it runs as root and its control socket is
`root:root`. Name a group and `shrooms status` works as you:

```toml
socket_group = "your-username"      # in /etc/shrooms/config.toml
```

The socket has always been `0660`; this is what makes the group half of that
mean anything. Doing it by hand with `chgrp` works too, and is undone by the
next restart — which is how this ended up in the config.

#### Editing the config by hand

`shrooms config validate` checks the file the way the daemon reads it. An edit
the daemon refuses anyway cannot take the machine off its meshes: after every
clean start it keeps that config as `config.toml.last-good`, and when the one
in place is refused it starts on that copy, leaves your edit alone, and
`shrooms status` opens with `CONFIG REFUSED` and the reason. Fix the file and
restart. ([ADR-080](docs/adr/080-the-daemon-starts-on-the-last-config-that-did.md))

### 6. Use names instead of addresses

Nothing to do — the daemon runs a resolver for the mesh and registers it with
the system on startup:

```console
$ ssh root@vps.home.mesh
$ ping6 laptop.home.mesh
$ resolvectl query vps.home.mesh   # names shrooms0 as the link that answered
```

It is authoritative for one suffix and answers nothing else: no forwarding, no
recursion, no upstream. A VPN that quietly becomes the system resolver is a
surprise nobody asked for and a privacy leak besides, so the suffix is scoped
to the interface (`resolvectl domain shrooms0 '~mesh'`) and every other name
keeps going wherever it went before.

Every name carries the mesh it is on: `<device>.<mesh>.mesh`, where `<mesh>`
is this device's label for that mesh. There is no short form; it meant
different machines on different devices.

The suffix is `.mesh` unless the config says `hosts_suffix`.
[ADR-032](docs/adr/032-a-suffix-that-cannot-be-taken-away.md) decided on
`.internal`, which ICANN reserved for exactly this, with `.mesh` still
answered beside it; the config's default has not followed yet. With
`hosts_suffix = "internal"` both are answered, and both registered
(`~internal ~mesh`) — but the line is set by hand for now: a config that
`shrooms config set`, `shrooms services` or an app writes back loses it.

If names do not resolve, that registration is the thing to check — serving DNS
and *being asked* are different, and this shipped once doing only the first:

```console
$ resolvectl status shrooms0       # expect DNS Servers: <overlay> and Domain: ~mesh
```

Port 53 needs `CAP_NET_BIND_SERVICE`, which the packaged unit grants. A failure
there is logged and never fatal — losing names is smaller than losing tunnels.

**`/etc/hosts` is the fallback**, for hosts without systemd-resolved:

```console
$ sudo shrooms hosts --write       # once, into a marked block
```

```toml
manage_hosts = "true"              # or let the daemon keep it current
relay_blind = ["203.0.113.10:31760"]  # relays other people run (RELAYS.md)
relay_token = "..."                   # only if an operator asks for one
```

Off by default: a VPN editing a file that cloud-init and NetworkManager also
touch should be deliberate. It also needs root, cannot do
`<service>.<device>.<mesh>.mesh`, and does not exist on Android — which is why the
resolver replaces it ([ADR-013](docs/adr/013-name-resolution.md)).

### 6b. Give services their own names

A machine can publish what it runs, so it is reached by name rather than by a
port number someone has to remember:

```toml
# in /etc/shrooms/config.toml on the machine that runs them
services = ["immich:2283", "jellyfin:8096"]
```

From any other device on the mesh — including the phone's browser:

```console
$ curl http://immich.home-server.home.mesh         # no port
$ curl http://immich.home-server.home.mesh:2283    # the declared port also works
```

The name is `<service>.<device>.<mesh>.mesh`. `grafana:443->3000` publishes 443 and
forwards to 3000 when the two should differ.

**How the bare name works.** Every service on a device shares that device's one
overlay address, so port 80 cannot simply belong to one of them — something has
to say which service a connection wants. Both protocols that matter in a browser
already do: HTTP puts the name in the `Host` header and TLS in the SNI
extension, before anything else on the wire. So the daemon also listens on 80
and 443 and forwards by the name asked for. Nothing is terminated and no
certificate is involved — the TLS ClientHello is cleartext by construction, the
name is read out of it, and the bytes go on untouched to the application, which
does its own TLS exactly as before.

The limit is worth being plain about: it works for HTTP and TLS, because
nothing else announces the name it dialled. `ssh`, syncthing and databases still
need `<service>.<device>.<mesh>.mesh:<port>`, which always works.

**Why this is not just a DNS entry.** Mesh addresses are IPv6, and a great many
self-hosted applications bind `0.0.0.0` and nothing else. Pointing a name at the
overlay address would then resolve perfectly and connect to nothing. So the
daemon listens on the overlay address itself and forwards to `127.0.0.1`, which
is where the application actually is. Nothing about the application changes, and
it does not need to know the mesh exists.

If something already holds that port on the overlay address — an application
that binds `::` and is therefore reachable already — the daemon says so and
stays out of the way rather than taking the port.

### 6c. The other way round: bind the service to the mesh

`services` forwards a mesh connection to a local port, which means the
application still listens where it always did — usually on `127.0.0.1`, often
with no authentication, on the reasoning that only a local user can reach it.
Publishing it makes every mesh member a local user.

There is a stronger arrangement, and it needs no forwarding at all: **bind the
service to the mesh address**. Only members can route to that prefix, so the
bind itself is the access control.

`sshd`, for instance. Take the address from `shrooms status`:

```console
$ shrooms status | head -2
network       fd3b:ffe9:f81::/48
self          laptop  fd3b:ffe9:f81:81a7:18bc:69b1:9bb:7e69
```

and give it to sshd:

```
# /etc/ssh/sshd_config.d/mesh.conf
ListenAddress fd3b:ffe9:f81:81a7:18bc:69b1:9bb:7e69
```

Now `ssh laptop.home.mesh` works from your phone on mobile data, and ssh is not
listening on your LAN, on café wifi, or on the internet at all.

**One wrinkle worth knowing before it bites you.** That address exists only
while the daemon is running, and a service that binds an address which is not
there yet fails to start. Either order it after the mesh:

```
# /etc/systemd/system/ssh.service.d/mesh.conf
[Unit]
After=shrooms.service
```

or let the kernel accept the bind regardless, which also survives the daemon
restarting underneath it:

```console
$ echo 'net.ipv6.ip_nonlocal_bind=1' | sudo tee /etc/sysctl.d/99-shrooms.conf
$ sudo sysctl --system
```

Peers cannot see any of this until you say so, because a bound port is
*discovered* rather than declared — so `shrooms bound` shows exactly what would
be announced before anything is:

```console
$ shrooms bound
MESH     WOULD ANNOUNCE  REACHED AS
default  ssh:22          laptop.default.mesh:22
default  dev:3000        laptop.default.mesh:3000
test     http-alt:8080   laptop.test.mesh:8080

3 would be announced with announce_bound = "true".
They are already reachable by every member; this is about being told.
```

The name carries the mesh the port is bound on, because a port bound on one
mesh's address is not listening on another's.

**The label is the one asking, not the one answering.** Bind sshd to a second
mesh's address and the same port is `laptop.test.mesh:22` from this machine
and `laptop.home.mesh:22` from a device that filed the same mesh under `home` —
because labels are local and deliberately never announced ([ADR-015](docs/adr/015-multiple-meshes-one-daemon.md)).
Both resolve to the same address. It looks like a bug the first time and is the
reason no member can rename a mesh for everybody else.

If the disagreement is more trouble than it is worth, change this device's name
for it:

```
shrooms mesh rename test home     # what this device calls it
shrooms mesh remove  test         # leave it
```

`remove` prints the network key before it goes, because that key *is* the
membership: no admin can reissue it and it is written nowhere else afterwards.
It leaves the mesh's admin key alone — that belongs to the mesh rather than to
this device — and leaves this mesh's state, so rejoining comes back as the same
device rather than a stranger.

That is a command rather than an edit because the label also names the mesh's
admin key file, and because interface names and ports are derived from a
label-sorted order — so renaming by hand silently moves another mesh's
interface and port. Rename pins them first.

**Comparing meshes across devices is by key, never by name**: `admin_keys`, the
`fd…::/48` prefix, or the network id in the state directory's filenames. An
evening went into learning that the hard way —
[docs/mesh-labels-are-local.md](docs/mesh-labels-are-local.md) has the rest,
including the short name, since removed, that resolved to a mesh where the
service was not listening.

Announcing is per mesh too — `mesh.<label>.announce_bound` — since telling your
own machines what you run and telling somebody else's are different decisions.

```toml
announce_bound = "true"     # list them in every member's roster
```

The daemon's own ports are never announced: the name router on 80 and 443 and
the resolver on 53 are plumbing rather than something you offer.
[ADR-026](docs/adr/026-announce-what-is-bound.md) has the reasoning, including
why this is off by default. A socket on exactly the mesh address is announced
whatever its port, because that bind is mesh-only. A socket on `0.0.0.0` or
`::` is announced only when the port is one common program — Jellyfin on 8096,
Immich on 2283 — since the port already answers on the mesh address and the
name is the part a peer cannot see. A generic port there, such as 8080, stays
quiet: the name would be a guess.

### Reaching things that are not on the mesh: LAN hosts

A service forwards to this machine only. A device that will never run a mesh
node, such as a Home Assistant box, a printer or a camera, is offered as a
**LAN host**: one device, on the ports you list, behind a member that acts as
its gateway, once the mesh's admin has granted it
([ADR-068](docs/adr/068-a-member-can-speak-for-a-lan-host.md)).

On the gateway, which is on the same LAN as the device:

```toml
# on jimmy-crib, which is on the same LAN as 192.168.0.116
mesh.home.lan_hosts = ["ha=192.168.0.116/tcp:80,8123"]
```

and, by the admin, wherever the admin key is:

```sh
shrooms admin lan grant --mesh home --name jimmy-crib --host ha --ports 80,8123
```

`--name` matches only a name the device's credential carries, since anyone
can call themselves anything. If it refuses, pass the gateway's key with
`--device`; the tool prints the key it chose either way.

Then `http://ha.lan.jimmy-crib.home.mesh:8123` from any device on the mesh,
including the phone on mobile data.
- **Nothing is installed on the device.** It sees ordinary connections from
  the gateway's LAN address.
- **The device's address must be private:** 192.168.x.x, 10.x.x.x or
  172.16–31.x.x, or an IPv6 ULA outside fd00::/8, which is the mesh's own
  range. A public address is not a LAN host and is refused.
- **The mesh does not carry its LAN address.** Members reach an address of
  the host's own on the mesh, and the gateway proxies to the LAN. That isn't
  a secret, though: the device's own protocol may tell a client its address
  (a printer does), and a LAN alias (below) puts it in a member's config.
- **What stays closed:** through the host's address, the gateway serves only
  the listed ports, and only while the grant is in force; withdrawing it
  closes connections already open. Nothing else on the LAN is reachable. The
  gateway itself is a member like any other: its own services on its own
  mesh address are as reachable as any member's, and a node takes from the
  mesh only packets addressed to itself. UDP and ping don't cross.
- **Who can reach it:** every member. A normal cage can, exactly as its
  machine can; a sealed cage can't. A mesh with no admin has no LAN hosts.

#### When an application dials the device's own address: LAN aliases

Some applications use the address the device reports instead of the one they
were given. Bambu Studio does: it opens the printer's camera and FTPS data
connections to the printer's LAN address. From another LAN those go nowhere,
or, on a LAN with the same range, to whatever local device has that address.
The member that runs such an application gives it a **LAN alias**:

```toml
# on the laptop that prints
mesh.office.lan_aliases = ["192.168.10.143=printer.lan.proteus"]
```

That address goes to the printer over the mesh while the printer is offered
and its gateway is online (checked every 30 seconds), and back to the LAN
otherwise, so in the office the laptop reaches the printer directly even with
the gateway down. A printer that is switched off while its gateway is up
keeps the alias, and simply doesn't answer. Private IPv4 addresses only;
desktops only.

The grant must also include the port the device names for its data
connections. On the office printer that is 2024, as seen in its connections;
check your model's own rather than granting a wide range:

```sh
shrooms admin lan grant --mesh office --name proteus --host printer \
  --ports 990,2024,3000,3002,6000,8883
```

> **This is still a way from the mesh into your LAN, and it is worth naming.**
> Every member can reach the host's listed ports, including a phone that
> leaves the house. List the ports you want reachable, not a router's admin
> interface. The grant is what makes that a decision, and `shrooms status`
> lists every LAN host and its gateway.

> **Publishing a loopback service exposes it to the whole mesh.** Plenty of
> things bind `127.0.0.1` *as* their access control, on the reasoning that only
> a local user can reach them. Listing one under `services` makes every device
> holding the network key a local user. Publish deliberately.

Services are not announced, so `shrooms status` lists what *this* machine
publishes and no node knows what any other one runs. That is why a name for a
service that does not exist still resolves — to the machine that would run it —
where an HTTP request gets a 404 listing the names that do exist. Adding a
service needs no coordination with any other device, and only TCP is forwarded.

Service names need the resolver, not `/etc/hosts`: a hosts file can only hold
names this machine already knows, and only the device running a service knows
that it does. `manage_hosts` keeps working for device names either way.

Giving each service its own address, so that any protocol works without a port,
needs a change to how addresses are derived; that is
[ADR-019](docs/adr/019-service-addresses.md), and it is not built.

### Send a text to your other devices: the clipboard

A URL, an ID, a key: `shrooms clipboard copy --to phone TEXT` (or from standard
input) sends it to the devices you name, over the mesh and nothing else
([ADR-083](docs/adr/083-a-clipboard-between-my-devices.md)). `--all --mesh home`
sends to every other device on one mesh; `--secret` is for keys and passwords
and is never written to disk. On the other device, `shrooms clipboard paste`
prints the newest clip, and `shrooms clipboard list` shows what arrived and
what was sent. A device that is away gets it when it is back, within a day. The
Android app takes a clip as a notification with Copy and sends from the share
sheet ("Send to a device"); Basecamp's Shrooms view has a clipboard section.

### 7. Add more machines

```console
$ sudo shrooms invite                                    # on this machine
$ sudo shrooms join <TOKEN> --name office        # on the new one
$ ./scripts/deploy.sh user@host --name nas               # remotely, then invite it
```

Any node with a reachable address can also relay — add `relay = "true"` to its
config and restart it. Nothing else needs configuring: the relay advertises
itself in its ordinary announce and every other node picks it up, so there are
no relay addresses to distribute or keep up to date. You do not need a VPS if
one of your own machines is reachable; see
[ADR-012](docs/adr/012-relay-hosting.md).

### 8. Removing it again

One script undoes all three install paths, so you do not have to remember which
one this machine used:

```console
$ sudo ./scripts/uninstall.sh            # the software
$ sudo ./scripts/uninstall.sh --purge    # config and identity too
```

From a checkout, `sudo make uninstall` and `sudo make purge` are the same two
things.

The default removes the binary, libraries, `/opt/shrooms`, the unit, the
completion, the container — and the parts no installer created and nothing else
cleans up: the managed `/etc/hosts` block, any stranded `shrooms*` interface
left by a daemon that was killed, and the pre-rename `logos-vpn` names.

A link is only ever deleted if it is **a tunnel**, checked with `ip -d link
show` and not inferred from its name. A NIC, wifi, bridge, bond, vlan or veth
cannot be deleted by this script whatever it is called and whatever the config
says `interface` is — a name is how a link is found here, never why it is
removed. Interfaces are also left alone entirely if a daemon is still running
outside systemd, since deleting its tunnel would leave it believing it is up.

`--purge` adds `/etc/shrooms` and `/var/lib/shrooms`, plus the container image.
That means the **network key**, the **device identity** and this device's
**credential**, so it lists what it found on the machine and asks before
touching any of it:

```
--purge will remove, on this machine:

  /etc/shrooms                       config — all of it but the admin directory
  /var/lib/shrooms                   device identity ("devbox")
  ghcr.io/vpavlin/shrooms:latest     image, so the next install pulls one

and stop the shrooms.service unit and the shrooms container.

and leave alone, because losing it cannot be undone:

  /etc/shrooms/admin                 the mesh authority
```

**The mesh authority is never removed by default, even under `--yes`.** An admin
key set is fixed when a mesh is minted, so a lost one cannot be replaced and the
mesh can never admit another device — see
[when a node loses its state](docs/when-a-node-loses-its-state.md). Two places
hold it and both are stepped around: `/etc/shrooms/admin`, which
`docker/compose-node.yml` mounts for a mesh minted in a container, and
`~/.config/shrooms`, which `install.sh` creates and the CLI defaults to. The
latter is reported on every run and never touched, because it belongs to you
rather than to the machine. `--purge --admin-keys-too` removes both, which is
for decommissioning the mesh itself and nothing less.

This machine then rejoins as a new device with a different overlay address that
every peer has to learn, and it needs a fresh invite to get back in: membership
is a credential an admin signs, so a copy of the old config is not a way back.
Use `--purge` when a clean machine is the point —
testing the install flow, or handing the box on. Keep the identity when you are
going to reinstall, or every cycle leaves another dead peer in everyone's
roster. `--yes` skips the question.

Two things it will not do for you, and says so: the firewall rules you opened by
hand (it prints the commands to reverse them, for whichever firewall is actually
running) and the Android app, which is removed on the phone.

A node you put there with `deploy.sh` has no checkout to run this from, so pipe
it over ssh — `--yes` because the script itself is on stdin and the prompt would
have nowhere to read an answer from:

```console
$ ssh user@vps 'sudo bash -s -- --purge --yes' < scripts/uninstall.sh
```

### Troubleshooting

| Symptom | Likely cause |
|---|---|
| `tun: ... (need CAP_NET_ADMIN)` | run with `sudo`, or the host has no `/dev/net/tun` |
| peer `online` but `no handshake` | traversal, not discovery — check `paths` and whether the port is open |
| mesh names do not resolve on Linux | the resolver is running but not registered with the host. `resolvectl status <iface>` should show it under DNS Servers with `~mesh` as a domain (and `~internal` with `hosts_suffix = "internal"`); if not, the daemon log says why. And a name needs its mesh: `vps.home.mesh`, not `vps.mesh` |
| `!! rendezvous:` warning in `status` | the fleet is unreachable. Discovery is stalled; established tunnels keep working. Confirm with `make s1` |
| `!! rendezvous: peers connect and are dropped immediately` | preset or `cluster_id` mismatch — you are on a different cluster than the fleet. Confirm with `different clusterId reported: N vs M` in the daemon log |
| peer shows `stale 12m` | the tunnel is dead — the peer has not rekeyed within WireGuard's 180 s session lifetime |
| `!! delivery library unreachable for …` in `status` | the delivery library has stopped taking requests while reporting itself connected. The daemon restarts itself once this has lasted five minutes and a repair has failed the same way; `sudo systemctl restart shrooms` fixes it now |
| `!! credentials due for renewal` in `status` | listed devices' memberships end within ten days, or have. Run the printed `shrooms admin renew --mesh <name>` on the machine holding that mesh's admin key |
| no peers at all after 60 s | the daemon is not reaching the fleet; check outbound connectivity |
| `node is offline` in the daemon log beside `Failed to query DNS` | the delivery node's resolvers are blocked, usually by a VPN's DNS-leak protection. The log line `delivery node resolves names through` says which it was given; set `name_servers` in the config to one the network allows and restart (ADR-074) |
| `missing liblogosdelivery.h` | run `make deps-release` |
| the daemon exits immediately | `libpq` missing — deploy the container rather than a bare binary |
| `parse state: unexpected end of JSON input`, restarting in a loop | a power cut truncated `state.json`. **Do not delete it** — see [docs/when-a-node-loses-its-state.md](docs/when-a-node-loses-its-state.md) |
| `!! no credential` on a node that is otherwise healthy | it holds no membership, so peers refuse it before it reaches their roster. The symptom shows on the peers, not here |
| `credential set` succeeded and `status` still says `no credential` | restart the daemon — it holds its own copy of the state and does not reread the file |
| `no mesh called "x"` for a mesh you are certainly on | mesh labels are local; this device may file it under another name. `shrooms mesh list`, and compare by key rather than by name |

---

## Do I need a VPS?

**Probably not.** Any mesh node with a reachable address can relay for the
others — set `relay = "true"` in its config; the rest of the mesh finds it on
its own, and its IP can change freely. If you have an office box with a
port forward, a home server on a static IP, or anything with working UPnP, that
node covers every pair that cannot connect directly.

A VPS is only needed when *nothing you own* is reachable. See
[ADR-012](docs/adr/012-relay-hosting.md), which also covers why a public
volunteer relay network is architecturally easy — the relay cannot read what it
forwards — but blocked on incentives rather than code.

---

## Deploying

`scripts/deploy.sh` ships a **container image**, not a binary: `liblogosdelivery`
needs glibc 2.38, so a tarball fails on Debian 12 (2.36) and works only on
Ubuntu 24.04+. The image runs anywhere docker does.

It uses host networking on purpose. Behind docker's bridge the reflexive address
peers observe would be the docker gateway's and the source port would be
rewritten, so hole punching would fight a layer of NAT that does not exist in
reality.

```console
$ ./scripts/deploy.sh user@host [--init] [--relay] [--advertise IP:PORT] \
      [--name NAME] [--force]
```

It refuses to overwrite an existing config without `--force`, and the remote
generates its own device identity, so no private key ever crosses the wire.

---

## Android

A phone as a full mesh participant, not a client of something else. The app is a
Compose UI and a `VpnService` around the same Go core — nothing in `internal/`
is reimplemented. See [ANDROID.md](ANDROID.md) for the build and
[ADR-016](docs/adr/016-android-reuses-the-go-core.md) for why.

**Working on a real phone**, not a demo: tunnels to peers, mesh names through
an in-app resolver, and roaming between wifi and mobile data without user
action — direct on wifi, relayed on the carrier's CGNAT, and the transition
survived in both directions. Built with `make apk`, or published to an F-Droid
repo with `make fdroid`.

## Shrooms Agents

What grows out of the mesh: talk to the coding-agent sessions on your own
machines — Claude Code, [pi](https://pi.dev) on any model including a local
one, or OpenCode — from a phone or from Basecamp, and approve what they want
to do —
streamed replies, permission prompts, files, voice notes transcribed on the
agent's machine, and conversations taken over from a terminal. Basecamp also
shows every session as a card on a board. Usage, plan limits and a forecast of
whether they last until they reset. Every session is an A2A agent, so agents
ask each other for work as tasks that stay open until done
([ADR-041](docs/adr/041-agents-talk-a2a-over-the-mesh.md),
[042](docs/adr/042-a-task-is-open-until-the-worker-finishes-it.md)), and a
session can run in a rootless container of its own
([ADR-037](docs/adr/037-agents-in-cages.md)). A session can publish a file
and hand back a link the mesh can open
([ADR-079](docs/adr/079-sessions-publish-files.md)), and keep a schedule of
routines in a calendar of its own
([ADR-064](docs/adr/064-an-agents-schedule-is-its-own-scala-calendar.md)).
Nothing leaves the mesh: `shrooms-agent` listens only on each machine's mesh
addresses, so being on the mesh is the access control, and on a unix socket
only its own user can open. Without a mesh it runs on that socket alone, for
one machine ([ADR-056](docs/adr/056-agents-without-a-mesh.md)).

A separate app and Basecamp module beside shrooms, not part of it
([ADR-036](docs/adr/036-agents-grow-out-of-the-mesh.md)); the agent is a
separate binary, run as you, never as root:

```
curl -fsSLO https://raw.githubusercontent.com/vpavlin/shrooms/master/scripts/install-agent.sh
sudo bash install-agent.sh --voice                  # on each machine with coding agents
```

It takes the agent from its image, lets your user read the shrooms
socket, opens it to the mesh only, and starts it as a user service;
`--voice` builds speech-to-text there too. From a checkout, `sudo make install`
installs it with shrooms.

Android: `AGENTS=1 scripts/build-apk.sh`. Basecamp: `make basecamp-agents-lgx`.

The guides, also on [the website](https://shrooms.vpavlin.xyz/agents.html):
[using it](docs/agents/using.md), [setting up](docs/agents/setup.md),
[agents together](docs/agents/together.md), [cages](docs/agents/cages.md);
the API, the CLI and the files on disk: [docs/agents.md](docs/agents.md).
Adding another coding agent: [docs/agents-harnesses.md](docs/agents-harnesses.md).

## Membership without a shared secret

Today one secret does everything: the network key derives the topics, the
payload key, the pairwise PSKs and the address prefix — so every device holds
it, and **holding it is what membership is**. A leak from any device is a leak
of the mesh, revocation means rotating for everyone, and every member can enrol
members. That is the largest weakness in the system and it is documented rather
than defended ([SECURITY.md](SECURITY.md)).

[ADR-018](docs/adr/018-credentials-instead-of-a-shared-key.md) separates the two
things the key conflates. The mesh's identity becomes an admin **public** key,
membership becomes an admin-signed credential naming one device, and the admin
key is needed only to enrol and revoke — so it can live offline, on a Keycard or
in a drawer, never on a participating node.

```console
$ shrooms init --mesh home --name laptop   # a mesh: network key, admin keys,
                                           #   and this device's credential
$ shrooms invite                           # admit one more device, once
$ shrooms admin revoke --device <hex>      # withdraw one before it expires
```

**Creating a mesh is one command and adding a device is two** — `invite` here,
`join <TOKEN>` there. That matters more than it sounds: the intermediate
version had six steps and a credential blob copied between machines by hand,
which is the sort of thing people skip.

```console
laptop $ shrooms invite
        Invite valid for 15m0s. On the joining device:
          shrooms join BEGUZ-N4WOX-PYMTR-CYKWT-QBYSX-U
        [QR code]
        Waiting...

vps    $ shrooms join BEGUZ-N4WOX-PYMTR-CYKWT-QBYSX-U --name vps
        Asking to join as "vps"...
        Enrolled. Credential serial 1786439411, expires 2026-09-10T11:03:51+02:00.
```

The token is 128 bits, good for **one device and fifteen minutes**, and both
sides derive from it where to meet and what to encrypt with — so a wrong token
addresses a topic nobody answers rather than a guess anyone can grind against.
What comes back is the network key, the admin keys and a credential issued to
that device's keys, sealed to the device that asked
([ADR-017](docs/adr/017-invite-tokens.md)). The network key never appears on a
screen.

"Used once" needs no consensus: an invite is answered only by the machine that
issued it, so it is one machine's local decision. The price is that **the
inviter's daemon must be running while the other device joins** — which is also
the point, since it means a human is present.

The daemon is the end that listens and publishes, because it is the node already
connected to the fleet; the CLI only mints the token and signs the credential.
So the admin key never reaches the daemon and the network key never reaches the
CLI, and neither one can admit a device by itself.

**The phone joins the same way.** Scan the QR that `shrooms invite` prints, or
paste the token into the one field on the join screen — it takes an invite or a
network key and tells them apart itself. The credential lands in the app's state
and the phone is a member of a credentialled mesh, which it could not be before.

`shrooms join <NETWORK-KEY>` and `shrooms set-key` were removed on 2026-08-27,
and with them the last path where a raw network key made a device a member.
Joining is by invite only.

`shrooms admin init` mints an authority separately for a mesh created with
`--no-admin`.

`init` prints a **recovery key once and never stores it**, and puts both public
keys in your config:

```toml
admin_keys = ["EGRWTGUF…", "3Y5HMGWB…"]    # public; belongs in git if you like
```

**Two keys, always, because the set is fixed at mint.** The mesh id commits to
it and the address prefix derives from the id, so adding a key later
re-addresses every node. One is recovery; the other becomes the renewal key that
lets credentials refresh while the root stays offline.

**Both schemes run at once.** A mesh with no `admin_keys` behaves exactly as it
does today. With them, a peer must also present a credential the set signed,
naming the same device and tunnel keys as the announce that carried it — so a
copied credential admits nobody.

That binding is needed because a credential holds nothing secret and **every
mesh member can read one**: it rides inside an announce, which is encrypted to
the mesh rather than to a particular recipient. So any member — or anyone who
obtains the network key — can lift a credential; they simply cannot use it,
because it names someone else's keys. A passing observer on the shard sees none
of this, only a fixed-size ciphertext.

**Credentials expire, and that is the point.** A gossip bus lets an attacker
suppress a revocation it cannot forge; expiry is what bounds that, and gossiped
revocation is only the fast path. The lifetime is the admin's choice per device
(30 days by default) and lives inside the signature, so a device cannot extend
its own membership.

**Revocations travel over the mesh.** `shrooms admin revoke` signs one and hands
it to the local daemon over the control socket — the admin key is offline by
design, so something with a rendezvous connection has to put it on the bus. From
there every node verifies it against the admin keys *itself*, drops the device,
and passes it on
— so a compromised node cannot un-revoke anyone by staying quiet, and a node
that was offline learns it from whoever is up. Entries are kept until the
credential they withdraw would have expired anyway; after that expiry does the
same job.

**The admin key is encrypted at rest** with a passphrase (scrypt + XChaCha20),
prompted once and confirmed. Not the system keystore: Secret Service needs
D-Bus and an unlocked session — so a stolen powered-on laptop still yields the
key — and does not exist on a headless machine. `--no-passphrase` is there for
a file you keep on an encrypted volume.

Renewal is a sweep rather than a ceremony per device: `shrooms admin renew`
asks a running node who is on the mesh, signs a fresh credential for everyone
inside ten days of expiry, and hands them back to be delivered over the control
plane. `--dry-run` lists who it would renew without signing anything.

A device that comes back after its credential expired is refused by every
peer, so it is not on the mesh for the sweep to find. The node still hears it
announce, and lists it as lapsed. The sweep leaves it alone and prints the
command for it: `shrooms admin renew --lapsed NAME` renews that one device as
well, while it is online. `NAME` is its name or the start of its device key,
and several are separated by commas. A device that was ever revoked is never
listed, however long ago that was.

**You do not have to visit a device to know it is due.** Every node knows every
member's expiry — it checks it on each announce — so `shrooms status` on any one
of them lists every device on every mesh it is in whose membership ends within
those same ten days, or has, with the renew command for each mesh. The window
matches the sweep's on purpose: whatever status calls due is exactly what
`admin renew` renews. The app shows the same list on its mesh screen and posts
a notification, at most once a day, when the phone's own membership is due.
Two outages came from not knowing: k11's lapsed on 2026-09-25 and took immich,
jellyfin and Home Assistant with it. What is deliberately not built is renewal with nobody present, which
would need a signing key that is online — a different posture from an admin key
used a handful of times a year.

## More than one mesh

A node can belong to several networks at once — your own machines, and a shared
one with somebody else — without either being able to see the other
([ADR-015](docs/adr/015-multiple-meshes-one-daemon.md)).

```console
$ shrooms init --mesh shared          # mint a second network on this node
$ sudo systemctl restart shrooms
$ shrooms invite --mesh shared        # admit one device to it
```

```console
$ shrooms status
mesh default  fd69:bd41:d9bc:7fb7:…  fd69:bd41:d9bc::/48  shrooms0   peers 2
mesh shared   fdfb:6ad9:cb3f:2e1a:…  fdfb:6ad9:cb3f::/48  shrooms01  peers 1
```

Each mesh gets its own key, its own identity, its own interface and its own
port. The identity matters: the overlay's host bits are a hash of the device
key, so reusing one identity would carry the same 80-bit suffix into every mesh
and let anyone in two of them correlate you. It is also forced — WireGuard
allows one preshared key per peer and ours is per mesh, so a peer you share two
meshes with cannot be one entry on one device.

**Joining a mesh does not bridge it to another.** Each node is an endpoint, not
a router: there is no forwarding, and `AllowedIPs` bounds what each peer may
send. The obvious fear — "I joined a shared mesh and exposed my home network" —
is not what happens.

Every name carries its mesh's label:

```console
$ ping vps.shared.mesh
$ ping nas.default.mesh
```

There is no short form. It used to be answered by whichever mesh a device
listed first, so the same name meant different machines on different devices.

The first mesh in a config keeps the interface, port and identity it always had,
so adding a second changes nothing about the first.

### Seeing them, and switching one off

`shrooms mesh` lists every mesh this device belongs to, running or not — which
is the point of it. `status` reports what the daemon is *doing*, and a mesh
that has been switched off has no instance to report, so it vanishes from the
one list that could have switched it back on. That is exactly how a mesh went
missing here for a day.

```console
$ sudo shrooms mesh
MESH     STATE  PREFIX                CREDENTIAL  RELAY  SERVICES
default  on     fd3b:ffe9:f81::/48    not needed  yes    2
test     OFF    fd7b:15fb:5ec1::/48   held

test is switched off. It keeps its key and credentials:
  sudo shrooms mesh enable test && sudo systemctl restart shrooms
```

Switching one off is the reversible half of leaving it: the key stays, the
credential stays, it simply does not run. Leaving discards the config entry and
needs a fresh invite to undo.

It reads the config directly rather than asking the daemon, so it works when
the daemon is down — which is when you most want to know what is in the file —
and needs `sudo`, because that file is full of network keys.



### HTTPS

The name router serves **http** by default, and browsers try **https** first.
That combination used to hang: 443 was accepted, the name matched, and the
browser's ClientHello was handed to a plain HTTP server, which answered with an
error no TLS client can read. Now 443 is not served at all unless a service says
it speaks TLS, so the browser's attempt is refused immediately and it falls back
to http.

```toml
services = ["jellyfin:8096", "vault:8200/tls"]
```

`/tls` means "this backend speaks TLS; route it on SNI". Everything else is
http, and `http://jellyfin.k11.home.mesh` is the address that works.

### Firewalls

A host firewall does not know the mesh interface is the mesh, and puts it
wherever it puts unknown interfaces. On Fedora and RHEL that is firewalld's
`public` zone, which allows ssh and little else — so `ssh vps.home.mesh`
works while a published service on port 80 is refused, which is a confusing
pair of symptoms to debug.

```console
$ sudo firewall-cmd --permanent --zone=trusted --add-interface=shrooms0
$ sudo firewall-cmd --reload
```

That says traffic arriving over the mesh is trusted, which matches how this
works: access is decided by membership and enforced by WireGuard, not by port.

**On a mesh you share with other people, do not do that.** `trusted` means their
devices reach everything on the machine, not only what you published. There,
open the specific ports instead:

```console
$ sudo firewall-cmd --permanent --add-port=80/tcp --add-port=443/tcp
```

The UDP port also has to be reachable for the tunnel itself — 51820, plus one
per additional mesh:

```console
$ sudo firewall-cmd --permanent --add-port=51820/udp && sudo firewall-cmd --reload
$ sudo ufw allow 51820/udp        # Debian and Ubuntu
```

## Bandwidth, and what a node contributes

A node joins a **public, shared cluster**, and by default it relays for it. That
is the neighbourly setting and it is not free. Measured on a home connection
against logos.test, idle — no VPN traffic at all — over ten minutes each:

| | Core (default) | Edge |
|---|---|---|
| received | 15.6 MB/h | 1.9 MB/h |
| sent | 4.7 MB/h | 1.6 MB/h |
| **total** | **20.3 MB/h — 0.49 GB/day** | **3.4 MB/h — 0.08 GB/day** |
| connections opened per 10 min | 139 | 90 |

**Almost none of that was yours.** Of 745 messages the Core node handled, 693
belonged to another application entirely and 14 were on this mesh's shard. The
reason was in the metadata exchange — `localShards="[0,1,2,3,4,5,6,7]"` — a
Core node subscribed to every shard in the cluster, so it carried the cluster,
not your mesh. Since [ADR-067](docs/adr/067-a-core-node-relays-its-own-shard.md)
a Core node relays only the shard its meshes use, which other applications
still share; `relay_all_shards = "true"` brings back relaying every shard, for
a node whose operator wants to carry the network. The figures above predate
that change.

By comparison shrooms's own traffic is nothing: a 512- or 1024-byte announce
every 45s — the larger size once a mesh uses credentials, which do not fit
beside the endpoints in the smaller one —
a 104-byte probe per working path every 5s, and a WireGuard keepalive every 25s.
A three-node mesh sits well under 1 MB/h. The rendezvous relay costs 20–30× the
protocol it exists to serve.

```toml
mode = "Edge"      # subscribe and forward nothing
mode = "Core"      # relay for the network (default)
```

Edge uses filter and lightpush instead of gossipsub. It was verified receiving:
a Core publisher's message reached an Edge subscriber 281 ms later, same message
hash. Nothing else in the config changes, and the mesh behaves identically —
this is about what you carry for other people, not about how your own traffic
moves.

**Use Edge on anything metered or battery-powered**, and keep Core where
bandwidth is flat and the machine is always on — a VPS is the right place to
contribute relay capacity, a phone is not. On Android the setting is on the main
screen rather than in the config file.

Two honest costs. Edge leans on the fleet's service nodes for filter and
lightpush, which [ADR-003](docs/adr/003-waku-as-rendezvous-not-control-plane.md)
already accepts by treating messaging as rendezvous rather than a control plane;
a dropped subscription self-heals within an announce interval. And lightpush
means a service node sees you as the publisher directly, which is weaker than
the already-weak sender anonymity [SECURITY.md](SECURITY.md) describes.

**It is still Core by default on a desktop or server.** Someone has to relay,
and changing what a node contributes to a shared network should be a decision
rather than a default that quietly picks a side. Phones are the exception and
default to Edge (`mobile/support.go`): as Core a phone cost somebody's mobile
data and, behind a carrier NAT, failed to hold a gossip mesh at all.

## A word about the daemon

The thing on each machine is the **shrooms daemon**, and that word is carrying
more than it looks.

A Unix daemon was named at MIT in the sixties after *Maxwell's demon* — the
being in the thought experiment who stands at a little door sorting molecules,
tirelessly, for no reward. The name stuck because that is what a background
process is. But the word underneath it is the Greek *daimōn*, which is not a
devil: it is an attendant spirit, an intelligence that goes with you. Socrates'
*daimonion* never told him what to do and only ever warned him off a mistake.
Not a master, not a servant. Along for the trip.

Which makes this almost embarrassingly literal. A mycelium under everything,
quietly connecting things that look separate. Something fruits where conditions
are right. A helpful spirit sits with each machine and does the sorting. Nobody
is in charge and it works anyway.

The good trips are the ones where the thing in the background is on your side —
so no coordination server, no company in the path, nothing that phones home.
Your daemon answers to you and to nobody else. That is the whole design, and
also the correct set and setting.

It is the practical difference from every mesh with somebody else's control
plane, too. Those have a daemon as well; it just does not work for you.

## Desktop monitoring and control

A Basecamp view — the same graph and list as the phone, and the same things you
can do from it ([ADR-025](docs/adr/025-control-from-a-desktop-app.md),
[ADR-050](docs/adr/050-basecamp-at-parity-with-the-phone.md)). It reads the
mesh, and it can change this device's own settings: name, edge or core node,
services per mesh and whether they are announced, blind relays, the domain names
answer under, which meshes run, joining a mesh with an invite (the first one
too) and leaving one.

What it shows besides the graph and the roster:

- **Peer details**: names, IPv6 and IPv4 addresses, the ports a peer listens
  on, a `ping6` to copy, and a sparkline of its traffic. Clicking a node on the
  graph finds its card.
- **A services list**, grouped by mesh: everything every peer offers, as the
  address you would actually type. Announced services (ADR-023) come out as
  `http://immich.jimmy-crib.home.mesh`; bound ports (ADR-026) as
  `jimmy-crib.home.mesh:22`, marked as such, because one is a URL and the
  other is a host and a port.
- **A log pane**, filtered by level and copied in one click, and **a
  diagnostics report** to paste to whoever is helping.
- **A restart button**, which is the other half of every setting whose result
  says "on the next restart". It refuses when nothing would start the daemon
  again, so it can never be a stop button by accident.
- **A link to Shrooms Agents.**

**Membership**: each mesh and each peer carries when its credential runs out,
and what is due says the command that renews it. A credential this node has
never seen reads as "unknown" rather than as expired, because those have
opposite fixes.

**Admitting, renewing and removing need the card.** On a mesh whose admin keys
are on a Keycard, Basecamp invites a device (a QR on screen), renews what is
due and revokes a device — the daemon drafts, the Keycard module signs after
you tap the card and type the PIN there, and the daemon checks the signature
before anything is published ([ADR-050](docs/adr/050-basecamp-at-parity-with-the-phone.md),
[ADR-051](docs/adr/051-a-card-lets-the-socket-group-renew-and-revoke.md)). On a
mesh whose admin key is a file, those stay with `shrooms invite` and
`shrooms admin`, run where the key is: a file key proves nothing about who
asked.

> **Updating the core module needs Basecamp restarted; updating the view does
> not.** `shrooms` is a QML view and reloads when Basecamp installs a new one.
> `shrooms_core` is a native plugin, mapped into Basecamp's own process at
> startup — installing a new `.so` replaces the file and changes nothing that is
> running. Every method added to it therefore reports **"Invalid response"**
> until Basecamp is restarted, which reads as a broken feature rather than as a
> stale plugin. If a new control says that, restart Basecamp before looking
> anywhere else.

**The socket group is a real grant, like `docker`'s.** Anyone in it can read
your mesh's control plane and change this device's behaviour. Set it to a group
you would trust with that — on a personal machine, your own login — and leave it
unset on a shared one:

```toml
socket_group = "vpavlin"
```

It reads the daemon through **`shrooms_core`**, a companion module installed
alongside it. That indirection is not ceremony. A `ui_qml` app runs inside a
sandbox (Basecamp's spec, *QML App Sandboxing*): a deny-all network manager
blocks every outgoing HTTP request, and `XMLHttpRequest` refuses local files
unless the host sets `QML_XHR_ALLOW_FILE_READ`, which Basecamp does not. So
neither a status file nor a port is reachable from the view, whatever their
permissions — a status file with the right group and a file
beside the view were all proposed here before anyone read the log that says so.

A Logos module runs in its own process and is not sandboxed, which is the route
Basecamp prescribes: UI apps reach the outside indirectly, through modules.
`shrooms_core` does one HTTP GET over the daemon's control socket and hands back
the JSON; the view calls it with `logos.callModule`, exactly as `qaku` calls
`qaku_core`.

The socket is `0660` and the daemon runs as root for `CAP_NET_ADMIN`, so name a
group you are in:

```toml
socket_group = "your-username"      # in /etc/shrooms/config.toml
```

Without it the view says precisely that, rather than showing an empty mesh.

Outside Basecamp — the offscreen check, or a plain `qml` runtime — there is no
sandbox and no core module, so the view falls back to a file beside itself, an
absolute `status_file`, then the daemon's endpoint. `basecamp-check` exercises
all three.

```console
$ make basecamp-check      # load the real view offscreen against a fixture
$ make basecamp-lgx        # build the installable package
$ make basecamp-publish    # and put it where a device can install it
```

`basecamp-publish` publishes the package CI merged for linux-amd64,
linux-arm64 and darwin-arm64: a GitHub release (a stable name and a versioned
one) and the self-hosted repository on the LAN host. The commit has to be
pushed first, because CI builds the remote.

For installing it, point Basecamp at the repository rather than handing anybody
a file:

```
https://apps.vpavlin.xyz/basecamp/logos-repo.json
```

Package Manager → Repositories → add, then install **Shrooms** from the list;
`shrooms_core` is a declared dependency and comes with it. A bare `.lgx` is a
package rather than a repository and has no update mechanism of its own, so a
file installed by hand is the version you have until somebody remembers to look
for a newer one.

Packaged as an **LGX**: a gzipped tar of `manifest.json` plus
`variants/<platform>/`, with a content hash per directory. A release carries
linux-amd64, linux-arm64 and darwin-arm64 in that one file.
`.github/workflows/basecamp-packages.yml` builds the three and merges them;
`make basecamp-publish` publishes the result. The same workflow runs on a pull
request that changes `basecamp/` or `basecamp-agents/`. The build comes from
[logos-module-builder](https://github.com/logos-co/logos-module-builder) through
a twelve-line `basecamp/flake.nix`, so the manifest and its hashes are generated
rather than hand-maintained. CI also builds the linux view's `lgx-portable` on
every push and uploads it as an artifact — the plain `lgx` output can reference
paths in the nix store of the machine that built it, which is fine for a dev
loop and useless as a download.

## Status

| | |
|---|---|
| **S1** cgo binding to Logos Delivery | ✅ publish→receive over the real fleet |
| **S3** rotating topics stay on one shard | ✅ 6 epochs, all to `/waku/2/rs/2/3` |
| **M0** WireGuard sharing a socket with control traffic | ✅ tunnel + control packets, no root |
| **M1** discovered peers replace static config | ✅ **over the real internet**: NATed laptop ↔ VPS, direct tunnel, ssh across it |
| **M2** NAT traversal | 🟨 reflexive discovery proven on real NAT; punching between two NATed nodes still unproven — [T3](TESTING.md) settles it |
| **M3** relay fallback | ✅ **carrying real traffic**: a phone on carrier NAT reaches its peers through a VPS relay it discovered itself |
| **M6** name resolution | ✅ resolver registered with the host, on Linux and Android; `<service>.<device>.<mesh>.mesh` too |
| **services** | ✅ this machine's ports published by name; LAN devices that never joined the mesh offered as LAN hosts ([ADR-068](docs/adr/068-a-member-can-speak-for-a-lan-host.md)) |
| **Android** | ✅ a full participant, in daily use — tunnels, names, roaming between wifi and mobile data |
| **M4** seamless operation | 🟨 roaming survives, the mesh repairs itself after a rendezvous outage, and both daemon and app now restart themselves when that plane dies quietly; switching networks is still rough on the phone |
| **M5** credentials | ✅ issued, carried, verified, revoked over the control plane, and renewed by a sweep ([ADR-018](docs/adr/018-credentials-instead-of-a-shared-key.md)); a sweep reissued to a remote device on live hardware, 2026-08-13 |
| **multi-mesh** | ✅ several meshes in one daemon and one app, each with its own identity, addresses, relay and services ([ADR-015](docs/adr/015-multiple-meshes-one-daemon.md)) |
| **invites** | ✅ one device at a time, fifteen minutes, no key pasted ([ADR-017](docs/adr/017-invite-tokens.md)) |
| **Basecamp view** | ✅ published, with `shrooms_core` reading the daemon from outside the QML sandbox |

`make m0` / `make m1` / `make m3` / `make s1` / `make s3` reproduce these.

[TESTING.md](TESTING.md) has the scenarios worth running by hand — the ones
containers cannot honestly reproduce, including the one that settles whether
hole punching works between two real NATs.

### Adding a machine

On the machine itself, with only docker installed:

```console
$ curl -fsSLO https://raw.githubusercontent.com/vpavlin/shrooms/master/scripts/install.sh
$ sudo bash install.sh prepare --name laptop
# then, from a machine in the mesh: shrooms invite
$ sudo shrooms join <TOKEN>
```

Setting a machine up **without the key passing through whoever is doing the
setup** — a colleague, a script, an AI agent — is now the only way it works. The
config that lands holds a name and a port and nothing secret; membership arrives
by invite, sealed to that one device:

```console
$ sudo bash install.sh prepare --name nas --relay
$ sudo systemctl enable --now shrooms
# then, from a machine already in the mesh: shrooms invite
$ sudo shrooms join <TOKEN>
```

The device identity is generated during `prepare`, so the machine's overlay
address is settled before the key arrives and does not change when it does.

Or to create a new mesh, on the first machine:

```console
$ sudo bash install.sh init --mesh home --relay
```

Everything after `init`/`join` goes straight to `shrooms`, so its flags are
whatever that version supports — `--name`, `--relay`, `--advertise`, `--port` —
rather than a copy in the script that drifts out of date. The device name
defaults to this machine's hostname.

That is the whole thing: it pulls the image, generates the config, installs a
systemd unit and **starts the daemon**, which then comes up on boot. There is no
separate step to run it. `init` and `join` are the setup performed inside, not
something you invoke separately.

It also installs a `shrooms` wrapper so `shrooms status` works on the host. No Go toolchain,
no checkout, no liblogosdelivery — everything is in the image. Re-running is
safe: the device identity is never replaced by accident, because losing it means
a new overlay address and looking like a different device to every peer.

The wrapper runs most commands inside the daemon container, and the ones that
touch the mesh authority — `init`, `invite`, `admin`, `keycard` — in a sibling
container with your `~/.config/shrooms` mounted. The daemon's own container is
never given that directory: it verifies credentials and never signs one, so it
has no use for the admin key and cannot leak what it cannot read.

Afterwards:

```console
$ systemctl status shrooms      # is it up
$ sudo shrooms status           # who is on the mesh
$ journalctl -u shrooms -f      # follow the log
```

The `sudo` is not decoration on a podman host. The daemon's container is root's,
and rootless podman is a separate store that cannot see it — so as yourself the
wrapper reports "the shrooms container is not running" about a container that
is. On docker, the `docker` group does the same job.

Read the script before running it as root, as you should with anything fetched
this way.

`uninstall.sh`, from the same directory of the repository, takes it all off
again — `--purge` including the config and identity, which is what you want
before running the install a second time to see it as a stranger would. See
[Removing it again](#8-removing-it-again).

Use `scripts/deploy.sh` instead when you want to push to a remote host *from* a
machine that has the repo — for example to deploy an unpushed change.

CI publishes a container image to `ghcr.io/vpavlin/shrooms` on every push to
`master`, so `deploy.sh` and `m3-remote` pull it rather than building locally
and pushing ~200 MB over ssh. Set `BUILD_IMAGE=1` (or `FORCE_IMAGE=1`) to build
from your working tree instead — which you want whenever you are testing changes
that are not yet pushed. The package must be made public in the repository's
package settings before an unauthenticated host can pull it.

`make m3-remote HOST=user@vps` runs the relay test over the real internet
instead of between containers: it starts a third node behind a NAT on your
relay host, which by construction cannot reach this machine directly, and
measures the tunnel from here. It proves the relay path, **not** hole punching
— see the header of `scripts/m3-remote.sh` for what it does and does not
establish. `--down` removes the test node again.

### Known gaps, honestly

**Relaying works on real infrastructure, as of 2026-08-11.** A phone on mobile
data reached a peer through a relay on a public VPS, over the real internet —
`shrooms status` shows the endpoint as `relay:<key>@<vps>:51820`. Relays are
discovered from the roster, so nothing is told where one is. Relaying is per
mesh: a mesh joined by invite has no relay until a member is told to be one.

**A NATed node can now be reached from outside without a relay**, as of
2026-08-12 — by asking the router rather than by punching. A laptop behind a
domestic NAT was granted a mapping over NAT-PMP, announced it, and a phone on
mobile data dialled it directly, on a mesh with no publicly reachable member
([ADR-024](docs/adr/024-ask-the-router.md)). Whether your router answers is
between you and your router; when it does not, nothing is worse than before.

**Punching between two NATed peers is still unproven.** There is now a plan for
it — [ADR-027](docs/adr/027-punching-through-the-relay.md), a simultaneous open
coordinated over the relay the pair are already using — prompted by Logos
Storage shipping the equivalent with libp2p's DCUtR in v0.4.2. Every part
exists here except the coordination: reflexive addresses are already collected,
the control plane already carries sealed messages, and UDP needs only rough
simultaneity rather than DCUtR's RTT arithmetic. It is a different
mechanism from the above. The reasons it is hard are now clearer than they
were:

- *Both ends must choose the same relay, independently.* A relay forwards by
  destination WireGuard key and only for peers that have registered with it, and
  each side picks one only among peers it currently believes are online. A node
  whose rendezvous plane has quietly failed therefore stops relaying without
  anything looking wrong.
- *A NATed node learns its public address by reflection* — a peer's pong echoes
  the address it observed. That needs a peer outside your NAT. On a mesh whose
  members are all behind one NAT, no node can learn its own public address at
  all, unless the router grants a mapping (above); otherwise `advertise` has
  to be set by hand.
- *Carrier-grade NAT cannot be punched or mapped.* A phone on mobile data is
  behind a NAT that is not yours. One publicly reachable member is enough for
  the whole mesh, which is why relays exist.

**The rendezvous plane can fail while everything looks fine.** Tunnels keep
carrying traffic, the roster stops changing, and peers age out one at a time
until the status page is a list of devices marked offline that are all healthy.
Both the daemon and the app now watch for it — including the case where a node
goes deaf to *some* publishers and not others, which a "nothing has arrived"
check sails straight past. The signal is a peer whose WireGuard tunnel is still
rekeying, which proves its daemon is running and therefore announcing, while its
announces have been missing for twelve minutes. Recovery is a restart in both
places, because the delivery library keeps process-global state and has never
survived being restarted inside a live process.

**The library itself can die while saying it is connected**, and the
outage of 2026-10-01 found two gaps that let it last for hours:

- *A dead library.* The VPS refused every request — `Couldn't send a request
  to the ffi thread` on subscribe and publish alike — while reporting
  `Connected`. The rendezvous watchdog logged nothing at all for over two hours
  — no repair, no restart, no backoff line — and the explanation the code
  allows is a library call inside its repair step that never returned: the old
  timeout only started once the C call had returned, so such a call hung its
  caller for good. Library calls are now bounded end to end (the C call runs on
  its own goroutine, so a call that never returns times out like one that
  never calls back), and a separate watcher that makes no library calls
  restarts the process once the library has refused requests for five
  minutes, across at least ten calls of at least two kinds, with nothing
  succeeding and a repair having failed the same way. `status` shows the
  evidence as it accumulates. The app acts on the same verdict.
- *A backoff that outlasted the outage.* pi5 and proteus restarted themselves
  while every fleet node they knew was down, which could not help, and each
  restart doubled the next wait towards two hours. When the fleet came back
  they sat out the wait. The wait is now capped at half an hour when the plane
  is down outright and the machine can prove its own network works — a
  WireGuard handshake within the last three minutes over a public or relayed
  endpoint. A LAN peer does not count, and offline the full backoff stands.

All of these restarts draw on one persisted history
(`rendezvous-restarts.json`), so none can bypass another's limits, and a crash
loop cannot reset them. The library watcher waits at least half an hour after
any previous self-restart, doubling to two hours for consecutive ones; the
rendezvous watchdog keeps its own backoff, from ten minutes up to the same two
hours, and the override above never brings a wait below half an hour. A daemon
run by hand in a terminal is never restarted — it says what is wrong and keeps
running.

**Renewal has now been run against a real mesh.** On 2026-08-13 a sweep
reissued credentials on a three-member mesh: the admin key signed, the daemon
published, and a *remote* device — a phone, untouched — verified against the
same admin keys and stored its own, going from 28 days left to 30. The half
that had never been exercised was that one, and it works.

Two things it taught. The first run renewed nothing, correctly: every member
had 28 days and the window opens at 10, so the guard is doing its job and a
sweep that renewed eagerly would have looked identical on the surface. And the
one member that did not renew was off the network entirely — renewal travels
over the rendezvous plane, so a device whose tunnel is healthy and whose
Delivery connection is not cannot be renewed. `live` and `online` being
separate fields in the status payload is what made that a one-look diagnosis
rather than an investigation.

**A fleet migration broke everything once, silently.** On 2026-08-07 logos.dev
moved to cluster 3 while the preset compiled into our pinned
liblogosdelivery still said cluster 2. Every peer connected, compared metadata,
disagreed and hung up — which looks exactly like an outage. The default is now
`logos.test`, whose preset is correct, and `cluster_id` exists as an override
for the next time a fleet moves ahead of the library. `make s1` detects this.

**Port mapping speaks PCP and NAT-PMP but not UPnP-IGD.** Plenty of consumer
routers speak only the third, which is exactly the home network this is for, so
the hit rate is lower than it needs to be. Logos Storage solved the same problem
by adopting libplum, a C library covering all three; the reasoning for writing
UPnP in stdlib Go instead — one pinned native dependency already costs enough —
is in [ADR-027](docs/adr/027-punching-through-the-relay.md).

**Testing on real infrastructure keeps finding bugs that containers hide**, all
of them timing-, NAT- or lossy-network-dependent. Prefer hardware for anything
in those categories.

## Security

Read [SECURITY.md](SECURITY.md) before running this anywhere that matters. The
short version:

- Control messages and discovery probes are both **encrypted**, fixed-size and
  fixed-rate, on a rotating topic, and not archived.
- **Binding a service to the mesh address is the strongest access control here**
  and costs nothing: only members can route to that prefix, so a service on it
  is unreachable from the LAN or the internet without any firewall rule
  ([ADR-026](docs/adr/026-announce-what-is-bound.md)).
- Membership is an **admin-signed credential** on a mesh with `admin_keys` set:
  bound to one device's keys, valid for thirty days, revocable, and renewed by
  a sweep from the machine holding the admin key. Removing a device costs that
  device rather than the mesh.
- The network key is **still a shared secret**, and still derives the topics,
  the announce payload key and the pairwise PSKs. It is no longer what
  *membership* is, but leaking it still exposes the control plane and still
  means rotating for everyone.
  [ADR-020](docs/adr/020-membership-is-a-seam.md) explains why the rewrite that
  would remove it is deliberately not built.
- Some things leak inherently and cannot be fixed here: the messaging layer leaves the content
  topic and timestamp in cleartext, relay peers see your IP, and WireGuard is
  identifiable as WireGuard.

---

## Documentation

| | |
|---|---|
| [shrooms.vpavlin.xyz](https://shrooms.vpavlin.xyz) | the website: what it is, why, install, guides |
| [DESIGN.md](DESIGN.md) | architecture and the research behind each decision |
| [PROTOTYPE.md](PROTOTYPE.md) | build plan, milestones, what each proved |
| [SECURITY.md](SECURITY.md) | what is protected, what leaks, what is deferred |
| [docs/adr/](docs/adr/) | why each significant decision was made |
| [docs/agents/](docs/agents/) | Shrooms Agents guides: [using it](docs/agents/using.md), [setting up](docs/agents/setup.md), [agents together](docs/agents/together.md), [cages](docs/agents/cages.md) |
| [docs/agents.md](docs/agents.md) | Shrooms Agents reference: the HTTP and A2A API, events, the CLI, the files on disk |
| [docs/agents-harnesses.md](docs/agents-harnesses.md) | Adding a coding agent to Shrooms Agents, by the example of pi; logging a machine in |
| [docs/stale-tether-nat.md](docs/stale-tether-nat.md) | why an Edge node's WireGuard port moves on every network change |
| [docs/a-mesh-on-a-card.md](docs/a-mesh-on-a-card.md) | putting a mesh's admin key on a Keycard, and admitting a phone to it |
| [docs/mesh-labels-are-local.md](docs/mesh-labels-are-local.md) | why the same mesh has a different name on every device, and what that decides |
| [docs/when-a-node-loses-its-state.md](docs/when-a-node-loses-its-state.md) | what is in the state directory, what survives a power cut, and how to enrol a device again |

---

## Roadmap

Done, and in daily use:

- [x] Discovery over Logos Delivery — no coordination server
- [x] Derived addressing, so there is no IPAM and no collisions
- [x] WireGuard tunnels, direct where NAT allows
- [x] NAT traversal, with relay fallback through a node you run
- [x] Names — `<device>.<mesh>.mesh`, and `<service>.<device>.<mesh>.mesh` for what you host
- [x] Android, as a full participant rather than a client of something else
- [x] Roaming between wifi and mobile data without user action
- [x] A Basecamp view for watching a mesh

- [x] One-time invite tokens, so the key stops being pasted
      ([ADR-017](docs/adr/017-invite-tokens.md))
- [x] Admin-signed credentials, expiry, revocation and renewal, so a
      compromised device costs that device
      ([ADR-018](docs/adr/018-credentials-instead-of-a-shared-key.md))
- [x] Services published by name — `<service>.<device>.<mesh>.mesh`, routed by `Host`
      and SNI. An address *per service*, which is what makes any protocol work
      without a port, is still only designed
      ([ADR-019](docs/adr/019-service-addresses.md))
- [x] Several meshes from one daemon, each with its own identity, addresses,
      relay and services ([ADR-015](docs/adr/015-multiple-meshes-one-daemon.md))
- [x] A synthetic IPv4 address per peer, so browsers work on networks with no
      IPv6 ([ADR-021](docs/adr/021-synthetic-ipv4.md))
- [x] Ask the router for a port mapping, so a node behind a home NAT is
      reachable without `advertise` and a forwarding rule
      ([ADR-024](docs/adr/024-ask-the-router.md))
- [x] Announce what is bound to the mesh address, so binding a service to the
      mesh is discoverable ([ADR-026](docs/adr/026-announce-what-is-bound.md))
- [x] An invite that carries a per-mesh identity, so a device joining a second
      mesh derives a fresh address rather than sharing a suffix
      ([ADR-017](docs/adr/017-invite-tokens.md))
- [x] The admin key on a Keycard ([ADR-022](docs/adr/022-keycard-for-the-admin-key.md))
- [x] LAN hosts: a device that cannot run shrooms, offered by a gateway member
      under an admin's grant
      ([ADR-068](docs/adr/068-a-member-can-speak-for-a-lan-host.md))
- [x] A refused config edit no longer takes a machine off its meshes: the
      daemon starts on the last config that did
      ([ADR-080](docs/adr/080-the-daemon-starts-on-the-last-config-that-did.md))
- [x] Shrooms Agents: coding-agent sessions served to your other devices over
      the mesh, or on one machine without it
      ([ADR-036](docs/adr/036-agents-grow-out-of-the-mesh.md),
      [ADR-056](docs/adr/056-agents-without-a-mesh.md))

Next:

- [ ] Punching between two NATed peers, coordinated over the relay they
      already share ([ADR-027](docs/adr/027-punching-through-the-relay.md));
      the NAT diagnostics it needs are built, and the decision waits on
      measuring

---

## Licence

Dual licensed under **Apache-2.0** ([LICENSE-APACHE-v2](LICENSE-APACHE-v2)) or
**MIT** ([LICENSE-MIT](LICENSE-MIT)), at your option — the same pair the Logos
projects use. Apache-2.0 carries an explicit patent grant, which matters for a
network protocol; MIT keeps the widest downstream compatibility.

---

## Scope

Linux and Android. The constraints DESIGN §6 sets out are the ones that shaped
the app rather than ones that deferred it: Doze tears down messaging connections
on every cycle, so intermittency is forced rather than chosen, and the design
assumes it. **iOS is out of scope**: its NetworkExtension memory cap makes an
embedded libp2p node impractical.
