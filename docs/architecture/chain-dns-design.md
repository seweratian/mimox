# 链式节点 DNS（D+）实施设计书

> 状态：设计稿，待 GPT 审计。审计通过前不改生产代码。
>
> - **代码基线：** `feat/native-first-phase3-trim` @ `c607838`（Native-First #74–#79 已叠入）。不以 `main@dd32e17` 为准。
> - **与 main 的差异：**
>   - 在 main 上，注入在执行覆写之前；`hardenRespectRulesDNS` / `appendDoHForPlainUDP` 也还在。
>   - 在基线上，注入已在覆写之后执行（`compiler/compiler.go:239`）；那两个函数已在 Phase 1（`26c68d8`）作为"静默改写 DNS"删除，**本设计不恢复它们**。
> - **证据：** [dns-injection-evidence.md](dns-injection-evidence.md)。
> - **决定来源：** 产品负责人选定 D+，即保留功能、删除隐式决策。

## 1. 目标与边界

一句话：**是否经前置代理解析落地域名，由用户在节点上明确决定；编译器只把这个决定翻译成 Mihomo 原生的 `proxy-server-nameserver-policy`；Mihomo 负责执行。**

要做的：

- 节点上保存一个显式设置：开或关，以及 DoH 上游。
- 编译器去掉三项猜测：
  - 推断"这条链是不是用户建的"（`userChained`）；
  - 比较覆写前后 DNS 是否改过（`dnsOverridden`）；
  - 强制覆盖 DNS（DNSForce）不再有任何特殊处理。
- 冲突按 Mihomo 实际的匹配规则处理：DNS 策略按域名生效，不按节点生效。
- 界面能看到每条生成的策略从哪里来。
- 升级后，已有的用户链行为不变。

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
| 策略里的多个上游**并发**查询，谁先给出有效答案用谁；全部失败就解析失败 | `dns/util.go:415` `batchExchange` | 不能把本地 DNS 放进去当"回退"，否则被污染的假答案最先返回、被采用。这是 Fail-Closed |
| 策略键：连续的普通域名键进同一棵域名树，**越具体越优先**；`geosite:`、`rule-set:` 按书写顺序成段匹配，先命中先用；键里的逗号会拆成多个键 | `dns/resolver.go:568` `makePolicy`、`config/config.go:1340` | 普通键：精确键会压过用户的 `+.` 通配，所以用户已覆盖时不能再写。geosite / rule-set：不加载数据无法判断是否覆盖，保守跳过 |
| 上游地址的 `#` 片段按 `&`、`=` 拆分，第一个不含 `=` 的段是代理名 | `config/config.go:1213-1222` | 代理名含 `&` 或 `=` 时无法表达；用户填的上游不能自带 `#` |

## 3. 节点上的设置

### 3.1 字段

```yaml
x-mimox-chain-dns:
  enabled: true                      # 必填，布尔
  nameservers:                       # 可省略；省略时用默认值
    - https://1.1.1.1/dns-query
    - https://8.8.8.8/dns-query
```

- **默认上游**是 `https://1.1.1.1/dns-query` 和 `https://8.8.8.8/dns-query`。默认值写在编译器里，不写进节点，以后调整默认值不需要迁移数据。
- **上游校验（第一版）：**
  - 只接受 `https://`；
  - 主机必须是 IP 字面量。如果写域名，解析这个 DoH 服务器本身就要先用本地 DNS，又回到被污染的老路；
  - 不允许带 `#` 片段（编译器会自动追加 `#前置名`）；
  - 1 到 4 个。
- **常量与校验函数：** 常量 `catalog.ChainDNSKey = "x-mimox-chain-dns"`，与 `catalog.FrontProxyKey` 同类。校验函数 `catalog.CheckChainDNS`。

### 3.2 存在哪里、谁说了算

| 节点 | 设置存放处 | 编译器是否采信 |
|---|---|---|
| 订阅节点（`source=subscription`） | `nodes.user_patch` | 只采信 `UserPatch` 里的值。订阅原文 `MihomoSpec` 里如果带了这个键，**不采信**，编译时删除并告警："订阅自带的 x-mimox-chain-dns 已忽略"。订阅不能替用户开这个开关 |
| 自建节点（`source=user`） | 有效 spec（`MergePatch(MihomoSpec, UserPatch)`） | 采信，因为自建节点的 spec 本来就是用户写的 |

写入口改动：

- `policy.CheckPatch` 目前只允许补丁写 `x-front-proxy` 这一个保留字段，改为同时允许 `x-mimox-chain-dns`，并调用 `CheckChainDNS`。
- 自建节点的 spec 校验（`CheckNodeSpec`）同样接受并校验这个键。

### 3.3 默认值与升级

规则：**一个节点得到"用户建立的链"时，如果没有显式设置，就写入 `{enabled: true}`。之后这个值只由用户改。**

"用户建立的链"的认定沿用现在 `compiler.go:390` 的三条，只在**写入时**判断一次，不再每次编译时推断：

1. 有效 spec 有 `x-front-proxy`；
2. `UserPatch` 里有非空的 `dialer-proxy`；
3. `source=user`，且有效 spec 有 `dialer-proxy`。

在哪里写入：

- **写入路径：** catalog 层的 `SetNodePatch`、`PatchNode`、`insertOwnNode`（覆盖 `AddOwnNode` 和 `ImportOwnNodes`）。补丁或新节点满足上述条件、又没带 `x-mimox-chain-dns` 时，在同一个事务里补上 `{enabled: true}`。界面、API、mimoxctl 都走这几条路径。
- **升级：** `OpenStore` 时，在一个事务里对满足条件、又没有这个键的节点写入 `{enabled: true}`。订阅节点写进 `user_patch`；自建节点写进 `user_patch`，与 3.2 一致，读取时 MergePatch 会合进去。

这样做是幂等的，不需要迁移标记：升级之后，所有建立链的写入路径都会显式写这个值，所以"有用户链、却没有设置"只可能是升级前的数据。用户关掉开关时存的是 `{enabled: false}`，而不是删除这个键，所以下次启动不会被重新打开。

| 节点情况 | 结果 |
|---|---|
| 新建的链（界面、API、导入） | 开（写入时显式记下） |
| 升级前用户建立的链 | 开（升级时显式记下），与现在的行为相同 |
| 机场订阅原生的 `dialer-proxy` | 不写入，相当于关；与现在相同 |
| 只靠覆写脚本加上的链 | 不写入，相当于关；脚本可以自己把开关写进节点（见第 4 节） |
| 没有链的节点 | 不写入 |

## 4. 编译流程（以 `c607838` 为准）

```
compose → generate（展开 x-front-proxy；节点 spec 带着 x-mimox-chain-dns）
        → 执行覆写（脚本能读、能改这个键；节点改名时它跟着节点走）
        → finalize → hideFronts
        → chainDNS()        ← 替换现在的 injectChainedDNS(dnsOverridden)
        → 从所有代理中删除 x-mimox-chain-dns
        → applyManaged → ExtractPlan → Render
```

**为什么让这个键跟着节点穿过覆写：**

- 编译器不需要在覆写前后对照节点 ID。节点改名了，键仍在；节点被删了，键也就没了；覆写改了 `server` 或 `dialer-proxy`，`chainDNS` 读到的就是改后的值。
- 这正好对应证据里的 S11（覆写修改链）、S11b（覆写新加链）、覆写删除链、节点改名。
- 覆写脚本如果要给自己建的链开启解析，可以直接写 `p["x-mimox-chain-dns"] = {enabled: true}`。这同样是用户写下的意图。

**订阅原文带的键**（3.2）在 `generate` 阶段就删除并告警，不会进入覆写。

**`chainDNS()` 的步骤：**

1. **收集。** 对最终配置里每个 `x-mimox-chain-dns.enabled == true` 的代理，逐项检查，不满足时给出该节点的提示并跳过：
   - 有 `dialer-proxy`；
   - 前置在配置里存在，且不是内置项、不是节点自己；
   - 前置名不含 `&`、`=`、换行；
   - 用 `proxyHosts` 取出落地域名：`server` 加上 WireGuard 的 `peers[].server`；跳过 IP、单标签名和局域网后缀。
2. **按域名聚合**，键是域名，值是 `{前置名, 上游列表, 节点名列表}`。
3. **冲突判断（按域名）：**

   | 情况 | 处理 |
   |---|---|
   | 同一域名，前置相同、上游相同 | 合并成一条，来源列出所有节点 |
   | 同一域名，前置不同，或上游不同 | **冲突**：这个域名不生成策略，提示列出各节点及其前置和上游 |
   | 同一域名还被没开开关的节点用着 | 照常生成，并提示"这条策略按域名生效，也会作用于节点 X" |
   | 落地域名正好是它的前置（或前置链上某个节点）自己的服务器 | 不生成，提示"会形成解析死锁" |

   现在的实现会把同一域名的多个前置悄悄合并进一条策略（最多 3 个），这一做法取消。
4. **DNS 段的前提：**
   - dns 段不存在，或 `enable: false`：不生成，对受影响的节点提示"DNS 已关闭，开关未生效"。
   - `proxy-server-nameserver` 为空：不生成，提示原因，**不补 `system`**。
5. **与用户已有策略的关系：** 沿用 `classifyDNSPolicy`。
   - 普通键（精确、`+.`、`*.`、`.`、逗号列表）已覆盖这个域名：以用户写的为准，不生成，提示"用户策略优先"。
   - 有 `geosite:`、`rule-set:` 或其他无法静态判断的键：不生成，提示无法判断，请用户自己写策略或调整。
   - "用户已有策略"包括订阅原文、应用 DNS 设置、高级设置、覆写写进去的所有内容。编译器不区分它们来自哪里，只看最终配置里写了什么。DNSForce 因此不再需要特殊处理。
6. **生成：** `<域名>: [<上游1>#<前置>, <上游2>#<前置>, …]`。前置名用现有的 `uriComponent` 编码。只**新增**键，不修改、不删除已有的键。
7. **输出给界面：** `Result.ChainDNS []ChainDNSEntry`，每项包含：
   - 域名、前置、上游、节点名；
   - 状态：生成 / 用户策略优先 / 冲突 / DNS 关闭 / 缺 `proxy-server-nameserver` / 无法判断 / 死锁。

   告警（`Warnings`）照常保留。

**清理：** 删除 `userChained` 推断（`compiler.go:390-392`、`generator.go:123`）、`dnsOverridden` 比较（`compiler.go:212-225`）、`injectChainedDNS` 及其参数。`proxyHosts`、`classifyDNSPolicy`、`uriComponent`、`collectNodeNames` 保留，必要时调整签名。

## 5. 界面（Flutter）

**节点编辑页**（`v3_node_form.dart`）：节点有 `dialer-proxy` 或遗留的 `x-front-proxy` 时，显示"落地域名解析"一节。

- **开关：** 文案为"经前置代理解析落地域名"。新建链时默认打开，并显式写入。
- **上游列表：** 显示当前上游，未自定义时显示默认值，可以增删；前端也做与 `CheckChainDNS` 相同的校验。
- **说明文字**（原样，三行）：
  - 开启后，落地服务器的域名经前置代理向上述 DoH 查询；列出的上游会**同时**查询，哪个先给出有效答案就用哪个，全部失败时连接失败，**不会**改用本地 DNS。
  - 主要影响 WireGuard、Hysteria2、TUIC 等 UDP/QUIC 落地，以及节点的 UDP 转发；TCP 落地的域名本来就由前置代理解析。
  - 关闭只是不生成这条策略，落地域名交给你现有的 `proxy-server-nameserver` 解析，并不是"强制用本地 DNS"。
- 落地服务器是 IP 时，开关置灰，提示"落地地址是 IP，无需解析"。

其他页面：

- **节点详情页：** 显示开关状态和上游。
- **当前配置预览或 DNS 预览：** 按 `Result.ChainDNS` 列出每个域名的状态和来源节点。冲突和"用户策略优先"要能直接看到，不只出现在告警列表里。
- **`V3NodeDraft`：** `_carry()` 会原样保留表单没有编辑的字段，新增的字段要纳入读回（`fromSpec`）和写出（`applyTo`），走现有的 RFC 7386 补丁。

## 6. 不得泄漏

- **最终 Mihomo 配置：** `chainDNS()` 之后从每个代理删除这个键。新增测试，断言最终配置里没有任何 `x-mimox-chain-dns`。
- **节点分享：**
  - `POST /v1/nodes/export` 的 YAML 目前输出完整的有效 spec（`api/nodes.go:277`），`x-front-proxy` 现在就会带出去。导出时删除 `x-mimox-chain-dns`。
  - 分享链接本来只写已知字段；这个键会出现在 `LostFields` 里，需要从中排除。
- **订阅分享或配置导出**（如果有）：做同样的检查，实施时逐个列出这些出口。

## 7. 验收

### 7.1 编译器与 catalog 测试（Go，进 CI）

| 编号 | 内容 |
|---|---|
| D01 | 界面、API、导入新建链时写入 `{enabled:true}` |
| D02 | `enabled:false` 不生成策略；关闭后重启不会被重新打开 |
| D03 | 升级：升级前的用户链在 `OpenStore` 后得到 `{enabled:true}`，编译结果与升级前相同（对照现有的 5 个注入测试）；机场原生链不被写入 |
| D04 | 自定义上游生效；非 https、主机不是 IP、带 `#`、0 个或超过 4 个时，在写入时被拒绝 |
| D05 | 开启 DNSForce、用户自己的策略已覆盖该域名时，不生成并标注"用户策略优先"；没有覆盖时照常生成。DNSForce 不再有任何特殊处理 |
| D06 | 高级设置里的 DNS 深合并之后，`chainDNS` 看到的是合并后的结果 |
| D07 / D08 | 用户的精确键、`+.`、`*.`、`.`、逗号列表覆盖该域名时，不生成 |
| D09 | DNS 关闭时提示原因 |
| D10 | 缺 `proxy-server-nameserver` 时提示原因，不补 `system` |
| D11 | 同一域名、不同前置或不同上游时报告冲突、不生成；前置和上游都相同时合并 |
| D12 | `x-front-proxy` 展开后，使用生成的前置名（例如 `落地 · 前置`），编码正确 |
| D13 | 覆写修改链、新加链（脚本同时写入开关）、删除链、改名，都按覆写后的结果生成 |
| D14 | WireGuard 多个 peer 的域名分别处理 |
| D16 | 生成的策略按上游顺序列出，且不包含本地 DNS |
| D17 | 订阅原文自带的 `x-mimox-chain-dns` 被忽略并告警 |
| D18 | 最终配置、节点导出的 YAML、分享链接的 `LostFields` 中都没有这个键 |
| D19 | 落地域名是前置自己的服务器时不生成（死锁）；被没开开关的节点共用时，照常生成并提示 |
| D20 | 有 `geosite:` 或 `rule-set:` 键时不生成，并提示无法判断 |

Flutter（D15 及界面）：编辑页的开关、默认值、校验、读回和写出（`V3NodeDraft` 往返），预览中显示来源；走 `flutter test`。

### 7.2 原版 Mihomo 端到端（Linux CI，全程隔离外联）

用来替代证据阶段"假前置代理只记录不转发"的做法，验证 GPT 指出的未验证路径。

- **隔离：** 在独立网络命名空间里运行，例如 `sudo unshare --net`，只启用 `lo`，没有外网路由。证据阶段 S04a/S04b 那种意外的公网连接在这里不可能发生。GitHub Ubuntu 运行器能否这样运行，需要在实施时先验证。
- **在命名空间内的 `lo` 上加地址 `1.1.1.1/32`、`8.8.8.8/32`**，在其上运行本地 DoH 服务器：证书由测试 CA 签发，通过 `SSL_CERT_FILE` 让 Mihomo 信任。它把 `land.mimox.test` 解析到 `127.0.0.2`。
- **"被污染的本地 DNS"：** `proxy-server-nameserver` 指向一个把同一域名解析成错误地址 `127.0.0.9` 的 UDP 服务器。
- **前置代理：** 第二个原版 Mihomo 实例，只有 socks 入站，出站走 DIRECT，真正转发。
- **落地：** 第三个原版 Mihomo 实例，在 `127.0.0.2` 上提供 shadowsocks 入站（含 UDP），后面接一个 UDP 回显服务器。
- **用例：**
  - **开关打开：** 经主实例 mixed 端口的 UDP 包往返成功；DoH 服务器收到查询；被污染的 DNS 没有收到查询。
  - **开关关闭：** 落地被解析到 `127.0.0.9`，UDP 失败；被污染的 DNS 收到了查询。
  - **DoH 不可达**（停掉 DoH 服务器）：开关打开时 UDP 失败，且被污染的 DNS 没有收到查询，即 Fail-Closed。
- 落地协议至少覆盖 ss 的 UDP；如果实施时能稳定地在本地搭起 hysteria2 服务器，再加一个 QUIC 落地。
- 这一组测试设为必跑（`MIMOX_REQUIRE_STOCK`），被跳过即判 CI 失败，与 Phase 0–4 的真实引擎测试一致。

### 7.3 真机验收（由你执行）

- **组合：** 机场香港节点做前置，加 WireGuard 或 Hysteria2 落地（落地地址用域名）。
- **分别测开关打开和关闭：** 握手、10 分钟稳定性、DNS 日志（引擎日志里的 `[DNS]` 和 `using <前置>`）。
- **再测一次"前置代理访问不到 1.1.1.1"的情况：** 例如前置换成一个只放行特定目标的代理。确认开关打开时失败，并且界面能看出原因。

## 8. 实施顺序（一个 PR，多个提交）

1. catalog：常量、`CheckChainDNS`、写入路径的默认值、`OpenStore` 时的升级写入；`CheckPatch` / `CheckNodeSpec` 接受新键。
2. compiler：用 `chainDNS()` 替换 `injectChainedDNS`，删除 `userChained` 和 `dnsOverridden`；处理订阅原文带的键；删除输出中的键；新增 `Result.ChainDNS`。
3. api：节点导出删除这个键；`LostFields` 排除它；把 `Result.ChainDNS` 交给界面。
4. Flutter：编辑页一节、`V3NodeDraft` 读回和写出、详情页、预览。
5. 测试：7.1 进现有 CI；7.2 新增一个 Linux CI 任务。
6. 文档：更新 `docs/architecture/data-contract.md`（新的节点扩展字段及其归属）和 `docs/SPEC.md`（用户可见行为）。

不在这个 PR 里：第 10 节的事项。

## 9. 风险

| 风险 | 处理 |
|---|---|
| 升级写入改了用户数据 | 只在有用户链、又没有设置时写入，而且写入的值与现在的行为等价（D03 对照） |
| 新建链默认打开，而前置代理访问不到 1.1.1.1 | 失败时，界面的预览和说明能看出原因；用户可以关掉或换上游（7.3 验证） |
| 用户把共享域名当成"按节点生效" | 第 4 节第 3 步的提示，以及预览里列出受影响的节点 |
| 网络命名空间在 CI 上不可用 | 实施第 5 步先单独验证可行性；不可行时回来调整方案，不悄悄降级成"假前置代理" |
| Android / OpenWrt 宿主行为不同 | 编译产物相同；两端的真机验收另列（证据文档第 7 节） |

## 10. 相关发现（本设计不处理，建议另行立项）

1. **DNS 策略键的顺序会丢失。**
   - catalog 把订阅的 dns 段存成 `Config`（Go map），输出 YAML 时键按字母顺序排列。`nameserver-policy`、`proxy-server-nameserver-policy` 里原有的书写顺序因此丢失。
   - Mihomo 对 `geosite:`、`rule-set:` 段是按顺序先命中先用（`makePolicy`），所以同一个域名同时被几个 geosite 或 rule-set 段命中时，结果可能与原版 Mihomo 直接读订阅不同。
   - 这只是从源码推断出来的，还没有用测试验证。如果属实，它属于 Native-First 的问题（MimoX 改变了订阅的语义）。
2. **节点导出的 YAML 现在会带出 `x-front-proxy`。** 别的客户端不认识这个字段，导入后会丢失前置。第 6 节只处理新增的键；`x-front-proxy` 要不要展开成 `dialer-proxy` 再导出，另行决定。
