#!/usr/bin/env bash
# Run in a dedicated extracted SDK. The caller supplies the source tree,
# pinned vendor directory and Go compiler. Never put the SDK key in a bundle.
set -euo pipefail
: "${MIMOX_SOURCE_DIR:?}" "${MIMOX_VENDOR:?}" "${MIMOX_GO:?}"
export MIMOX_SOURCE_DIR MIMOX_VENDOR MIMOX_GO
test -f include/package-pack.mk
test -f "$MIMOX_VENDOR/modules.txt"
test -x "$MIMOX_GO"
mkdir -p package/mimox
cp -a "$MIMOX_SOURCE_DIR/packaging/openwrt/." package/mimox/
names=(mimox-controlplane mimox-gateway luci-app-mimox)
touch .config
for n in "${names[@]}"; do
 sed -i "/^CONFIG_PACKAGE_${n}=/d;/^# CONFIG_PACKAGE_${n} is not set/d" .config
 echo "CONFIG_PACKAGE_${n}=m" >>.config
done
make defconfig
if grep -qx CONFIG_USE_APK=y .config; then
 # The SDK normally signs its feed index only. Sign standalone APKs at
 # mkpkg time as well. Restore the SDK recipe even if the build fails.
 file=include/package-pack.mk
 backup=$(mktemp)
 cp "$file" "$backup"
 trap 'cp "$backup" "$file"; rm -f "$backup"' EXIT
 sed -i 's|/bin/apk mkpkg |/bin/apk --sign-key $(TOPDIR)/private-key.pem mkpkg |' "$file"
 grep -q '/bin/apk --sign-key .*private-key.pem mkpkg' "$file"
fi
for n in "${names[@]}"; do
 make "package/mimox/$n/clean" V=s
 make -j3 "package/mimox/$n/compile" V=s
done
if grep -qx CONFIG_USE_APK=y .config; then
 mkdir -p tmp/mimox-public
 cp public-key.pem tmp/mimox-public/
 staging_dir/host/bin/apk --keys-dir "$PWD/tmp/mimox-public" verify bin/packages/*/base/*mimox*3.1.1-r21.apk
fi
find bin/packages -name '*mimox*3.1.1-r21*'
