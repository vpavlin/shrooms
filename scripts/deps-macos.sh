#!/usr/bin/env bash
# Stage liblogosdelivery, its headers, and a native libtinycbor.a on macOS.
#
# Logos Basecamp on macOS ships liblogosdelivery.dylib (and its transitive
# dylibs such as librln.dylib) inside its delivery_module directory, without
# C headers or libtinycbor.a. This script:
#   1. Copies Basecamp's *.dylib into LD_DIR (default docker/build/lib).
#   2. Fetches the pinned deps tarball (verified against deps/CHECKSUMS) to
#      extract the architecture-independent C headers (liblogosdelivery*.h,
#      generated/, tinycbor/).
#   3. Fetches pinned TinyCBOR v0.6.0 (verified by sha256) and compiles a
#      native macOS libtinycbor.a.
#
#   make deps-basecamp
set -euo pipefail

cd "$(dirname "$0")/.."

BASECAMP_LIB=${BASECAMP_LIB:-"$HOME/Library/Application Support/Logos/LogosBasecamp/modules/delivery_module"}
DEST=${LD_DIR:-docker/build/lib}
REPO=${REPO:-vpavlin/shrooms}
TAG=${DEPS_TAG:-deps-v4}
ASSET=liblogosdelivery-linux-arm64.tar.gz

TINYCBOR_VER=0.6.0
TINYCBOR_URL="https://github.com/intel/tinycbor/archive/refs/tags/v${TINYCBOR_VER}.tar.gz"
TINYCBOR_SHA256=512e2c9fce74f60ef9ed3af59161e905f9e19f30a52e433fc55f39f4c70d27e4

if [ ! -f "$BASECAMP_LIB/liblogosdelivery.dylib" ]; then
    echo "no liblogosdelivery.dylib in $BASECAMP_LIB" >&2
    echo "install Logos Basecamp (with the Delivery module) or set BASECAMP_LIB=/path/to/delivery_module" >&2
    exit 1
fi

mkdir -p "$DEST/generated" "$DEST/tinycbor"

echo "==> copying macOS dylibs from $BASECAMP_LIB"
# Copy liblogosdelivery.dylib, its linked deps (librln -> libiconv -> libcharset),
# and libpq.dylib (which liblogosdelivery dlopens at runtime) with its OpenSSL/Kerberos
# closure — leaving out Basecamp's Qt plugin and libcurl, which are unused here.
for lib in \
    liblogosdelivery.dylib \
    librln.dylib \
    libiconv.2.dylib \
    libcharset.1.dylib \
    libpq.dylib \
    libpq.5.dylib \
    libssl.3.dylib \
    libcrypto.3.dylib \
    libgssapi_krb5.2.2.dylib \
    libkrb5.3.3.dylib \
    libk5crypto.3.1.dylib \
    libcom_err.3.0.dylib \
    libkrb5support.1.1.dylib \
    libresolv.9.dylib
do
    if [ -f "$BASECAMP_LIB/$lib" ]; then
        cp -f "$BASECAMP_LIB/$lib" "$DEST/"
    fi
done
# Basecamp's dylib has install name @loader_path/./liblogosdelivery.dylib, which
# ignores -Wl,-rpath on binaries in other directories (bin/, go test, /usr/local/bin).
# Rewriting the id to @rpath/ lets -Wl,-rpath resolve it everywhere; re-signing
# is required on Apple Silicon after modifying a Mach-O header.
chmod u+w "$DEST/liblogosdelivery.dylib"
install_name_tool -id @rpath/liblogosdelivery.dylib "$DEST/liblogosdelivery.dylib"
codesign --force --sign - "$DEST/liblogosdelivery.dylib"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ ! -f "$DEST/liblogosdelivery.h" ] || [ ! -f "$DEST/generated/logosdelivery.h" ] || [ "${FORCE:-0}" = "1" ]; then
    echo "==> fetching headers from $REPO@$TAG ($ASSET)"
    url="https://github.com/$REPO/releases/download/$TAG/$ASSET"
    curl -fsSL "$url" -o "$tmp/$ASSET"

    want=$(awk -v k="$TAG/$ASSET" '$2 == k {print $1}' deps/CHECKSUMS)
    if [ -z "$want" ]; then
        echo "no pinned checksum for $TAG/$ASSET in deps/CHECKSUMS" >&2
        exit 1
    fi
    got=$(shasum -a 256 "$tmp/$ASSET" | awk '{print $1}')
    if [ "$got" != "$want" ]; then
        echo "checksum mismatch for $TAG/$ASSET: expected $want, got $got" >&2
        exit 1
    fi
    echo "==> headers checksum ok"

    tar xzf "$tmp/$ASSET" -C "$tmp"
    cp -f "$tmp"/lib/liblogosdelivery*.h "$tmp"/lib/.ld-rev "$DEST/"
    cp -af "$tmp"/lib/generated/. "$DEST/generated/"
    cp -af "$tmp"/lib/tinycbor/. "$DEST/tinycbor/"
fi

if [ ! -f "$DEST/libtinycbor.a" ] || [ "${FORCE:-0}" = "1" ]; then
    echo "==> building native libtinycbor.a (v${TINYCBOR_VER})"
    curl -fsSL "$TINYCBOR_URL" -o "$tmp/tinycbor.tar.gz"
    got=$(shasum -a 256 "$tmp/tinycbor.tar.gz" | awk '{print $1}')
    if [ "$got" != "$TINYCBOR_SHA256" ]; then
        echo "checksum mismatch for tinycbor v${TINYCBOR_VER}: expected $TINYCBOR_SHA256, got $got" >&2
        exit 1
    fi
    tar xzf "$tmp/tinycbor.tar.gz" -C "$tmp"
    objs=()
    for f in cborencoder.c cborencoder_close_container_checked.c cborparser.c cborparser_dup_string.c cborerrorstrings.c; do
        cc -O2 -fPIC -I"$DEST/tinycbor" -c "$tmp/tinycbor-${TINYCBOR_VER}/src/$f" -o "$tmp/${f%.c}.o"
        objs+=("$tmp/${f%.c}.o")
    done
    rm -f "$DEST/libtinycbor.a"
    ar rcs "$DEST/libtinycbor.a" "${objs[@]}"
fi

echo "==> staged macOS dependencies in $DEST"
echo "    now run: make shrooms"
