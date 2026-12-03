#!/usr/bin/env bash
# Fetch the Android build of liblogosdelivery: v0.41.0, built by us (ADR-088).
#
# Upstream publishes no Android library, and its x86_64 Android target does not
# compile at v0.41.0. Ours is upstream's tag plus one Android-only patch, built
# for arm64-v8a and x86_64 (so the emulator has a node), 16 KB page aligned.
# The release directory also holds build-android.sh and the patch, which
# rebuild it from scratch.
#
# Lays out, under android/libs:
#   <abi>/liblogosdelivery.so, librln.so   packaged into the APK
#   <abi>/libtinycbor.a                    linked into libgojni by the ld040
#                                          binding (-ltinycbor), not packaged
#   liblogosdelivery*.h, generated/, tinycbor/
#
#   make android-deps
set -euo pipefail
cd "$(dirname "$0")/.."

DEST=${ANDROID_LIB_DIR:-android/libs}
VER=${ANDROID_LIB_VER:-0.41.0-android.1}
ASSET=liblogosdelivery-v${VER%%-android*}-${VER#*-}.tar.gz
# The owner's file host, on the mesh. Not a trust anchor: the hashes in
# deps/CHECKSUMS are, so a copy served from anywhere else is as good.
SRC=${ANDROID_LIB_SRC:-http://files.pi5.office.mesh/releases/liblogosdelivery-android/$VER}
ABIS="arm64-v8a x86_64"

if [ -f "$DEST/x86_64/liblogosdelivery.so" ] && [ -f "$DEST/tinycbor/cbor.h" ] && [ "${FORCE:-0}" != "1" ]; then
    echo "==> $DEST already populated (FORCE=1 to refetch)"
    exit 0
fi
# An old layout (the v0.38.1 arm64-only copy, with libc++_shared.so) would
# otherwise be packaged beside the new one by build-aar.sh's *.so glob.
rm -rf "$DEST"

sha() { sha256sum "$1" | cut -d' ' -f1; }
want() { awk -v n="$1" '$2 == n {print $1; exit}' deps/CHECKSUMS; }

echo "==> fetching $ASSET from $SRC"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/$ASSET" "$SRC/$ASSET"

# The tarball first, before anything in it is unpacked: this is the native code
# that goes inside the VPN app, the process that sees every packet and holds the
# network key, so it is checked against hashes committed here rather than
# trusted for having come from a host we recognise.
w=$(want "android-$VER/$ASSET")
[ -n "$w" ] || { echo "no hash for android-$VER/$ASSET in deps/CHECKSUMS"; exit 1; }
if [ "$(sha "$tmp/$ASSET")" != "$w" ]; then
    echo "checksum mismatch: $ASSET"
    echo "  expected $w"
    echo "  got      $(sha "$tmp/$ASSET")"
    echo "refusing to ship unverified native code into the APK."
    echo "If the library was deliberately updated, change VER and deps/CHECKSUMS in one commit."
    exit 1
fi
tar xzf "$tmp/$ASSET" -C "$tmp"

mkdir -p "$DEST"
for abi in $ABIS; do
    mkdir -p "$DEST/$abi"
    for f in liblogosdelivery.so librln.so libtinycbor.a; do
        cp "$tmp/out/$abi/$f" "$DEST/$abi/$f"
    done
done
cp "$tmp"/out/*.h "$DEST/"
cp -r "$tmp/out/generated" "$tmp/out/tinycbor" "$DEST/"

# And each library again, after the copy: the tarball hash proves the archive,
# these prove what the build actually picks up.
fail=0
while read -r want name; do
    case "$want" in ''|\#*) continue;; esac
    case "$name" in android/*) ;; *) continue;; esac
    f="$DEST/${name#android/}"
    [ -f "$f" ] || { echo "missing after fetch: $f"; fail=1; continue; }
    got=$(sha "$f")
    if [ "$got" != "$want" ]; then
        echo "checksum mismatch: ${name#android/}"
        echo "  expected $want"
        echo "  got      $got"
        fail=1
    fi
done < deps/CHECKSUMS
if [ "$fail" != 0 ]; then
    echo "refusing to ship unverified native code into the APK."
    rm -rf "$DEST"
    exit 1
fi
echo "==> checksums ok"

file "$DEST/arm64-v8a/liblogosdelivery.so" | grep -q aarch64 || { echo "not an arm64 library"; exit 1; }
file "$DEST/x86_64/liblogosdelivery.so" | grep -q x86-64 || { echo "not an x86_64 library"; exit 1; }
echo "==> $(du -sh "$DEST" | cut -f1) in $DEST"
echo "    now run: make android-core"
