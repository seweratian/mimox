#!/bin/sh
# Same-layout manual installs only. Run from a verified private directory.
set -eu
umask 077
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] && [ -f /etc/openwrt_release ] || exit 1
case "$(uname -m):$(cat ARCH)" in x86_64:amd64|aarch64:arm64) ;; *) exit 1 ;; esac
case "$1" in --check|--upgrade|--rollback) ;; *) exit 1 ;; esac
save=/root/mimox-rollback
lock=/var/run/mimox-manual-upgrade
mkdir "$lock"
trap 'rmdir "$lock"' EXIT
[ "$(uci -q get mimox.main.enabled)" = 1 ] || exit 1
idle() {
 mimoxctl --rpc-user mimox --data-dir /etc/mimox session inspect --json |
  grep -q '"status":"Idle"'
}
idle || { echo '请先断开连接并确认服务空闲'; exit 1; }
files() {
 while read -r src dst mode extra; do
  case "$src" in openwrt-files/*|mimoxctl|mimoxd|mimox-gateway|mimox-netexec) ;; *) continue ;; esac
  case "$dst" in /etc/config/mimox) continue ;; /etc/*|/usr/*|/www/*) ;; *) return 1 ;; esac
  case "$dst" in *..*) return 1 ;; esac
  [ -z "$extra" ] && [ -f "$dst" ] && [ ! -L "$dst" ] && [ -f "$src" ] && [ ! -L "$src" ] || return 1
  case "$1" in
   backup) cp -p "$dst" "$save/${src##*/}" || return 1 ;;
   check) [ ! -e "$dst.mx-next" ] && [ ! -L "$dst.mx-next" ] || return 1 ;;
   restore|install)
    if [ "$1" = restore ]; then
     cp -p "$save/${src##*/}" "$dst.mx-next" || return 1
    else
     cp "$src" "$dst.mx-next" && chmod "$mode" "$dst.mx-next" || return 1
    fi
    mv -f "$dst.mx-next" "$dst" || return 1 ;;
  esac
 done < INSTALL.txt
}
restart() {
 /etc/init.d/mimox start && /etc/init.d/rpcd restart || return 1
 for n in 1 2 3 4 5 6; do
  sleep 1
  if idle && ubus call mimox inspect | grep -q '"Idle"'; then return 0; fi
 done
 return 1
}
files check
if [ "$1" = --rollback ]; then
 [ ! -L "$save" ] && [ -f "$save/ready" ] && cmp "$save/ready" INSTALL.txt || exit 1
else
 [ ! -e "$save" ] && [ ! -L "$save" ] || { echo '请先归档上一份回滚目录'; exit 1; }
 [ "$(df -k /root | awk 'END{print $4}')" -gt $((2*$(du -sk . | awk '{print $1}')+4096)) ] || exit 1
 [ "$1" != --check ] || { echo '手工升级检查通过'; exit 0; }
 mkdir "$save"
 files backup
 cp INSTALL.txt "$save/ready"
fi
/etc/init.d/mimox stop
sleep 1
if [ "$1" = --upgrade ]; then
 if files install && restart; then echo '升级完成'; exit 0; fi
 echo '升级检查失败，正在恢复'
 /etc/init.d/mimox stop || :
 sleep 1
fi
files restore
restart || exit 1
echo '已恢复程序文件，用户数据保持原位'
[ "$1" = --rollback ]
