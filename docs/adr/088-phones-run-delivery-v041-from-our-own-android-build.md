# 088. Phones run Delivery v0.41 from our own Android build

_Numbered 088: 087 is macOS support (#75), opened first._

**Status:** accepted 2026-12-02 for the emulator; built. The phone build
(arm64) waits on one run on a real phone before it is published. Amends
ADR-071 (the phone was the last user of `-tags legacy`).

## Context

Since 2026-11-30 the desktops and the vps run logos-delivery v0.41.0 through
the default (ld040) binding (ADR-071). The phone did not: its library was a
prebuilt v0.38.1 copied out of another project (qaku-logos, pinned by
commit), arm64 only, needing `libc++_shared.so`, and the app built with
`-tags legacy` to match it.

Upstream publishes no Android library. Its own Android targets build arm64
at v0.41.0; the x86_64 one does not compile (Leopard-RS is given `-DANDROID`
and takes its NEON path on a CPU without NEON). So there was no x86_64 node,
and the emulator could not run one: every test of the node needed a phone.

On Android the node also had a failure of its own. With no connected peers,
`online_monitor.updateOnlineState` decides whether the node is online with a
raw UDP DNS query. On a phone that probe can fail while the network is fine
(private DNS, a VPN's routing, no resolver on port 53), and the peer manager
does not dial while offline, so one failed probe with no peers left the node
offline for good. Loam's v0.38.1 build carries a fix for the same deadlock.

## Decision

**The phone runs our own build of logos-delivery v0.41.0, the release
`liblogosdelivery-android/0.41.0-android.1`, through the same ld040 binding as
the desktops. No `-tags legacy`.**

- **Source.** Tag `v0.41.0` (2a76fd0f) and one patch,
  `0001-android-online-without-dns-probe.patch`: on Android only, "no
  connected peers" counts as online, so the peer manager keeps dialing and a
  real outage shows as failed dials. Other platforms are unchanged. librln is
  zerokit v2.0.2. NDK 27.1, API 30. The release directory holds the tarball,
  `build-android.sh` (rebuilds it from scratch, no docker or nix), the patch,
  and `SHA256SUMS`.
- **Why our own build.** The DNS patch; an x86_64 library (the build
  overrides Leopard's flags for x86_64 without changing the source), so the
  emulator runs a node; both `.so` files linked for 16 KB pages, which
  Android 15+ devices with 16 KB pages require; and no `libc++_shared.so`
  (NEEDED is libm, liblog, librln, libdl, libc).
- **Pinned.** `scripts/fetch-android-lib.sh` fetches the tarball, checks its
  sha256 against `deps/CHECKSUMS` before unpacking, then each `.so` and
  `libtinycbor.a` again after laying them out under `android/libs/<abi>/`.
  The old android lines went in the same commit.
- **Two binds, merged.** `scripts/build-aar.sh` runs `gomobile bind` once per
  architecture, because gomobile gives every target the same `CGO_LDFLAGS`
  and lld, with both ABI directories on `-L`, fails on the first
  wrong-architecture library instead of skipping it. The arm64 `.aar` is the
  base; the amd64 one adds `jni/x86_64/libgojni.so`, and the build stops if
  the two `classes.jar` differ. Only `.so` files go into `jni/<abi>/`;
  `libtinycbor.a` is linked into libgojni. libgojni is linked for 16 KB pages
  too (it came out 4 KB aligned before).
- **The APK carries `arm64-v8a` and `x86_64`.**

### One library with Loam

ADR-071 settled on one Android library shared with Loam. This is the one
offered: jimmy-crib/vpavlin will move Loam to it once it connects on a real
phone. Until then Loam embeds its v0.38.1, which binds fixed ports (TCP 60000,
UDP 9000); the phone still chooses free ports of its own
(`mobile/support.go`, `withFreePorts`), so the two apps can run side by side.

## How it was tested

On the Android emulator on the owner's laptop (2026-12-02, AVD
`Medium_Phone_API_36.1`, x86_64, Android 16): the debug APK from
`make apk` installed, the app created a new mesh of its own (not one of the
owner's), connected, and logged `rendezvous plane up preset=logos.test`. The
node held TCP connections to five of logos.test's six entry nodes on port
30303, with no rendezvous problem shown and no watchdog restart. The app
process loaded `liblogosdelivery.so` from the APK's `lib/x86_64/`, the
pinned v0.41.0 build.

Not tested: a real phone (arm64), joining one of the owner's meshes from the
emulator, and the patch's case (a failed DNS probe with no peers).

## Open items

- **minSdk is 30, the library's API** (owner, 2026-12-02: "I'm using the
  latest version of the Android and nobody else is using it, so if anybody
  else needs anything else, they can rebuild or ask for it"). The library
  needs `aligned_alloc` (a strong reference, API 28), so on Android 8 it
  could not load; it calls `memfd_create` (API 30) and `getrandom` (API 28).
  A build for older phones is the same script with a lower `API`.
- **The legacy binding has no users now.** `binding_legacy.go` and
  `-tags legacy` remain until the phone build has run on a real phone; they
  go in a change of their own.

## Consequences

- Every node, phones included, builds the same binding. ADR-071's note that
  the July binding stays "for the phone" no longer holds.
- The emulator runs a Delivery node, so the node can be tried without a
  phone. A real phone is still the test that counts for arm64.
- Updating the phone's library is: a new release directory, `VER` in
  `fetch-android-lib.sh`, and its hashes in `deps/CHECKSUMS`, in one commit.
- The library's compiled-in logos.test entry nodes are still the ones rotated
  out on 2026-11-27, so ADR-085's list stays necessary on the phone too.

## Amended 2026-12-07: an Edge node runs no discv5 and no rendezvous

From the day the phone moved to v0.41 (build vc94, 2026-12-03), Shrooms'
traffic on it doubled, from about 175 MB sent a day to over 400 MB, and the
owner charged the phone three times on 2026-12-06. `dumpsys batterystats` on
2026-12-07: in 2 h 25 min on battery, Shrooms kept the mobile radio active
for 49 min 33 s, 111 of its 117 mAh, with CPU at 4 mAh; about 470,000
packets in 70 MB.

The cause is a default, not our config, which did not change. v0.38.1
(`waku/api/api_conf.nim`) set Edge's protocols and left discv5 and
rendezvous "for user choice", defaulting to off. v0.41.0, given our flat
config, applies Edge's flags and then fills every protocol Edge does not name
from the kernel defaults (`parseFlatConf`, `DefaultKernelModeFlags`), which
turn discv5 and rendezvous on. So the phone ran a discv5 DHT all day: a
stream of small UDP packets that never let the radio rest.

`asBefore` in the binding now sets `discv5Discovery: false` and
`rendezvous: false` for an Edge node, as it already restores the other
defaults v0.40 changed. Checked on the laptop with the same library and the
phone's config: before, a discv5 UDP port bound and rendezvous mounted;
after, neither, with relay off and peer exchange still on, which is how an
Edge node finds its service peers. Core nodes are unchanged.

The first fix (vc95) did not lower the traffic, only its cost while the
phone was on Wi-Fi: the same 2026-12-07, Shrooms alone (Agents and Loam
stopped) still moved about 9 kB/s in 73 packets a second, and phone-wide TCP
outnumbered UDP almost three to one. The Delivery node held 37-53
connections, had about 8 dials pending at any time and touched 56 distinct
peers in a minute: both versions allow 150 connections, and peer exchange
keeps the table full. An Edge node uses a handful of service peers, so
`asBefore` also caps it at 16 (`edgeMaxConnections`). Not lower: v0.41
reserves half the connections for relay even with relay off, wants 8 there,
and at 12 crashes with SIGSEGV in `setShardGetter` instead of refusing the
config. With 16, the same laptop check connected and completed a publish
and receive round trip in 151 ms.

**Amended 2026-12-24: what is published is arm64 only.** The x86_64 libraries
serve the emulator and nobody's phone, and with them the APK was 174 MB. The
public repository is on GitHub, which refuses a file over 100 MB. Release and
agents builds now carry arm64-v8a alone; debug builds keep both, and
`EMULATOR=1` adds x86_64 to a release or agents build to try it in the
emulator. That one is never published.
