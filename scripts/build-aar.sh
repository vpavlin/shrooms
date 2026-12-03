#!/usr/bin/env bash
# Build android/logosvpn.aar from the Go core.
#
# Runs in a container: gomobile needs a JDK and Go >= 1.25, and hard-coding
# those onto every developer's machine is worse than one docker run. The host
# Android SDK/NDK is mounted read-only rather than re-downloaded.
#
#   make aar
set -euo pipefail
cd "$(dirname "$0")/.."

SDK=${ANDROID_SDK:-$HOME/Android/Sdk}
NDK_VER=${NDK_VER:-android-ndk-r27c}
API=${ANDROID_API:-24}
OUT=android/logosvpn.aar

[ -d "$SDK/ndk/$NDK_VER" ] || { echo "no NDK at $SDK/ndk/$NDK_VER — set ANDROID_SDK/NDK_VER"; exit 1; }
for abi in arm64-v8a x86_64; do
    [ -f "android/libs/$abi/liblogosdelivery.so" ] || { echo "run 'make android-deps' first (no $abi library)"; exit 1; }
done

# gomobile must be the same version as the x/mobile the module already pins.
#
# It was installed at @latest, which is a supply-chain hole that closed itself
# on 2026-08-21: x/mobile published a build requiring Go 1.26 while this image
# has 1.25, and the APK stopped building for reasons nothing in this repository
# had changed. Reading the version out of go.mod means the tool and the library
# cannot drift apart, and that an old checkout builds the way it did.
MOBILE_VER=$(awk '/golang.org\/x\/mobile v/ {print $2; exit}' mobile/go.mod)
[ -n "$MOBILE_VER" ] || { echo "no golang.org/x/mobile version in mobile/go.mod"; exit 1; }

echo "==> binding (container: JDK + Go 1.26.11 + gomobile $MOBILE_VER)"
# A persistent module cache, because this container is --rm and without one
# every build re-downloads x/mobile, x/tools, x/mod and x/sync and recompiles
# gomobile from source. That was minutes of every build and every publish, paid
# identically each time for bytes that had not changed — and publishing rebuilds
# the binding unconditionally, so tonight it was paid twice in a row.
#
# Named volumes rather than a host path: docker owns them, so nothing here has
# to reason about the uid mismatch the chown below exists to undo.
docker volume create shrooms-gomod >/dev/null
docker volume create shrooms-gocache >/dev/null

docker run --rm \
    -v shrooms-gomod:/go/pkg/mod -v shrooms-gocache:/root/.cache/go-build \
    -v "$PWD:/src" -v "$SDK:/sdk:ro" -w /src/mobile \
    -e ANDROID_HOME=/sdk -e ANDROID_NDK_HOME="/sdk/ndk/$NDK_VER" \
    -e HOST_UID="$(id -u)" -e HOST_GID="$(id -g)" \
    golang:1.26.11 bash -euc '
        apt-get update -qq && apt-get install -y -qq default-jdk-headless >/dev/null 2>&1
        go install golang.org/x/mobile/cmd/gomobile@'"$MOBILE_VER"' golang.org/x/mobile/cmd/gobind@'"$MOBILE_VER"'

        export PATH=$PATH:/go/bin:/root/go/bin
        # The default (ld040) binding, as on the desktop (ADR-071, ADR-088).
        # The generated header includes <tinycbor/cbor.h>, hence the top of
        # android/libs; tinycbor/ itself too, as the desktop build has.
        export CGO_CFLAGS="-I/src/android/libs -I/src/android/libs/tinycbor"
        # One bind per architecture, merged below. gomobile builds every
        # -target with the same CGO_LDFLAGS, and the library is per-ABI:
        # with both ABI directories on -L, lld takes the first liblogosdelivery
        # it finds and fails ("is incompatible with elf_x86_64") rather than
        # skipping it, as GNU ld would. Checked with the NDK r27c clang.
        for pair in arm64:arm64-v8a amd64:x86_64; do
            arch=${pair%%:*}; abi=${pair#*:}
            # 16 KB pages: the library is linked that way (ADR-088), and
            # libgojni came out 4 KB aligned without this, which Android 15+
            # devices with 16 KB pages refuse to load.
            export CGO_LDFLAGS="-L/src/android/libs/$abi -llogosdelivery -Wl,-z,max-page-size=16384"
            gomobile bind -target=android/$arch -androidapi '"$API"' -o /src/android/logosvpn-$arch.aar .
            # The container runs as root; hand the artefacts back or the host
            # cannot even append to the file it just asked for.
            chown "$HOST_UID:$HOST_GID" /src/android/logosvpn-$arch.aar /src/android/logosvpn-$arch-sources.jar 2>/dev/null || true
        done
        chown "$HOST_UID:$HOST_GID" /src/mobile/go.mod /src/mobile/go.sum 2>/dev/null || true
    '

# Merge the two binds: the arm64 one is the base, and the amd64 one adds its
# jni/x86_64/libgojni.so. The Java side gobind generates does not depend on the
# architecture, so the two classes.jar must be the same; if they are not, the
# merge would be quietly wrong, so it stops.
tmp=$(mktemp -d); trap 'rm -rf "$tmp" android/logosvpn-arm64.aar android/logosvpn-amd64.aar android/logosvpn-arm64-sources.jar android/logosvpn-amd64-sources.jar' EXIT
for arch in arm64 amd64; do
    mkdir -p "$tmp/$arch" && ( cd "$tmp/$arch" && unzip -q "$OLDPWD/android/logosvpn-$arch.aar" )
done
cmp -s "$tmp/arm64/classes.jar" "$tmp/amd64/classes.jar" ||
    { echo "the arm64 and amd64 binds differ in classes.jar; not merging"; exit 1; }
cp android/logosvpn-arm64.aar "$OUT"
[ -f android/logosvpn-arm64-sources.jar ] && cp android/logosvpn-arm64-sources.jar android/logosvpn-sources.jar

# gomobile packages only what it built, so the prebuilt node and its
# dependencies have to be added. Without them the .aar loads and then dies at
# the first call into liblogosdelivery, which reads as a Go bug. Only the .so
# files: libtinycbor.a is already inside libgojni. No libc++_shared.so any more:
# the v0.38.1 library needed it, this one does not (NEEDED is libm, liblog,
# librln, libdl, libc), and neither does librln or libgojni.
echo "==> adding the native libraries"
mkdir -p "$tmp/add/jni/arm64-v8a" "$tmp/add/jni/x86_64"
cp "$tmp/amd64/jni/x86_64/libgojni.so" "$tmp/add/jni/x86_64/"
for abi in arm64-v8a x86_64; do
    cp "android/libs/$abi/liblogosdelivery.so" "android/libs/$abi/librln.so" "$tmp/add/jni/$abi/"
done
( cd "$tmp/add" && zip -qr "$OLDPWD/$OUT" jni )

echo
echo "==> $OUT ($(du -h "$OUT" | cut -f1))"
unzip -l "$OUT" | grep -E '\.so|classes\.jar' | awk '{printf "    %-40s %8.1f MB\n", $4, $1/1048576}'

# A missing dependency here is a runtime crash on a phone, a long way from here.
for abi in arm64-v8a x86_64; do
    for lib in libgojni.so liblogosdelivery.so librln.so; do
        # Not grep -q: it exits at the first match, unzip dies of SIGPIPE, and
        # pipefail reports a library that is there as missing.
        unzip -l "$OUT" | grep "jni/$abi/$lib" >/dev/null || { echo "MISSING jni/$abi/$lib"; exit 1; }
    done
done
echo "    libgojni, liblogosdelivery and librln present for arm64-v8a and x86_64"
