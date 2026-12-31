#!/bin/sh
# Fresh installation only. Run inside the verified, privately extracted archive.
set -eu
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] && [ -r /etc/openwrt_release ] || { echo '需要在 OpenWrt 上以 root 运行'; exit 1; }
[ -f INSTALL.txt ] && [ -f ARCH ] || exit 1
case "$(uname -m):$(cat ARCH)" in
 x86_64:amd64|aarch64:arm64) ;;
 *) echo '架构不匹配'; exit 1 ;;
esac
[ -x /usr/bin/mihomo ] || { echo '请先安装 /usr/bin/mihomo'; exit 1; }
[ -f /www/luci-static/resources/luci.js ] && [ -r /usr/share/libubox/jshn.sh ] || { echo '请安装 LuCI 和 jshn'; exit 1; }
for cmd in ubus uci rpcd procd; do command -v "$cmd" >/dev/null || exit 1; done
if [ -e /etc/mimox ] || grep -Eq '^mimox:|^[^:]*:[^:]*:4269:' /etc/passwd /etc/group; then
 echo '已存在数据、用户或 UID/GID 4269，请按升级说明处理'; exit 1
fi
free="$(df -k /usr/bin | awk 'END{print $4}')"
need="$(du -sk . | awk '{print $1}')"
[ "$free" -gt $((need+4096)) ] || { echo '可用空间不足，请预留安装空间'; exit 1; }
files() {
 while read -r src dst mode extra; do
  case "$src" in openwrt-files/*|mimoxctl|mimoxd|mimox-gateway|mimox-netexec) ;; *) continue ;; esac
  [ -z "$extra" ] && [ -f "$src" ] && [ ! -L "$src" ] || exit 1
  case "$dst" in /etc/*|/usr/*|/www/*) ;; *) exit 1 ;; esac
  case "$dst" in *..*) exit 1 ;; esac
  if [ -e "$dst" ] || [ -L "$dst" ]; then echo "目标已存在 $dst"; exit 1; fi
  if [ "$1" = copy ]; then
   mkdir -p "${dst%/*}"
   cp "$src" "$dst"
   chmod "$mode" "$dst"
  fi
 done < INSTALL.txt
}
files check
if [ "${1:-}" = --check ]; then echo '新装检查通过'; exit 0; fi
[ "${1:-}" = --install ] || { echo '使用 --check 检查，--install 新装'; exit 1; }
files copy
echo 'mimox:x:4269:' >> /etc/group
echo 'mimox:x:4269:4269::/etc/mimox:/bin/false' >> /etc/passwd
uci set mimox.main.enabled=1
uci commit mimox
/etc/init.d/mimox enable
/etc/init.d/mimox start
/etc/init.d/rpcd restart
echo '已启用基础服务。请重新登录 LuCI，网关接管默认关闭。使用 TUN 前须重新加载 fw4。'
