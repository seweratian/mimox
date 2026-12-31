#!/bin/sh
# Read-only checks. Never install packages or change UCI or the firewall.
set -u
base=0
gateway=0
need() { if ! command -v "$1" >/dev/null 2>&1; then echo "缺少命令 $1"; base=1; fi; }
case "$(uname -m)" in
 x86_64) echo "架构 amd64" ;;
 aarch64) echo "架构 arm64" ;;
 *) echo "本次没有此架构的预编译包"; base=1 ;;
esac
if [ -r /etc/openwrt_release ]; then
 grep '^DISTRIB_RELEASE=' /etc/openwrt_release
else
 echo "未识别 OpenWrt，请核对固件"
 base=1
fi
if command -v apk >/dev/null 2>&1; then echo "包管理器 apk"
elif command -v opkg >/dev/null 2>&1; then echo "包管理器 opkg"
else echo "未识别包管理器"; fi
for tool in ubus uci procd rpcd; do need "$tool"; done
for f in /usr/share/libubox/jshn.sh /www/luci-static/resources/luci.js /etc/rc.common; do
 if [ ! -r "$f" ]; then echo "缺少 $f"; base=1; fi
done
for engine in mihomo xray; do
 path="$(uci -q get "mimox.main.${engine}_bin" 2>/dev/null || true)"
 if [ ! -x "${path:-/usr/bin/$engine}" ]; then
  echo "未找到 $engine，请核对 UCI 路径"
  [ "$engine" = xray ] || base=1
 fi
done
if ! command -v fw4 >/dev/null 2>&1 || ! command -v nft >/dev/null 2>&1; then
 echo "网关需要 fw4 和 nft"
 gateway=1
elif ! nft -j list tables >/dev/null 2>&1; then
 echo "不能读取 nft JSON，请检查权限及 nftables-json"
 gateway=1
elif ! nft -c -f - <<EOF
table inet mx_probe_$$ {
 chain pre {
  type nat hook prerouting priority -101; policy accept;
  fib daddr type local return
  ether saddr { 02:00:00:00:00:01 } return
  meta l4proto { tcp, udp } th dport 53 redirect to :1053
  tcp dport 443 redirect to :7892
 }
}
EOF
then
 echo "网关规则预检未通过"
 gateway=1
fi
ip -j rule show >/dev/null 2>&1 || echo "高级接管需要 ip-full"
command -v getcap >/dev/null || echo "高级 LAN 接管需要 libcap-bin 和支持文件能力的文件系统"
engine="$(uci -q get mimox.main.mihomo_bin || :)"
engine="${engine:-/usr/bin/mihomo}"
[ "$engine" = /usr/bin/mihomo ] && [ ! -L "$engine" ] || echo "高级 LAN 接管要求 /usr/bin/mihomo 为原版独立文件"
[ ! -x "$engine" ] || "$engine" -v 2>/dev/null | grep -q '^Use tags:.*with_gvisor' || echo "mihomo 不含 gVisor，TUN 协议栈只能用 system"
[ -x /usr/libexec/mimox/mimox-netexec ] || echo "部署后请检查小型网络权限启动器"
[ -d /sys/module/nft_tproxy ] || echo "未检测到 nft_tproxy 模块，TPROXY 模式需要 kmod-nft-tproxy"
nft list chain inet fw4 forward 2>/dev/null | grep -q 'MimoX LAN to TUN' || echo 'TUN 转发规则未加载，需由管理员添加，写法见 UDP-health.md'
[ -c /dev/net/tun ] || echo "未检测到 TUN 设备，TUN 模式需要 kmod-tun"
for option in flow_offloading flow_offloading_hw; do
 [ "$(uci -q get "firewall.@defaults[0].$option")" != 1 ] || echo "$option 已开启，请核实已建立连接是否绕过接管"
done
port="$(uci -q get mimox.gateway.dns_port || echo 1053)"
case "$port" in ''|*[!0-9]*) echo 'DNS 端口设置无效'; gateway=1 ;;
 *) if netstat -ln 2>/dev/null | awk -v p=":$port" '$1~/^(tcp|udp)/ && $4~(p "$"){found=1} END{exit !found}'; then
  echo "DNS 端口 $port 已被监听，请核对是否属于运行中的 MimoX"
 fi ;;
esac
awk '/MemAvailable/{print "可用内存 KiB", $2}' /proc/meminfo
df -k /usr/bin | awk 'END{print "程序目录可用 KiB", $4}'
if [ "$base" -ne 0 ]; then echo "请先补齐基础环境"; exit 1; fi
echo "基础环境初检通过。双内核节点还需要 Xray。"
if [ "$gateway" -ne 0 ]; then echo "仅建议使用基础模式"; exit 2; fi
echo "网关基础语法检查通过，仍须安装网关助手并核实实际转发。"
