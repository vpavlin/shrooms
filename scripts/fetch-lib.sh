#!/usr/bin/env bash
# Fetch a prebuilt liblogosdelivery from this repo's releases.
#
# liblogosdelivery has no canonical distribution, and building it from source
# takes tens of minutes and a GitHub token (docker/build-lib.Dockerfile), so a
# fresh machine — CI, a VPS, a new laptop — downloads a prebuilt copy instead,
# for whichever architecture it is running on.
#
# deps-v2 (2026-10-20): both built from source at the pin, with the Core shard
# patch (ADR-067). deps-v1 was Basecamp's library repackaged for amd64 and a
# source build for arm64; DEPS_TAG=deps-v1 still fetches it.
# deps-v3 (2026-10-23): the same, with logging compiled at INFO; deps-v2 logged
# at trace whatever a node asked. Built by the deps workflow on native runners.
# deps-v4 (2026-11-30): logos-delivery v0.41.0, the new C ABI (ADR-071).
# deps-v5 (2026-12-03): v0.41.0 with the RLN reply copied by malloc, so a reply
# from a thread Nim did not create no longer crashes (patch 0002, upstream
# logos-delivery#4903).
#
#   make deps-release
set -euo pipefail

cd "$(dirname "$0")/.."

REPO=${REPO:-vpavlin/shrooms}
TAG=${DEPS_TAG:-deps-v5}
# Which prebuilt to fetch. Both architectures are published as release assets, so
# this is the only thing that differs between them — the amd64 image, the tests and
# the end-to-end jobs all take this path, and arm64 does now too.
# ARCH=arm64 fetches the other one, for building an arm64 package on an amd64
# machine (scripts/build-portable.sh).
case "${ARCH:-$(uname -m)}" in
    x86_64|amd64)  ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) echo "no prebuilt liblogosdelivery for ${ARCH:-$(uname -m)}; build it with docker/build-lib.Dockerfile" >&2; exit 1 ;;
esac
ASSET=liblogosdelivery-linux-$ARCH.tar.gz
DEST=${LD_DIR:-docker/build/lib}

if [ -f "$DEST/liblogosdelivery.so" ] && [ -f "$DEST/liblogosdelivery.h" ] && [ "${FORCE:-0}" != "1" ]; then
    echo "==> $DEST already populated (FORCE=1 to refetch)"
    exit 0
fi

echo "==> fetching $ASSET from $REPO@$TAG"
mkdir -p "$DEST"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT

# curl rather than `gh`, so this works unauthenticated on a bare VPS. Release
# assets on a public repo need no token.
url="https://github.com/$REPO/releases/download/$TAG/$ASSET"
if ! curl -fsSL "$url" -o "$tmp/$ASSET"; then
    echo "download failed: $url"
    echo "if the release moved, set DEPS_TAG to the right tag"
    exit 1
fi

# Verify before unpacking. This is native code that ends up linked into every
# binary and running as root, so "we downloaded it over HTTPS" is not enough:
# TLS says who served the bytes, not what they are. See deps/CHECKSUMS.
want=$(awk -v k="$TAG/$ASSET" '$2 == k {print $1}' deps/CHECKSUMS)
if [ -z "$want" ]; then
    echo "no pinned checksum for $TAG/$ASSET in deps/CHECKSUMS"
    echo "if you are moving to a new build, add its sha256 there in the same commit:"
    echo "  sha256sum <the downloaded tarball>"
    exit 1
fi
got=$(sha256sum "$tmp/$ASSET" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
    echo "checksum mismatch for $TAG/$ASSET"
    echo "  expected $want"
    echo "  got      $got"
    echo "refusing to unpack. Either the release was rebuilt — in which case"
    echo "update deps/CHECKSUMS deliberately — or this is not the file we pinned."
    exit 1
fi
echo "==> checksum ok"

tar xzf "$tmp/$ASSET" -C "$tmp"
# The bundled files may be read-only (deps-v1's came from a Basecamp
# install), so a plain cp over an existing copy fails with EACCES.
#
# -r, and lib/. rather than lib/*, because a bundle may carry a directory beside
# the library: the arm64 one has an (empty) generated/. Without -r, cp reports
# "omitting directory", returns non-zero and `set -e` ends the script — after
# copying the .so and .h, so it fails having apparently succeeded. That is how
# the first arm64 image job failed, seconds after "checksum ok", while the same
# copy exited 0 on the laptop it was tested on.
cp -rf --no-preserve=mode "$tmp"/lib/. "$DEST/" 2>/dev/null || {
    chmod -R u+w "$DEST" 2>/dev/null || true
    cp -rf --no-preserve=mode "$tmp"/lib/. "$DEST/"
}

[ -f "$DEST/liblogosdelivery.so" ] || { echo "bundle did not contain liblogosdelivery.so"; exit 1; }
[ -f "$DEST/liblogosdelivery.h" ]  || { echo "bundle did not contain liblogosdelivery.h"; exit 1; }

echo "==> $(ls "$DEST" | wc -l) files in $DEST"
echo "    glibc required: $(objdump -T "$DEST/liblogosdelivery.so" 2>/dev/null | grep -oE 'GLIBC_[0-9.]+' | sort -Vu | tail -1)"
echo "    now run: make shrooms"
