# shrooms
#
# Building needs liblogosdelivery (shared library + matching header). There is
# no canonical place for it, so pick one:
#
#   make deps-release         download a prebuilt copy (works anywhere) <- use this
#   make deps-basecamp        reuse the copy Logos Basecamp installed
#   make deps                 build from source in a container (blocked upstream)
#   make LD_DIR=/path/to/lib  point at your own build
#
# `make dist` produces a portable distribution built entirely in containers.

LD_DIR ?= docker/build/lib
LD_LIB ?= $(LD_DIR)
LD_INC ?= $(LD_DIR)

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
SHLIB_EXT    := dylib
BASECAMP_LIB ?= $(HOME)/Library/Application Support/Logos/LogosBasecamp/modules/delivery_module
else
SHLIB_EXT    := so
BASECAMP_LIB ?= $(HOME)/.local/share/Logos/LogosBasecamp/modules/delivery_module
endif

# Absolute paths: cgo runs the compiler in each package's directory, so a
# relative -I or -L resolves relative to internal/waku rather than the repo root.
# tinycbor: v0.40+'s generated header includes <cbor.h>, staged beside it.
export CGO_CFLAGS  += -I$(abspath $(LD_INC)) -I$(abspath $(LD_INC))/tinycbor
export CGO_LDFLAGS += -L$(abspath $(LD_LIB)) -llogosdelivery -Wl,-rpath,$(abspath $(LD_LIB))

GO ?= go
comma := ,
# Release tags only, so this never names a dependency drop.
#
# The one tag this repo had was deps-v1 — the release holding the
# liblogosdelivery tarballs — so `git describe` produced names like
# "deps-v1-592-g20e303d": the nearest tag, 592 commits, the commit. True, and
# no use to anybody reading it on a phone. --match 'v*' means only release
# tags count, whatever else gets tagged later.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)

.PHONY: all deps deps-basecamp check-lib shrooms wakuspike s3topics m0demo \
        s1 s3 probe relay relay-image m0 m1 m2 m2-edm m3 m3-remote dist dist-arm64 image push-image agent-image agent-image-ctx push-agent-image deps-release install uninstall test-uninstall purge build-all vet-cgo vet-pcsc test test-unit e2e e2e-two-nodes e2e-keycard e2e-keycard-mesh android-deps android-core aar apk fdroid basecamp-check basecamp-core-check basecamp-agents-core-check basecamp-lgx basecamp-agents-lgx basecamp-agents-core-lgx site-adrs fmt clean shrooms-attacker

all: shrooms

## --- dependencies ---

## Build liblogosdelivery from source in a pinned container.
## GITHUB_TOKEN, when set, authenticates the build's ~50 clones (a BuildKit
## secret: in no layer, no log); GitHub refuses a burst of anonymous ones.
deps:
	docker build -f docker/build-lib.Dockerfile --target lib \
		$(if $(GITHUB_TOKEN),--secret id=github_token$(comma)env=GITHUB_TOKEN) -o $(LD_DIR) .

## Reuse the library Logos Basecamp installed.
## Linux: copies every shipped .so (liblogosdelivery dlopens libpq at runtime).
## macOS: copies Basecamp's .dylibs, fetches the pinned headers, and compiles a
## native libtinycbor.a (scripts/deps-macos.sh).
deps-basecamp:
ifeq ($(UNAME_S),Darwin)
	@LD_DIR="$(LD_DIR)" BASECAMP_LIB="$(BASECAMP_LIB)" ./scripts/deps-macos.sh
else
	@test -f "$(BASECAMP_LIB)/liblogosdelivery.so" \
		|| { echo "no liblogosdelivery.so in $(BASECAMP_LIB) — set BASECAMP_LIB"; exit 1; }
	@mkdir -p $(LD_DIR)
	@cp $(BASECAMP_LIB)/*.so $(BASECAMP_LIB)/*.so.* $(LD_DIR)/ 2>/dev/null || true
	@if [ -n "$(HDR)" ]; then cp "$(HDR)" $(LD_DIR)/; fi
	@test -f "$(LD_DIR)/liblogosdelivery.h" \
		|| echo "note: no liblogosdelivery.h staged — set HDR=/path/to/liblogosdelivery.h"
	@echo "staged $$(ls $(LD_DIR) | wc -l) files in $(LD_DIR)"
endif

check-lib:
	@test -f "$(LD_INC)/liblogosdelivery.h" \
		|| { echo "missing $(LD_INC)/liblogosdelivery.h — run 'make $(if $(filter Darwin,$(UNAME_S)),deps-basecamp,deps-release)'"; exit 1; }
	@test -f "$(LD_LIB)/liblogosdelivery.$(SHLIB_EXT)" \
		|| { echo "missing $(LD_LIB)/liblogosdelivery.$(SHLIB_EXT) — run 'make $(if $(filter Darwin,$(UNAME_S)),deps-basecamp,deps-release)'"; exit 1; }

## --- binaries ---

## Smartcard reader support needs no tag any more and no build dependency.
##
## It was `TAGS=pcsc`, which linked libpcsclite through cgo. That put the
## library in DT_NEEDED, so a machine without it could not start the binary at
## all — including the daemon, which never touches a card — and the only way to
## get a card-capable build was a Go toolchain and the development headers.
##
## internal/keycard/pcsc_load.go opens the library at first use instead. One
## binary everywhere, cards wherever pcsc-lite is installed, and a clear message
## naming the package to install where it is not.
##
## TAGS is kept for anything else worth building conditionally.
TAGS ?=
GOTAGS = $(if $(TAGS),-tags $(TAGS),)

shrooms: check-lib
	$(GO) build -trimpath $(GOTAGS) -ldflags "-X main.version=$(VERSION)" -o bin/shrooms ./cmd/shrooms

## A daemon with the audit F-03 e2e hooks (SHROOMS_ANNOUNCE_WG,
## SHROOMS_E2E_ALLOW_DUPLICATE_WG). Never shipped; see scripts/e2e-f03-*.sh.
shrooms-attacker: check-lib
	$(GO) build -trimpath -tags e2e_attacker -o bin/shrooms-attacker ./cmd/shrooms

wakuspike: check-lib
	$(GO) build -o bin/wakuspike ./cmd/wakuspike

s3topics: check-lib
	$(GO) build -o bin/s3topics ./cmd/s3topics

m0demo:
	$(GO) build -o bin/m0demo ./cmd/m0demo

## Portable distribution, built entirely in containers.
dist:
	./scripts/build-portable.sh

## The same for arm64 (a Debian/Ubuntu arm64 machine: a Pi, an arm tablet), into
## dist-arm64/: cross-compiled, its library from the deps release.
dist-arm64:
	ARCH=arm64 ./scripts/build-portable.sh

## --- container image ---
##
## The image is how this gets deployed: liblogosdelivery needs glibc 2.38 and
## exists only where Logos Basecamp is installed, so a machine without it can
## neither build nor run a bare binary. Publish once from a machine that has the
## library; every other machine pulls.

IMAGE ?= ghcr.io/vpavlin/shrooms
TAG   ?= latest

image: shrooms check-lib
	@rm -rf docker/build/ctx && mkdir -p docker/build/ctx/lib
	@cp bin/shrooms docker/build/ctx/
	@cp docker/gateway.sh docker/entrypoint-nat.sh docker/build/ctx/
	@cp $(LD_LIB)/*.so $(LD_LIB)/*.so.* docker/build/ctx/lib/ 2>/dev/null || true
	docker build -t $(IMAGE):$(TAG) -f docker/Dockerfile docker/build/ctx
	@echo "built $(IMAGE):$(TAG)"

push-image: image
	docker push $(IMAGE):$(TAG)
	@echo "pushed $(IMAGE):$(TAG) — other machines need only 'docker pull'"

## shrooms-agent's own image, amd64 and arm64: what scripts/install-agent.sh
## copies the agent out of. Separate from the shrooms image so publishing it
## rolls nothing onto nodes that auto-update shrooms (docker/agent.Dockerfile).
AGENT_IMAGE ?= ghcr.io/vpavlin/shrooms-agent
agent-image-ctx:
	@rm -rf docker/build/agent && mkdir -p docker/build/agent
	for arch in amd64 arm64; do \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch $(GO) build -trimpath -o docker/build/agent/shrooms-agent-$$arch ./cmd/shrooms-agent || exit 1; \
	done

## This machine's architecture only, loaded here: for trying install-agent.sh.
agent-image: agent-image-ctx
	docker build -t $(AGENT_IMAGE):$(TAG) -f docker/agent.Dockerfile docker/build/agent

push-agent-image: agent-image-ctx
	docker buildx inspect shrooms-multi >/dev/null 2>&1 || docker buildx create --name shrooms-multi --driver docker-container >/dev/null
	docker buildx build --builder shrooms-multi --platform linux/amd64,linux/arm64 \
		-t $(AGENT_IMAGE):$(TAG) -f docker/agent.Dockerfile --push docker/build/agent
	@echo "pushed $(AGENT_IMAGE):$(TAG) (amd64, arm64)"

## Fetch a prebuilt liblogosdelivery from this repo's releases, so a machine
## without Logos Basecamp can still build.
deps-release:
	./scripts/fetch-lib.sh

## --- install ---

PREFIX  ?= /usr/local
LIBDIR  ?= $(PREFIX)/lib/shrooms

## Install the binary, its libraries and the service definition (systemd on
## Linux, launchd on macOS).
##
## The binary is relinked with an rpath pointing at the installed library
## directory, so it does not depend on this checkout still existing.
install: check-lib
	install -d $(DESTDIR)$(LIBDIR) $(DESTDIR)$(PREFIX)/bin
ifeq ($(UNAME_S),Darwin)
	install -m 0755 $(LD_LIB)/*.dylib $(DESTDIR)$(LIBDIR)/
	CGO_LDFLAGS="-L$(abspath $(LD_LIB)) -llogosdelivery -Wl,-rpath,$(LIBDIR)" \
		$(GO) build -trimpath $(GOTAGS) -ldflags "-X main.version=$(VERSION)" \
		-o $(DESTDIR)$(PREFIX)/bin/shrooms ./cmd/shrooms
	$(GO) build -trimpath -o $(DESTDIR)$(PREFIX)/bin/shrooms-agent ./cmd/shrooms-agent
	install -d $(DESTDIR)/Library/LaunchDaemons
	sed -e 's#/usr/local/#$(PREFIX)/#g' packaging/xyz.vpavlin.shrooms.plist \
		> $(DESTDIR)/Library/LaunchDaemons/xyz.vpavlin.shrooms.plist
	chmod 0644 $(DESTDIR)/Library/LaunchDaemons/xyz.vpavlin.shrooms.plist
	@echo
	@echo "installed:"
	@echo "  $(PREFIX)/bin/shrooms"
	@echo "  $(PREFIX)/bin/shrooms-agent"
	@echo "  $(LIBDIR)/"
	@echo "  /Library/LaunchDaemons/xyz.vpavlin.shrooms.plist"
	@echo
	@echo "next:"
	@echo "  sudo shrooms init --mesh home --name $$(scutil --get LocalHostName 2>/dev/null || hostname -s)   # or: sudo shrooms join <TOKEN>"
	@echo "  sudo launchctl bootstrap system /Library/LaunchDaemons/xyz.vpavlin.shrooms.plist"
	@echo
	@echo "agents on the mesh (optional, as yourself — not root):"
	@echo "  sed -e 's#/usr/local/#$(PREFIX)/#g' -e \"s#SHROOMS_HOME#\$$HOME#g\" packaging/xyz.vpavlin.shrooms-agent.plist > ~/Library/LaunchAgents/xyz.vpavlin.shrooms-agent.plist"
	@echo "  launchctl bootstrap gui/$${SUDO_UID:-$$(id -u)} ~/Library/LaunchAgents/xyz.vpavlin.shrooms-agent.plist"
else
	install -m 0644 $(LD_LIB)/*.so $(DESTDIR)$(LIBDIR)/
	@cp $(LD_LIB)/*.so.* $(DESTDIR)$(LIBDIR)/ 2>/dev/null || true
	CGO_LDFLAGS="-L$(abspath $(LD_LIB)) -llogosdelivery -Wl,-rpath,$(LIBDIR)" 		$(GO) build -trimpath $(GOTAGS) -ldflags "-X main.version=$(VERSION)" 		-o $(DESTDIR)$(PREFIX)/bin/shrooms ./cmd/shrooms
	install -d $(DESTDIR)/etc/systemd/system
	install -m 0644 packaging/shrooms.service $(DESTDIR)/etc/systemd/system/
	@# shrooms-agent (docs/agents.md): pure Go, no library, and a user unit —
	@# it runs as the user whose Claude Code sessions it serves, never as root.
	$(GO) build -trimpath -o $(DESTDIR)$(PREFIX)/bin/shrooms-agent ./cmd/shrooms-agent
	install -d $(DESTDIR)/etc/systemd/user
	install -m 0644 packaging/shrooms-agent.service $(DESTDIR)/etc/systemd/user/
	install -d $(DESTDIR)$(PREFIX)/share/bash-completion/completions
	install -m 0644 packaging/shrooms.bash $(DESTDIR)$(PREFIX)/share/bash-completion/completions/shrooms
	@echo
	@echo "installed:"
	@echo "  $(PREFIX)/bin/shrooms"
	@echo "  $(LIBDIR)/"
	@echo "  /etc/systemd/system/shrooms.service"
	@echo "  $(PREFIX)/bin/shrooms-agent, /etc/systemd/user/shrooms-agent.service"
	@echo "  $(PREFIX)/share/bash-completion/completions/shrooms"
	@echo
	@echo "next:"
	@echo "  sudo shrooms init --mesh <name> --relay --name $$(hostname)   # or: shrooms join <INVITE-TOKEN>"
	@echo "  sudo systemctl daemon-reload"
	@echo "  sudo systemctl enable --now shrooms"
	@echo
	@echo "agents on the mesh (optional, as yourself — not root):"
	@echo "  systemctl --user enable --now shrooms-agent"
	@echo
	@echo "completion applies to new shells; for this one:"
	@echo "  source $(PREFIX)/share/bash-completion/completions/shrooms"
	@echo
	@echo "to undo this:"
	@echo "  sudo make uninstall    # the software; config and identity stay"
	@echo "  sudo make purge        # those too, as if never installed"
endif

## Remove the software. Config and identity stay, so this machine rejoins as
## the same device; `make purge` takes those too.
##
## Both delegate to one script, which also undoes the other two installers
## (install.sh, packaging/install-dist.sh) and the things a running daemon
## leaves behind — you should not have to remember which way this machine was
## installed in order to remove it.
uninstall:
	PREFIX=$(PREFIX) LIBDIR=$(LIBDIR) DESTDIR=$(DESTDIR) ./scripts/uninstall.sh

## Exercise the uninstaller against a staged tree. No root, nothing of this
## machine touched: DESTDIR stages every path and HOSTS_FILE points at a copy.
## Run by CI, because the one bug found in that script by review was the kind
## only a real run finds.
test-uninstall:
	./scripts/test-uninstall.sh

## As if never installed: also removes /etc/shrooms, /var/lib/shrooms, the
## pre-rename paths and the container image. This is the one to use before
## testing the install flow — the device identity goes, so the machine comes
## back as a new device rather than a returning one.
##
## It lists what it found and asks first. `make purge YES=1` does not, which is
## what an unattended run needs: without a terminal to read an answer from, the
## question is a failure rather than a prompt.
##
## Neither takes the mesh authority — /etc/shrooms/admin or ~/.config/shrooms.
## A lost admin key cannot be replaced and the mesh could then never admit
## another device, so removing it is `./scripts/uninstall.sh --purge
## --admin-keys-too` and nothing shorter.
purge:
	PREFIX=$(PREFIX) LIBDIR=$(LIBDIR) DESTDIR=$(DESTDIR) \
		./scripts/uninstall.sh --purge $(if $(YES),--yes,)

## --- spikes and milestones ---

## S1: cgo -> liblogosdelivery round trip over logos.dev
s1: wakuspike
	./bin/wakuspike -v

## Print what the library accepts, then exit
probe: wakuspike
	./bin/wakuspike -probe -v

## S3: rotating rendezvous topics must stay on one shard
s3: s3topics
	./scripts/check-s3.sh

## M0: two WireGuard peers sharing a socket with the control protocol.
## Needs no root — uses a netstack TUN.
m0: m0demo
	./bin/m0demo

## M1: two containerised nodes discover each other over logos.dev and tunnel.
## Needs docker and /dev/net/tun.
m1:
	./scripts/m1-containers.sh

## M2: two nodes behind separate NATs punch through to each other.
m2:
	./scripts/m2-containers.sh

## M3: two NATed nodes carry traffic through a relay. Does not depend on
## punching, so it is unaffected by the MASQUERADE mapping problem.
m3:
	RELAY=1 ./scripts/m2-containers.sh

## M3 over the real internet: run a NATed node on a remote relay host and
## measure the tunnel from here. Containers prove the mechanism; only a real
## path proves the system. Needs a deployed relay: make m3-remote HOST=user@vps
## Depends on shrooms: the script ships this binary to the remote host and
## also queries the local daemon with it. Running a stale bin/ against fresh
## sources has produced two confusing failures already.
m3-remote: shrooms
	@[ -n "$(HOST)" ] || { echo "usage: make m3-remote HOST=user@vps"; exit 1; }
	./scripts/m3-remote.sh $(HOST) $(M3_ARGS)

## M2 under endpoint-dependent NAT, where punching is expected to fail and
## the relay (M3) is required.
m2-edm:
	NAT_MODE=edm ./scripts/m2-containers.sh

## --- checks ---

## Unit tests that do not need liblogosdelivery. This is what CI runs on every
## push; the cgo-bound packages are covered by the build and the m1 harness.
## CGO_LDFLAGS is cleared: these packages do not link liblogosdelivery, and
## inheriting -llogosdelivery would fail the link when the library is absent —
## which is exactly the situation in CI before the build job runs.
test-unit:
	CGO_CFLAGS= CGO_LDFLAGS= $(GO) test -race $$(./scripts/test-packages.sh pure)

## --- android ---

NDK      ?= $(HOME)/Android/Sdk/ndk/android-ndk-r27c
ANDROID_API ?= 24
ANDROID_TC  = $(NDK)/toolchains/llvm/prebuilt/linux-x86_64/bin
ANDROID_LIB = $(abspath android/libs)
# GOARCH, the NDK's target triple, and the library's ABI directory, per arch.
# x86_64 is for the emulator (ADR-088).
ANDROID_ARCHES = arm64:aarch64-linux-android:arm64-v8a amd64:x86_64-linux-android:x86_64

## Fetch our Android liblogosdelivery (v0.41.0, ADR-088), arm64 and x86_64.
android-deps:
	./scripts/fetch-android-lib.sh

## Cross-compile the core for android/arm64 and android/amd64. This is the
## check that matters: if the cgo core does not link here, no amount of Kotlin
## helps. The default (ld040) binding, as on the desktop: no -tags legacy.
## The library's generated header includes <tinycbor/cbor.h>, so the top of
## android/libs is on the include path; tinycbor/ itself too, as the desktop has.
## The binding is a separate module (see mobile/go.mod), so it is built from
## inside it rather than by a ./... pattern from here.
android-core: android-deps
	@set -e; for a in $(ANDROID_ARCHES); do \
	    goarch=$${a%%:*}; rest=$${a#*:}; triple=$${rest%%:*}; abi=$${rest#*:}; \
	    cc="$(ANDROID_TC)/$${triple}$(ANDROID_API)-clang"; \
	    test -x "$$cc" || { echo "no NDK clang at $$cc; set NDK="; exit 1; }; \
	    echo "==> android/$$goarch"; \
	    export GOOS=android GOARCH=$$goarch CGO_ENABLED=1 CC="$$cc" \
	        CGO_CFLAGS="-I$(ANDROID_LIB) -I$(ANDROID_LIB)/tinycbor" \
	        CGO_LDFLAGS="-L$(ANDROID_LIB)/$$abi -llogosdelivery"; \
	    $(GO) build ./internal/...; \
	    ( cd mobile && $(GO) build ./... ); \
	 done
	@echo "core and mobile binding build for android/arm64 and android/amd64"

## Load the Basecamp view offscreen and assert it reads a status snapshot.
## There is no display here, but the QML runtime does not need one — and "the
## QML looks right" is not a test.
basecamp-check:
	./basecamp/test/check.sh

## The core module's daemon calls, against a stand-in daemon. Needs the Logos
## C++ SDK headers (LOGOS_SDK_INCLUDE, or found in the nix store).
basecamp-core-check:
	./basecamp/test/core_check.sh

## Shrooms Agents' core on its own (ADR-084): the document chat's pieces, the
## ai-session/1 contract against a stand-in agent, preferences, the recorder.
## Needs the Logos C++ SDK headers and nlohmann/json, found in the nix store.
basecamp-agents-core-check:
	./basecamp-agents/test/core_check.sh

## Build the Basecamp module as a portable LGX, the installable package format.
##
## `lgx-portable`, not `lgx`: the plain one can reference paths in the nix store
## of the machine that built it, which is fine for a dev loop and useless as a
## download. Needs nix with flakes; CI builds this on every push.
basecamp-lgx:
	nix build ./basecamp#lgx-portable --print-build-logs
	@find -L result -name '*.lgx' -exec ls -lL {} \;

## Build Shrooms Agents (docs/agents.md): a view of its own beside the shrooms
## one, with a core of its own (ADR-084), which does the networking the sandbox
## forbids here.
basecamp-agents-lgx:
	nix build ./basecamp-agents#lgx-portable --print-build-logs --out-link result-agents
	@find -L result-agents -name '*.lgx' -exec ls -lL {} \;

## Shrooms Agents' core: the agents' network side, and the provider of
## Basecamp's ai.session (ADR-084). Published with the Agents view.
basecamp-agents-core-lgx:
	nix build ./basecamp-agents/core#lgx-portable --print-build-logs --out-link result-agents-core
	@find -L result-agents-core -name '*.lgx' -exec ls -lL {} \;

## Build the core module — the part that talks to the daemon.
##
## Its own flake, because it is a different kind of package: a native plugin
## rather than a QML view. The view declares a dependency on it and is useless
## without it, which is the reason they are always published together below.
basecamp-core-lgx:
	nix build ./basecamp/core#lgx-portable --print-build-logs --out-link result-core
	@find -L result-core -name '*.lgx' -exec ls -lL {} \;

## Publish both Basecamp packages, everywhere, every time.
##
## Both packages: the view and the core it depends on. Publishing the view
## alone leaves Basecamp running a new interface against an old plugin, which
## fails as buttons that do nothing rather than as an error anybody can read.
##
## Both places: the GitHub release anybody can fetch, and the self-hosted
## repository Basecamp on this network installs from. The second half goes
## through that host's own publisher (the logos-publish-artifacts skill), which
## regenerates the index by rescanning the directory — writing an index from
## here meant a second implementation of somebody else's format, aimed at a
## repository nothing read.
##
## Named the way the other modules on apps.vpavlin.xyz are — <name>-v<version>
## for the tag, <name>-<version>.lgx for the asset — so adding these to that
## repository's index later is a URL and nothing else.
basecamp-publish: basecamp-lgx basecamp-core-lgx
	@set -e; \
	for lgx in $$(readlink -f result/*.lgx) $$(readlink -f result-core/*.lgx); do \
	  name=$$(tar xzOf "$$lgx" manifest.json | python3 -c 'import json,sys; print(json.load(sys.stdin)["name"])'); \
	  ver=$$(tar xzOf "$$lgx" manifest.json | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])'); \
	  tag=$$name-v$$ver; \
	  tmp=$$(mktemp -d); \
	  cp "$$lgx" "$$tmp/$$name-$$ver.lgx"; \
	  cp "$$lgx" "$$tmp/$$name.lgx"; \
	  echo "==> publishing $$tag"; \
	  gh release view "$$tag" >/dev/null 2>&1 \
	    && gh release upload "$$tag" "$$tmp"/*.lgx --clobber \
	    || gh release create "$$tag" "$$tmp"/*.lgx \
	         --title "$$name $$ver" \
	         --notes "A Basecamp package for shrooms. Install through Basecamp; the view and the core module are versioned separately and the view needs the core." ; \
	  rm -rf "$$tmp"; \
	  echo "    https://github.com/vpavlin/shrooms/releases/download/$$tag/$$name-$$ver.lgx"; \
	done
	@# Both packages in one call, and through the repository host's own
	@# publisher rather than an index written here. See scripts/publish-lan.sh.
	@./scripts/publish-lan.sh $$(readlink -f result/*.lgx) $$(readlink -f result-core/*.lgx)

## Build the .aar for the Android app. Container-based: gomobile needs a JDK,
## which the core does not, and the container pins the Go it builds with.
aar: android-deps
	./scripts/build-aar.sh

## Build the Android app to an installable APK.
apk: aar
	./scripts/build-apk.sh

## Sign the release APK with the F-Droid repo key and publish it to the LAN
## repo. The key stays on that host; this builds unsigned and signs there.
fdroid:
	./scripts/publish-fdroid.sh

## Build the standalone blind relay, and the probe that checks one
## (docs/blind-relays.md).
##
## No cgo and no liblogosdelivery: internal/relay depends on nothing native,
## which is what lets the same binary ship on scratch and run here without the
## library the rest of this project needs. So this deliberately does not use
## check-lib, and works on a machine that has never fetched it.
relay:
	CGO_ENABLED=0 $(GO) build -trimpath -o shrooms-relay ./cmd/shrooms-relay
	@echo "built ./shrooms-relay — serve with it, or check a relay with:"
	@echo "  ./shrooms-relay -probe <host>:<port>"

## Build the relay container. amd64 explicitly, because that is what hosted
## providers run and a scratch image built for the wrong architecture fails at
## run rather than at pull.
## Build the relay image locally, for this machine's architecture.
##
## CI publishes it for amd64 AND arm64 on every push (see .github/workflows/
## ci.yml, relay-image) — this target is for trying a change before pushing.
## The Dockerfile cross-compiles, so `--platform linux/arm64` here works from an
## amd64 machine in seconds, which is worth knowing because nothing else in this
## project does.
relay-image:
	docker build --platform linux/amd64 -f docker/relay.Dockerfile \
		-t ghcr.io/vpavlin/shrooms-relay:latest \
		-t ghcr.io/vpavlin/shrooms-relay:$$(git rev-parse --short HEAD) .

## Build every package. test-unit skips the cgo-bound ones, so without this an
## API change can break a command without any check noticing — which is exactly
## what happened to cmd/m0demo when the control-plane signature changed.
build-all: check-lib
	$(GO) build $(GOTAGS) ./...
	@# The mobile module is nested, so ./... does not reach it — which is how a
	@# change to a struct it reads got as far as an F-Droid publish before
	@# anything complained.
	cd mobile && $(GO) build $(GOTAGS) ./...

## Vet the packages that link liblogosdelivery. The no-cgo vet in CI cannot
## reach these, so without it internal/mesh is never vetted at all.
##
## internal/waku is excluded: it passes a cgo.Handle as the void* userData the
## library's callback signature demands, which vet flags as unsafe.Pointer
## misuse. That is the common idiom for FFI userdata and is safe here (a Handle
## is a map key, not an address), but silencing it properly means reshaping the
## bridge to pass uintptr_t. Left alone rather than blanket-disabling vet.
## Vet the reader code. No longer a separate build — it is in every build now —
## but kept as a target because CI names it, and because the cgo flags for
## liblogosdelivery are exported by this file: running the command directly
## fails on a missing header, which is how this was first shipped red.
vet-pcsc: check-lib
	$(GO) vet ./cmd/shrooms/... ./internal/keycard/...

vet-cgo: check-lib
	$(GO) vet ./internal/mesh/... ./cmd/...

## -race, because the failure this caught was invisible without it: a counter
## incremented on the dispatch path while a read lock was held, which CI found
## and a plain `make test` had been passing over for a day. The whole suite
## takes about twenty seconds with it, which is not a reason to run a weaker
## check than the one that gates a push.
test: check-lib
	@# Formatting first, and part of `make test` rather than only in CI.
	@# It was a separate CI step alone, so a local loop could be green for a
	@# whole day while every push was red — which teaches you to ignore CI.
	@unformatted=$$(gofmt -l ./cmd ./internal ./mobile); \
	if [ -n "$$unformatted" ]; then \
	  echo "not gofmt'd:"; echo "$$unformatted"; \
	  echo "run: make fmt"; exit 1; \
	fi
	@# Two invocations, split by whether a package reaches liblogosdelivery
	@# (scripts/test-packages.sh). CGO_LDFLAGS is exported for the whole
	@# Makefile, and -race links runtime/cgo into every test binary, so a
	@# package with no cgo of its own still came out needing the library —
	@# linked internally, without the rpath, so the loader could not find it.
	@# Twenty-one packages failed with "cannot open shared object file" on a
	@# machine where the library was right there, and `make test` only
	@# worked with LD_LIBRARY_PATH set by hand. The packages that use the
	@# library are linked externally and keep the rpath; the rest are built
	@# with the flags cleared, as CI's test-unit always has.
	$(GO) test -race $$(./scripts/test-packages.sh linked)
	CGO_CFLAGS= CGO_LDFLAGS= $(GO) test -race $$(./scripts/test-packages.sh pure)
	@# The mobile module is nested, so ./... above does not reach it. build-all
	@# has known that since a struct change reached an F-Droid publish before
	@# anything complained — but `make test` did not depend on it, so the same
	@# thing happened again: the binding was broken and every check was green.
	@#
	@# `test` and not only `build`: mobile/ has had tests since the Keycard
	@# work started and nothing has ever run them. They passed, which is the
	@# part worth noticing — a suite nobody runs is not passing, it is
	@# unobserved, and the two look identical in a green terminal.
	cd mobile && $(GO) test ./...

## End-to-end tests for managing a mesh: minting, admitting, renaming,
## recovering a node that lost its state. Offline, so unlike m1/m2/m3 it runs
## on every push. See scripts/e2e-management.sh for what each scenario is for.
e2e: shrooms
	./scripts/e2e-management.sh

## The life of a mesh whose authority is a Keycard, against a real card: mint,
## issue, install, revoke, teardown. Needs a reader, a card and a PIN, so it
## cannot run in CI:
##     make shrooms && SHROOMS_CARD_PIN=nnnnnn make e2e-keycard
e2e-keycard:
	./scripts/e2e-keycard.sh

## The same, with two nodes and a daemon: mint, invite, join, renew, revoke.
## In containers, so no sudo — only a reader with a card on it:
##     make shrooms && SHROOMS_CARD_PIN=nnnnnn make e2e-keycard-mesh
## KEEP=1 leaves the containers up to look at.
e2e-keycard-mesh:
	./scripts/e2e-keycard-mesh.sh

## Two nodes on one machine with a local fleet: mint, admit, discover, tunnel.
## Needs root for the WireGuard device, unlike `make e2e`.
e2e-two-nodes: shrooms
	./scripts/e2e-two-nodes.sh

## --- site ---

## Render docs/adr/*.md into site/adr/*.html, so the decision record reads in
## the site's own type instead of sending people to GitHub.
##
## Generated rather than committed, and .gitignored: the markdown is the source
## — it is what the repository shows, what a pull request edits, and what the
## in-tree cross-links point at — so a checked-in copy would be a second copy
## of twenty-six files to regenerate and forget. The Pages workflow runs this
## before every deploy, which makes the published pages a function of the
## markdown rather than of whoever last remembered. Stdlib Python only, so this
## needs nothing installed.
site-adrs:
	python3 scripts/render-adrs.py

fmt:
	@# ./mobile too, though `make test` has always CHECKED it: the check listed
	@# a directory the fix did not touch, so a mobile file could only ever be
	@# fixed by running gofmt by hand — which is the sort of thing somebody
	@# discovers while trying to commit something else.
	gofmt -w ./cmd ./internal ./mobile

clean:
	rm -rf bin dist docker/build docker/run
