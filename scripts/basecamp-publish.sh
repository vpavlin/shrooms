#!/usr/bin/env bash
# Publish the four Basecamp packages CI merged for linux-amd64, linux-arm64
# and darwin-arm64.
#
# A release is a commit already on origin. This dispatches
# basecamp-packages.yml on that branch, waits for it, then does what
# `make basecamp-publish` always did: a GitHub release, then
# scripts/publish-lan.sh. It does not publish the public catalog. That still
# waits for the owner's phone (ADR-055).
#
#   make basecamp-publish
set -euo pipefail

cd "$(dirname "$0")/.."

if [ -n "$(git status --porcelain --untracked-files=no)" ]; then
    echo "commit first; a release is a commit CI can build" >&2
    exit 1
fi

branch=$(git rev-parse --abbrev-ref HEAD)
if [ "$branch" != "master" ]; then
    echo "publish from master (AGENTS.md: publish after the merge); currently on $branch" >&2
    exit 1
fi

sha=$(git rev-parse HEAD)
git fetch origin master
remote=$(git rev-parse --verify origin/master)
if [ "$sha" != "$remote" ]; then
    echo "HEAD ($sha) does not match origin/master ($remote); pull or push master first" >&2
    exit 1
fi

# Remember the runs that already exist, so the one this dispatch creates is
# the one we wait on. A second dispatch of the same commit would otherwise
# be indistinguishable.
old_ids=$(gh run list --workflow basecamp-packages.yml --limit 50 \
    --json databaseId --jq '.[].databaseId' | tr '\n' ' ')

echo "==> building basecamp packages on $branch ($sha)"
gh workflow run basecamp-packages.yml --ref "$branch"

id=""
i=0
while [ "$i" -lt 60 ]; do
    i=$((i + 1))
    sleep 5
    while read -r cand; do
        [ -n "$cand" ] || continue
        case " $old_ids " in
            *" $cand "*) continue ;;
        esac
        id=$cand
        break
    done < <(gh run list --workflow basecamp-packages.yml --limit 20 \
        --json databaseId,event,headSha \
        --jq ".[] | select(.event==\"workflow_dispatch\" and .headSha==\"$sha\") | .databaseId")
    [ -n "$id" ] && break
done
if [ -z "$id" ]; then
    echo "no basecamp-packages run appeared for $sha" >&2
    exit 1
fi

echo "==> waiting for run $id"
gh run watch "$id" --exit-status

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
gh run download "$id" -n basecamp-packages -D "$dir"

pkgs=()
for name in shrooms shrooms_core shrooms_agents shrooms_agents_core; do
    f=$(find "$dir" -name "${name}.lgx" | head -1)
    if [ -z "$f" ]; then
        echo "artifact basecamp-packages has no ${name}.lgx" >&2
        find "$dir" -type f >&2
        exit 1
    fi
    ./scripts/lgx-check.sh variants "$f"
    pkgs+=("$f")
done

for lgx in "${pkgs[@]}"; do
    name=$(./scripts/lgx-check.sh field "$lgx" name)
    ver=$(./scripts/lgx-check.sh field "$lgx" version)
    tag=$name-v$ver
    tmp=$(mktemp -d)
    cp "$lgx" "$tmp/$name-$ver.lgx"
    cp "$lgx" "$tmp/$name.lgx"
    echo "==> publishing $tag"
    notes="A Basecamp package for shrooms. Install through Basecamp. The view and the core are versioned separately, and the view needs the core. This package carries linux-amd64, linux-arm64 and darwin-arm64."
    if gh release view "$tag" >/dev/null 2>&1; then
        gh release upload "$tag" "$tmp"/*.lgx --clobber
    else
        gh release create "$tag" "$tmp"/*.lgx \
            --target "$sha" \
            --title "$name $ver" \
            --notes "$notes"
    fi
    rm -rf "$tmp"
    echo "    https://github.com/vpavlin/shrooms/releases/download/$tag/$name-$ver.lgx"
done

# Both the views and the cores, through the repository host's own publisher.
# See scripts/publish-lan.sh.
./scripts/publish-lan.sh "${pkgs[@]}"
