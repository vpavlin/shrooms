#!/usr/bin/env bash
# Fetch the libp2p_module the relay advertiser image carries (ADR-090,
# docker/relay-advertise.Dockerfile) into docker/build/libp2p_module/<arch>.lgx.
#
# Built by the libp2p-module workflow from deps/libp2p-module/flake.nix and
# attached to a release by hand, like liblogosdelivery (scripts/fetch-lib.sh),
# and pinned the same way in deps/CHECKSUMS: this is native code that runs in a
# container strangers are asked to deploy.
#
#   ARCH=arm64 scripts/fetch-libp2p-module.sh
set -euo pipefail

cd "$(dirname "$0")/.."

REPO=${REPO:-vpavlin/shrooms}
TAG=${LIBP2P_MODULE_TAG:-libp2p-module-v1}
case "${ARCH:-$(uname -m)}" in
    x86_64|amd64)  ARCH=amd64 ;;
    aarch64|arm64) ARCH=arm64 ;;
    *) echo "no libp2p_module build for ${ARCH:-$(uname -m)}" >&2; exit 1 ;;
esac
ASSET=libp2p_module-linux-$ARCH.lgx
DEST=docker/build/libp2p_module/$ARCH.lgx

want=$(awk -v k="$TAG/$ASSET" '$2 == k {print $1}' deps/CHECKSUMS)
if [ -z "$want" ]; then
    echo "no pinned checksum for $TAG/$ASSET in deps/CHECKSUMS" >&2
    exit 1
fi
if [ -f "$DEST" ] && [ "$(sha256sum "$DEST" | cut -d' ' -f1)" = "$want" ]; then
    echo "==> $DEST is already $TAG"
    exit 0
fi

echo "==> fetching $ASSET from $REPO@$TAG"
mkdir -p "$(dirname "$DEST")"
tmp=$(mktemp); trap 'rm -f "$tmp"' EXIT
url="https://github.com/$REPO/releases/download/$TAG/$ASSET"
curl -fsSL "$url" -o "$tmp" || { echo "download failed: $url" >&2; exit 1; }
got=$(sha256sum "$tmp" | cut -d' ' -f1)
if [ "$got" != "$want" ]; then
    echo "checksum mismatch for $TAG/$ASSET: expected $want, got $got" >&2
    exit 1
fi
# mktemp makes it 0600, and the image copies modes as they are: the advertiser
# runs as nobody and could not have read its own module.
chmod 0644 "$tmp"
mv "$tmp" "$DEST"
echo "==> $DEST ok"
