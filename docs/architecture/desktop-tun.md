# 桌面 TUN：从两层到一层

状态：Windows 的共用查表已实现；Linux 的一层是原型，只在测试里，未接入控制面。

## 现状

桌面 TUN 的每条连接经过两个 mihomo：

```
程序 → TUN → mimox-svc（特权，按程序分流）→ 127.0.0.1 SOCKS5 → 用户内核（普通权限，用户规则和节点）→ 网络
```

第二层来自 [SPEC §6.5.6](../SPEC.md) 的边界：用户配置、订阅和覆写不以 SYSTEM / root 运行。
代价有两项：流量多转发一次；`mimox-svc` 为每条新连接查一次程序，因为它靠程序名放行
用户内核自己的流量（防回环）。

## 约束（mihomo 1.19.35 / sing-tun 0.4.30，不改上游源码）

| 平台 | 特权进程建 TUN，普通权限的内核接管 |
|---|---|
| Linux | 可以：`tun.file-descriptor`，见原型 |
| macOS | 上游代码支持传入描述符，未验证 |
| Windows | 不可以：`tun_windows.go` 的 `New` 遇到 `FileDescriptor` 直接返回错误 |

## 决定

### Windows：保留两层，合并查程序

Windows 不能按单条连接查询，每次都要读整张系统连接表。原来每条连接各读一遍，
同时来的连接互相等待。现在同时到来的连接共用一次读取（`core/engine/process.go`）：
每个等待者只使用在它到来**之后**才开始的读取，所以结果不会比连接本身旧。
`mimox-svc` 的配置关掉 mihomo 自带的查找（`find-process-mode: off`），改由
`core/engine` 的 `mappedProcess` 规则查。匹配条件与上游相同，另外能认出 IPv6 套接字上的 IPv4 连接。

不采用：

- **由服务直接运行用户配置**，或以管理员权限运行用户内核：可以去掉一层，但用户可控的配置
  会得到特权，破坏 §6.5.6。
- **把第二层换成极薄的转发器**：实测 CPU 与完整的 mihomo 相同（1.95 与 1.96 秒/GB），
  开销在本机回环，不在 mihomo。

以后可选：把用户规则开头的一段直连规则（只含网段和域名数据）交给服务直接放行，
使国内直连只走一层。须保持规则顺序，并扩充服务的参数白名单；未做，未测。

### Linux：把 TUN 交给用户内核

```
程序 → TUN（mimox-svc 建网卡、地址、路由，不读包）→ 用户内核（普通权限）→ 网络
```

1. `mimox-svc` 建网卡和路由，自己保留描述符，经现有的 Unix 套接字把副本交给 `mimoxd`。
2. `mimoxd` 启动原版 mihomo 时让它继承该描述符，配置写 `file-descriptor: 3`、
   `auto-route: false`、`auto-detect-interface: true`。
3. 防回环靠把出站绑定到默认网卡，不再靠程序名；没有按程序规则时不需要查程序。

原型 `core/cmd/mimox-svc/single_layer_linux_test.go` 验证：内核有效权限为空；TCP、UDP、IPv4、
IPv6、hysteria2 节点均通且不回环；重载配置后仍通；内核重启后可接着用同一网卡；
网卡关闭后网络恢复。

接入前要解决：

| 问题 | 处理 |
|---|---|
| 描述符只能在启动时继承 | 开关 TUN 须重启用户内核，现有连接会断；要在界面说明 |
| 普通权限只认得出同一用户的程序（已实测，root 的程序没有名字） | 有按程序规则时退回两层；没有时用一层 |
| 发行的用户内核没有 `with_gvisor` | 一层只能用 `system` 栈；或在构建中加上该标签（不改源码），再用 `gvisor` / `mixed` |
| Xray 等辅助程序不绑定网卡 | 须另做绕行，例如由其出站绑定网卡；原型未覆盖 |
| 内核崩溃时网卡和路由还在，会断网 | 沿用服务的探活：连续失败就收回路由 |
| 停止时内核仍持有描述符 | 服务撤掉路由后显式删除网卡 |
| 系统解析器指向 TUN（`dns-mode: hijack`） | 由服务设置；原型未覆盖 |

## 默认协议栈与 MTU

全新的桌面安装（`api.OpenDesktopSettings`，原因见下）：Windows 用 `mixed` 和 1500，macOS 用 `mixed`
和 9000，Linux 用 `gvisor` 和 9000。已有的设置文件、旧版迁移和
备份恢复保留原值：文件存有全部字段，分不出用户的选择和旧默认值。手机和路由器仍为 `gvisor` 和 1500；
Android 引擎的 MTU 固定为网卡的 1500，桌面备份恢复到手机也不受影响。

同一台 Linux 虚拟机，现有两层结构，各三轮：

| | 吞吐 Mbps | CPU 秒/GB |
|---|---|---|
| gVisor，1500 | 709–766 | 22.8–24.4 |
| gVisor，9000 | 874–907 | 15.9–16.6 |
| mixed，1500 | 1084–1209 | 13.5–15.0 |
| mixed，9000 | 3037–3938 | 4.2–5.3 |

**限制。** `mixed` 和 `system` 的 TCP 由系统协议栈接收，须过本机防火墙的入站规则。Windows 由
sing-tun 自动加放行规则。Linux 不会：入站默认拒绝时（如启用 ufw）经 TUN 的 TCP 全部超时，UDP 正常，
`gvisor` 不受影响（已实测），所以 Linux 默认用它；没有这类防火墙的用户可在设置里改成 `mixed`。

**Windows 的 MTU。** 在一台 Windows 11（10.0.26300）上用 3.1.1 的服务实测：设 1400 时网卡为 1400，
设 1501 或 9000 时仍为 1500，TCP MSS 为 1460，超过 1500 的不分片 UDP 发不出去。原因未查明，其他机器
未测。同一台机器经真实节点并发下载，服务的 CPU 为 `gvisor` 24.6、`mixed` 多为 12 秒/GB，每项只测一两次，
有一次为 3.8，只作参考。macOS 只由 CI 验证能连通，未测速度。

## 测量

Linux：Debian 13（内核 6.12，4 核虚拟机），MTU 1500，每轮下载 4 秒，三轮。CPU 为整机，
含收发两端。绝对值受虚拟机影响，只宜比较各行。

| | 吞吐 Mbps | CPU 秒/GB | 新连接往返 |
|---|---|---|---|
| 两层，gVisor 栈（原默认） | 703–780 | 22.3–28.1 | 4.0–4.1 ms |
| 两层，system 栈 | 858–1178 | 13.6–19.3 | 3.8–3.9 ms |
| 一层，system 栈 | 2477–2535 | 6.3–6.4 | 0.56–0.63 ms |

Windows：约 1000 条系统连接时，同时查 N 条新连接的程序（含等待），只测查找函数，未开真实 TUN。

| 同时到来 | 原来 中位 / 95% | 现在 中位 / 95% |
|---|---|---|
| 1 | 1.6 / 2.6 ms | 0.5 / 1.0 ms |
| 10 | 2.2 / 2.8 ms | 1.6 / 1.6 ms |
| 50 | 6.0 / 9.7 ms | 2.5 / 3.0 ms |
| 200 | 26.1 / 41.6 ms | 5.0 / 8.0 ms |

重测 Linux：

```sh
cd core && go test -c -tags with_gvisor,no_tailscale,no_easytier,no_zerotier,no_fake_tcp -o /tmp/svc.test ./cmd/mimox-svc
sudo env MIMOX_MIHOMO_BIN=/path/to/mihomo MIMOX_TUN_MEASURE=1 /tmp/svc.test -test.v -test.run '^TestTunHandedToTheCore$'
```

内核文件须名为 `mihomo`（两层按这个名字防回环），且 `nobody` 能执行它。
