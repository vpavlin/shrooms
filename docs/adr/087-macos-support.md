# 087. macOS support

**Status:** accepted 2026-12-02; built.

## Context

Shrooms supported Linux and Android only. Running the daemon on macOS was
blocked by six Linux-only assumptions:

1. `internal/wg/tun_linux.go` used `//go:build linux` and shelled out to `ip`
   (iproute2) with a Linux-style interface name (`shrooms0`).
2. `internal/dns/register.go` registered `.mesh.internal` and `.mesh` exclusively
   via `systemd-resolved` (`resolvectl`).
3. `cmd/shrooms/peercred.go` used Linux's `SO_PEERCRED` (`syscall.Ucred`), and
   `cmd/shrooms/invite.go` called Linux-only `syscall.Dup3`.
4. The default control socket lived under `/run/shrooms/shrooms.sock`, whereas
   macOS has a read-only root volume with no `/run`.
5. `Makefile` and `deps-basecamp` expected Linux `.so` shared libraries and
   `systemd` units.
6. Prebuilt `deps-v4` release tarballs ship Linux `.so` binaries only, while
   Logos Basecamp on macOS ships `liblogosdelivery.dylib` (v0.41.0) and
   `librln.dylib` without headers or `libtinycbor.a`, and with a Mach-O install
   name (`@loader_path/./liblogosdelivery.dylib`) that ignores `-Wl,-rpath`.

## Decision

- **TUN and routing (`internal/wg/tun_darwin.go`):** map configured names that
  do not start with `utun` (such as `shrooms0`) to `"utun"` so the kernel
  assigns `utunN`, then configure the IPv6 overlay address, `/48` route,
  synthetic IPv4 point-to-point address and route (at `mtu - 20`), and LAN alias
  host routes via `ifconfig` and `route`. `localUnderlay`, `shrooms status`, and
  DNS registration use the kernel-assigned `tunName` so `utunN` is excluded from
  underlay change detection and reported accurately.
- **Traffic to our own addresses (`internal/wg/loopback.go`):** XNU delivers a
  packet for a local address through the output routine of the interface that
  owns it, and a utun's output is the daemon. Unlike on Linux, the Mac's own
  overlay and synthetic IPv4 addresses therefore reached WireGuard, which
  dropped them: the resolver `/etc/resolver` names, `ssh` to the Mac's own mesh
  name, and any local client of a service on its mesh address all timed out.
  `CreateTUN` wraps the utun in `wg.Loopback`, which writes such packets
  straight back in as inbound, recomputing their TCP or UDP checksum and the
  IPv4 header checksum: XNU leaves the transport checksum unfinished on a
  packet it means to loop internally, and may leave `ip_sum` unfinished too,
  and the reflected copy is otherwise dropped as "bad checksum". Routes cannot fix it. The IPv6 route to our own
  address already pointed at `lo0`. A hand-made `route change` of the IPv4 /32
  to `127.0.0.1` rewrote the default route instead and took the machine
  offline (2026-12-02).
- **DNS registration (`internal/dns/register_darwin.go`):** write
  `/etc/resolver/<suffix>` files (as noted in ADR-013) prefixed with
  `# managed by shrooms (<iface>)` so `Unregister` removes only files managed by
  this interface. A file that does not carry that marker is left in place:
  replacing it would make the next unregister delete somebody else's resolver.
- **Control socket and peer credentials (`internal/sock`, `cmd/shrooms/peercred_darwin.go`):**
  the daemon socket path is one constant, `/var/run/shrooms/shrooms.sock` on
  macOS and `/run/shrooms/shrooms.sock` elsewhere. The CLI and the agent both
  use it. Basecamp's module tries `/var/run` only when `/run` does not exist.
  Peer UIDs are read via `LOCAL_PEERCRED` (`unix.GetsockoptXucred`). `invite.go`
  uses `unix.Dup2` across Unix platforms.
- **Dependencies (`scripts/deps-macos.sh`, `Makefile`):** `make deps-basecamp`
  on Darwin copies `liblogosdelivery.dylib`, its linked deps (`librln.dylib`,
  `libiconv.2.dylib`, `libcharset.1.dylib`), and the `libpq.dylib` closure
  (`liblogosdelivery` dlopens `libpq.dylib` at runtime) from Logos Basecamp's
  `delivery_module` — excluding unrelated Basecamp plugins and `libcurl`, which
  would otherwise shadow system libraries. It rewrites `liblogosdelivery.dylib`'s
  install name to `@rpath/liblogosdelivery.dylib` and ad-hoc re-signs it for
  Apple Silicon, extracts the architecture-independent C headers from the
  checksum-pinned `deps-v4` tarball, and compiles a native `libtinycbor.a` from
  checksum-pinned TinyCBOR v0.6.0.
- **Service management (`packaging/xyz.vpavlin.shrooms.plist`,
  `packaging/xyz.vpavlin.shrooms-agent.plist`):** `make install` on macOS
  installs binaries, dylibs, and a `launchd` LaunchDaemon plist setting
  `WorkingDirectory=/var/lib/shrooms` and `SHROOMS_SUPERVISED=1` (recognized by
  `restartable()`), with no `DYLD_LIBRARY_PATH` override (resolved via embedded
  `-Wl,-rpath`). The plist is installed with `PREFIX` substituted, and
  `make uninstall` boots the job out and removes the plist. The agent's
  LaunchAgent logs under `~/Library/Logs`, with the home and prefix substituted
  by the install command `make install` prints.

## Consequences

- The full Go daemon (`shrooms`), `shrooms-agent`, `shrooms-relay`, and
  `wakuspike` build, link against `liblogosdelivery.dylib`, and pass `make test`
  on macOS (Apple Silicon).
- Features that depend on Linux kernel interfaces remain Linux-only and degrade
  without breaking the daemon: Keycard PC/SC (`internal/keycard/pcsc_stub.go`),
  `/proc`-based memory/listener/terminal inspection, and rootless Podman `nft`
  cages.
