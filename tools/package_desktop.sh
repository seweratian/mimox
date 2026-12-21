#!/usr/bin/env bash
# Builds MimoX for the Linux or macOS machine it runs on and packs it:
#
#   bash tools/package_desktop.sh [output directory, default build/dist]
#
# Linux:  mimox-<version>-linux-<arch>.tar.gz and mimox_<version>_<arch>.deb
# macOS:  MimoX-<version>-macos-arm64.dmg, signed ad hoc: without an Apple
#         developer account the user has to allow it in System Settings once.
#
# The engines are the unmodified upstream builds controlplane/
# upstream-manifest.json records: taken from MIMOX_MIHOMO_BIN and
# MIMOX_XRAY_BIN, else built here at the pinned commits. Either way their
# SHA-256 must match the manifest. Needs flutter, go, git and jq.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD
dist=${1:-build/dist}
mkdir -p "$dist"
dist=$(cd "$dist" && pwd)
version=$(sed -n 's/^version: *\([^+ ]*\).*/\1/p' pubspec.yaml)
manifest=$root/controlplane/upstream-manifest.json
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

goos=$(go env GOHOSTOS) goarch=$(go env GOHOSTARCH)
case $goos in
linux)
  flutter build linux --release
  case $goarch in amd64) flutter_arch=x64 ;; *) flutter_arch=$goarch ;; esac
  bundle=$root/build/linux/$flutter_arch/release/bundle
  programs=$bundle
  ;;
darwin)
  flutter build macos --release
  bundle=$work/dmg/MimoX.app
  mkdir "$work/dmg"
  cp -R build/macos/Build/Products/Release/mimox.app "$bundle"
  programs=$bundle/Contents/MacOS
  ;;
*)
  echo "this script packs Linux and macOS; on Windows use tools/build_installer.ps1" >&2
  exit 1
  ;;
esac

export CGO_ENABLED=0
(cd controlplane && go build -mod=readonly -trimpath -ldflags '-s -w -buildid=' -o "$programs/" ./cmd/mimoxd ./cmd/mimoxctl)
# Tags and version as in tools/build_v3_desktop.ps1.
(cd core && go build -trimpath -tags with_gvisor,no_tailscale,no_easytier,no_zerotier,no_fake_tcp \
  -ldflags "-s -w -buildid= -X github.com/metacubex/mihomo/constant.Version=$(go list -m -f '{{.Version}}' github.com/metacubex/mihomo) -X github.com/seweratian/mimox/core/svc.BuildVersion=$version" \
  -o "$programs/mimox-svc" ./cmd/mimox-svc)

engine() { # name, prebuilt binary or empty
  local out=$programs/$1 want got
  if [ -n "$2" ]; then
    cp "$2" "$out"
  else
    local source=$work/$1 entry flags
    git clone --quiet --depth 1 --branch "$(jq -r ".engines.$1.tag" "$manifest")" "$(jq -r ".engines.$1.repository" "$manifest")" "$source"
    test "$(git -C "$source" rev-parse HEAD)" = "$(jq -r ".engines.$1.commit" "$manifest")"
    entry=$(jq -r ".engines.$1.build.entry" "$manifest")
    read -ra flags <<<"$(jq -r ".engines.$1.build.flags | join(\" \")" "$manifest")"
    (cd "$source" && GOFLAGS='' GOTOOLCHAIN=go$(jq -r .toolchain.go "$manifest") go build "${flags[@]}" -o "$out" "$entry")
  fi
  chmod 755 "$out"
  want=$(jq -r ".engines.$1.artifacts[\"$goos/$goarch\"].sha256 // empty" "$manifest")
  got=$(shasum -a 256 "$out" | cut -d' ' -f1)
  if [ "$want" != "$got" ]; then
    echo "$1 for $goos/$goarch: sha256 $got, the manifest pins '${want:-nothing}'" >&2
    exit 1
  fi
}
engine mihomo "${MIMOX_MIHOMO_BIN:-}"
engine xray "${MIMOX_XRAY_BIN:-}"

if [ "$goos" = darwin ]; then
  # Only the app itself: signing the engines again would change the hashes
  # they are recognized by. Go's linker has signed them ad hoc.
  codesign --force --sign - --entitlements macos/Runner/Release.entitlements "$bundle"
  codesign --verify --deep --strict "$bundle"
  ln -s /Applications "$work/dmg/Applications"
  hdiutil create -quiet -ov -volname MimoX -srcfolder "$work/dmg" -format UDZO "$dist/MimoX-$version-macos-$goarch.dmg"
else
  tar -C "$(dirname "$bundle")" --transform 's,^bundle,mimox,' --owner=0 --group=0 \
    -czf "$dist/mimox-$version-linux-$goarch.tar.gz" bundle
  id=io.github.seweratian.mimox
  deb=$work/deb
  install -d "$deb/DEBIAN" "$deb/opt" "$deb/usr/bin"
  cp -R "$bundle" "$deb/opt/mimox"
  ln -s /opt/mimox/mimox "$deb/usr/bin/mimox"
  ln -s /opt/mimox/mimoxctl "$deb/usr/bin/mimoxctl"
  install -Dm644 packaging/linux/$id.desktop "$deb/usr/share/applications/$id.desktop"
  install -Dm644 assets/icon/icon_1024.png "$deb/usr/share/pixmaps/$id.png"
  install -m755 packaging/linux/prerm "$deb/DEBIAN/prerm"
  # "~" sorts a beta before its release.
  cat > "$deb/DEBIAN/control" <<CONTROL
Package: mimox
Version: ${version/-/\~}
Architecture: $goarch
Maintainer: seweratian <noreply@github.com>
Section: net
Priority: optional
Installed-Size: $(du -sk "$deb/opt" | cut -f1)
Depends: libgtk-3-0t64 | libgtk-3-0, libx11-6, libxi6, libegl1, libgles2, libepoxy0, xdg-utils
Recommends: pkexec | policykit-1, fonts-noto-cjk
Homepage: https://github.com/seweratian/mimox
Description: Proxy client on unmodified mihomo and Xray
CONTROL
  dpkg-deb --root-owner-group --build "$deb" "$dist/mimox_${version}_$goarch.deb"
fi
ls -l "$dist"
