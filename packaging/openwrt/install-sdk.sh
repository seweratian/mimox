#!/bin/sh
# Extract a matching SDK bundle to a private directory before running.
set -eu
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] && [ -r /etc/openwrt_release ] || exit 1
case "${1:-}" in --check|--install) ;; *) echo '使用 --check 或 --install'; exit 1;; esac
sha256sum -c SHA256SUMS
[ -x /usr/bin/mihomo ] || { echo '需要先安装原版 /usr/bin/mihomo'; exit 1; }
[ -r /www/luci-static/resources/luci.js ] || { echo '需要 LuCI'; exit 1; }
if [ -e /etc/init.d/mimox ]; then
 if [ -f /etc/apk/arch ]; then
  apk info -e mimox-controlplane >/dev/null || { echo '请先处理原有手工安装'; exit 1; }
 else
  opkg list-installed | grep -q '^mimox-controlplane ' || { echo '请先处理原有手工安装'; exit 1; }
 fi
 if pidof mimoxd >/dev/null; then
  ubus call mimox inspect | grep -q '"status": "Idle"' || { echo '请先断开连接'; exit 1; }
 fi
fi
if [ -f /etc/apk/arch ]; then
 arch="$(cat /etc/apk/arch)"
 case "$arch" in x86_64|aarch64_generic) ;; *) echo "没有匹配的软件包 $arch"; exit 1;; esac
 install_set() {
  apk --keys-dir "$PWD/keys" --repositories-file /dev/null --no-network --force-non-repository add "$@"    "./mimox-controlplane-3.1.1-r25.apk" "./mimox-gateway-3.1.1-r25.apk" "./luci-app-mimox-3.1.1-r25.apk"
 }
 for name in mimox-controlplane mimox-gateway luci-app-mimox; do
  apk --keys-dir "$PWD/keys" verify "./$name-3.1.1-r25.apk"
 done
 # apk simulation accounts for net installed size. During an upgrade
 # the replacement binary must coexist with its predecessor.
 required=1024
 for name in mimox-controlplane mimox-gateway luci-app-mimox; do
  bytes="$(apk adbdump "./$name-3.1.1-r25.apk" | awk '/^  installed-size: [0-9]+$/ {print $2}')"
  case "$bytes" in ''|*[!0-9]*) echo '无法确认 APK 安装空间'; exit 1;; esac
  required=$((required+(bytes+1023)/1024))
 done
 free="$(df -Pk /usr/bin | awk 'END {print $4}')"
 case "$free" in ''|*[!0-9]*) exit 1;; esac
 if [ "$free" -lt "$required" ]; then
  echo "APK 解包需要至少 ${required} KiB，当前可用 ${free} KiB。请先扩容或释放空间。"
  exit 1
 fi
 install_set --simulate
else
 case "$(uname -m)" in x86_64) arch=x86_64;; aarch64) arch=aarch64_generic;; *) exit 1;; esac
 opkg print-architecture | grep -q "^arch $arch " || exit 1
 install_set() {
  opkg "$@" install "./mimox-controlplane_3.1.1-r25_$arch.ipk" "./mimox-gateway_3.1.1-r25_$arch.ipk" "./luci-app-mimox_3.1.1-r25_all.ipk"
 }
 # opkg checks individual package sizes even during an upgrade. Check
 # the whole set before starting a transaction to avoid a partial update.
 required=0
 for package in ./*.ipk; do
  bytes="$(tar -xzOf "$package" ./control.tar.gz | tar -xzOf - ./control | awk '/^Installed-Size:/ {print $2}')"
  case "$bytes" in ''|*[!0-9]*) echo '无法确认 IPK 安装空间'; exit 1;; esac
  required=$((required+(bytes+1023)/1024))
 done
 free="$(df -Pk /usr/bin | awk 'END {print $4}')"
 case "$free" in ''|*[!0-9]*) exit 1;; esac
 if [ "$free" -lt "$required" ]; then
  echo "安装包共需 ${required} KiB，当前可用 ${free} KiB。请先扩容或释放空间。"
  exit 1
 fi
 install_set --noaction
fi
df -k /usr/bin
[ "$1" = --install ] || exit 0
install_set
[ -x /usr/bin/mimoxd ] && [ -x /usr/libexec/mimox/mimox-netexec ] || exit 1
echo '安装完成。已保留现有 UCI 设置，新装默认关闭。'
