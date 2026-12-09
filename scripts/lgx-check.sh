#!/usr/bin/env bash
# Shared checks for .lgx packages (variant presence and manifest fields).
#
# One place for the canonical release variants so build, merge, and publish
# cannot drift apart.
#
#   lgx-check.sh field FILE KEY
#   lgx-check.sh variants FILE [VARIANT ...]
set -euo pipefail

ALL_VARIANTS=(linux-amd64 linux-arm64 darwin-arm64)

case "${1:-}" in
    field)
        [ $# -eq 3 ] || { echo "usage: $0 field FILE KEY" >&2; exit 2; }
        tar xzOf "$2" manifest.json \
            | python3 -c 'import json,sys; print(json.load(sys.stdin)[sys.argv[1]])' "$3"
        ;;
    variants)
        [ $# -ge 2 ] || { echo "usage: $0 variants FILE [VARIANT ...]" >&2; exit 2; }
        lgx=$2
        shift 2
        if [ $# -gt 0 ]; then
            want=("$@")
        else
            want=("${ALL_VARIANTS[@]}")
        fi
        # Capture the full listing rather than piping to grep -q: pipefail
        # treats tar's SIGPIPE from an early reader close as a failure.
        listing=$(tar tzf "$lgx")
        for v in "${want[@]}"; do
            case "$listing" in
                *"variants/${v}/"*) ;;
                *)
                    echo "$lgx is missing variants/${v}/" >&2
                    printf '%s\n' "$listing" >&2
                    exit 1
                    ;;
            esac
        done
        ;;
    *)
        echo "usage: $0 {field FILE KEY | variants FILE [VARIANT ...]}" >&2
        exit 2
        ;;
esac
