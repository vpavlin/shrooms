#!/usr/bin/env bash
# Merge per-platform builds of ONE module into a single multi-platform .lgx, safely.
#
# Copied from the logos-multiplatform-modules skill. Keep the three checks:
# align manifestVersion to the base, refuse a different name or version, and
# prove the base variants stay byte- and metadata-identical.
#
#   lgx-merge-platforms.sh -o OUT.lgx BASE.lgx EXTRA.lgx [EXTRA.lgx ...]
#
# BASE is the package you already publish (e.g. the linux-amd64 one); each EXTRA adds its platforms
# (darwin-arm64 from macOS CI, linux-arm64 from ARM CI, ...). What this adds over a bare `lgx merge`:
#   1. aligns each EXTRA's manifestVersion to BASE's — different builder revs stamp different values
#      (0.2.0 / 0.3.0 / 0.6.0) and `lgx merge` refuses mismatched manifests; only manifest.json changes;
#   2. checks name + version match (merging two different releases is never what you want);
#   3. proves BASE's existing variants keep identical paths, file types, modes, symlink targets, and
#      bytes in the output, so users already on those platforms get exactly what they had.
# Needs the `lgx` CLI (nix build github:logos-co/logos-package -o ~/lgxtool; LGX=~/lgxtool/bin/lgx).
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
LGX="${LGX:-lgx}"
[ "${1:-}" = "-o" ] && [ $# -ge 4 ] || { sed -n '2,17p' "$0"; exit 2; }
OUT="$2"; BASE="$3"; shift 3
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
field() { "$SCRIPT_DIR/lgx-check.sh" field "$1" "$2"; }
WANT_MV=$(field "$BASE" manifestVersion); NAME=$(field "$BASE" name); VER=$(field "$BASE" version)
cur="$BASE"; i=0
for extra in "$@"; do
  [ "$(field "$extra" name)" = "$NAME" ] && [ "$(field "$extra" version)" = "$VER" ] \
    || { echo "!! $extra is $(field "$extra" name) $(field "$extra" version), expected $NAME $VER"; exit 1; }
  fixed="$TMP/extra$i.lgx"
  python3 - "$extra" "$fixed" "$WANT_MV" <<'PY'
import tarfile, io, json, sys
src, dst, mv = sys.argv[1:4]
with tarfile.open(src) as t:
    members = [(m, t.extractfile(m).read() if m.isfile() else None) for m in t.getmembers()]
with tarfile.open(dst, "w:gz") as t:
    for m, data in members:
        if m.name.lstrip("./") == "manifest.json":
            d = json.loads(data); d["manifestVersion"] = mv
            data = json.dumps(d, indent=2).encode(); m.size = len(data)
        t.addfile(m, io.BytesIO(data) if data is not None else None)
PY
  nxt="$TMP/merged$i.lgx"
  "$LGX" merge "$cur" "$fixed" -o "$nxt" -y >/dev/null
  cur="$nxt"; i=$((i+1))
done
cp "$cur" "$OUT"
if ! verify_out=$("$LGX" verify "$OUT" 2>&1); then
  case "$verify_out" in
    *"unsigned"*|*"Unsigned"*) printf '%s\n' "$verify_out" | tail -2 ;;
    *) printf '%s\n' "$verify_out" >&2; exit 1 ;;
  esac
fi
variants=$(python3 - "$BASE" "$OUT" <<'PY'
import sys, tarfile

base_path, out_path = sys.argv[1:3]

def read_variants(path):
    entries = {}
    with tarfile.open(path) as t:
        for m in t.getmembers():
            name = m.name.lstrip("./").rstrip("/")
            parts = name.split("/")
            if len(parts) < 2 or parts[0] != "variants":
                continue
            variant = parts[1]
            data = t.extractfile(m).read() if m.isfile() else None
            entries.setdefault(variant, {})[name] = (
                m.type,
                m.mode & 0o7777,
                m.linkname,
                data,
            )
    return entries

base_v = read_variants(base_path)
out_v = read_variants(out_path)
for v, want in sorted(base_v.items()):
    got = out_v.get(v)
    if got != want:
        print(f"!! {v} changed in the merge", file=sys.stderr)
        want_keys, got_keys = set(want), set(got or {})
        for k in sorted(want_keys - got_keys):
            print(f"   missing: {k}", file=sys.stderr)
        for k in sorted(got_keys - want_keys):
            print(f"   extra:   {k}", file=sys.stderr)
        for k in sorted(want_keys & got_keys):
            if want[k] != got[k]:
                wt, wm, wl, wd = want[k]
                gt, gm, gl, gd = got[k]
                print(
                    f"   differs: {k} (type {wt!r}->{gt!r}, mode {oct(wm)}->{oct(gm)}, "
                    f"link {wl!r}->{gl!r}, bytes_eq={wd == gd})",
                    file=sys.stderr,
                )
        sys.exit(1)
print(" ".join(sorted(out_v)))
PY
)
echo "$NAME $VER -> $OUT: $variants (base variants identical)"
