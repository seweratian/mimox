# MimoX 产品规格

本文写用户看得到的行为和它们的规则。实现结构见[架构设计书](ARCHITECTURE.md)，数据格式见[资料与配置契约](architecture/data-contract.md)。章节号和功能编号（F-…）保持不变，删去的章节不补号。

标记「⚠ 待核实」的内容，实现前先读上游源码或文档确认。「✅ 验收」是可验证的要求，要有对应的测试或真机检查。

## 1. 产品定位与核心体验

**一句话**：我已经在用一份订阅，扫一个自建节点的二维码，就能在当前策略组里选它；明天订阅更新，我的节点、备注和选择都还在。

**✅ 核心体验验收（全程不写任何 YAML）：**

1. 导入一份 Clash YAML 订阅，并连接。
2. 扫描一个自建 VLESS + Reality 节点的二维码，在预览页选择「加入策略组：节点选择」。
3. 在「节点选择」里选中这个自建节点，实际出口 IP 变成自建服务器的 IP。
4. 给一个订阅节点改备注、收藏，并在另一个手选组里选中它。
5. 更新订阅。用以下四类样本各测一次：
   - 同名节点：两个节点名称相同；
   - 订阅重排：节点顺序打乱，部分改名；
   - provider-only：订阅只有 `proxy-providers`，没有静态 `proxies`；
   - 更新失败：订阅地址返回 500 或格式错误的内容。
6. 重启 App 和 VPN。

检查点：自建节点仍在原来的组里；备注和收藏落在正确的节点上；各组的选择不变；实际出口与界面显示一致；更新失败时一切保持原状。

**产品原则：**
- 简单模式下只隐藏高级入口，但「设置 → 界面模式」始终可见。
- 任何操作失败，都不能让正在运行的网络变成错误状态，比如悄悄改成直连。

---

## 2. 功能清单

优先级：**P0** = 首版必须有；**P1** = 正式版必须有；**P2** = 后续增强。

### 2.1 连接与运行

| ID | 功能 | 优先级 | 实现方式 | 参考 |
|---|---|---|---|---|
| F-RUN-1 | 一键连接 / 断开 | P0 | Android：Flutter → MethodChannel → `CoreVpnService`（`:core` 进程）→ JNI → Go `Start`；桌面：管理 core 子进程 | CMFA、FlClash |
| F-RUN-2 | 运行模式：规则 / 全局 / 直连。全局模式没选过出口时跟随主策略组（没有主组时用 MATCH 的目标），不用 mihomo 默认的 DIRECT；出口是 DIRECT 时首页写明直连 | P0 | `PATCH /configs {"mode"}` | mihomo REST API |
| F-RUN-3 | 代理方式：TUN / 系统代理（桌面）/ 仅本地端口 | P0 | §6 | Clash Verge Rev |
| F-RUN-4 | 分应用代理：全部 / 黑名单 / 白名单 | P0 | §6.1；名单变化后重建 TUN | v2rayNG、CMFA |
| F-RUN-5 | 防回环 | P0 | §6.1、§6.2 | CMFA、v2rayN |
| F-RUN-6 | 开机自启、常驻通知（速率 + 默认出口 + 断开按钮） | P1 | `BOOT_COMPLETED` + 前台服务 | CMFA |
| F-RUN-7 | 快捷设置开关 | P1 | `TileService` | v2rayNG |
| F-RUN-8 | 桌面小部件 | P2 | `AppWidgetProvider` | — |
| F-RUN-9 | 网络切换处理（Wi-Fi ⇄ 蜂窝） | P0 | `ConnectivityManager.NetworkCallback` → `setUnderlyingNetworks` + 关闭旧连接 | CMFA |
| F-RUN-10 | VPN 授权被撤销或被其他 VPN 抢占 | P0 | 在 `onRevoke()` 里停止 core，把状态同步给 UI | Android 官方 VPN 指南 |

### 2.2 导入

| ID | 功能 | 优先级 | 实现方式 |
|---|---|---|---|
| F-IMP-1 | 剪贴板导入 | P0 | §4.1：先识别意图，再预览 |
| F-IMP-2 | 扫描二维码（相机 / 图片） | P0 | `mobile_scanner` |
| F-IMP-3 | 分享链接（单条或多行） | P0 | §4.2；批量时逐行给出结果，坏行不影响其他行。导入后在后台检测新节点的落地（不超过 10 个时自动，更多时在提示条上点「检测落地」）；不在节点库里的节点单独编译后检测，失败不提示 |
| F-IMP-4 | 订阅 URL：Clash YAML / Base64 / sing-box JSON | P0（sing-box P1） | §5；导入前的对话框（每个入口都是同一个，深链接的预览也是它）可填名称、自动更新与间隔、通过代理更新、User-Agent（第一次下载就用，并保存），以及「导入后检测落地」与范围（默认关）。导入后只补存与导入默认值不同的设置；补存失败时订阅保留，提示到编辑订阅里重新设置 |
| F-IMP-5 | 本地文件 | P1 | 与剪贴板走同一流程 |
| F-IMP-6 | Xray 完整 JSON | P2 | 预览页明确列出能提取的出站、会被忽略的路由和 DNS（§3.10） |
| F-IMP-7 | 深链接 `clash://install-config?url=`、`mimox://` | P1 | intent-filter / URL scheme；只弹出导入预览，不会自动导入 |
| F-IMP-8 | 导入预览 | P0 | 逐条显示新增、重复、失败（附原因）；选择目标：**加入当前配置的某个策略组**（默认）或**仅保存到节点库** |

### 2.3 配置、订阅与节点库

| ID | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-PRO-1 | 订阅卡片：流量进度、到期、上次更新、错误红点 | P0 | 订阅没提供额度或到期时显示「未提供」，不显示 0 或「已过期」 |
| F-PRO-2 | 手动 / 自动更新 | P0 | WorkManager；默认间隔取 `profile-update-interval` |
| F-PRO-3 | 自定义 UA | P0 | 预置 `clash.meta` / `v2rayN` / 自定义 |
| F-PRO-4 | 通过代理更新 | P1 | — |
| F-PRO-5 | 更新后保留用户数据 | P0 | §3.5 |
| F-PRO-6 | 多配置切换（同一时间一个激活） | P0 | 走 §3.9 的事务 |
| F-PRO-7 | **节点库** + **「加入当前策略组」** | **P0** | 自建节点属于节点库，不属于任何订阅；配置里只保存对它的引用（§3.4） |
| F-PRO-8 | 节点库独立运行：没有订阅时，可以只用自建节点 + 规则模板 | P0 | §3.8 |
| F-PRO-9 | 跨订阅组合：把订阅 B 的节点引入订阅 A 的组 | P1 | 与 F-PRO-7 是同一套成员引用机制，只是来源换成另一个订阅 |
| F-PRO-10 | 订阅官网链接 | P2 | — |
| F-PRO-11 | **借用订阅规则**：节点库（或 Base64 等纯节点订阅）的「规则来源」可以选「内置模板」，也可以选「借用某个已有订阅的规则」。借用后，单个自建节点也能按机场的规则分流，订阅更新后规则自动跟随 | **P0** | §3.8.2 |

### 2.4 策略组与节点

| ID | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-PRX-1 | 策略组列表：类型徽标（手选 / 自动 / 故障转移 / 负载均衡）、当前选择 | P0 | §7 |
| F-PRX-2 | 节点卡片网格、选中、延迟 | P0 | — |
| F-PRX-3 | 单个节点测速 / 整组测速 | P0 | `/proxies/{n}/delay`、`/group/{n}/delay` |
| F-PRX-4 | 自动组的「固定」和「恢复自动」 | P0 | mihomo 允许对 url-test 和 fallback 组固定选择；界面要明确显示当前处于固定状态，并提供恢复按钮 |
| F-PRX-5 | 选择持久化（按节点 ID） | P0 | §3.6 |
| F-PRX-6 | 排序、筛选、收藏、隐藏、备注 | P0（收藏和备注）/ P1 | — |
| F-PRX-7 | 节点表单编辑 / 新建 | P0 | §6.3；只对「可编辑」的节点开放（§3.10） |
| F-PRX-8 | 导出：链接 / 二维码 / YAML | P0 | §4.3 |
| F-PRX-9 | 链式代理：表单里选「前置代理」，生成 `dialer-proxy` | P1 | 不再新建 relay 组 |
| F-PRX-10 | provider 节点：展示、选择、测速、「复制为本地节点」 | P1 | §3.7 |
| F-PRX-11 | 已移除节点（stale）：标记、默认退出自动组、一键清理 | P0 | §3.5 |
| F-PRX-12 | 切换到 Xray 引擎 | P2 | §6.4 |
| F-PRX-13 | 链式节点的落地域名解析：开关「经前置代理解析落地域名」与 DoH 上游；预览按域名列出结果 | P1 | §6.3；[设计书](architecture/chain-dns-design.md) |

### 2.5 规则

| ID | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-RUL-1 | 查看生效规则 | P1 | `/rules`、`/providers/rules` |
| F-RUL-2 | 规则模板（默认「绕过大陆」），只用于纯节点来源 | P0 | §3.8；完整的 Clash 配置沿用它自己的规则；也可以改为借用订阅规则（F-PRO-11） |
| F-RUL-3 | 可视化规则编辑 | P1 | 新规则默认插在终止规则（`MATCH`）之前；目标从现有组里选 |
| F-RUL-4 | 从连接页一键生成规则 | P1 | 同上 |
| F-RUL-5 | 不可达规则检测 | P1 | `MATCH` 之后的规则标黄提示（原始 YAML 编辑也会检测） |
| F-RUL-6 | rule-provider 手动更新 | P1 | — |

### 2.6 覆写

| ID | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-OVR-1 | 可视化覆写 | P1 | §3.11 |
| F-OVR-2 | YAML Merge 覆写 | P1 | 与 Clash Verge Rev 的语义一致 |
| F-OVR-3 | **JS 脚本覆写** | **P1** | Go 内核里嵌入 goja 引擎（§3.11），四平台行为一致 |
| F-OVR-4 | 作用范围（全局 / 单配置）、排序、启停 | P1 | — |
| F-OVR-5 | 查看最终配置（只读，敏感字段默认打码） | P0 | — |
| F-OVR-6 | 原始配置编辑器（仅限本地 YAML 配置） | P1 | — |

### 2.7 监控

| ID | 功能 | 优先级 |
|---|---|---|
| F-MON-1 | 实时速率 + 折线图 | P0 |
| F-MON-2 | 连接列表（域名、应用、命中规则、链路），可关闭单条或全部 | P1 |
| F-MON-3 | 日志（过滤、搜索、导出时脱敏） | P1 |
| F-MON-4 | 内存 | P2 |
| F-MON-5 | 按天统计流量 | P2 |

### 2.8 设置

| ID | 功能 | 优先级 |
|---|---|---|
| F-SET-1 | 端口、允许局域网（一键开启，自动选地址；认证可选；显示地址、填写说明和正在使用的设备）、IPv6 | P0 |
| F-SET-2 | DNS（P0 先用默认模板，P1 开放编辑） | P0 / P1 |
| F-SET-3 | 嗅探、TUN 栈、MTU | P1 |
| F-SET-4 | 测速 URL / 超时 / 并发数 | P0 |
| F-SET-5 | 主题、动态取色 | P0 |
| F-SET-6 | 中文 / English | P0 |
| F-SET-7 | 界面模式：简单 / 标准 / 高级（入口始终可见） | P0 |
| F-SET-8 | 备份与恢复 | P1 | 
| F-SET-9 | 内核 / Geo 数据版本与更新 | P1 |
| F-SET-10 | 诊断包：脱敏后的配置、日志、设备信息 | P1 |

**备份与恢复（F-SET-8）：**
- 打包成 zip，内容包括：数据库、订阅原文、provider 缓存、覆写和脚本文件、设置。
- 包内一律用相对路径，恢复时重新映射到新安装的目录，确保能在全新安装上恢复。
- 导出前提示：备份里含有订阅地址、节点密码和私钥。
- 默认提供加密：AES-256-GCM，密钥由口令经 Argon2id 派生。
- P2：WebDAV 同步（只同步加密后的包）。
- 安卓关闭系统备份和换机传输：应用数据含节点密码和私钥，只能由用户自己导出加密备份。

---

### 2.9 桌面专属：进程代理（Proxifier 式）

**要解决的问题**：有些软件和游戏不读系统代理（自己直连、只走 UDP、或者用自己的网络栈），而开 TUN 又会接管整机流量、改路由，影响面太大。需要「只抓指定程序」的第三条路。

| ID | 功能 | 优先级 | 说明 |
|---|---|---|---|
| F-PXF-1 | 进程规则：按 **exe 文件名**、**完整路径**、或**从运行中的进程里选**添加 | P1 | 路径支持通配符，例如 `D:\Games\*\Game.exe` |
| F-PXF-2 | 包含子进程（启动器拉起游戏本体时也能抓到） | P1 | §6.5.4 |
| F-PXF-3 | 每条规则的去向：**按 mihomo 规则分流**（默认）、**强制走某个策略组**、**直连**或**拒绝** | P1 | §6.5.3、§6.5.5 |
| F-PXF-4 | 协议：TCP + UDP（游戏大多需要 UDP） | P1 | UDP 需要节点本身支持 UDP，界面上提示 |
| F-PXF-5 | 实时查看被抓的连接（进程名、目标、命中的规则和出口） | P1 | 复用连接页，按来源「进程代理」过滤 |
| F-PXF-6 | 排除项：本机回环、局域网（可选）、MimoX 自身进程永远不抓 | P1 | 防回环 |
| F-PXF-7 | 与其他模式共存：可以和系统代理同时开；开了 TUN 时自动停用（TUN 已经抓全部流量），并提示 | P1 | — |
| F-PXF-8 | 强制目标失效时继续接管并拒绝新流量，不回落直连 | P1 | §6.5.5 |
| F-PXF-9 | TUN 模式下的「按程序选去向」 | P1 | §6.5.7 |

只做桌面端。Android 已有分应用代理（F-RUN-4），不需要这个功能。

## 3. 配置模型

### 3.1 设计原则

1. **引用一律用数据库永久 ID**。收藏、补丁、组成员、当前选择都挂在 `nodes.id` 上，名称和顺序只用来显示。
2. **mihomo 字段名作为编辑和生成的规范命名**，但不把它当成唯一真相：同时保留来源原文和其他引擎的专属配置（§3.10）。
3. **无损往返**：不认识的字段放进 `extra`，原样写回 mihomo 配置。注意这只保证 mihomo 侧不丢数据，不代表其他引擎能正确执行。
4. **分层叠加，不修改原始数据**：订阅层、用户层、覆写层、托管层按固定顺序合成（§3.9）。
5. **每次生效都是一次事务**：失败不会破坏正在运行的状态。
6. **输出可复现**：同样的输入得到逐字节相同的 YAML。

### 3.4 节点库与「加入当前策略组」

- **节点库**是一个全局唯一、`kind='library'` 的 profile。所有手动导入、手动新建的节点都放在这里（`source='user'`）。
- 把节点「加入当前策略组」，就是写一条 `group_additions(profile=当前配置, group_name=目标组, member=NodeRef(id))`。
- 生成配置时，把节点库中被引用到的节点写进 `proxies`，再按 `group_additions` 追加到对应组的成员里。
- 导入预览的选项：
  - 目标组：默认是当前配置里第一个手选（select）组，可以改选别的组，也可以多选；
  - 「加入节点库」：成为节点库的成员；当前配置就是节点库或没有策略组时默认选它；
  - 「仅保存」：只作为自建节点保存，可以单独运行。
- 预览不写入任何数据；保存节点和加入策略组在同一个事务里，要么全成，要么都不发生。
- 订阅更新后目标组不存在了：
  - 这条 addition 标记为 `orphaned`；
  - 为了不让自建节点从界面上消失，临时注入到当前配置的第一个 select 组；
  - 弹出提示，让用户重新选择目标组。
- 同一个节点可以加入多个配置的多个组。删除节点时，级联删除它的所有 addition 和 selection。

### 3.5 订阅更新：身份匹配算法

**两种指纹：**
- `fp_core = sha256(type, server, port, 主凭据)`；
- `fp_full = sha256(fp_core 的字段 + 传输与安全参数)`。

传输与安全参数包括：network，path / host / serviceName / mode，sni，alpn，flow，reality 的 public-key 和 short-id，ss 的插件及参数，hy2 的 obfs 和 ports，wireguard 的 peers 等。

**匹配流程（在同一个订阅内进行，每一步匹配成功的节点从候选池中移除）：**

```
第 1 步：upstream_id 完全相同                         → 匹配
第 2 步：fp_full 完全相同，且两边都只有一个            → 匹配
第 3 步：type 和 upstream_name 都相同，且两边都只有一个 → 匹配（名称不变，参数变了，比如服务器换 IP）
第 4 步：fp_core 相同，且两边都只有一个                → 匹配（名称和传输参数都变了，机器还是那台）
第 5 步：剩下的都视为「无法确定」：
  旧节点没有用户数据        → 删除
  旧节点有用户数据          → 保留，标记 stale=true；
                              如果它在第 2–4 步中是因为「不唯一」才没匹配上，再加 needs_review=true
  新节点                    → 插入为新节点
```

「用户数据」指：user_patch、remark、favorite、被 selections 或 group_additions 引用。

**匹配成功后：**
- 更新 `mihomo_spec`、`upstream_name`、`source_raw` 和两个指纹；
- 保留 `id`、`user_patch`、`remark`、`favorite`、`hidden`；
- user_patch 中如果有字段在新 spec 里已经不存在，就丢弃这个字段并记录到更新报告里。

**stale 节点：**
- 默认不出现在自动组（url-test / fallback / load-balance）和模板的「全部节点」里；
- 用户手动放进 select 组的仍然保留；
- UI 显示「已从订阅移除」，提供「转为本地节点」（移入节点库）和「删除」；展开订阅的节点列表后可一键清理全部。正被当前连接使用的保留，并告知数量（运行这份订阅时，它的全部节点都算在用）。

**needs_review 节点**：更新报告页列出这些节点，让用户手动指定对应关系，或者确认它们是不同的节点。

**✅ 验收用例（单元测试）：**
- 两个 VLESS 节点地址、端口、UUID 都相同，只有 WS path 不同：订阅调换顺序后，补丁和备注仍然落在正确的节点上（第 2 步）；
- 机场只改名：第 2 步匹配；
- 服务器换 IP、名称不变：第 3 步匹配；
- 两个同名节点同时改了参数：进入第 5 步，产生 needs_review，不会把用户数据转移到错误的节点上；
- 订阅里同一个节点出现两次（完全重复）：去重后只保留一个，并在更新报告中注明。

**订阅更新本身也是事务**：新数据先写进临时表，生成并通过 §3.9 的检查后才提交；失败就完整保留旧数据。

### 3.6 选择的持久化

- 不使用 mihomo 的 `store-selected`，高级设置也不能打开。选择偏好完全由 App 管理；没有偏好的组不带入任何选择，初始选择由 Mihomo 按原始配置决定，App 读取实际的 `now` 显示。
- App 订阅 `/proxies` 的变化（选择操作都经过 App，App 写完 API 就同步写入 `selections`）。
- 每次启动或重载成功后，App 按 `selections` 逐组调用 `PUT /proxies/{group}`，恢复选择。
  - 节点 ID 先翻译成本次生成的名称；
  - 被选中的节点已不存在时，回退到该组的第一个成员，并给出提示。
- 对 url-test / fallback 组的固定选择也存在这里（`fixed=true`）；「恢复自动」就是删除这一行，并调用 mihomo 的取消固定接口（⚠ 待核实接口形式）。

### 3.7 只有 proxy-providers 的订阅（动态订阅）

- 生成配置时，provider 的 `url` 原样保留，由 mihomo 自己拉取。
- App 另外自己下载一份 provider 内容，存到 `providers.cache_rel_path`，并解析成只读的节点快照。这份快照只用于展示详情、导出和「复制为本地节点」。
- 运行中的组成员来自 `/providers/proxies` 和 `/proxies` 接口。UI 支持展示、选择、测速。选择以 `ProviderNodeRef(provider, name)` 记录。
- 首版**不支持**原地编辑 provider 节点。只提供「复制为本地节点」：复制进节点库，再按需加入组。
- 等 provider 节点更新后的身份匹配有了明确定义，再考虑开放原地编辑（另行设计）。

### 3.8 规则模板（只用于纯节点来源）

- 适用：节点库独立运行、Base64 订阅、sing-box 订阅。
- 完整的 Clash YAML 订阅沿用它自己的规则，不套模板。
- 默认模板：**绕过大陆**。

```yaml
proxy-groups:
  - { name: 节点选择, type: select,   proxies: [自动选择, 故障转移, <可用节点>, DIRECT] }
  - { name: 自动选择, type: url-test, proxies: [<可用节点，排除 stale>], url: <测速URL>, interval: 300, tolerance: 50, lazy: true }
  - { name: 故障转移, type: fallback, proxies: [<可用节点，排除 stale>], url: <测速URL>, interval: 300 }
rule-providers:   # MetaCubeX/meta-rules-dat 的 mrs 格式，interval 86400
  private / cn_domain / geolocation-!cn / cn_ip / private_ip
rules:
  - RULE-SET,private,DIRECT
  - RULE-SET,geolocation-!cn,节点选择
  - RULE-SET,cn_domain,DIRECT
  - RULE-SET,private_ip,DIRECT,no-resolve
  - RULE-SET,cn_ip,DIRECT
  - MATCH,节点选择
```

- 其他模板：全局代理、去广告 + 绕过大陆、仅代理 GFW 列表、精细分流。
- 去广告 + 绕过大陆：在绕过大陆的规则里，先拒绝 `GEOSITE,category-ads-all`。
- 仅代理 GFW 列表：`GEOSITE,gfw`、Google（含 Play 商店）和 Telegram 的 IP 走「节点选择」，其余 `MATCH,DIRECT`。兜底是直连，所以首页控制组固定取模板的「节点选择」，不从 MATCH 推断。
- 订阅自己的规则：有多个手选组时，用户选之前首页不显示任何一组，写「请选择分组」，不拿 MATCH 的目标或别的组代替，免得看起来像已经选好；只有一个手选组时直接显示它。不替用户换组或选节点；订阅的默认选择原样保留。选好的分组停在 DIRECT 时首页写明还没选择节点。
- 规则集要内置一份初始文件，避免第一次启动时还没下载到规则集，导致无法启动。
- ⚠ 待核实：meta-rules-dat 的路径，以及 mrs 格式对 behavior 字段的要求。

### 3.8.2 借用订阅规则（F-PRO-11）

**场景**：你只有一个自建节点，但想用机场订阅那套精细的分流（流媒体、AI、Telegram、广告拦截、国内直连……），又不想自己写规则。

**用法**：在节点库（或某个纯节点订阅）的设置里，把「规则来源」从「内置模板」改为「借用：<某订阅>」，然后激活节点库即可。

**借用的内容**（取自被借用订阅的订阅层和它自己的用户规则；不包括它的覆写）：
- `rules`（完整顺序，含 MATCH）；
- `rule-providers`（URL 原样保留，由 mihomo 下载；App 预取一份，避免首次启动失败）；
- 策略组的**骨架**：组名、类型、url / interval 等参数、组与组之间的嵌套关系、内置成员（DIRECT / REJECT 等）。

**不借用的内容**：订阅自己的节点和 proxy-providers。骨架里原本指向机场节点的位置，按 `borrow_group_map` 换成你的节点。

**每个组怎么填（mode）**，首次借用时自动推断，用户可以在「组映射」页逐组修改：

| 被借用组的原始成员 | 自动推断的 mode | 生成结果 |
|---|---|---|
| 只有内置成员（如「广告拦截: [REJECT, DIRECT]」「国内: [DIRECT, 节点选择]」） | `as_is` | 原样保留 |
| 含有机场节点，且是规则里流量最多的入口（MATCH 的目标）或被大量组引用的主组 | `all_nodes` | 你的全部可用节点 + 原有的内置成员和子组 |
| 含有机场节点的其他组（流媒体、AI、地区组等） | `follow_main` | 成员改为 [主组, 原有的内置成员和子组]，即默认跟随主组 |
| 用户手动指定 | `pick` | 只放选中的节点 + 原有的内置成员和子组 |

- 组上带 `filter`（如按「港」字过滤）或 `use`（引用 provider）的，借用时去掉这两个字段，因为它们针对的是机场节点。在映射页里提示这一点。
- 生成后**不允许出现空组**（§3.9 ⑦ 的规则不变）：`follow_main` 本身就保证了不会空；`pick` 选空了会在保存时被拦下。
- 「主组」默认取 MATCH 规则的目标组；如果 MATCH 指向的是一个本身就跟随别的组的组，沿着引用往上找到第一个含节点的组。

**跟随更新**：
- 被借用的订阅更新后，借用方下次生效时自动用新的规则和骨架重新生成（如果借用方正在运行，订阅更新成功后触发一次热重载）。
- 新出现的组按上表自动推断 mode；已存在且 `user_set=true` 的映射保持不变；消失的组删除映射。
- 更新报告里列出「新增 / 删除的组」，方便你检查。

**被借用的订阅被删除或长期更新失败**：
- 删除：借用方自动退回「内置模板：绕过大陆」，并提示；
- 更新失败：继续使用上一次成功的规则（它本来就有缓存），不影响借用方运行。

**与跨订阅组合（F-PRO-9）的区别**：
- 组合：激活的是订阅，把自建节点**加进**订阅的组（订阅节点仍在）；
- 借用：激活的是节点库，只借订阅的**规则和组结构**，里面只有你自己的节点，机场节点完全不参与。
- 两者共用同一套组骨架解析代码。

**参考**：Clash Verge Rev 的覆写和 subconverter 的「远程规则配置」（external config）思路类似，都是把规则和节点分开管理；这里的区别是规则来源直接用你已有的订阅，不需要另找规则模板地址。

### 3.9 配置生效流水线（事务）

```
生成候选配置：
 ① 基础层：base_extra
 ② 订阅层：订阅（或模板，或借用来的规则与组骨架 + borrow_group_map）的 nodes / groups / rules / providers
 ③ 用户层：user_patch、user 组、user 规则、group_additions（含节点库节点）、跨订阅组合
 ④ 覆写层：按 priority 依次执行 visual → yaml_merge → script
 ⑤ 兼容转换：把 relay 组转换为 dialer-proxy 链；转换不了的报错（mihomo 新版遇到 relay 会直接拒绝启动）
 ⑥ 托管层，最后执行，覆写也改不了：
     - 先剥离以下键（无论来自订阅还是覆写）：
         external-controller*（含 -tls / -unix / -pipe / -cors）、external-ui*、secret、
         port、socks-port、redir-port、tproxy-port、mixed-port、listeners、
         allow-lan、bind-address、authentication、skip-auth-prefixes、tun、
         profile.store-selected
     - 再按 App 设置重新生成：控制端点（§6）、mixed-port、局域网与认证、TUN、store-selected
     - 防回环规则（桌面）
     - Xray 节点替换为本地 socks 代理
 ⑦ 静态检查：
     - 引用都存在；没有循环引用；名称唯一；
     - **空策略组 → 报错，不会补 DIRECT**；
     - MATCH 之后的规则 → 警告；
     - rule-provider 的本地文件存在，或有内置的初始版本。
 ⑧ 内核检查：core.Validate(yaml)，等价于 mihomo -t

应用：
 ⑨ 写入 candidate 文件 → 热重载（PUT /configs?force=true）或冷启动
 ⑩ 健康检查（5 秒内）：控制端点能响应 /version；mixed 端口在监听；TUN 已就绪（Android 由 core 回报）
 ⑪ 成功 → 把 candidate 提交为 active，上一个 active 变成 last_good，恢复 selections（§3.6）
    失败 → 重新加载 last_good，状态设为 failed，UI 显示失败的层和具体项
    首次启动没有 last_good → 不启动，显示具体错误（例如「策略组『流媒体』为空」）
```

### 3.10 多引擎的能力标注

| 能力位 | 含义 |
|---|---|
| IMPORTED | 能导入 |
| EDITABLE | 能用表单编辑（mihomo_spec 存在，且协议有对应的表单 schema） |
| RUN_MIHOMO | mihomo 能运行 |
| RUN_XRAY | Xray 能运行（xray_outbound 存在） |
| EXPORT_LINK | 能导出成标准分享链接，且不丢字段 |

- 来源是分享链接：两种 spec 都尝试生成，各自独立设置能力位。
- 来源是 Xray JSON：
  - xray_outbound 原样保留；
  - 能映射到 mihomo 的才生成 mihomo_spec；
  - 依赖 Xray 路由、DNS、多出站组合的部分不提取，导入预览里逐项列出「已提取 / 已忽略」。
- 表单编辑的是 mihomo_spec。只有 Xray 能运行的节点，用 JSON 编辑器编辑 xray_outbound。
- **不承诺**以后接入 sing-box 时模型和 UI 无需改动。只保证 generator 是独立的接口，接入时需要重新评估能力位和数据模型。

### 3.11 覆写层

- **visual**（JSON）：`prependRules`、`appendRules`、`addGroups`、`patchGroups`、`dns`、`sniffer`、`tun`。
  - `appendRules` 实际插入在终止规则之前；
  - `tun` 只能改 stack 和 mtu 这类参数，开关由托管层控制。
- **yaml_merge**：与 Clash Verge Rev 一致。普通键深度合并；`prepend-` / `append-` 加上 `rules`、`proxies`、`proxy-groups` 的六个特殊键做列表插入。
  - `append-rules` 同样插入到终止规则之前，并在 UI 上说明这一点；
  - Clash Verge Rev 当前版本不再处理这六个键；MimoX 为兼容旧片段继续支持，另支持 `+key` / `key+` / `key!`。
- **script**（JS）：
  - 函数签名：`function main(config, profileName) { return config }`；
  - 在 Go 内核里用 goja（纯 Go 的 JS 引擎）执行，通过 core 的 `RunScript(js, configJson, profileName)` 接口调用，四个平台行为一致，不需要额外的 Flutter 插件；
  - 沙箱：不提供文件、网络、定时器；超时 1 秒，用 `vm.Interrupt` 中断；输出超过 16MB 视为失败；
  - 提供 `console.log`，输出显示在覆写编辑页；
  - 兼容 Clash Verge Rev 的脚本签名，方便复用社区脚本。

---

## 4. 导入 / 导出

### 4.1 识别意图（发起任何网络请求之前）

1. 逐行切分输入。每一行分别归类为：
   - **订阅 URL**：http(s) URL，且没有 userinfo、有 path 或 query，或者是常见的订阅特征；
   - **代理节点**：已知 scheme，或者带 `#备注` 的 `socks5://`、`http://`；
   - **歧义**：http(s) URL 带 userinfo，或者只有 host:port、没有 path。
2. 整体不是逐行格式的，按 YAML（Clash）→ JSON（Xray / sing-box）→ Base64（解码后回到第 1 步）的顺序识别。
3. 进入**预览页**：
   - 歧义项让用户选「HTTP 代理节点」还是「订阅地址」；
   - 订阅地址要用户确认后才发起下载；
   - 批量导入逐行显示成功、重复（与哪个已有节点重复）或失败（原因）；
   - 重复的节点不新增，但换用新链接里的参数（例如服务器更换后的证书指纹、ECH 密钥）；名称、备注和用户的修改保留；
   - 一条坏行不影响其他行导入。
4. 错误信息和原文片段一律脱敏：uuid、password、token 类的 query 参数、userinfo 都替换为 `***`。

### 4.2 分享链接解析（目标为 mihomo 字段）

| Scheme | 关键映射 |
|---|---|
| `vless://uuid@host:port?…#name` | `security=tls/reality`→`tls: true`；`sni`→`servername`；`fp`→`client-fingerprint`；`pbk`/`sid`→`reality-opts`；`flow`；`type`→`network`（ws/grpc/h2/httpupgrade/xhttp）；`path`/`host`/`serviceName`/`mode`/`extra`→对应的 `*-opts`；`allowInsecure`→`skip-cert-verify` |
| `vmess://` Base64(JSON) | v2rayN 格式的 `add/port/id/aid/scy/net/type/host/path/tls/sni/alpn/fp/ps` |
| `trojan://` | `sni`、`type`、`fp`、`alpn`、`allowInsecure` |
| `ss://` | SIP002 和旧格式；插件参数映射为 `plugin` 和 `plugin-opts`（obfs、v2ray-plugin、shadow-tls） |
| `hysteria2://` / `hy2://` | `obfs`、`obfs-password`、`sni`、`insecure`、`pinSHA256`、端口跳跃→`ports` |
| `tuic://` | `congestion_control`、`udp_relay_mode`、`alpn`、`sni` |
| `wireguard://` / `wg://` | `address`→`ip`/`ipv6`；`reserved` 支持逗号分隔的数字或 Base64 |
| `anytls://` | `sni`、`insecure` |
| `socks5://` / `http(s)://` | 见 §4.1 的歧义处理 |
| `hysteria://`、`ssr://` | P1 / P2 |

- Clash YAML 里的 relay 组：导入时转换为 dialer-proxy 链，并在预览页说明。
- 参考：v2rayNG `fmt/`、subconverter、mihomo `common/convert`（用于交叉验证）。
- **✅ 验收**：每种 scheme 至少 5 条样例，做「解析 → 导出 → 再解析」的往返测试；无效样例要给出明确的错误信息，不能崩溃。

### 4.3 导出

- 分享链接按 v2rayNG 的格式输出。
- 没有 EXPORT_LINK 能力的节点，导出前列出会丢失的字段。
- 二维码只用于单个节点。
- 也可以导出 YAML 片段。

---

## 5. 订阅

- **请求**：超时 30 秒；跟随重定向；可选走代理。失败时保留旧数据，错误脱敏后写入 `last_error`。
- **响应头**：
  - `subscription-userinfo`：某一项缺失就存 NULL，显示「未提供」；
  - `profile-update-interval`；
  - `content-disposition`：用作默认名称；
  - `profile-web-page-url`。
- **内容**：
  - Clash YAML：拆成 nodes / groups / rules / providers，剩余顶层字段放进 base_extra；
  - Clash YAML 与 YAML 覆写按 mihomo 的读法：展开合并键（`<<`，自身的键优先，列表中靠前的优先；加引号的 `"<<"` 是普通键）；没加引号的数字名称按文字处理；
  - Base64：只有节点，套用模板；
  - sing-box：`outbounds` 转成节点，规则用模板。
- **合并**：见 §3.5，整个更新是一次事务。

---

## 6. 平台实现

### 6.1 Android

```
main 进程（Flutter UI）
  ⇅ MethodChannel → Kotlin → bound Service + Messenger（跨进程）
:core 进程：CoreVpnService（前台服务）
  1. 按分应用模式构建 VpnService.Builder（见下表）
  2. establish() 得到 fd → JNI → Go Start(homeDir, configPath, fd)
  3. NetworkCallback：网络变化时 setUnderlyingNetworks，并让 core 关闭旧连接
  4. onRevoke()：停止 core，把状态通知 UI
UI 访问运行时数据：mihomo external-controller-unix，socket 放在 App 私有目录
```

**分应用模式**（`addAllowedApplication` 和 `addDisallowedApplication` 不能在同一个 Builder 上混用）：

| 模式 | Builder 调用 | 自身（core、Xray）的流量 |
|---|---|---|
| 全部应用 | `addDisallowedApplication(self)` | 被排除在 VPN 之外 |
| 黑名单 | `addDisallowedApplication(self)` + 名单内每个应用 | 被排除 |
| 白名单 | 只对名单内每个应用调用 `addAllowedApplication(app)`；UI 不允许把自己加进名单 | 不在白名单里，所以自然不走 VPN |

- 三种模式下，core 和 Xray（与 App 同一个 uid）的出站流量都不进 TUN，不需要逐个 `protect()` 套接字。
- 名单或模式变化时：重建 Builder、得到新的 fd、重启 core 的 TUN（首版直接整体重启 core，几百毫秒的中断可以接受）。
- **控制端点安全**：Unix socket 不校验 secret，所以安全性依赖 App 私有目录的权限（只有本 uid 能访问）。依然会设置 secret，但不依赖它。
- **✅ 真机验收清单**：
  - TCP、UDP（QUIC）、DNS 都能用；
  - 全部、黑名单、白名单三种模式各测一次；
  - 修改名单后立即生效；
  - 在系统设置里撤销 VPN 授权；
  - 被其他 VPN 应用抢占；
  - Wi-Fi 与蜂窝互相切换；
  - 杀掉 UI 进程后网络不断；
  - 停止 VPN 后网络完全恢复；
  - 重启手机后自动连接（开启自启时）。
- **TUN fd 的接入方式**：⚠ 待核实，先读 CMFA 的 `core/src/main/golang` 和 mihomo 的 `listener/sing_tun`。

### 6.2 桌面

- core 作为独立进程，以**普通用户权限**运行。需要提权的操作（TUN 网卡、进程代理驱动）交给功能受限的 Windows 服务 `mimox-svc`，见 §6.5.6。
- **控制端点默认用回环 TCP + secret**：`127.0.0.1:<随机端口>`，secret 随机生成、每次启动更换。这种方式会校验 secret。
- 只有在验证过可以为命名管道或 Unix socket 设置访问控制，限制为当前用户之后，才改用管道或 socket（⚠ 待核实 mihomo 是否支持设置管道的 DACL）。
- 系统代理：
  - Windows：WinINet 设置；
  - macOS：networksetup；
  - Linux：gsettings 或 KDE 的对应设置。
- **系统代理必须可靠恢复**：退出时恢复；崩溃后下次启动检测并恢复。
- 防回环：生成 `PROCESS-NAME,<core 和 xray 进程名>,DIRECT`，放在规则最前面。Linux 上 mihomo 查不到用 IPv6 套接字发 IPv4 的程序（内核自己的 UDP 就是这样），服务在这条规则之前补查一次。

### 6.3 节点表单编辑器

- schema 驱动：每个字段描述 key、类型、是否必填、默认值、所属分组、可见条件。
- 分组：
  - 基础（名称、地址、端口、凭据）始终展开；
  - 传输、TLS / Reality、多路复用、高级默认折叠；
  - 链式代理在「高级」里，选择「前置代理」后生成 `dialer-proxy`。
  - **落地域名解析**（F-PRX-13）：节点的有效配置有 `dialer-proxy` 或 `x-front-proxy` 时显示（不论来自订阅原文还是用户补丁）。
    - 开关「经前置代理解析落地域名」，不置灰；新建链时默认打开并写入。开关只从节点的用户补丁读，订阅或导入原文里自带的同名键不显示、不采信，所以订阅原文自带 `x-front-proxy` 而用户没设置过的节点显示为关。
    - DoH 上游列表：未自定义时显示默认的 `https://1.1.1.1/dns-query`、`https://8.8.8.8/dns-query`（不写入），可增删，1 到 4 个；每项是 URL（`https://`，主机必须是 IP，有路径，不带用户信息、查询串、`#`）和可选的「证书名称」。证书名称只在服务商证书不含这个 IP 时填写，只用于校验证书，不作为 SNI 或 Host 发出；没有跳过证书校验的选项。
    - 说明文字写明：所有上游同时查询，第一个被接受的回答胜出，「域名不存在」也算回答；全部失败时连接失败，不会改用本地 DNS。主要影响 WireGuard、Hysteria2、TUIC 等 UDP/QUIC 落地和节点的 UDP 转发，TCP 落地的域名本来就由前置解析。设置按域名生效，共用同一服务器域名的其他节点也会经这个前置解析。关闭只是不生成策略，落地域名交给现有的 `proxy-server-nameserver`。
    - 节点详情页显示开关状态和上游。
    - 当前配置预览按域名列出结果：生成，或不生成的原因（设置不合格、已有策略覆盖、冲突、死锁或成环、前置无法列全、依赖无法静态分析、DNS 关闭、缺 `proxy-server-nameserver`、无法判断已有策略、前置不是代理（开关开着但没有前置，或前置是 DIRECT 等内置出口）、无需解析），以及开启的节点、受影响的其他节点、无法列出的代理集合。冲突、成环、「已有策略覆盖」直接显示，不只出现在告警里。
- 切换「YAML」可以直接编辑这个节点的字典。
- 保存：
  - 订阅节点：与 spec 求差异，存为 user_patch，提供「还原为订阅原始值」；
  - 节点库节点：直接写入 spec。

### 6.4 Xray 插件

- 多个 Xray 节点共用一个 Xray 子进程，每个节点一个 socks 入站（127.0.0.1、随机端口、随机账号）。mihomo 里生成同名的 socks5 代理指向它。
- Android：Xray 可执行文件打包为 `jniLibs/<abi>/libxray.so`，从 `nativeLibraryDir` 启动。
- **发行方式**：只有一个版本（完整版）。按 ABI 拆分出 APK，另外提供一个通用 APK。
- **✅ 验收**：
  - 固定 Xray 和 mihomo 的版本；
  - 准备一组固定的服务端配置样本；
  - 每个样本分别验证 TCP、UDP、DNS，以及 Xray 进程被杀后的恢复（core 自动拉起或 UI 报错）；
  - 结果要能重复对照。「某个节点切过去能用」不算验收。

### 6.5 桌面进程代理

关闭 TUN、保留系统路由时，只接管选中的程序，其他程序照常直连。不建虚拟网卡，只有 Windows 有。

#### 6.5.1 驱动

用 Windows Packet Filter（NDIS 过滤驱动，经 MIT 许可的 ndisapi-go 调用）。驱动由厂商签名，免费授权不含再分发，所以由用户从官方发布页安装，MimoX 负责下载、核对和打开安装程序。

代价要如实说明：驱动只能按地址和端口过滤，其他程序发出的包也要经过一次用户态；进程靠系统连接表查找。

#### 6.5.2 数据流

服务取得所有网卡发出的包，按五元组加地址族识别一条流，查出所属进程，再按规则处理：

- 命中「按配置规则」：新连接反射给服务的本地监听，经 socks 交给普通权限的 mihomo；
- 命中「直连」或没有命中：原样放行；
- 命中「拒绝」：丢弃；
- 暂时查不到所属进程：短暂保留再查，到时仍不知道就放行。

进程实例用「PID 加创建时间」标识，防止 PID 复用。一个 UDP socket 对多个目标时，每个远端是一条独立的流，回包送回对应的应用。服务启动前已建立的连接不接管。

#### 6.5.3 交给 mihomo

TUN 与进程代理都把选中的流量交给用户自己的 mihomo，由它按当前配置的规则分流。命中的程序和去向在连接页按程序显示。

**强制策略组。** 控制面为每个被强制的策略组在用户的 mihomo 里开一个只听回环、带同一组账密的 socks 入口，入口的 `proxy` 就是这个组。从它进来的 TCP 和 UDP 固定走该组，不看配置规则，也不看规则、全局、直连模式；组里当前选哪个节点仍由用户决定。入口只在内核启动时打开：运行中改接管模式，若需要的入口还没有，控制面会重启内核一次。

#### 6.5.4 进程匹配与子进程

- 进程实例 = `(PID, 创建时间)`，路径用 `QueryFullProcessImageNameW` 查询。
- 子进程：服务定时读取进程列表，记录父子关系。规则勾选「包含子进程」时，父进程实例命中则子孙实例都命中，父进程退出后仍然算数。
- 必测：启动器拉起游戏后立刻退出；PID 复用；同名 exe 在不同路径。
- 永远不抓：MimoX 自身（UI、core、服务、Xray）；回环；可选不抓局域网和组播。

#### 6.5.5 规则模型

规则存在控制面的 `proxifier_rules` 表：匹配方式（`exe_name`、`exe_path`、`name_glob`、`path_glob`）、匹配内容、是否包含子进程、动作（`follow_rules`、`force_group`、`direct`、`reject`）、强制的策略组和它所属的配置、开关和顺序，最多 512 条，按顺序第一条命中生效，TCP 和 UDP 一起处理。客户端启动或切换接管时只提交模式，规则与 TUN 设置由控制面在每次应用时读取。

**约定（✅ 验收）**：接管开启期间，强制规则的目标不可用时，**继续接管并拒绝该程序的新流量**，规则列表标红、首页提示重选策略组。「目标不可用」包括：
- 订阅更新后该组消失；
- 当前运行的不是目标所属的配置。新配置里有同名组也**不自动沿用**，需要用户重选一次；目标所属的配置被删除也一样。

不同情况下的后果要在界面和文档里写清楚：

| 情况 | 被抓程序的网络 |
|---|---|
| 强制目标失效（接管仍开着） | 新连接被拒绝；**不会**直连 |
| 用户主动关闭进程代理 | 新连接恢复直连（用户的明确操作） |
| 服务崩溃或被停止 | 驱动停止拦截，新连接走系统默认网络（**等于直连**）。界面在下次启动时提示「进程代理异常停止过」 |
| 已建立的 TCP 连接 | 上述任何切换都**不承诺**无缝转移：被接管的连接会断开，程序需要重连 |

服务崩溃时直连这一点无法在用户态完全避免（驱动拦截依赖活着的句柄），所以如实告知。若用户要求「崩溃也绝不直连」，需要另配系统防火墙规则，列为以后的可选项。

#### 6.5.6 权限与进程结构

不把整个 core 以 SYSTEM 运行。需要特权的操作由**功能受限的服务** `mimox-svc` 完成：

- 它只做两件事：运行 TUN，或运行进程代理。两者不同时运行。
- mihomo、配置解析、订阅下载、脚本覆写都在**普通用户权限**的进程里。
- 服务和控制面之间用命名管道通信，管道只允许**安装服务的那个用户**（以及管理员）连接；服务只接受白名单里的命令，不接受任意配置或路径。协议见[运行时契约](architecture/runtime-contract.md)。

#### 6.5.7 TUN 模式下按程序选去向

开启 TUN 时，同一套程序规则由服务的 TUN 执行：命中的程序按规则走配置规则、指定的策略组、直连或拒绝。规则界面和程序选择器与进程代理共用，界面上标明当前是哪一种。

#### 6.5.8 macOS / Linux

已有：`mimox-svc` 以 systemd 服务或 LaunchDaemon 运行，协议与 Windows 相同，提供 TUN 和 TUN 上的按程序分流（§6.5.7）。

之后（不开 TUN 的进程代理）：

- Linux：cgroup v2 + nftables 按 cgroup TPROXY 到 mihomo 的 tproxy 入站。
- macOS：NetworkExtension `NETransparentProxyProvider`，需要 Apple 开发者账号和签名授权，单独评估。

#### 6.5.9 ✅ 验收

用可控的测试程序，两端都记录实际出口：

- 同时运行两组流量：A 组命中进程规则走节点，B 组保持原有出口。
- TCP 大量快速短连接，统计漏判和误判。
- **同一个 UDP socket 对两个不同目标的双向通信**，回包不串；IPv4 和 IPv6 都测。
- 服务运行之前就已建立的连接不接管；服务退出时的行为与 §6.5.5 表格一致。
- 强制目标的策略组被删除或换了配置：新连接被拒绝而不是直连。
- 未选中程序的吞吐和 CPU 开销，与不开进程代理对比。
- 启动器快速退出、PID 复用、同名 exe 在不同路径。
- 实际游戏：登录、匹配、对局、语音、断线重连。兼容结论只限定到**实测过的游戏及其版本**。

---

## 7. UI

底部导航：首页 / 代理 / 配置 / 工具（标准模式起显示）/ 设置。设置在任何模式下都可见。

- **首页**：
  - 连接开关；
  - 当前配置；
  - **分组**（规则模式，订阅有多个手选组时）：`primary_group` 单独一行，点开可换；列表按订阅的顺序，没选过时写「请选择分组」；列表写明每组现在走哪个节点或直连、有几个分组跟随它。换分组只换首页显示哪一组，不改任何组的选择。只陈述，不推荐、不自动切换；首页不统计有几个分组走直连，因为有些本来就该直连。使用内置规则模板时主组固定、其他组跟随它，不显示这一行；节点库借用订阅规则时照常显示；
  - **这个分组的节点**：该组的当前选择，点开更换；
  - 速率曲线；
  - 订阅额度和到期；
  - 运行模式切换。
- **代理**：
  - 组卡片带类型徽标；
  - 手选组：点击节点即选中；
  - 自动组（url-test / fallback）：点击节点会弹出确认「固定到此节点？」；固定后显示「已固定 · 恢复自动」；
  - 负载均衡组：只展示，不能选；
  - provider 节点带「动态」标签；stale 节点显示为灰色，带「已移除」标签。
- **配置**：
  - 节点库固定显示在顶部；
  - 订阅卡片；
  - 「+」导入。
- **工具**：连接、日志、规则、覆写、分应用代理、诊断。
- **视觉**：Material 3 + 动态取色；宽屏时改为侧边导航 + 双栏布局。

---
