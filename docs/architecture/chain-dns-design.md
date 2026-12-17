# 链式节点 DNS（D+）实施设计书

> 状态：第五版，**设计定稿**，待 GPT 最终放行。审计通过前不改生产代码。
>
> **定稿规则：** 第五版之后不再改设计书，以后的发现按以下方式处理：
> - 凡是能被"无法静态分析就不生成"（第 4 节第 4 步的白名单）兜住的遗漏，都不改设计书，留到实施审查里处理；
> - 只有兜不住、会让编译器生成错误策略或破坏已有行为的问题，才回到设计书。
>
> - **代码基线：** `feat/native-first-phase3-trim` @ `c607838`（Native-First #74–#79 已叠入）。不以 `main@dd32e17` 为准。
> - **与 main 的差异：**
>   - 在 main 上，注入在执行覆写之前；`hardenRespectRulesDNS` / `appendDoHForPlainUDP` 也还在。
>   - 在基线上，注入已在覆写之后执行（`compiler/compiler.go:239`）；那两个函数已在 Phase 1（`26c68d8`）作为"静默改写 DNS"删除，**本设计不恢复它们**。
> - **证据：** [dns-injection-evidence.md](dns-injection-evidence.md)。
> - **决定来源：** 产品负责人选定 D+，即保留功能、删除隐式决策。
> - **修订记录：** 第 11 节（第二版，对应 GPT 第一轮审计）、第 12 节（第三版，对应第二轮审计）、第 13 节（第四版，对应第三轮审计）、第 14 节（第五版，对应第四轮审计）、第 15 节（第五版增补，对应第五轮审计）、第 16 节（第五版增补二，对应第六轮审计）。

## 1. 目标与边界

一句话：**是否经前置代理解析落地域名，由用户在节点上明确决定；编译器只把这个决定翻译成 Mihomo 原生的 `proxy-server-nameserver-policy`；Mihomo 负责执行。**

要做的：

- 节点上保存一个显式设置：开或关，以及 DoH 上游。
- 编译器去掉三项猜测：
  - 推断"这条链是不是用户建的"（`userChained`）；
  - 比较覆写前后 DNS 是否改过（`dnsOverridden`）；
  - 强制覆盖 DNS（DNSForce）不再有任何特殊处理。
- 冲突按 Mihomo 实际的匹配规则处理：DNS 策略按域名生效，不按节点生效。
- 界面能看到每条生成的策略从哪里来、会影响哪些节点。
- 升级后，没有冲突的已有用户链行为不变。

不做的：

- 不改 Mihomo 和 `go.mod`；不加数据库表或列；不做 DNS 管理器。
- 不动 `defaultDNS`、`ManagedSettings`（DNS / DNSForce / Advanced）、Render 对监听的接管。
- 不恢复 Phase 1 删除的自动补 DoH（`hardenRespectRulesDNS`、`appendDoHForPlainUDP`）。
- 不处理第 10 节列出的相关发现，它们另行立项。

## 2. 依据：Mihomo v1.19.34 的实际行为

| 行为 | 源码 | 对设计的约束 |
|---|---|---|
| TCP 落地经 `dialer-proxy` 拨号时，把域名原样交给前置代理，由前置代理去解析 | `component/proxydialer/proxydialer.go` `DialContext` → `SetRemoteAddress` | 开关只影响"本地解析代理服务器地址"的路径，界面要说明这一点 |
| UDP 拨号和部分协议在本地解析服务器地址：ss/ssr/socks5/hysteria/wireguard 的 `resolveUDPAddr`；hysteria2、tailscale、mieru、ECH 用 `ProxyServerHostResolver` | `adapter/outbound/util.go`、`hysteria2.go:302` 等 | 这些就是开关真正起作用的地方 |
| `proxy-server-nameserver-policy` 非空而 `proxy-server-nameserver` 为空时，拒绝整份配置 | `config/config.go:1458` | 缺 `proxy-server-nameserver` 时只报告原因，不自动补 `system` |
| 策略里的多个上游**并发**查询，第一个被接受的响应胜出；SERVFAIL、REFUSED 不被接受，**NXDOMAIN 会被接受**；全部失败就解析失败 | `dns/util.go:415-444` `batchExchange` | 不能把本地 DNS 放进去当"回退"，否则被污染的假答案最先返回、被采用。这是 Fail-Closed。界面文案要准确（第 5 节） |
| 策略表是有序的（`RawDNS.ProxyServerNameserverPolicy` 为 `orderedmap`）。连续的普通域名键进同一棵域名树，树内**越具体越优先**；`geosite:`、`rule-set:` 各自成段，段与段之间按书写顺序先命中先用 | `config/config.go:246`、`:1340`；`dns/resolver.go:568` `makePolicy`、`:261` `matchPolicy` | 第 4 节第 6 步：只要有不透明键就不生成。没有不透明键时，所有键都在同一棵树里，与键的顺序无关 |
| 上游地址的 `#` 片段按 `&`、`=` 拆分：第一个不含 `=` 的段是代理名，其余是参数 | `config/config.go:1213-1222` | 代理名含 `&`、`=` 时无法表达；用户填的上游不能自带 `#` |
| DoH 的证书默认完整校验。参数 `name-cert-verify=<名字>` 改为用这个名字校验证书链和主机名，**仍是完整校验**，不是跳过；`skip-cert-verify=true` 才跳过 | `dns/doh.go:94-97`、`:400-409`；`component/ca/config.go:106-120` | 自定义上游可以表达"按 IP 连接、按域名校验证书"；编译器永远不写 `skip-cert-verify` |
| DoH 请求时整体替换 URL 的查询串（`RawQuery = "dns=..."`） | `dns/doh.go:218` | 用户填的查询串不会生效，直接拒绝 |

## 3. 节点上的设置

### 3.1 字段

```yaml
x-mimox-chain-dns:
  enabled: true                      # 必填，布尔
  nameservers:                       # 可省略；省略时用默认值
    - url: https://1.1.1.1/dns-query
    - url: https://8.8.8.8/dns-query
    - url: https://203.0.113.7/dns-query
      tls-name: doh.example.net      # 可选：证书上的名字与 IP 不符时填写；只用于校验证书
```

- **默认上游**是 `https://1.1.1.1/dns-query` 和 `https://8.8.8.8/dns-query`。默认值写在编译器里，不写进节点，以后调整默认值不需要迁移数据。这两个服务的证书都含对应的 IP SAN，按 IP 直接完整校验即可；7.2 用测试 CA 验证"IP SAN 校验通过"这条路径，7.3 在真机上验证真实证书。
- **上游校验（第一版），写入时执行（`catalog.CheckChainDNS`）：**
  - `url` 必须是 `https://`；主机必须是 IPv4 或 `[IPv6]` 字面量，可带端口；必须有路径。如果主机写域名，解析这个 DoH 服务器本身就要先用本地 DNS，又回到被污染的老路。
  - `url` 不能有用户信息（`user@`）、查询串（`?`）、片段（`#`）。
  - `tls-name` 可选，必须是合法的 DNS 主机名（不能是 IP，不能有通配符），编译成 `name-cert-verify=<tls-name>`。
  - **`tls-name` 只决定"用哪个名字校验证书"，不改变连接时发出的 SNI，也不改变 HTTP 的 Host**：两者都来自 URL 里的 IP（Go 对 IP 不发 SNI）。所以要求服务器"按域名的 SNI 选证书"或"按 Host 路由"的 DoH 服务，第一版不支持；它们在 E4 那样的测试里会表现为证书校验失败。
  - 1 到 4 个上游。
  - 没有"跳过证书校验"的选项。证书校验失败等同于这个上游不可用，同样不会改用本地 DNS。
- **常量：** `catalog.ChainDNSKey = "x-mimox-chain-dns"`，与 `catalog.FrontProxyKey` 同类。

### 3.2 存放位置与可信来源

**规则：这个设置只存在 `nodes.user_patch` 里，订阅节点和自建节点都一样。`MihomoSpec` 里出现这个键一律不采信。**

理由：

- `compose()` 用 `policy.EffectiveSpec(n)` 把 `MihomoSpec` 和 `UserPatch` 合并成一份（`compiler.go:389`、`policy/engine.go:80`）。合并之后就分不清值从哪里来，所以必须在**合并之前**筛掉来源不可信的部分，不能在 `generate` 阶段再猜。
- `MihomoSpec` 的内容可能来自机场订阅、粘贴的分享链接或 YAML，也就是第三方。`UserPatch` 只由 MimoX 的编辑入口写入，代表用户本人的操作。
- 只认一个位置，就不会有两份设置不一致的问题。

实现：

- **`policy.EffectiveSpec`** 合并前先去掉 `MihomoSpec` 里的 `x-mimox-chain-dns`：**先复制**再删，不能改动调用方的 `n.MihomoSpec`；只去掉这一个键，其余原样保留。编译器经过它，看到的是可信值。节点导出（`exportNode`）用的是 `policy.MergePatch`（`api/nodes.go:272`），**不经过** `EffectiveSpec`，由导出接口自己删除这个键（第 6 节）。`compose()` 发现 `MihomoSpec` 带了这个键时追加一条告警："节点 X 的原始配置自带 x-mimox-chain-dns，已忽略"。
- **唯一的校验入口 `catalog.CheckChainDNS`**：所有写入这个设置的路径都必须先经过它，校验不过就拒绝保存。`CheckNodeSpec` 不认识这个键，`XrayFor` 又会忽略它，两者都**不能**代替这项校验。
- **`policy.CheckPatch`**（编辑路径）：目前只允许补丁写 `x-front-proxy` 这一个保留字段，改为同时允许 `x-mimox-chain-dns`，并调用 `CheckChainDNS`。
- **新建自建节点**（`POST /v1/library/node`，`api/nodes.go:24` 的 `createOwnNode`，即节点编辑器）：请求的 spec 里如果带了这个键，API **在做任何引擎判断（`XrayFor`、`ResyncNode`）之前**把它从 spec 里拆出来，用 `CheckChainDNS` 校验，不合格就拒绝创建（D27）；合格的存进这个节点的 `user_patch`（`insertOwnNode` 增加一个补丁参数）。拆分和校验写成一个函数，与编辑路径共用，不各写一份。新建路径不经过 `CheckPatch`（基线里只做 `CheckNodeSpec`，`api/nodes.go:116`），所以这里必须显式调用。这个入口的内容是用户在 MimoX 编辑器里填的。
- **节点详情**（`POST /v1/nodes/detail`）返回的是原始的 `mihomoSpec` 和 `userPatch` 两份（`api/nodes.go:93-94`），不是合并结果。所以编辑器（`V3NodeDraft`）和详情页读开关时**只从 `userPatch` 读**，`mihomoSpec` 里的这个键一律当作不存在。这样编辑器、详情页、编译预览三处一致。
- **导入**（`ImportOwnNodes`，分享链接或 YAML 粘贴）：内容来自第三方，带了这个键也照样留在 `MihomoSpec` 里，因而不被采信；默认值按 3.3 写入。

### 3.3 默认值、升级与归档

规则：**一个节点成为"用户建立的链"时，如果 `user_patch` 里还没有这个设置，就在同一个事务里写入 `{enabled: true}`。之后这个值只由用户改。**

"用户建立的链"沿用现在 `compiler.go:390` 的三条，只在**写入时**判断，不再每次编译时推断。第 1 条按可信来源收窄：

1. `UserPatch` 里有 `x-front-proxy`，或 `source=user` 且有效 spec 有 `x-front-proxy`；
2. `UserPatch` 里有非空的 `dialer-proxy`；
3. `source=user`，且有效 spec 有 `dialer-proxy`。

**为什么收窄第 1 条：** 现在的第 1 条是"有效 spec 有 `x-front-proxy`"，不看来源。订阅解析不过滤 `x-` 字段（`catalog/refresh_rows.go:117` 的 `prepareNodes` 原样存 spec），生成器又对任何节点展开 `x-front-proxy`（`generator.go:126`）。所以订阅原文里带 `x-front-proxy` 的节点，用户什么也没做，现在也会被注入。这与"订阅不能替用户打开开关"（3.2）冲突，而且订阅刷新不在写入路径里，新刷出来的这类节点在 D+ 下本来就是关，不收窄的话升级前后、刷新前后会不一致。收窄后：

- 这类订阅节点升级后**不再生成**策略。这是有意的行为变化，与 D03 的冲突变化一样写进测试和更新说明；用户在编辑页打开开关即可恢复。
- 用户给订阅节点加的前置（不论 `x-front-proxy` 还是 `dialer-proxy`）、自建节点的前置、归档后的节点，都与现在相同。

在哪里写入：

| 写入路径 | 说明 |
|---|---|
| `SetNodePatch`、`PatchNode` | 编辑节点，包括给订阅节点加前置 |
| `insertOwnNode`（`AddOwnNode`、`ImportOwnNodes`） | 新建或导入自建节点 |
| **`ArchiveNode`**（`catalog/library.go:221`） | 把订阅里已删除的旧节点转为自建节点（`source` 变为 `user`）。转换后按**同样的三条**判断：原始配置或补丁里有 `x-front-proxy` 或 `dialer-proxy` 都算。现在的编译器从这一刻起就会注入，所以归档时写入 `{enabled: true}`，与现在的行为一致。已有设置（含 `false`）不改写。归档不会把 `MihomoSpec` 里来自订阅的该键变为可信（3.2） |
| `OpenStore` 升级 | 对满足条件、又没有这个设置的节点写入。覆盖升级前已归档的节点 |

- **幂等，不需要迁移标记：** 升级之后，所有能让节点满足条件的写入路径都会显式写入这个值，所以"满足条件、却没有设置"只可能是升级前的数据。
- **关闭不会被重新打开：** 用户关掉开关时存的是 `{enabled: false}`，不是删除这个键。
- **订阅刷新**不会使节点满足条件（三条都依赖用户补丁或 `source=user`），所以不写入。

| 节点情况 | 结果 |
|---|---|
| 新建的链（编辑器、API、导入） | 开（写入时显式记下） |
| 升级前用户建立的链 | 开（升级时显式记下）；没有冲突时与现在行为相同（7.1 的 D03） |
| 归档带 `dialer-proxy` 的旧订阅节点 | 开（归档时显式记下），与现在行为相同 |
| 机场订阅原生的 `dialer-proxy` | 不写入，相当于关；与现在相同 |
| 订阅原文自带 `x-front-proxy` 的节点 | 不写入，相当于关；**与现在不同**（现在会注入），见上文 |
| 只靠覆写脚本加上的链 | 不写入，相当于关；脚本可以自己把开关写进节点（见第 4 节） |
| 没有链的节点 | 不写入 |

### 3.4 与 Xray 引擎判断隔离

这个键只给 Mihomo 编译用，不是协议字段，不能影响一个节点能不能用 Xray 跑。

现在的问题（基线 `c607838`）：

- `rebuildOutbound` 对每种协议只接受已知字段（`policy/xray.go` 的 `onlyFields`），多一个 `x-mimox-chain-dns` 就重建失败；
- `changedXrayFields` 只忽略 `name` 和 `udp`（`policy/engine.go:94`），这个键会被当成"Xray 配置改了"；
- `ResyncNode`（`policy/node.go:259`）和 `createOwnNode`（`api/nodes.go:120`）都把合并后的配置直接交给 `XrayFor`。

节点有前置时，`frontProxyField` 先把 Xray 排除，这个键不起作用。会出错的是：

- 用户**去掉前置、开关设置留在补丁里**：本该恢复 Xray，却恢复不了；`UsableEngines` 在编辑器里少列 Xray；用户手动指定 Xray 时保存失败。
- 导入或订阅的原始配置里带了这个键：节点本来能用 Xray，却被判为不能。

修法（三处，不新增别的抽象；全部先复制再删，不改调用方的 map）：

1. `changedXrayFields` 像 `name`、`udp` 一样跳过 `x-mimox-chain-dns`。
2. `XrayFor` 入口先得到一份去掉这个键的配置再判断。`createOwnNode`、`ResyncNode`、`CheckXrayOutbound`，以及节点导入（`ParseNodeImport`，`api/library.go:51`）用的转换函数 `xrayOf`（`api/nodes.go:28`），都经过它。订阅 YAML 解析不派生 Xray 出站（`nativeSubscriptionNode(spec, nil)`，`catalog/subscription.go:168`），分享链接有各自的转换，原始内容也带不进这个键，所以不在这三处之列。
3. `xrayForEdits` 调用 `rebuildOutbound` 之前同样去掉这个键。`UsableEngines`、`DecideEngine` 都经过 `xrayForEdits`，随之正确。

`x-front-proxy` 和其他保留字段的语义与校验不变。

## 4. 编译流程（以 `c607838` 为准）

```
compose（EffectiveSpec：只采信 user_patch 里的 x-mimox-chain-dns）
  → generate（展开 x-front-proxy；节点 spec 带着可信的 x-mimox-chain-dns）
  → [有覆写时] 执行覆写（脚本能读、能改这个键；节点改名时它跟着节点走）
             → finalize
  → hideFronts
  → chainDNS()        ← 替换现在的 injectChainedDNS(dnsOverridden)
  → 从所有代理中删除 x-mimox-chain-dns
  → applyManaged → ExtractPlan → Render
```

`finalize` 只在有覆写时执行（`compiler.go:213-232`），与现在相同。

**为什么让这个键跟着节点穿过覆写：**

- 编译器不需要在覆写前后对照节点 ID。节点改名了，键仍在；节点被删了，键也就没了；覆写改了 `server` 或 `dialer-proxy`，`chainDNS` 读到的就是改后的值。
- 这正好对应证据里的 S11（覆写修改链）、S11b（覆写新加链）、覆写删除链、节点改名。
- 覆写脚本如果要给自己建的链开启解析，可以直接写 `p["x-mimox-chain-dns"] = {enabled: true}`。覆写是用户自己写的，这同样是用户的意图。
- 进入覆写之前，不可信的来源已经在 `compose` 筛掉了，覆写看到的只有用户补丁里的值。

**`chainDNS()` 的步骤：**

1. **收集。** 对最终配置里每个带 `x-mimox-chain-dns` 的代理，逐项检查，不满足时给出该节点的提示并跳过：
   - 设置先经 `catalog.CheckChainDNS` 校验，与写入路径用同一个函数。覆写脚本可以直接写这个键而不经过写入路径，所以编译时必须再校验一次；不合格的设置不进入最终配置，提示"节点 X 的 x-mimox-chain-dns 不合格：原因"；
   - `enabled == true`；
   - 有 `dialer-proxy`；
   - 前置在配置里存在，不是内置项，不是节点自己；
   - 前置名不含 `&`、`=`、`#`、换行；
   - 用 `proxyDependencies`（见下）取出需要解析的落地域名，跳过 IP、单标签名和局域网后缀。一个都没有时，状态为"落地地址都是 IP，无需解析"。落地节点自己"无法静态分析"时（例如带动态 ECH），照常只为它的 `server` 等已知域名生成，其余部分在预览里注明未覆盖。

   **`proxyDependencies(代理)`：** 取代现在的 `proxyHosts`，返回 `{域名列表, 无法分析的原因}`。第 1 步、第 4 步（依赖图）和第 7 步（影响范围）都用这一个函数。它**只认白名单**，不去逐个模拟 Mihomo 各协议的解析行为：

   | 情况 | 结果 |
   |---|---|
   | 协议在白名单内：`ss`、`ssr`、`vmess`、`vless`、`trojan`、`hysteria`、`hysteria2`、`tuic`、`wireguard`、`socks5`、`http`、`snell`、`anytls`、`mieru`、`ssh` | 域名列表 = `server`，WireGuard 另加 `peers[].server` |
   | 类型是 `direct`、`reject`、`dns` 的代理（不连代理服务器） | 没有域名依赖 |
   | 动态 ECH，见下方「ECH 的位置」 | 无法分析：ECH 配置要另外查询域名（`adapter/outbound/ech.go`，查询名可能是 `query-server-name` 或 TLS 的 ServerName，不一定等于 `server`） |
   | `vless` 且 `network: xhttp`，带 `xhttp-opts.download-settings.server` | 这个域名也是依赖：下载连接拨到这里（`adapter/outbound/vless.go:725`，不填时用顶层 `server`）。`network` 不是 `xhttp` 时，`download-settings` 整块不被使用（它只在 `case "xhttp"` 分支里读取，`vless.go:614-741`），**不计入依赖**，也不会为这个域名生成策略 |
   | `hysteria2` 带 `realm-opts.enable: true` | 无法分析：Realm 会解析 `server-url`、`stun-servers` 等其他域名（`adapter/outbound/hysteria2.go`） |
   | `easytier` | 无法分析：它的 DNS 查询（含 TXT、SRV）由运行时决定（`component/easytier/platform.go`）。原版 Mihomo 构建没有 `no_easytier` 标签（`controlplane/upstream-manifest.json` 只有 `-mod=readonly -trimpath`），EasyTier 确实可用 |
   | `tailscale` | 无法分析。原版 Mihomo 构建没有 `with_gvisor`，Tailscale 出站不在当前发行版里；以后启用也自动落在这一行，不会被悄悄放行 |
   | 其他任何协议，包括 Mihomo 以后新增的 | 无法分析 |

   **ECH 的位置。** 「动态 ECH」指一个 `ech-opts` 的 `enable: true` 且 `config` 为空。Mihomo 只在这些位置读取 `ech-opts`：

   | 位置 | 何时会去查询 |
   |---|---|
   | 顶层 `ech-opts`（`vmess`、`vless`、`trojan`、`hysteria`、`hysteria2`、`tuic`、`anytls` 等） | 动态 ECH 时 |
   | `ss` 的 `plugin: v2ray-plugin` 或 `plugin: gost-plugin` 下的 `plugin-opts.ech-opts`（`adapter/outbound/shadowsocks.go:351-394`） | 仅当 `plugin-opts.tls: true` 且为动态 ECH；`tls` 关闭时不初始化 ECH，没有这项依赖 |
   | `vless` 的 `xhttp-opts.download-settings.ech-opts`（`vless.go:737`） | 仅当 `network: xhttp`、下载连接的有效 TLS 为真（`download-settings.tls`，没写时继承顶层 `tls`，`vless.go:727`），且为动态 ECH。有效 TLS 为假时不做 TLS，也就不查询 ECH |

   静态 `config` 存在、或 `enable` 不为 `true` 时，没有这项依赖，照常按 `server` 分析。

   **顶层 `ech-opts` 不看 TLS 是否打开，动态 ECH 一律算。** Mihomo 在建立出站时就解析顶层 `ech-opts`（例如 `vless.go:516`），真正查询发生在 TLS 握手时；各协议何时做 TLS 各不相同（`hysteria2`、`tuic` 总是 TLS，`vless`、`vmess` 看 `tls`，REALITY 另有规则）。逐个协议模拟正是白名单要避免的事。这里多算的后果只是前置闭包「不生成」（安全方向），落地节点只是预览多一条「ECH 查询未覆盖」，不会多生成策略。顶层与下载设置各自独立判断：下载设置写了自己的 `ech-opts`，不影响对顶层的判断。

   **已知但未生效的位置：** 上表的条件不成立时（如 `network` 不是 `xhttp`，或插件 `tls` 关闭），对应位置是「已知、未使用」，直接忽略：既不计入依赖，也不触发下面的兜底。

   **兜底：** 白名单协议的配置里，在上面列出的位置之外，任何一层出现 `ech-opts` 或 `server` 键，都算「无法分析」。检查按路径进行（例如 `xhttp-opts.download-settings.server`、`plugin-opts.ech-opts`），先匹配上表的已知路径，再看剩下的路径，不做全文字符串搜索。这样 Mihomo 现有或以后新增的嵌套位置不会被当成"没有依赖"漏过。

   白名单内协议的已知额外解析只有上面几项（各位置的动态 ECH、VLESS 的下载服务器、Realm）。依据：Mihomo v1.19.34 中所有调用 `ProxyServerHostResolver` 的出站是 `easytier`、`ech`、`hysteria2`（含 Realm）、`mieru`、`tailscale`，以及通用的 `util.go`、`component/dialer`（只解析 `server`）。**每次升级 Mihomo 都要重新列一遍这些调用者**，写进[原版内核契约](upstream-engines.md)的升级检查清单（实施第 6 步）。
2. **按域名聚合**，键是域名，值是 `{前置名, 上游列表, 开启的节点名}`。
3. **同一域名的冲突：**

   | 情况 | 处理 |
   |---|---|
   | 前置相同、上游相同 | 合并成一条，来源列出所有开启的节点 |
   | 前置不同，或上游（含 `tls-name`）不同 | **冲突**：这个域名不生成，提示列出各节点及其前置和上游 |

   现在的实现会把同一域名的多个前置悄悄合并进一条策略（最多 3 个），这一做法取消。
4. **前置依赖与死锁。** 这条策略生效后，解析这个域名要先经前置连上 DoH 上游。如果前置可能用到的节点本身也要解析这个域名，就会形成递归依赖。对每个待生成的域名 D 和它的前置 F，先求 F 的**前置闭包**：

   1. F 是节点：把它放进闭包；它有 `dialer-proxy` 时，沿 `dialer-proxy` 继续。
   2. F 是策略组：遍历 `proxies` 里的所有静态成员，成员是组就递归，是节点就按第 1 条处理。内置项（DIRECT 等）跳过。
   3. 节点的 `proxyDependencies` 报告"无法分析"：**不生成**，提示"前置「F」经由节点 X（协议或功能 Y），它要解析的域名无法静态列出"。
   4. 组带有 `use`（proxy-providers）、`include-all`、`include-all-proxies`、`include-all-providers`，或者用了 `filter` / `exclude-filter` / `exclude-type` 之类会改变成员的字段：成员无法静态列全，**不生成**，提示"前置「F」的成员无法完整列出，不能排除解析死锁"。
   5. 遍历中遇到环：**不生成**，提示前置引用成环。

   然后检查：
   - 闭包里任何节点的 `proxyDependencies` 含 D：**不生成**，提示"前置「F」可能经由节点 X 连接，而 X 本身要解析 D"。
   - **解析依赖：** 只查"闭包里的节点要解析 D"还不够，还要看闭包里节点的服务器域名**由谁解析**，那个解析器可能又经代理依赖 D，或依赖一个本身就解析不出来的环。按下面的规则建一张依赖图：
     - **图的点**有两类：需要解析的**服务器域名**，和需要解析的 **DNS 上游域名**（上游 URL 的主机是域名时）。
     - **服务器域名 X 由谁解析：** 取 `proxy-server-nameserver-policy` 里**所有**能匹配 X 的普通键（包括待生成的项）的上游**合起来**；一个都不匹配就用 `proxy-server-nameserver`。Mihomo 的域名树在多个键同时命中时只用一个（精确优先，其次 `*`，再次 `.`；`+.` 展开为域名本身和 `.` 后缀，`component/trie/domain.go`），这里不去模拟它，而是把所有命中项都算作可能的路径：只会多拦，不会漏检。`controlplane` 不依赖 Mihomo 的 Go 模块，也不为此复制它的匹配代码。走到这一步时，第 6 步已保证已有策略里没有不透明键，所以"哪些键命中"可以静态判断。
     - **DNS 上游域名由谁解析：** 由 `default-nameserver` 解析。Mihomo 要求 `default-nameserver` 的主机是 IP（`config/config.go:1473-1486`），但**允许 `#代理名`**：它经 `parseNameServer` 解析（`:1470`），默认解析器建立连接时按代理名找代理（`dns/util.go:116-138` → `tunnel/dns_dialer.go`）。我们生成的上游都是 IP，不经过这一步；已有策略或 `proxy-server-nameserver` 里用域名写的上游会经过。
     - **解析器的边：** 一个解析器（一组上游）的每个上游：
       - 带 `#代理名`：求这个代理的前置闭包（同上面 1–5），闭包里每个节点的服务器域名都是依赖；
       - 带 `#RULES`：走哪个代理由分流规则决定，**无法静态判断**；
       - 主机是域名：这个上游域名是依赖（由 `default-nameserver` 解析，见上）；
       - 不带代理、代理是内置项（DIRECT 等）：没有边；
       - **上游写法只认白名单：** `udp://`、`tcp://`、`tls://`、`https://`、`quic://`、不带前缀的地址，以及 `system`、`dhcp://`、`rcode://`（后两者不经代理，`rcode` 只合成回答，都没有边）。`easytier://`、`et://`、`tailscale://`、`ts://`（Mihomo 对这几种写法的别名，`config/config.go:1251-1262`）和其他任何写法都算**无法静态判断**。
     - **前置自己的服务器：** D 的前置闭包里节点的服务器域名，同样是 D 的依赖。
     - **判定：** 从每个待生成域名 D 出发，沿依赖走遍能到达的所有点：
       - 走到 D 自己，或走到**任何**环（包括用户原有配置里本来就有、不经过 D 的环，例如 D → E → F → E）：D **不生成**，提示"解析依赖成环"并列出路径和环；
       - 走到无法静态判断的地方（`#RULES`、成员无法列全的组、不存在的代理名）：D **不生成**，提示原因；
       - 一个解析器有多个上游时，Mihomo 并发查询，只要一条路径通就可能解析成功；这里不作这种判断，**任何一条**可达路径有问题就不生成。
     - 从任何待生成域名都走不到的旧环，与这个开关无关，不报告。
5. **DNS 段的前提：**
   - dns 段不存在，或 `enable: false`：不生成，对受影响的节点提示"DNS 已关闭，开关未生效"。
   - `proxy-server-nameserver` 为空：不生成，提示原因，**不补 `system`**。
6. **与已有策略的关系**（沿用 `classifyDNSPolicy`，但改为**完整扫描**所有键：现在遇到第一个匹配的键就返回，结果会随 Go map 的遍历顺序变化。改后一次返回「是否覆盖」「所有不透明键」「所有匹配 D 的普通键」三项，第 4 步的依赖图也用后者）。"已有策略"指最终配置里的全部内容：订阅原文、应用 DNS 设置、高级设置、覆写写进去的都算。编译器不区分来源，DNSForce 因此不需要特殊处理。
   - 已有的 `proxy-server-nameserver-policy` 里有**任何**无法静态判断的键（`geosite:`、`rule-set:`、中间带通配符的键如 `a.*.example.com`、其他不认识的形式）：**不生成**，提示无法判断已有策略是否已覆盖该域名，也无法保证新增的键的匹配位次。这里不对优先级作任何承诺，无论已有键里有没有精确匹配 D 的键。
   - 只有普通键（精确、`+.`、开头的 `*.`、`.`、逗号列表），且其中有键能匹配 D：**不生成**，提示"已有策略覆盖该域名，保留不动"。
   - 只有普通键且都不匹配 D：生成。这时所有键（含新增的）都在 Mihomo 的同一棵域名树里，与键的顺序无关（第 2 节）。
7. **影响范围（DNS 策略按域名生效）。** 对每个会生成的域名，列出最终配置里所有 `proxyDependencies` 含这个域名的代理，**不论它是否开启开关、是否有前置、在哪个组里**。例如一个直连的 Trojan 节点和链式 WireGuard 落地共用 `land.example.com`，这条策略也会让 Trojan 节点的服务器地址经前置解析。
   - 照常生成。这是用户开启的设置，MimoX 不替用户撤回；预览列出全部受影响的节点。
   - 有节点报告「无法分析」时，它要解析的其他域名可能也受影响，预览注明「节点 X 的部分解析无法静态列出」。
   - 配置里有 proxy-providers 时，它们的节点要到运行时才知道，提示"影响范围可能还包括代理集合「P」里的节点，无法静态列出"。
8. **生成：** `<域名>: [<url>#<前置>[&name-cert-verify=<tls-name>], …]`。前置名用现有的 `uriComponent` 编码。只**新增**键，不修改、不删除已有的键。
9. **输出给界面：** `Result.ChainDNS []ChainDNSEntry`，每项包含：
   - 域名、前置、上游、开启的节点、受影响的其他节点、是否有无法列出的代理集合；
   - 状态：生成 / 设置不合格 / 已有策略覆盖 / 冲突 / 死锁或成环 / 前置无法列全 / 依赖无法静态分析 / DNS 关闭 / 缺 `proxy-server-nameserver` / 无法判断已有策略 / 无需解析。

   告警（`Warnings`）照常保留。

**清理：** 删除 `userChained` 推断（`compiler.go:390-392`、`generator.go:123`）、`dnsOverridden` 比较（`compiler.go:212-225`）、`injectChainedDNS` 及其参数。`proxyHosts` 改为 `proxyDependencies`；`classifyDNSPolicy` 改为完整扫描；`uriComponent`、`collectNodeNames` 保留，必要时调整签名。

## 5. 界面（Flutter）

**节点编辑页**（`v3_node_form.dart`）：节点的有效配置有 `dialer-proxy` 或 `x-front-proxy` 时（不论来自订阅原文还是用户补丁），显示"落地域名解析"一节。订阅原文自带 `x-front-proxy`、用户没有设置过的节点，这一节显示开关为关，预览显示"未开启"，代理链本身照常显示。

- **开关：** 文案为"经前置代理解析落地域名"。新建链时默认打开，并显式写入。
- **开关不置灰。** 是否真的需要解析，以编译器的 `proxyDependencies` 结果为准（包括 WireGuard 的 `peers[].server`）。都是 IP 时，预览显示"无需解析"。界面不重复实现一套判断。
- **上游列表：** 显示当前上游，未自定义时显示默认值，可以增删。每项是 URL 加一个可选的"证书名称"。前端做与 `CheckChainDNS` 相同的格式校验，服务端仍以 `CheckChainDNS` 为准。
- **说明文字**（原样，四行）：
  - 开启后，落地服务器的域名经前置代理向上述 DoH 查询。所有上游**同时**查询，采用第一个被接受的回答，**"域名不存在"也算回答**；不是主备切换，也不是多数表决。全部失败时连接失败，**不会**改用本地 DNS。
  - 主要影响 WireGuard、Hysteria2、TUIC 等 UDP/QUIC 落地，以及节点的 UDP 转发；TCP 落地的域名本来就由前置代理解析。
  - 这条设置按**域名**生效：其他节点如果用同一个服务器域名，也会经这个前置解析。
  - 关闭只是不生成这条策略，落地域名交给你现有的 `proxy-server-nameserver` 解析，并不是"强制用本地 DNS"。
- **"证书名称"的说明：** 只在服务商的证书不含这个 IP 时填写，填服务商证书上的域名；证书仍会完整校验。它只用于校验证书，不会作为 SNI 或 Host 发出，所以需要按域名区分服务的 DoH（只认 SNI 或 Host）不能用。
- **开关的读取：** 只从节点详情的 `userPatch` 读；`mihomoSpec` 里自带的这个键不显示、不采信（3.2）。

其他页面：

- **节点详情页：** 显示开关状态和上游。
- **当前配置预览或 DNS 预览：** 按 `Result.ChainDNS` 列出每个域名的状态、开启的节点、受影响的其他节点，以及无法列出的代理集合。冲突、死锁、"已有策略覆盖"要能直接看到，不只出现在告警列表里。
- **`V3NodeDraft`：** `_carry()` 会原样保留表单没有编辑的字段，新增的字段要纳入读回（`fromSpec`）和写出（`applyTo`），走现有的 RFC 7386 补丁。

## 6. 不得泄漏

- **最终 Mihomo 配置：** `chainDNS()` 之后从每个代理删除这个键。新增测试，断言最终配置里没有任何 `x-mimox-chain-dns`。
- **节点分享：**
  - `POST /v1/nodes/export` 的 YAML 目前输出 `policy.MergePatch(MihomoSpec, UserPatch)` 的结果（`api/nodes.go:272-277`），不经过 `EffectiveSpec`。导出接口在合并后**自己**删除 `x-mimox-chain-dns`，不依赖 `EffectiveSpec`。
  - 分享链接本来只写已知字段；这个键会出现在 `LostFields` 里，需要从中排除。
- **其他导出口**（如果有）：做同样的检查，实施时逐个列出这些出口。

## 7. 验收

### 7.1 编译器与 catalog 测试（Go，进 CI）

| 编号 | 内容 |
|---|---|
| D01 | 编辑器、API、导入新建链时，`user_patch` 写入 `{enabled:true}` |
| D02 | `enabled:false` 不生成策略；关闭后重启不会被重新打开 |
| D03 | 升级：升级前的用户链在 `OpenStore` 后得到 `{enabled:true}`；机场原生链不被写入。**没有冲突的旧链**，编译结果与升级前相同（对照现有的 5 个注入测试）。**同域名、不同前置或不同上游**的旧链，按新规则报告冲突、不生成；**订阅原文自带 `x-front-proxy`、用户没动过的节点**不再生成（3.3）。测试明确断言这两项行为变化 |
| D04 | 自定义上游生效，`tls-name` 编译为 `name-cert-verify`；非 https、主机不是 IP、缺路径、带用户信息、带查询串、带 `#`、`tls-name` 非法、0 个或超过 4 个时，在写入时被拒绝；编译结果中从不出现 `skip-cert-verify` |
| D05 | 开启 DNSForce、已有策略覆盖该域名时，不生成并标注"已有策略覆盖"；没有覆盖时照常生成。DNSForce 不再有任何特殊处理 |
| D06 | 高级设置里的 DNS 深合并之后，`chainDNS` 看到的是合并后的结果 |
| D07 / D08 | 已有的精确键、`+.`、`*.`、`.`、逗号列表覆盖该域名时，不生成 |
| D09 | DNS 关闭时提示原因 |
| D10 | 缺 `proxy-server-nameserver` 时提示原因，不补 `system` |
| D11 | 同一域名、不同前置或不同上游时报告冲突、不生成；前置和上游都相同时合并 |
| D12 | `x-front-proxy` 展开后，使用生成的前置名（例如 `落地 · 前置`），编码正确 |
| D13 | 覆写修改链、新加链（脚本同时写入开关）、删除链、改名，都按覆写后的结果生成 |
| D14 | WireGuard：顶层 `server` 是 IP、`peers[].server` 是域名时照样生成；多个 peer 的域名分别处理 |
| D16 | 生成的策略按上游顺序列出，且不包含本地 DNS |
| D17 | 来源可信：订阅节点、导入的自建节点在 `MihomoSpec` 里自带 `enabled:true`，`EffectiveSpec` 看不到、不生成并告警；只有 `user_patch` 里的值生效；编辑器新建时 spec 里的键被移入 `user_patch`；`EffectiveSpec` 不改动传入的 `MihomoSpec`（调用后原 map 仍带这个键） |
| D18 | 最终配置、节点导出的 YAML、分享链接的 `LostFields` 中都没有这个键 |
| D19 | 影响范围：同一域名被以下节点共用时照常生成，并列出它们：关闭开关的链式节点、直连节点、只出现在策略组里的节点；有 proxy-providers 时提示无法列全 |
| D20 | 已有策略里有 `geosite:`、`rule-set:` 或中间带通配符的键（`a.*.example.com`）时不生成，即使同时有精确匹配该域名的键 |
| D21 | `ArchiveNode`：以下四种旧订阅节点归档后，`user_patch` 都写入 `{enabled:true}`，编译结果与升级前的归档节点相同：`MihomoSpec` 有 `x-front-proxy`；`UserPatch` 有 `x-front-proxy`；`MihomoSpec` 有 `dialer-proxy`；`UserPatch` 有 `dialer-proxy`。已有 `{enabled:false}` 不被改写；归档不会采信 `MihomoSpec` 里来自订阅的该键 |
| D22 | 死锁与成环：前置是节点且服务器就是 D；前置是组，某个静态成员的服务器是 D；嵌套组；前置节点自己有 `dialer-proxy`，链上节点的服务器是 D；组用 `use` 或 `include-all` 或 `filter`（无法列全）；前置引用成环；两条待生成的策略互相依赖。以上都不生成并给出对应状态 |
| D23 | 与 Xray 隔离（vless、vmess、trojan、ss、hysteria2、wireguard 各一）：补丁只加 `enabled:true` 或只加 `enabled:false`，`UsableEngines` 和 `DecideEngine` 的结果不变；去掉前置但保留开关设置后，Xray 恢复可用，手动指定 Xray 能保存；原始配置自带这个键的导入节点，引擎判断与不带时相同；编辑器新建带开关的节点能成功创建，引擎判断与不带时相同；有开关设置的节点改其他字段时，Xray 照常重建 |
| D24 | 解析依赖环（第 4 节第 4 步）：D 的前置闭包里节点的域名 E 被已有普通键策略覆盖，那条策略经 `#F2` 依赖到要解析 D 的节点；`proxy-server-nameserver` 自己带 `#代理`，代理闭包里有节点要解析 D；已有策略的 `#代理` 是成员无法列全的组；以上不生成并给出对应状态。对照：已有策略的上游不带代理、或代理是 DIRECT 时照常生成 |
| D25 | `default-nameserver` 参与的依赖：已有策略的上游用域名写，`default-nameserver` 带 `#F3`，F3 闭包里有节点要解析 D：不生成；`default-nameserver` 带 `#RULES`：依赖走到它的 D 不生成；`default-nameserver` 是不带代理的 IP、没有环：照常生成 |
| D26 | 可达的旧环：D → E → F → E（D 不在环上）时 D 不生成；与任何待生成域名无关的旧环不影响生成；一个解析器有两个上游、只有一个上游的路径成环时，D 仍不生成（保守） |
| D27 | `POST /v1/library/node`：开关设置不合格（上游非 https、主机不是 IP、带查询串或 `#`、`tls-name` 非法、数量不对、`enabled` 不是布尔、类型错误）时拒绝创建，什么都不写入；合格时写入 `user_patch`。新建时明确传入 `enabled:false`，存下的仍是 `false`，不被「新建链默认打开」改写 |
| D29 | ECH：前置闭包里有节点带 `ech-opts.enable: true` 而没有静态 `config`（`query-server-name` 与 `server` 不同、或不填）：不生成，状态「依赖无法静态分析」；同样的节点带静态 `config`：照常分析。`ss` 节点用 `v2ray-plugin`、`gost-plugin` 各测一遍：`plugin-opts.tls: true` 且 `plugin-opts.ech-opts` 为动态 ECH 时不生成；带静态 `config`、`enable` 不为 `true`、或 `plugin-opts.tls` 关闭时照常分析。`vless` 的 `xhttp-opts.download-settings`：只在 `network: xhttp` 时生效，其 `server` 计入依赖，其动态 ECH 在下载有效 TLS 为真时不生成（详细用例见第 16 节）。上述位置之外出现 `ech-opts` 或 `server` 时不生成（兜底）。落地节点自己带动态 ECH（含插件里的）：照常为已知域名生成，预览注明「ECH 查询未覆盖」 |
| D30 | Hysteria2 Realm：前置闭包里有 `hysteria2` 节点开了 `realm-opts`：不生成；`realm-opts.enable: false` 或没有：照常分析 |
| D31 | EasyTier 与未知写法：前置闭包里有 `easytier` 节点、`tailscale` 节点、或不在白名单内的协议：不生成并说明协议；依赖图里的解析器有 `easytier://`、`et://`、`tailscale://`、`ts://` 或不认识的上游写法：依赖走到它的 D 不生成，不把它当成普通域名；`system`、`dhcp://`、`rcode://` 上游没有边，照常生成 |
| D32 | 覆写写入的设置：覆写脚本写入不合格的 `x-mimox-chain-dns`（URL 不合格、`tls-name` 非法、类型错误）：该节点不生成，状态「设置不合格」，最终配置里没有这个键；合格时照常生成 |
| D33 | `classifyDNSPolicy` 完整扫描：同时有匹配 D 的普通键和不透明键时，结果是「有不透明键、不生成」，并列出全部匹配的普通键；多次运行结果相同（不依赖 map 顺序）；返回的不透明键和匹配键列表按字典序排序，预览和告警里的顺序稳定 |
| D28 | 多个普通键同时命中：同一个服务器域名同时被精确键、`+.`、`*.`、`.` 命中，各自的上游带不同的 `#代理`，只有其中一个代理的闭包会依赖 D：仍判为依赖 D、不生成（所有命中项合起来查，不漏检） |

Flutter（D15 及界面）：编辑页的开关、上游与证书名称的校验、读回和写出（`V3NodeDraft` 往返），预览中显示来源和影响范围；订阅原文自带 `x-front-proxy` 的节点，编辑页显示"落地域名解析"一节且开关为关；**原始配置自带 `enabled:true`、`userPatch` 里没有设置的节点，编辑页开关显示为关**，保存、重新打开后仍一致；走 `flutter test`。

### 7.2 原版 Mihomo 端到端（Linux CI，全程隔离外联）

用来替代证据阶段"假前置代理只记录不转发"的做法，验证 GPT 指出的未验证路径。**编译器测试不能替代协议的实际运行。**

**环境：**

- **隔离：** 在独立网络命名空间里运行（`sudo unshare --net`，由 root 直接创建，不涉及 Ubuntu 24.04 对非特权用户命名空间的限制），只启用 `lo`，没有外网路由。证据阶段 S04a/S04b 那种意外的公网连接在这里不可能发生。
- **预检先行：** 写 E1–E5 之前，先用一个单独的工作流在 GitHub Ubuntu 运行器上确认：`sudo unshare --net` 能用；命名空间里能启用 `lo` 并加上 `1.1.1.1/32` 等地址；能 `modprobe wireguard` 并创建、删除 WireGuard 接口。预检通过后再验证两个 WireGuard 服务端同时运行、Mihomo 能完成握手和 UDP 往返。预检失败时，改用带 `NET_ADMIN` 的容器网络命名空间或自托管 Linux 运行器；**不得**跳过 E1–E5，也不得退回假前置代理或只检查生成的配置。
- **DoH：** 在命名空间内的 `lo` 上加地址 `1.1.1.1/32`、`8.8.8.8/32`、`198.51.100.7/32`，在其上运行本地 DoH 服务器，证书由测试 CA 签发，通过 `SSL_CERT_FILE` 让 Mihomo 信任：
  - 1.1.1.1、8.8.8.8 的证书含对应的 IP SAN（对应默认上游）；
  - 198.51.100.7 的证书**只含** `doh.test`，不含 IP（对应 `tls-name`）。
  - DoH 把 `land.mimox.test`、`peer-a.mimox.test`、`peer-b.mimox.test` 解析到正确的地址。
- **"被污染的本地 DNS"：** `proxy-server-nameserver` 指向一个 UDP 服务器，它把同样的域名解析到错误地址 `127.0.0.9`，并记录收到的查询。
- **前置代理：** 第二个原版 Mihomo 实例，只有 socks 入站，出站走 DIRECT，真正转发。
- **落地：**
  - **Shadowsocks：** 第三个原版 Mihomo 实例，在 `127.0.0.2` 上提供 ss 入站（含 UDP）。
  - **WireGuard（必做）：** Mihomo 没有 WireGuard 入站，用命名空间内的内核 WireGuard（`ip link add … type wireguard`，配置工具 `wireguard-tools`）。两个接口分别监听 `127.0.0.3`、`127.0.0.4`，对应 `peer-a.mimox.test`、`peer-b.mimox.test`。Mihomo 的 WireGuard 落地用 `peers:` 写两个 peer，各自的 `allowed-ips` 指向各自接口后面的回显服务。
  - **命名空间划分：** 主 Mihomo 实例在命名空间 A；前置、DoH、被污染的 DNS、落地都在命名空间 B。A 只能经一对 veth 访问 B 里前置的 socks 端口和被污染的 DNS（后者用于 E2 和「没有收到查询」的断言），其余地址在 A 里没有路由。
  - **Hysteria2（必做，如 CI 上稳定）：** 第三个实例同时提供 hysteria2 入站（Mihomo 自带，测试 CA 签证书）。
  - 每个落地后面都有 UDP 回显服务器。

**用例：**

| 编号 | 内容 |
|---|---|
| E1 | 开关打开：ss UDP、WireGuard 两个 peer、Hysteria2 各自往返成功；DoH 收到查询；被污染的 DNS 没有收到这些域名的查询。**DoH 确实经过前置：**主实例所在的命名空间 A 到 DoH 地址没有路由，`#前置` 不生效时 DoH 必然失败；同时断言前置实例的 `GET /connections` 里有到 `1.1.1.1:443`（或 `8.8.8.8:443`）的连接，DoH 服务器看到的来源地址在命名空间 B |
| E2 | 开关关闭：落地被解析到 `127.0.0.9`，连接失败；被污染的 DNS 收到了查询 |
| E3 | DoH 不可达（停掉 DoH 服务器）：开关打开时，WireGuard 和 ss 都失败，被污染的 DNS 没有收到查询（Fail-Closed） |
| E4 | 证书名称校验（不是 SNI）：上游 `https://198.51.100.7/dns-query` 加 `tls-name: doh.test` 时成功；不填 `tls-name` 时证书校验失败、连接失败，且被污染的 DNS 没有收到查询。测试 DoH 服务器只有一张证书、不按 SNI 选证书。DoH 服务器记录每次握手的 ClientHello SNI 和每个请求的 HTTP Host，断言 SNI 为空、Host 是 `198.51.100.7`，即 `tls-name` 只改变了证书校验用的名字 |
| E5 | 默认上游：只用默认的 1.1.1.1、8.8.8.8（测试证书含 IP SAN），证书校验通过。这只证明 IP SAN 的校验路径正确，真实公网证书由 7.3 验证 |

这一组测试设为必跑（`MIMOX_REQUIRE_STOCK`），被跳过即判 CI 失败，与 Phase 0–4 的真实引擎测试一致。

### 7.3 真机验收（由你执行）

- **组合：** 机场香港节点做前置，加 WireGuard 或 Hysteria2 落地（落地地址用域名）。
- **分别测开关打开和关闭：** 握手、10 分钟稳定性、DNS 日志（引擎日志里的 `[DNS]` 和 `using <前置>`）。
- **默认上游的真实证书：** 开关打开时连上，说明 1.1.1.1、8.8.8.8 的真实证书校验通过。
- **前置代理访问不到 DoH 上游的情况：** 默认的两个上游是并发查询，只挡住 1.1.1.1 时 8.8.8.8 仍可能成功。所以要么**同时挡住** 1.1.1.1 和 8.8.8.8（例如前置换成一个只放行特定目标的代理），要么把上游改成只有一个再挡住它。确认开关打开时失败，并且界面能看出原因。

## 8. 实施顺序（一个 PR，多个提交）

0. CI 预检：网络命名空间与内核 WireGuard（7.2）。
1. catalog / policy：常量、`CheckChainDNS`（新建与编辑共用的拆分加校验函数）；`EffectiveSpec` 复制后去掉 `MihomoSpec` 里的键；Xray 判断的三处隔离（3.4）；`CheckPatch` 接受新键；所有写入路径（含 `ArchiveNode`）的默认值；`OpenStore` 时的升级写入；编辑器新建时在引擎判断之前把键移入 `user_patch`。
2. compiler：用 `chainDNS()` 替换 `injectChainedDNS`，删除 `userChained` 和 `dnsOverridden`；前置闭包与解析依赖图；影响范围；删除输出中的键；新增 `Result.ChainDNS`。
3. api：节点导出删除这个键；`LostFields` 排除它；把 `Result.ChainDNS` 交给界面。
4. Flutter：编辑页一节、`V3NodeDraft` 读回和写出、详情页、预览。
5. 测试：7.1 进现有 CI；7.2 新增一个 Linux CI 任务。
6. 文档：更新 `docs/architecture/data-contract.md`（新的节点扩展字段及其归属）、`docs/SPEC.md`（用户可见行为），以及[原版内核契约](upstream-engines.md)的升级检查清单：每次升级 Mihomo，重新列出所有调用 `ProxyServerHostResolver` 的出站、所有读取 `ech-opts` 的位置、所有带独立 `server` 的嵌套配置，与 `proxyDependencies` 的白名单核对；同时核对策略组会改变成员的字段（现为 `use`、`include-all`、`include-all-proxies`、`include-all-providers`、`filter`、`exclude-filter`、`exclude-type`），有新增的就加入第 4 节第 4 步「成员无法列全」的名单。

不在这个 PR 里：第 10 节的事项。

## 9. 风险

| 风险 | 处理 |
|---|---|
| 升级写入改了用户数据 | 只在有用户链、又没有设置时写入，写入的值与现在的行为等价（D03、D21） |
| 有冲突的旧链、订阅原文自带 `x-front-proxy` 的节点升级后不再生成策略 | 有意的行为变化（D03、3.3），预览中显示原因，更新说明写明 |
| 开关设置影响 Xray 引擎判断 | 3.4 的三处隔离；D23 |
| 新建链默认打开，而前置代理访问不到 1.1.1.1 | 失败时，界面的预览和说明能看出原因；用户可以关掉或换上游（7.3 验证） |
| 用户把共享域名当成"按节点生效" | 说明文字第三行、第 4 节第 7 步的影响范围、预览 |
| 前置是动态组时不生成，用户觉得开关"没用" | 预览给出原因；用户可改为指定静态成员的组或单个节点 |
| 网络命名空间或内核 WireGuard 在 CI 上不可用 | 实施第 5 步先单独验证可行性；不可行时回来调整方案，不悄悄降级成"假前置代理" |
| Android / OpenWrt 宿主行为不同 | 编译产物相同；两端的真机验收另列（证据文档第 7 节） |

## 10. 相关发现（本设计不处理，另行立项）

1. **DNS 策略键的顺序会丢失。**
   - Mihomo 的策略表是有序的（第 2 节），而 catalog 把订阅的 dns 段存成 `Config`（Go map），输出 YAML 时键按字母顺序排列，原有的书写顺序因此丢失。
   - 同一个域名同时被几个 `geosite:` 或 `rule-set:` 段命中时，结果可能与原版 Mihomo 直接读订阅不同。属于 Native-First 问题（MimoX 改变了订阅的语义）。
   - 需要用重叠的 geosite / rule-set 配置实际验证。D+ 第 4 节第 6 步遇到不透明键就不生成，不依赖这个问题的结论。
2. **节点导出的 YAML 会带出 `x-front-proxy`。** 别的客户端不认识这个字段，导入后会丢失前置。应考虑展开成原生 `dialer-proxy` 再导出，而不是简单丢弃。属于节点分享兼容性问题。

## 11. 第二版修订记录（对应 GPT 第一轮审计）

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1-01 来源在 `EffectiveSpec` 合并后无法区分 | 成立 | 3.2：设置只存 `user_patch`；`EffectiveSpec` 合并前去掉 `MihomoSpec` 里的键；D17 |
| `ArchiveNode` 迁移（裁决第 2 条） | 成立：归档会把 `source` 改为 `user`，现在的编译器随即开始注入 | 3.3 写入路径表；D21 |
| P1-02 DoH 证书校验 | 成立；Mihomo 原生支持 `name-cert-verify`（完整校验，不是跳过） | 第 2 节；3.1 改为 `{url, tls-name}`；D04；E4、E5 |
| P1-03 前置是策略组时的死锁 | 成立；另外补了"两条待生成的策略互相依赖"的情况 | 第 4 节第 4 步；D22 |
| P1-04 WireGuard 真实运行 | 成立；Mihomo 没有 WireGuard 入站，改用命名空间内的内核 WireGuard | 7.2 |
| P1-05 影响范围 | 成立；采用"照常生成并列出全部受影响节点" | 第 4 节第 7 步；说明文字第三行；D19 |
| P2-01 WireGuard 的界面判断 | 成立；改为开关不置灰，以编译器结果为准，避免界面另写一套判断 | 第 5 节；D14 |
| P2-02 NXDOMAIN | 成立 | 第 2 节；说明文字第一行 |
| P2-03 URL 约束 | 成立 | 3.1；D04 |
| P2-04 字段归属 | 成立；统一为只存 `user_patch` | 3.2 |
| P2-05 D03 范围 | 成立 | D03 |
| 不透明键与精确键共存时不承诺优先级 | 成立 | 第 4 节第 6 步；D20 |
| `finalize` 有条件执行 | 成立 | 第 4 节流程图 |
| 键顺序、`x-front-proxy` 导出另行立项 | 同意 | 第 10 节 |

## 12. 第三版修订记录（对应 GPT 第二轮审计）

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1-01 开关字段影响 Xray 引擎判断 | 成立。补充：节点有前置时 Xray 本来就被排除，出错的是"去掉前置、开关设置留下"和"原始配置自带这个键"两种情况。修法只改三处（`changedXrayFields` 跳过、`XrayFor` 入口去掉、`xrayForEdits` 重建前去掉），不另建一套引擎配置 | 3.4；`createOwnNode` 的拆分顺序见 3.2；D23 |
| P2-01 `tls-name` 不是 SNI | 成立 | 3.1；第 5 节；E4 |
| P2-02 已有策略与 `proxy-server-nameserver` 参与的依赖环 | 成立。依赖图改为按"每个域名由哪个解析器解析、解析器经哪个代理"建，只报告经过待生成域名的环 | 第 4 节第 4 步；D24 |
| P2-03 归档用完整的旧链判定 | 成立。补充：旧规则第 1 条不看来源，会把订阅原文自带的 `x-front-proxy` 当成用户的链，与 3.2 冲突；第三版按可信来源收窄第 1 条，并把由此产生的行为变化写进 D03 | 3.3；D03；D21 |
| P2-04 节点详情返回原始数据；入口路由 | 成立。编辑器只从 `userPatch` 读；入口改为 `POST /v1/library/node` | 3.2；第 5 节；Flutter 测试 |
| P2-05 合并前要先复制 | 成立 | 3.2、3.4；D17 |
| CI 预检 | 同意；作为实施第 0 步 | 7.2；第 8 节 |

## 13. 第四版修订记录（对应 GPT 第三轮审计）

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1 `default-nameserver` 能带 `#代理` | 成立，第三版写错了。依赖图加入"DNS 上游域名"这类点，由 `default-nameserver` 解析；它的 `#代理` 求闭包，`#RULES` 视为无法判断 | 第 4 节第 4 步；D25 |
| P1 能走到的旧环 | 成立。改为从 D 出发能走到的任何环都让 D 不生成；多上游不作"有一条通就行"的判断 | 第 4 节第 4 步；D26 |
| P2 新建节点的校验 | 成立。`CheckChainDNS` 为唯一校验入口，新建与编辑共用一个拆分加校验函数 | 3.2；D27 |
| P2 多个普通键同时命中 | 成立。采用"所有命中项合起来"的保守做法，而不是模拟 Mihomo 的域名树：`controlplane` 不依赖 Mihomo 的 Go 模块，合起来只会多拦、不会漏检 | 第 4 节第 4 步；D28 |
| 补充：中间带通配符的键 | 核对时发现：`classifyDNSPolicy` 不认识 `a.*.example.com` 这类键，Mihomo 的域名树却支持。第四版把它算作无法静态判断的键 | 第 4 节第 6 步；D20 |
| 文档：`xrayOf` 的使用范围 | 成立。它只用于节点导入（`ParseNodeImport`） | 3.4 |
| 文档：导出不经过 `EffectiveSpec` | 成立。导出接口自己删除这个键 | 3.2；第 6 节 |
| 订阅原文自带 `x-front-proxy` 时编辑器要显示入口 | 第三版已按有效配置判断，第四版写明并补测试 | 第 5 节；Flutter 测试 |

## 14. 第五版修订记录（对应 GPT 第四轮审计）与定稿

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1 依赖不只来自 `server` | 成立。核对：原版 Mihomo 构建没有 `no_easytier`，EasyTier 可用；Tailscale 需要 `with_gvisor`，不在当前发行版；ECH、Hysteria2 Realm 会解析其他域名。**做法不采用逐个协议提取**，改为白名单：只认清楚的协议和字段，其余一律「无法静态分析、不生成」，以后 Mihomo 新增的协议也自动落入这一类 | 第 4 节第 1、4、7 步的 `proxyDependencies`；D29–D31 |
| DNS 上游的特殊写法 | 成立。上游写法也改为白名单，`easytier://` 和不认识的写法算无法判断 | 第 4 节第 4 步；D31 |
| P2-01 覆写写入的设置未校验 | 成立。编译时用同一个 `CheckChainDNS` 再校验 | 第 4 节第 1 步；D32 |
| P2-02 E1 不能证明经过前置 | 成立。主实例单独放一个命名空间，到 DoH 没有路由；再看前置的 `/connections` 和 DoH 看到的来源地址 | 7.2；E1 |
| P2-03 E4 要证明 SNI 不变 | 成立。DoH 服务器记录 SNI 和 Host 并断言 | E4 |
| P2-04 7.3 的失败场景 | 成立。两个上游同时挡住，或只配一个 | 7.3 |
| P2-05 `classifyDNSPolicy` 完整扫描 | 成立 | 第 4 节第 6 步；D33 |
| D27 补 `enabled:false` | 成立 | D27 |
| 防止再次遗漏 | 每次升级 Mihomo 都要重新核对 `ProxyServerHostResolver` 的调用者，写进原版内核契约的升级检查清单 | 第 8 节第 6 步 |

### 依赖图最终说明

- **点：** 需要解析的服务器域名；需要解析的 DNS 上游域名。
- **服务器域名由谁解析：** `proxy-server-nameserver-policy` 里所有能匹配它的普通键（含待生成项）合起来；都不匹配就用 `proxy-server-nameserver`。
- **DNS 上游域名由谁解析：** `default-nameserver`。
- **边：**
  - 解析器的上游带 `#代理`：这个代理前置闭包里所有节点的 `proxyDependencies`；
  - 解析器的上游主机是域名：这个上游域名；
  - 待生成域名 D：它的前置闭包里所有节点的 `proxyDependencies`。
- **判定：** 从 D 出发走遍所有可达的点，走到 D 自己、走到任何环、或走到「无法静态分析」的地方，D 都不生成。

### 仍然保守、不生成的全部情况

| 情况 | 预览状态 |
|---|---|
| 开关设置不合格（含覆写写入的） | 设置不合格 |
| 同一域名、前置或上游不同 | 冲突 |
| 已有策略已覆盖该域名 | 已有策略覆盖 |
| 已有策略里有 `geosite:`、`rule-set:`、中间带通配符等不透明键 | 无法判断已有策略 |
| DNS 关闭，或缺 `proxy-server-nameserver` | DNS 关闭 / 缺 `proxy-server-nameserver` |
| 前置闭包里的组成员无法列全（`use`、`include-all*`、`filter`、`exclude-*`），或前置引用成环、不存在 | 前置无法列全 / 死锁或成环 |
| 前置闭包里有节点要解析 D | 死锁或成环 |
| 前置闭包里有白名单以外的协议（EasyTier、Tailscale、未知协议），或带动态 ECH、Hysteria2 Realm 的节点 | 依赖无法静态分析 |
| 依赖图中可达 D 自己或任何环 | 死锁或成环 |
| 依赖图中走到 `#RULES`、`easytier://`、不认识的上游写法 | 依赖无法静态分析 |
| 一个解析器多个上游、只有一条路径有问题 | 按有问题处理（不生成） |

### 定稿

设计至此定稿。以后的处理办法见文首的「定稿规则」。实施从第 8 节第 0 步（CI 预检）开始。

## 15. 第五版增补（对应 GPT 第五轮审计）

按文首的定稿规则，这一项属于「兜不住」的情况：`ss`、`vless` 在白名单内，嵌套的 ECH 不会被判为无法分析，编译器可能漏掉一条依赖、生成无法工作的策略。所以回到设计书修订。其他架构决策不变。

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1 `ss` 插件里的动态 ECH | 成立（`shadowsocks.go:351-394`：`v2ray-plugin`、`gost-plugin` 在 `plugin-opts.tls` 打开时解析 `plugin-opts.ech-opts`） | 第 4 节第 1 步「ECH 的位置」；D29 |
| 补充：`vless` 的 XHTTP 下载设置 | 核对 `ech-opts` 的全部读取位置时发现：`xhttp-opts.download-settings` 有自己的 `server` 和 `ech-opts`（`vless.go:720-741`）。前者是一个额外的拨号域名，后者是又一处动态 ECH | 同上；D29 |
| 补充：嵌套位置的兜底 | 为不再逐个追加位置，白名单协议里出现未列出的嵌套 `ech-opts` 或 `server` 时算「无法分析」 | 同上；D29 |
| D31 别名 | 成立：`et://`、`ts://` 是 `easytier://`、`tailscale://` 的别名 | 第 4 节第 4 步；D31 |
| D33 排序稳定 | 成立 | D33 |
| 升级检查加策略组字段 | 成立；同时加入 `ech-opts` 位置和嵌套 `server` | 第 8 节第 6 步 |

D01–D33 的验收意图全部保留，第 11–14 节的历史记录不变，定稿规则不变。

## 16. 第五版增补二（对应 GPT 第六轮审计）

属于定稿规则中「兜不住」的情况：把未使用的 `download-settings.server` 当成落地节点的依赖，会为一个实际不连接的域名生成全局生效的策略。只修激活条件，其他不变。

| 审计项 | 结论 | 修订位置 |
|---|---|---|
| P1 XHTTP 下载设置只在 `network: xhttp` 时生效 | 成立（`vless.go:614-741`） | 第 4 节第 1 步白名单表与「ECH 的位置」；「已知但未生效的位置」；D29 |
| P2 下载 ECH 看有效 TLS | 成立（`vless.go:727`，下载 TLS 继承顶层） | 「ECH 的位置」；D29 |
| 顶层 ECH 是否看 TLS | 核对后**不看**：动态即算。多算只会让前置闭包不生成或落地预览多一条提示，不会多生成策略；逐个协议模拟 TLS 违背白名单原则 | 「ECH 的位置」下的说明；D29 |
| 路径感知检查 | 成立 | 兜底规则 |

D29 补充的用例：

1. `vless`、`network: xhttp`，下载服务器是域名：计入依赖；作为落地节点时为它生成策略。
2. `vless`、`network: ws`，带同样的 `download-settings`：不计入依赖，不为它生成策略，也不触发兜底。
3. `vless`、`network: grpc`，带同样的 `download-settings`：同上。
4. `network: xhttp`，下载有效 TLS 为真、下载 `ech-opts` 为动态：前置闭包里不生成。
5. `network: xhttp`，下载有效 TLS 为假（`download-settings.tls: false`，或没写且顶层 `tls: false`），只有下载 `ech-opts` 是动态：不因它不生成。
6. 顶层 ECH 独立判断：顶层动态 ECH 时，无论下载设置是否覆盖了 ECH、`tls` 是否打开，前置闭包里都不生成；顶层静态 ECH 或未开启时照常分析。
7. 共享域名：未生效的下载服务器域名（`network: ws`）同时是另一个节点的 `server`，并且那个节点没有开开关：不为这个域名新增策略。

D01–D33 的验收意图、第 11–15 节的历史记录和定稿规则都不变。
