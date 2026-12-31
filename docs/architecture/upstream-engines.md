# 原版内核集成契约

本章约束五个平台的引擎制品、适配器和发布验收。**上游 mihomo 与 Xray 的源码保持原样。** 产品策略、配置生成、设备接管、进程监督和状态恢复均由 MimoX 维护。锁定上游源码后可以直接编译该目标支持的产物。设备上的系统授权、签名、资源交接和包格式仍由每个平台交付。对应的整体设计见[架构设计书](../ARCHITECTURE.md)。

## 1. 明确制品和支持级别

| 交付形态 | 如何构建 | 何时选用 |
| --- | --- | --- |
| 原版可执行文件 | 校验官方制品，或从锁定提交按上游入口及受支持的编译参数干净构建。宿主只使用配置、公开命令、控制接口和本机网络端点 | 桌面用户态及 OpenWrt 的首选。Xray 作为需要时启动的出站进程。可在平台上启动子进程和交接资源，是该形态的前提 |
| 平台链接适配器 | 在自己的模块中编译 JNI、C ABI 或受系统管理的扩展，链接未修改的上游依赖。记录使用的导出符号、编译参数与仓库版本，以契约测试隔离变化 | Android 或受签名与沙箱约束的扩展，在独立进程无法满足平台要求时采用。所得制品标为“MimoX 平台适配器 + 原版上游依赖” |
| 能力尚未验证 | 保留资料及用户引擎偏好，资格判断返回能力名、目标制品、阻塞原因和可用模式 | 锁版上游缺接口、特定 CPU／内存超预算、系统权限不足、实际流量语义不能等价。发布前由能力矩阵显式记录 |

**变更纪律。** 每一项适配跟随上游公开接口；Go 包导出的符号仍可能在下次升级时发生变化，故仅链接适配器可以导入这些包。常规发布构建禁止应用补丁、改写模块缓存、引用私有 fork 或通过非公开符号注入产品策略。锁定版本缺少必要扩展点时，可在宿主或受支持的包流适配层补足；若确需上游新增接口，待上游发布后升级锁定版本。产品标记的支持范围随验收证据更新。

## 2. 各项能力由谁负责

Android 的 `core/` 通过 Go 库嵌入 mihomo，直接调用配置、执行器、监听器等包。Android 构建入口生成 MimoX 自己的共享库；Xray 构建入口已使用上游 main 包。[库集成](../../core/engine/engine.go) · [Android 构建](../../core/build_android.ps1) · [Xray 构建](../../plugins/xray/build.ps1)

| 当前行为 | 原版集成的职责与验收 |
| --- | --- |
| 配置检查、启动、热载与健康确认 | mihomo 使用锁版 CLI 校验、控制器加载及查询；Xray 使用其 CLI 测试配置与启动。控制面保存配置摘要、部署身份和资源凭据。校验退出码、控制器应答、实际监听归属和本机受控数据探针分别检查，单次 HTTP 成功只证明该调用结果。[mihomo 命令入口](https://github.com/MetaCubeX/mihomo/blob/v1.19.35/main.go) · [控制 API](https://wiki.metacubex.one/en/api/) · [Xray 命令](https://xtls.github.io/en/document/command.html) |
| 永久 ID 与策略组 | 编译器保存稳定 ID → 本次名称映射，适配器在内核就绪后通过受支持接口恢复选择并回读。需要第一条流量即选中原节点的操作，在确认前保持外部接管未开放；默认监听的短暂暴露也须纳入验收。进行中会话必须声明切换窗口和允许的中断语义。[选择与回读](../../controlplane/adapter/shared/selections.go) |
| `x-mimox-xray` 与双内核 | 宿主把逻辑计划物化为两份上游可接受的配置和私有的组合清单。只在需要时准备、验证并启动 Xray 出站，前置探活后放行主引擎，再验证真实链路。替换失败时按部署回执恢复前一组合；主故障及恢复故障分开记录。[Xray 监督](../../controlplane/adapter/stockengine/runtime.go) |
| WireGuard 双栈、重解析及网络切换 | 当前生产路径会替换已解析的内存代理对象。原版进程适配优先跑原生 WireGuard 并验证域名端点、内外地址族和网络切换；仅可用上游正常配置和已验证的宿主重部署补偿。对无法保持的语义标能力缺口。[现有双栈逻辑](../../core/engine/wg_dualstack.go) |
| 系统 DNS 变动、网络状态与捕获 | 网络变更由平台上报，经编译器物化托管配置，按能力重载、重建或提示重新连接；验证查询路径、缓存、IPv4/IPv6 及旧连接。现有 Android 实现直接调用 mihomo DNS 包，须单独验证进程版的替代路径。[Android DNS 适配](../../core/engine/sysdns_android.go) |
| 系统代理、进程规则、脚本、备份、订阅 | 权限和规则验证继续在 OS 适配层；脚本执行、口令封装、订阅等由 MimoX 的应用服务完成。Windows 提权进程只接受受限接管计划；其他平台以其实际系统机制验收。核心只消费适配器允许传入的本次引擎配置。[Windows 服务配置构造](../../core/svc/config.go) · [现有工具分派](../../core/tools/call.go) |

### 最小适配器约定

运行适配器根据已鉴定的制品能力完成探测、物化校验、激活、观察与释放。对外返回引擎身份、制品摘要、所需能力、配置阶段与可恢复错误，数据面进程无需理解资料库 ID。热载为可选能力；若须重启或替换，则提前报告连接中断范围。支持显示速率的引擎可提供易失遥测；缺少某项能力时由 UI 明示。仅拥有宿主认证和权限的调用者可间接提交有限命令。内核控制器的升级、原始配置和调试接口不得成为 LAN 管理 API。

## 3. 受系统管理的数据包入口

- **Android。** Kotlin 的 VpnService 获得用户授权并建立 VPN。锁定的 mihomo 版本在配置与监听实现中读到 `tun.file-descriptor`，描述符只能在实际持有它的进程中使用。选择可执行文件方案时需要在子进程启动边界显式合法继承或传递实际 FD，并验证打包、启动、撤权、重复关闭及沙箱。链接方案需定义 PFD、JNI、Go 转移所有权与失败释放。当前按应用策略让应用自身 UID 处于 VPN 之外；若采用逐套接字保护，则平台适配器须能对真实出站套接字执行保护，分别覆盖主内核、Xray 和 DNS。仅传一个整数或打开 allowBypass 均不能证明不会回流。[Android VPN 指南](https://developer.android.com/develop/connectivity/vpn) · [锁版上游 TUN 配置](https://github.com/MetaCubeX/mihomo/blob/v1.19.35/config/config.go#L319) · [现有服务](../../android/app/src/main/kotlin/io/github/seweratian/mimox/core/CoreVpnService.kt)
- **macOS。** 普通用户态代理、选择性透明代理、访问远端网络的 VPN 分别验收。选择性代理采用符合条件的透明代理 provider；远端 VPN 采用系统管理的 Packet Tunnel Provider 并通过公开 packetFlow 收发包。禁止从私有属性推断 FD，也不能假设扩展获准拉起任意内核子进程。依据所选 provider 核对 entitlement、签名、分发方式与系统支持；在签名安装后验证 DNS、UDP、撤权与睡眠唤醒。[Apple 预期使用场景 TN3120](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers) · [Apple 分发矩阵 TN3134](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment) · [Apple Packet Flow](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider/packetflow)
- **Windows、桌面 Linux、OpenWrt。** 服务、驱动或防火墙的所有者独立于引擎。由平台选择经过验证的接管方式，并为引擎出站、DNS 和管理通道配置相应边界。平台声明“代理监听正常”“选定进程已接管”“某 LAN 范围已接管”分别取证。Linux 桌面用户、OpenWrt 网关转发和路由器自身流量采用不同验收样例。

## 4. 构建清单与发布门槛

发行的原版内核（mihomo `v1.19.35`、Xray `v26.12.22`）以 [`controlplane/upstream-manifest.json`](../../controlplane/upstream-manifest.json) 为唯一来源：记录仓库、标签、不可变提交、构建参数、许可证和各目标制品的 SHA-256；CI 按同一来源构建，`TestUpstreamManifestMatchesCI` 检查两者一致，`tools/build_desktop.ps1 -VerifyChecksums` 拒绝未锁定或不符的制品。每个候选制品固定来源 URL、不可变提交、源码／制品摘要、GOOS/GOARCH 与 CPU 最低特性、libc／ABI、工具链、编译 tags、形态、数据依赖、签名及匹配的平台包。离线签名清单携带支持能力与测试集合版本。设备据清单和本机条件选择已验证制品，核验失败沿用旧版本。遵循各上游及其依赖的许可证和分发要求。[当前内核依赖](../../core/go.mod) · [当前 Xray 依赖](../../plugins/xray/go.mod)

OpenWrt 另外接受 mihomo 官方发行的二进制，登记在 [`controlplane/openwrt-engines.json`](../../controlplane/openwrt-engines.json)：版本与提交必须和上面的清单相同（`TestOpenWrtEnginesMatchTheManifest`），只有带 `mimox_openwrt` 标签的构建读取，其他平台不受影响。清单里的 mihomo 不带 `with_gvisor`，TUN 协议栈只能用 `system`；官方发行版带该标签，`gvisor` 与 `mixed` 也可用。官方流程编译前会刷新内置的 CA 证书，因此二进制标有 `vcs.modified=true`，并使用 MetaCubeX 发布的 Go 工具链。升级 mihomo 时两份文件一起更新。

OpenWrt 按受支持的固件系列、目标、架构和 libc 用匹配 SDK 产包。记录启动峰值 RSS、持续内存、必需规则数据、剩余存储及升级回退所需双份空间。资源紧张的型号可以选配 Xray；产品清单要求支持 Xray 的完整版设备必须为双内核及升级保留经过测量的预算。交叉编译成功、QEMU 启动、真实目标完成流量及恢复测试是三个独立结果。[OpenWrt SDK](https://openwrt.org/docs/guide-developer/toolchain/using_the_sdk)

| 发布检查 | 可核验的结果 |
| --- | --- |
| 引擎来源与可重建性 | 在干净环境从锁定源构建，核对源码树无 MimoX 修改；已签名产品的签名前构建结果与最终签名清单分别核验。按目标记录模块、依赖和许可证清单 |
| 标准行为矩阵 | 每个声明支持的目标跑受控回环的 TCP／UDP、DNS、双栈、固定选点、插件实际出站、进程退出和恢复；缺制品、不可用或跳过不能计作通过 |
| 旧部署等价性 | 同一资料、相同脚本输出和上游版本产生可比较的有效规则。针对前表每种已有自定义能力，提供等价证据或用户可见的版本差异 |
| 平台入口 | 实测授权和撤权、接管范围、句柄释放、睡眠／网络切换或路由器重启。捕获测试需要真实系统侧证据，与核心进程存活分别记录 |
| 升级／回滚 | 同时保留可核验旧制品及其匹配配置；能力发生变化时先验证候选再切换。旧版本无法重载候选格式时，用旧制品和旧部署一起恢复，不从全库任取历史配置 |

## 5. mihomo 升级检查清单：链式节点 DNS

[链式节点 DNS](chain-dns-design.md) 的编译器（`controlplane/compiler/chain_dns.go`）只认白名单：知道一个代理要解析哪些域名，才为它的前置生成 `proxy-server-nameserver-policy`，不认识的一律「无法静态分析、不生成」。白名单是按锁定版本的源码写的，升级 mihomo（改 `controlplane/upstream-manifest.json`）时逐项重新核对，有差异就先改编译器和设计书第 4 节，再升级。现行结论以 v1.19.35 为准。

| 核对项 | 在新版本源码里怎么查 | v1.19.35 的结论 | 对应的编译器代码 |
| --- | --- | --- | --- |
| 本地解析服务器地址的出站 | 列出所有调用 `resolver.ProxyServerHostResolver` 的位置，以及 `adapter/outbound/util.go` 的 `resolveUDPAddr` 系列的调用者 | `easytier`、`ech`、`hysteria2`（含 Realm）、`mieru`、`tailscale`，以及通用的 `util.go`、`component/dialer`（只解析 `server`） | `chainDNSProtocols`；新增或改变解析方式的出站先不放进白名单 |
| `ech-opts` 的读取位置 | 搜索 `ECHOptions`／`ech-opts` 在各出站选项结构里的位置，以及 `adapter/outbound/ech.go` 的调用者，记下每处何时生效 | 顶层 `ech-opts`（各 TLS 出站）；`ss` 的 `v2ray-plugin`、`gost-plugin` 的 `plugin-opts.ech-opts`（`plugin-opts.tls` 打开时）；`vless` 的 `xhttp-opts.download-settings.ech-opts`（`network: xhttp` 且下载有效 TLS 为真） | `proxyDependencies` 的 `echAt` 调用与 `used` 路径 |
| 带独立 `server` 的嵌套配置 | 搜索出站选项结构里除顶层外名为 `Server`、映射到 `server` 的字段，确认何时被拨号 | `wireguard` 的 `peers[].server`；`vless` 的 `xhttp-opts.download-settings.server`（只在 `network: xhttp` 时使用，不填用顶层） | `proxyDependencies` 的 `used` 路径；其余位置的 `server` 或 `ech-opts` 由兜底判为无法分析 |
| 「已知、未使用」的位置 | 核对上面每个嵌套位置的生效条件是否变化 | `network` 不是 `xhttp` 时 `download-settings` 整块不读；插件 `tls` 关闭时不初始化 ECH | `unused` 与各分支的条件 |
| 会改变策略组成员的字段 | 读 `adapter/outboundgroup/parser.go` 的组选项 | `use`、`include-all`、`include-all-proxies`、`include-all-providers`、`filter`、`exclude-filter`、`exclude-type` | `dynamicGroupFields`；新增的加入「成员无法列全」 |
| DNS 上游写法 | 读 `config/config.go` 的 `parseNameServer`，列出所有 scheme 和别名 | 无边：`udp://`、`tcp://`、`tls://`、`https://`、`quic://`、不带前缀、`system`、`dhcp://`、`rcode://`；无法静态判断：`easytier://`、`et://`、`tailscale://`、`ts://`（别名在 `config.go:1253-1264`）及其他写法；`#RULES` 无法判断 | `upstreamEdges` 的 scheme 白名单 |
| `#` 片段与 `default-nameserver` | 核对片段按 `&`、`=` 拆分的规则，`default-nameserver` 是否仍要求 IP 主机、是否仍允许 `#代理` | 第一个不含 `=` 的段是代理名；`default-nameserver` 主机必须是 IP，可带 `#代理` | `upstreamEdges`、`resolver` |
| 策略表的匹配 | 核对 `makePolicy`／`matchPolicy` 与 `component/trie/domain.go` 的键形式 | 普通键（精确、`+.`、开头的 `*.`、`.`、逗号列表）进同一棵域名树；`geosite:`、`rule-set:`、中间带通配符的键算不透明 | `classifyDNSPolicy` |
| DoH 行为 | 核对 `dns/doh.go` 的证书校验参数和查询串处理，`dns/util.go` 的 `batchExchange` | `name-cert-verify` 仍完整校验；查询串被整体替换；多上游并发、NXDOMAIN 被接受、全部失败不回退 | `catalog.CheckChainDNS`、`chainUpstreams` |

核对后运行链式节点 DNS 的编译器测试（设计书 D01–D33）和 CI 的 `Chain DNS stock engine end-to-end (Linux netns)`（E1–E5，原版 mihomo 在网络命名空间里实际运行）。两者都通过才能更新锁定版本。

mihomo 连 REALITY 默认去掉 X25519MLKEM768 密钥，新版 Xray 服务器（v26.12.22）会拒绝这种连接，节点要写 `reality-opts.support-x25519mlkem768: true` 才能连上；Xray 内核没有这个问题，自动选择的节点由 `/v1/nodes/try-xray` 换过去。升级时核对这个默认值是否改变。

## 6. Xray 升级检查清单

资料库保存 Xray 出站时用分享配置的旧写法（服务器在 `vnext`／`servers` 里），节点身份和备份都按它计算，升级时不改。锁定版本的写法只在 `controlplane/policy/xray_engine.go` 一处处理：`XrayEngineForm` 翻译写法，`xrayRefusal` 说明哪些节点它拒绝启动。一个被拒绝的出站会让整个 Xray 起不来，所以必须在启动前挑出来。

| 核对项 | 在新版本源码里怎么查 | v26.12.22 的结论 |
| --- | --- | --- |
| 出站写法 | `infra/conf` 各协议的客户端配置结构，搜索 `PrintRemovedFeatureError` | `vnext`／`servers`、`proxySettings` 被拒绝，服务器和账号直接写在 `settings` 里 |
| 悄悄失效的字段 | 对照 `XrayEngineForm` 和 `rebuildOutbound` 写出的每个字段，未知字段 Xray 不报错 | `quicParams.udpHop` 改为 `finalmask.udp` 的 `udphop`（放在第一位）；XHTTP 的 `sessionPlacement`、`sessionKey` 改名为 `sessionIDPlacement`、`sessionIDKey`；WireGuard 的 `domainStrategy` 改由 `targetStrategy` 和 `sockopt.domainStrategy` 表达；`mux` 不再生效 |
| 拒绝启动的节点 | `infra/conf/xray.go` 的 `validateOutboundTransportSecurity`，`shadowsocks.go` 的加密方式 | 公网上没有加密的 VLESS、Trojan；`none`／`plain` 的 Shadowsocks |
| Android 构建 | 上游 `release.yml` 的 Android 参数 | 需要 `-checklinkname=0` |

核对后运行 `TestStockXrayAcceptsEveryOutbound`（设置 `MIMOX_XRAY_BIN`）和 `TestStockProtocols`。
