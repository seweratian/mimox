# DNS 自动注入：三层证据（原始订阅 · 编译结果 · 原版 Mihomo 运行）

> 本文件只陈述证据，不提出、也不实施任何 DNS 生产代码改动。保留、调整还是删除自动注入，由 GPT 审计后由产品负责人决定。
>
> - 代码基线：`feat/native-first-phase3-trim` @ `c607838`（#74–#79 已叠入）。
> - 引擎：Mihomo v1.19.34，提交 `0455d0d28c4526937380505153e65a843d8612e8`，`vcs.modified=false`；与 `controlplane/upstream-manifest.json` 一致，是项目自己的 Release 构建。
> - 取证程序：`controlplane/adapter/stockengine/dns_evidence_test.go`（构建标签 `dnsevidence`，CI 不运行）。
> - 原始记录：[`dns-evidence/`](dns-evidence/) 下每个场景一个 JSON，临时路径与本机用户名已替换为 `<tmp>`、`<user>`。

## 0. 结论摘要（只陈述事实）

1. **注入只在 Mihomo「本地解析代理服务器域名」时起作用。**
   - TCP 落地节点经 `dialer-proxy` 拨号时，Mihomo 把**域名原样**交给前置代理，由前置代理去解析。所有场景的 TCP 探测里，前置收到的都是 `CONNECT land.mimox.test:8388`，本地 DNS 一次都没被问到。这些连接不使用 `proxy-server-nameserver(-policy)`。
   - 只有本地解析服务器地址的路径会用到它：ss/ssr/socks5/hysteria/wireguard 的 UDP 拨号（`resolveUDPAddr`），以及 hysteria2、tailscale、mieru、ECH 等直接调用 `ProxyServerHostResolver` 的地方。本次运行验证的是 ss 的 UDP 路径。
2. **注入生效时，Mihomo 选择经前置代理去连 1.1.1.1、8.8.8.8 的 DoH 上游，本地 DNS 一次都没收到落地域名的查询**（S03、S05、S08b、S10b、S11）。引擎日志原文：`[TCP] mihomo --> 1.1.1.1:443 using Front`。
   - 证实的范围只到"前置收到 `CONNECT 1.1.1.1:443`"为止：假前置随即拒绝，没有建立隧道，没有 TLS 握手，也没有发出 DoH 请求。
   - DoH 查询成功、之后 UDP 落地连接建立，**都没有验证**。
3. **不注入时**（机场原生链 S02、无 proxy-server-nameserver 的 S07、有 geosite 策略键的 S09、覆写改过 DNS 的 S10a、覆写新加链的 S11b），落地域名由 `proxy-server-nameserver` **在本机直接解析**，不经过前置代理。
4. **注入的策略命中后不回退。** 1.1.1.1、8.8.8.8 都失败时，Mihomo 没有再去问 `proxy-server-nameserver`（S03 本地 DNS 一次也没收到），UDP 连接以 `couldn't find ip` 失败。
5. **「用户显式改了 DNS」的判定口径不一致。**
   - 通过覆写改 DNS 的任一字段（S10a 只加了 `fallback`），注入整段跳过并告警。
   - 通过应用 DNS 设置的「强制覆盖」（DNSForce，S10b）给出的 DNS，同样是用户显式填写的，MimoX 却照常注入，且没有告警。
6. **「谁算用户链式」在覆写之前就确定了。**
   - 覆写脚本给原本没有链的订阅节点加上 `dialer-proxy`（S11b），不注入，也不告警。
   - 覆写脚本修改已有用户链的 server 和 `dialer-proxy`（S11），注入跟随覆写后的新值。
7. **编译结果、交给 Mihomo 的文件、`mihomo -t` 三者一致。**
   - Render 对 DNS 只删除 `dns.listen`；网关模式另会写入 `enable` 和 `listen`。17 个场景里，渲染文件的 dns 段与编译结果逐字段相同，`mihomo -t` 全部通过。
   - 运行时控制器的 `GET /configs` 不返回任何 DNS 字段，所以「运行时的 DNS 配置」无法从接口读回。本文的运行层证据是：交给 Mihomo 的文件、`-t` 结果、实际网络行为、引擎日志。

## 1. 取证方法

每个场景都走产品的真实路径：

- 订阅经 `catalog.CreateLocalYAML` 导入；用户改动用 `SetNodePatch` / `SaveOverride` / `AddOwnNode`。
- 按 `api.Settings.compile` 的同样参数编译：`DefaultManagedSettings`、`scriptjs.Run`、`LibraryPicker: true`；唯一差别是 `MixedPort=0`。
- `stockengine.Adapter.Prepare`（`mihomo -t`）后 `Activate`。

测试用的服务器都在本机：

- **前置 `Front`：** 本地 SOCKS5，记录每个 CONNECT / UDP ASSOCIATE 后拒绝，不向外转发。
- **订阅 DNS：** `default-nameserver`、`nameserver`、`proxy-server-nameserver` 都指向本地 DNS 记录器，它对每个查询回 REFUSED。
- **落地 `Landing`：** `ss`，`server: land.mimox.test`，`udp: true`。
- **TCP 探测：** 控制器对 `Landing` 做延迟测试。
- **UDP 探测：** 经 mixed 端口发起 SOCKS5 UDP ASSOCIATE，发一个包到 192.0.2.53:53，由 `MATCH,Main` 规则送到 `Landing`。

前置记录器和本地 DNS 记录器分两段读取：TCP 探测后读一次，UDP 探测后再读一次。

未触及：系统代理、TUN、开机启动、7890 端口。

**这次取证没有阻断外联，不能保证流量全部留在本机。** 假前置只拦截经过它的请求，Mihomo 直接对外的连接没有被拦：

- S04a、S04b 的引擎日志里有 `223.5.5.5:443 match GeoIP(cn) using DIRECT`，即直接连接了公网 DoH。
- S05、S04a、S04b 使用默认模板 DNS，它的 `nameserver` 是公网 DoH（223.5.5.5、doh.pub），`proxy-server-nameserver` 是 `system`。
- S06 的 DNS 关闭，Mihomo 退回系统解析器，这是一个记录器看不到的出口。

要证明零外联，需要在隔离的网络里重跑并阻断全部出站，方案见 [chain-dns-design.md](chain-dns-design.md) 第 7.2 节。

**取证程序不是自动验收测试。** 它要设置 `MIMOX_DNS_EVIDENCE_OUT` 才运行；遇到准备或启动失败时，只把错误写进记录，测试照样通过。本次 17 份记录都没有这类失败（GPT 也独立核对过），但这 17 个场景不能计入 CI 的自动验收。

## 2. 第一层：原始订阅与 Catalog

| 来源 | 字段 | 进入编译器的方式 |
|---|---|---|
| 订阅 `dns:` 段 | 全部字段 | `ParseSubscription` 原样存进 `profiles.base_extra_json`（`Snapshot.Profile.BaseExtra["dns"]`）。所有场景里 `catalogBaseDNS == sourceDNS`。 |
| 订阅 `proxies[].dialer-proxy` | 机场原生链 | 存在 `nodes.mihomo_spec`，`source=subscription`。 |
| 用户节点补丁 | `UserPatch["dialer-proxy"]` | `nodes.user_patch`（S03）。 |
| 用户自建节点 | `dialer-proxy` 或内嵌 `x-front-proxy` | 节点库 `source=user`（S04a、S04b）。 |
| 应用 DNS 设置 | `ManagedSettings.DNS` / `DNSForce` | 偏好 `dns.yaml`（`api/settings.go:168`）。 |
| 高级设置 | `ManagedSettings.Advanced` | 深合并进最终配置；`dns` 不在 `managedKeys` 中，所以高级设置里的 `dns` 键会深合并进 DNS 段（只读了源码路径，未运行验证）。 |
| 覆写 | yaml_merge / visual / script | `overrides` 表，编译时执行。 |

真实机场样例 S00（`01_yukihasu_sanitized.yaml`）：订阅自带完整 dns（`respect-rules`、`proxy-server-nameserver`、`nameserver-policy`、`fallback-filter`），没有链。编译结果与订阅原文逐字段相同，`mihomo -t` 通过。

## 3. 第二层：编译器的 DNS 链路（源码，`c607838`）

按执行顺序：

1. **底稿**（`compiler/generator.go:165-177`）：
   - 订阅有 `dns`、且没开 DNSForce：用订阅的 dns，原样保留。
   - 订阅没有 `dns`，或开了 DNSForce：用 `ManagedSettings.DNS`。它为空时用 `defaultDNS(ipv6)`（`compiler/dns.go:25`），其中 `proxy-server-nameserver: [system]`、`respect-rules: true`、fallback 为 1.1.1.1 / 8.8.8.8 的 DoH。
   - DNSForce 时会先删除订阅里的 `dns` 键，包括大小写变体。
2. **高级设置深合并**（`generator.go:196` 的 `mergeMaps(cfg, withoutManaged(m.Advanced))`）。
3. **覆写**（`compiler/compiler.go:212-231`）：
   - 执行前后各复制一份 dns 并比较：`dnsOverridden = !sameConfig(before, after)`。
   - 任何字段有差异都算「用户改了 DNS」。覆写写入与原值相同的内容不算改动（S10a 的第一版取证就是这样，已修正场景重跑）。
4. **前置隐藏**（`hideFronts`），与 DNS 无关。
5. **`injectChainedDNS(dnsOverridden)`**（`compiler/dns.go:167`），在覆写之后、只运行一次。执行条件全部满足才注入：
   - 至少一个「用户链式」节点。判定在编译开始时、覆写之前（`compiler.go:390-392`），满足任一即可：
     - 节点带内嵌 `x-front-proxy`；
     - `UserPatch["dialer-proxy"]` 非空；
     - `source=user` 且 spec 带 `dialer-proxy`。
   - dns 段存在，且 `enable != false`。
   - 该节点的 `dialer-proxy` 指向配置里存在的代理或组，不是内置项、不是自己，名字里不含 `&`、`=`、换行（Mihomo 解析 `#` 片段时会按 `&` `=` 拆分）。
   - 落地域名不是 IP、不是单标签、不是 `.local` `.lan` `.localdomain` `.home.arpa`，也没有被任何非链式节点同时使用（避免引导死锁）。
   - 现有 `proxy-server-nameserver-policy` 没有覆盖它。由 `classifyDNSPolicy` 判断：只识别精确域名、`+.`、`*.`、`.` 后缀；键里含 `:`（geosite:、rule-set: 等）或其他通配符一律视为无法判定，跳过并告警 ChainedDNSConflict。
   - `dnsOverridden == false`，否则跳过并告警。
   - `proxy-server-nameserver` 非空，否则跳过并告警。Mihomo 在 policy 非空而 proxy-server-nameserver 为空时会拒绝整份配置（`config/config.go:1458`）。旧实现在这里静默补 `system`，Phase 1 改成了告警。
   - 写入内容：`<域名>: [https://1.1.1.1/dns-query#<前置>（最多 3 个前置各一条）, https://8.8.8.8/dns-query#<第一个前置>]`，只增加键，不修改已有的键。
6. **托管覆盖**（`applyManaged`），不碰 dns。
7. **Render**（`adapter/shared/render.go:227`）：删除 `dns.listen`；网关 DNS 重定向时写入 `enable: true` 和 `listen`（`render.go:511`）。

结果和计划的一致性：17 个场景里，`Result.Config["dns"]` 与交给 Mihomo 的 `mihomo.yaml` 的 dns 段相同（`renderedDNS == compiled`）。

**固定使用 Cloudflare / Google 的理由：** 来自最初的 Dart 实现（`95eb2eb`，2026-12-01），原注释的意思是：经前置代理用境外 DoH 解析链式落地域名，避免本地 DNS 污染导致落地节点不可用。使用 IP 形式的 DoH 地址，可以避免引导解析再去依赖 DNS。仓库里没有其他书面理由，也没有可配置项。

## 4. 第三层：原版 Mihomo 运行

| 场景 | 编译后 proxy-server-nameserver-policy | 告警 | mihomo -t | TCP 探测：前置收到 / 本地 DNS 收到 | UDP 探测：前置收到 / 本地 DNS 收到 |
|---|---|---|---|---|---|
| S00 真实机场样例 01_yukihasu_sanitized（无链式） | 无 | — | 通过 | 未运行（样例服务器是真实地址） | 未运行 |
| S01 普通机场订阅，无链式代理 | 无 | — | 通过 | — / land.mimox.test×4 | — / land.mimox.test×10 |
| S02 机场原生 dialer-proxy | 无 | — | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×12 |
| S03 用户修改 dialer-proxy（节点补丁） | `land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT land.mimox.test:8388×1 / — | CONNECT 1.1.1.1:443×8、CONNECT 8.8.8.8:443×8 / — |
| S04a 用户创建的链式节点：节点库自有节点 dialer-proxy 指向另一自有节点 | `land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT land.mimox.test:8388×4、CONNECT www.gstatic.com:443×2 / — | CONNECT land.mimox.test:8388×4 / — |
| S04b 用户创建的链式节点：节点库自有节点内嵌前置（x-front-proxy） | `land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Landing%20%C2%B7%20%E5%89%8D%E7%BD%AE`） | — | 通过 | CONNECT land.mimox.test:8388×4 / — | CONNECT land.mimox.test:8388×4 / — |
| S05 原始订阅没有 DNS（用户链式） | `land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT land.mimox.test:8388×1 / — | CONNECT 1.1.1.1:443×4、CONNECT 8.8.8.8:443×4、CONNECT land.mimox.test:8388×8 / — |
| S06 原始订阅 DNS 禁用（用户链式） | 无 | — | 通过 | CONNECT land.mimox.test:8388×1 / — | — / — |
| S07 原始 DNS 没有 proxy-server-nameserver（用户链式） | 无 | ChainedDNSConflict：无 proxy-server-nameserver | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×6 |
| S08 已有精确域名与通配符策略（用户链式） | `+.mimox.test` → 1 个（订阅原有）、`exact.example.test` → 1 个（订阅原有） | — | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×10 |
| S08b 已有策略只覆盖别的域名（用户链式） | `exact.example.test` → 1 个（订阅原有）、`land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT land.mimox.test:8388×1 / — | CONNECT 1.1.1.1:443×8、CONNECT 8.8.8.8:443×8 / — |
| S09 存在 geosite 策略（无法静态判断，用户链式） | `geosite:cn` → 1 个（订阅原有） | ChainedDNSConflict：无法判定的策略键 | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×8 |
| S10a 用户覆写显式修改 DNS（yaml_merge，用户链式） | 无 | ChainedDNSConflict：覆写改了 DNS | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×8 |
| S10b 应用 DNS 设置强制覆盖（DNSForce，用户链式） | `land.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT land.mimox.test:8388×1 / — | CONNECT 8.8.8.8:443×4、CONNECT 1.1.1.1:443×4 / land.mimox.test×2 |
| S11 覆写脚本改节点 server 与 dialer-proxy | `moved.mimox.test` → 2 个（MimoX 注入：1.1.1.1, 8.8.8.8 经 `Front`） | — | 通过 | CONNECT moved.mimox.test:8388×1 / — | CONNECT 1.1.1.1:443×8、CONNECT 8.8.8.8:443×8 / — |
| S11b 覆写脚本给未链式的订阅节点加 dialer-proxy | 无 | — | 通过 | CONNECT land.mimox.test:8388×1 / — | — / land.mimox.test×8 |
| S12 覆写脚本删除前置代理 | 无 | — | 通过 | — / land.mimox.test×4 | — / land.mimox.test×10 |

读表说明：

- **TCP 一列：** 前置收到的是落地**域名**，说明 TCP 链由前置代理远端解析。S01、S12 没有链，落地域名由本地 DNS 解析。
- **UDP 一列：**
  - 有注入时，前置收到发往 1.1.1.1、8.8.8.8 的 CONNECT，即 DoH 经前置发出；本地 DNS 收不到查询。
  - 无注入时，本地 DNS 收到落地域名的查询，即本机直接解析。
- **S10b 的 `land.mimox.test×2`：** 来自 UDP 探测之后对控制器 `/dns/query` 的调用。它走主解析器，与 proxy-server 解析无关。
- **S04a / S04b：** 节点库用模板规则，UDP 探测包没有落到 `Landing`，前置没有收到 DoH 连接。这两个场景的注入只在编译层得到证实，运行时"经前置去连 DoH 上游"这一步由同一机制的 S03、S05 证实。

## 5. 字段对照（订阅自带 dns、未开 DNSForce 时）

| 字段 | 原始值 | 编译后 | 是否变化 | 原因 / 负责模块 | 是否 MimoX 自动注入 |
|---|---|---|---|---|---|
| enable、ipv6、enhanced-mode、fake-ip-range、fake-ip-filter(-mode)、respect-rules | 订阅值 | 订阅值 | 否（除非覆写或高级设置） | — | 否 |
| default-nameserver、nameserver、fallback、fallback-filter、nameserver-policy、direct-nameserver | 订阅值 | 订阅值 | 否（除非覆写或高级设置） | — | 否 |
| proxy-server-nameserver | 订阅值 | 订阅值 | 否 | 缺失时只告警，不补值（Phase 1 起） | 否 |
| proxy-server-nameserver-policy | 订阅值或缺失 | 订阅值加上链式落地域名键 | 满足第 3 节条件时变化 | `injectChainedDNS` | **是** |
| listen | 订阅值 | 删除；网关模式改为 `0.0.0.0:<端口>` | 是 | Render | 是（运行需要） |

订阅没有 dns 或开了 DNSForce 时，整段换成应用设置或默认模板（第 3 节第 1 步），注入照常作用在换上去的这一段上（S05、S10b）。

## 6. 现有测试覆盖

| 测试 | 覆盖 |
|---|---|
| `TestEmbeddedFrontProxyExpandsAndChainsDNS` | 内嵌前置展开并注入 |
| `TestChainedDNSIgnoresAirportNativeDialerProxy` | 机场原生链不注入 |
| `TestChainedDNSRespectsWildcardPolicyAndReportsConflictWithoutProxyServerNameserver` | 通配符已覆盖；缺 proxy-server-nameserver 时告警 |
| `TestAddOwnNodeDirectDialerProxyGetsChainedDNS` | 自建节点 `dialer-proxy` 注入 |
| `TestChainedDNSConservativeConflictOnOpaquePolicyKeys` | geosite / rule-set 键跳过并告警 |
| `TestChainedDNSRunsOncePostOverrideAndHonorsUserDNSOverride` | 覆写改了 server / dialer 后跟随；覆写改了 DNS 时不注入 |
| `TestSubscriptionDNSVerbatimNoAutoDoH` | 订阅 DNS 原样保留，不自动补 DoH |
| `adapter/shared/render` 相关测试、`TestGatewayDNSNeedsProfileNameservers` | Render 和网关对 dns 的改动 |

没有的：

- 原版 Mihomo 下链式 DNS 的运行时测试（本次取证程序之前没有）；
- DNSForce 与注入的交互；
- 覆写新加链（S11b）；
- 高级设置里的 dns 深合并。

## 7. 未验证事项

- **DoH 成功的路径：** 前置是假的，收到 `CONNECT` 后就拒绝，没有隧道、没有 TLS、没有 DoH 请求。「DoH 查询成功」「解析成功后 UDP 落地连接建立」「代理链完整建立到落地」都没有验证，只证实到前置收到请求为止。
- **真实污染环境：** 没有在被污染的网络里对比过有无注入的成功率。
- **落地协议：** 只跑了 ss（TCP + UDP）。hysteria2、tuic、wireguard、tailscale 等按源码会走 `ProxyServerHostResolver`，没有运行验证。
- **S04a / S04b 的运行时 UDP 路径**（见第 4 节）。
- **S06**（DNS 关闭）时，Mihomo 用系统解析器解析代理服务器域名，记录器看不到。
- **其他宿主：** Android（`androidhost`）、OpenWrt 宿主没有验证；本次只覆盖桌面 stockengine。
- **高级设置**里的 `dns` 深合并只读了源码，它与 DNSForce 组合时的结果也没有运行验证。
- **设置的持久化链路：** S10b 是直接构造 `ManagedSettings` 传给编译器的，只证实了编译器收到设置之后的行为。设置接口写入 `settings.json`、重启后读回、经 API 更新这几步都没有验证。
- **网关模式**与注入的组合没有验证。
- **外联：** 本次没有阻断外联（见第 1 节）。
- **缓存与时序：** IPv6、DNS 缓存、并发下的行为未测。

## 8. 现状评价

**优点**

- 范围收得很窄：只处理用户自己建立的链，机场原生链不动；只增加键，不改已有的键。
- 无法判断时保守跳过，并给出可读的告警（S07、S09、S10a）。
- 执行时机正确：在覆写之后运行一次，覆写改过的 server 和 dialer 能被跟随（S11）。
- 编译、渲染、`-t` 三者一致，没有隐藏的二次改写。

**缺陷与架构风险**

1. **作用面与实际需要不完全对应。** TCP 链用不到注入，但注入是按节点、不按协议写入的。它主要影响 UDP / QUIC 类落地节点，以及 TCP 节点的 UDP 转发。
2. **固定使用两家境外 DoH，且不可配置。** 命中策略后不回退。前置代理到不了 1.1.1.1、8.8.8.8 时，这个落地节点的 UDP 必定失败；而不注入时，它本可以用订阅自己的 proxy-server-nameserver 解析。
3. **用户显式 DNS 的口径不一致。** 覆写改 DNS 时跳过注入；DNSForce 时照常注入，而且没有告警（S10a 对比 S10b）。
4. **用户链式的判定早于覆写**（S11b 对比 S11），通过覆写建立的链得不到注入，也没有提示。
5. **DNS 段的写入者多：** 订阅、应用 DNS 设置、默认模板、高级设置深合并、覆写、注入、Render、网关。界面能说明「最终 DNS 由谁决定」的地方只有告警文本。

## 9. 保留 / 调整 / 删除的利弊

| 选项 | 利 | 弊 |
|---|---|---|
| **保留现状** | 证实了预期的 DNS 拨号路径被选中（S03：Mihomo 经前置去连 DoH 上游）；在污染环境里能否真正解决问题尚未验证；改动为零 | 第 8 节的问题 3、4 继续存在；固定 DoH 不回退；DNSForce 下静默修改用户填写的 DNS |
| **调整**（不在本阶段实施，只列方向） | 可以逐条消除不一致：DNSForce 与覆写同口径；按落地协议决定是否需要；可配置或关闭；覆写后的链也能识别；告警进入界面 | 每多一个条件就多一个 MimoX 自己的规则，离「原版 Mihomo 怎么写就怎么跑」更远；需要新测试，并在其他宿主上验收 |
| **删除** | 最符合 Native-First：DNS 完全由订阅或用户的配置决定，没有隐式写入；少一个模块，少 3 条告警分支 | 用户自建的 UDP / QUIC 链（例如 WireGuard、hysteria2 落地），其域名将由本机 proxy-server-nameserver 解析；本地 DNS 被污染时会连不上。用户需要自己通过覆写或 DNS 设置写 policy。需要给出迁移说明，并处理已经依赖注入的用户 |

需要决策的问题：

1. 是否保留自动注入。
2. 如果保留，DNSForce 是否与覆写同口径（跳过，或照常注入并告警）。
3. 固定的 DoH 上游是否需要可配置，或是否需要回退。
4. 通过覆写建立的链是否也要识别。
