#!/usr/bin/env bash
# Builds an unmodified upstream engine as controlplane/upstream-manifest.json
# records it, and checks its SHA-256 against the manifest:
#
#   bash tools/build_engine.sh <mihomo|xray> <os/arch> <output> [prebuilt binary]
#
# With a prebuilt binary that one is copied and checked instead. Needs go,
# git, jq and openssl.
set -euo pipefail
name=$1 target=$2 out=$3 prebuilt=${4:-}
manifest=$(cd "$(dirname "$0")/.." && pwd)/controlplane/upstream-manifest.json
pinned() { jq -r ".engines.$name.$1" "$manifest" | tr -d '\r'; }

if [ -n "$prebuilt" ]; then
  cp "$prebuilt" "$out"
else
  source=$(mktemp -d)
  trap 'rm -rf "$source"' EXIT
  # Windows would check text files out with CRLF, embedded ones included.
  git clone --quiet --depth 1 -c core.autocrlf=false --branch "$(pinned tag)" "$(pinned repository)" "$source"
  test "$(git -C "$source" rev-parse HEAD)" = "$(pinned commit)"
  read -ra flags <<<"$(pinned 'build.flags | join(" ")')"
  (cd "$source" && CGO_ENABLED=0 GOOS=${target%/*} GOARCH=${target#*/} GOFLAGS='' \
    GOTOOLCHAIN=go$(jq -r .toolchain.go "$manifest" | tr -d '\r') go build "${flags[@]}" -o "$out" "$(pinned build.entry)")
fi
chmod 755 "$out"
want=$(pinned "artifacts[\"$target\"].sha256 // empty")
got=$(openssl dgst -sha256 -r <"$out" | cut -d' ' -f1)
if [ "$want" != "$got" ]; then
  echo "$name for $target: sha256 $got, the manifest pins '${want:-nothing}'" >&2
  exit 1
fi
