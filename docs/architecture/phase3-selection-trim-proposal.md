# Phase 3 选择持久化精简方案（第 2.3 版，未改代码）

**基线**：`origin/feat/native-first-phase4-validation-recovery` @ cb3d09d。对照：

- `origin/main` @ dd32e17
- `docs/SPEC.md`（1.0.15 规格）
- 1.0.15 的实际代码（main 的 `lib/app/app_state.dart`）

本方案只描述设计，不修改源码、数据库结构、分支或 PR。文中源码位置都指 cb3d09d，另有说明的除外。

## 修订记录

### 第 2.3 版：用户裁决与 GPT 第五轮审计

**用户裁决**（2026-12-16）：同组已有 Pending 时，采用 GPT 的"**替换前先结算**"。

- 新操作开始之前，先把旧 Pending 写进 Catalog。
- 结算失败时，只拒绝这个组的新操作，其他组照常。
- 这样，Mihomo 已确认过的选择不会因为一次新操作而丢失。

| 问题 | 处理 |
|---|---|
| F1：V2.2 先删除旧 Pending，新选择执行之前崩溃时，上一次已确认的选择会丢失 | 改为替换前先结算（§1.2）。这条规则同时用于运行中选择、路径选择和离线写入 |
| 路径上的多组 Pending 被一次性删除 | 改为逐组处理：结算 → 切换 → 回读 → 写库，然后才处理下一组（§3.2） |
| 部署时结算失败，新部署可能用到旧偏好 | 部署时，Pending 覆盖数据库中同组的偏好；Pending 一直保留到结算成功（§2.3） |
| `provider_pending` 由谁重新判断 | 两个现有入口：每次部署，以及 `reconcile_providers` 命令（`selection.go:206`）。Provider 删除和同名节点换了 Provider 的处理写明（§4.3） |
| C5 把 API 闸门说成保护运行中选择 | 改正（§1.3） |
| T1 与 CatalogEpoch 的矛盾 | **前提不成立**，见下。但"冻结的 NodeID 已被删除"的处理之前确实没写，本版补上（§1.2） |
| 补充测试 | T1b、T3b、T3c、T4a、T4f、T4g、T8f、T8g、T10c、T10d、T12d、T18（§8） |

**为什么说 T1 的前提不成立**：

- `BumpEpoch` 只在备份恢复时调用（`archive/catalog.go:173`）。订阅刷新不改变 CatalogEpoch。
- 所以"选择之后订阅刷新"不会因为 epoch 而被拒绝。
- 写库时实际起作用的是成员合法性校验。冻结的 NodeID-A 如果在刷新后被删除了，校验会失败，处理方式见 §1.2。任何情况下都不会改写成 NodeID-B。

### 早期版本

- **第 2.2 版**（GPT 第四轮）：
  - Pending 只在两个现有结算点处理；
  - 路径算法独立成 `selectpath` 包；
  - 第一条 MATCH 规则；
  - 改正部分成功时的描述；
  - JournalFault 的实际清除点。
- **第 2.1 版**：
  - 用户裁决首页主组与地球点击；
  - 采纳 GPT 第三轮的大部分意见。
- **第 2 版**：
  - 单一写入入口；
  - Pending 的真实位置；
  - 更正 store-selected 的历史；
  - Provider 来源按运行时成员计算；
  - 数据库处理。

---

## 0. 结论

- **产品语义不变**：Mihomo 是运行中选择的唯一事实源；MimoX 只保存用户偏好（NodeRef、GroupRef、BuiltinRef、RuntimeProxyRef）。偏好在部署时带给 Mihomo，之后以回读为准。
- **删除**：
  - 每组 `SelectionVersion`、CAS、tombstone、`ProfileStructureRevision`；
  - `sync_pending_selections` 命令；
  - `ApplyPending` 的多种结算状态。
- **替代它们的规则**：对某个（Profile, 组）的任何新写入，都先把这个组的旧 Pending 结算到 Catalog，并从 `state.json` 中删除、保存成功，然后才动引擎或写库。结算失败就拒绝这个组的新操作。由此得出两条保证：
  - 旧 Pending 不会覆盖之后的新选择；
  - 新操作完成之前崩溃，最多丢失这次新操作，上一次已确认的选择仍然保存在 Catalog 中。
- **保留**：
  - 按部署时冻结的身份解析成员；
  - 引擎回读确认；
  - `CatalogEpoch` 检查；
  - 每组最多一条 Pending；
  - Provider 缓存世代与 flights；
  - 成员合法性校验。
- **首页与地球**：
  - 主组：用户绑定的组；未绑定时自动取第一条 MATCH 的直接目标，并标注「自动」。
  - 地球点击：沿 1.0.15 的最短路径逐组切换，路径算法是共用的纯函数。

## 1. 选择写入

### 1.1 现状（cb3d09d）

| 写入路径 | 位置 | 锁 |
|---|---|---|
| 运行中选择、取消固定 | `session/selection.go:runtimeSelection`，在 `Coordinator.run` 的 goroutine 中执行 | 不持有 API 闸门，也不持有 `c.enter`；同一时刻只执行一条命令（`c.running`） |
| Pending 结算 | `coordinator.go:172`（Open）、`selection.go:255`（部署）、`syncPending` 命令 | 同上 |
| 离线设置、删除 | `api/product.go:setSelection` → `store.SetSelection` / `DeleteSelection` | API 闸门，**不经过 Coordinator** |
| 订阅刷新、编辑、备份恢复 | `api/refresh.go:60`、`api/backup.go:80` 等 | API 闸门 |

### 1.2 新规则

#### 共用步骤：结算同组 Pending

`PendingSelectionSync` 里没有目标组的记录时，跳过这一步。有记录时：

1. 通过 `SelectionPersister.WriteOffline` 把它写进 Catalog，校验规则见 §6.1。
2. 根据写入结果处理：

| 写入结果 | 处理 |
|---|---|
| 成功 | 进入 `c.enter`，删除这条 Pending，保存 `state.json`，然后继续 |
| 不可重试：epoch 不一致、Profile 已删除，或成员校验失败（例如节点已被删除） | 同样删除这条记录并保存，然后继续；回执带 `PendingSelectionDiscarded` 警告。这条记录已经永远写不进去，留着只会永久挡住这个组 |
| 可重试：数据库被锁、磁盘错误等 | **拒绝这次操作**，返回 `PendingSelectionUnresolved`，引擎和数据库都不变。其他组不受影响 |
| `state.json` 保存失败 | 拒绝，返回 `JournalFailed`，引擎不变。数据库里已经是结算后的值，和 Pending 内容相同。重启时会再结算一次，结果一样 |

保存成功后，经现有的 `publish()` 更新内存 State，并清除 `JournalFault`。

#### 运行中选择（`runtimeSelection`）

1. 读取 Observe，检查组是否存在、类型和成员是否合法。
2. 结算同组 Pending。失败就按上表拒绝，这时还没动引擎。
3. `driver.Select` 或 `Unpin`，然后用 `confirmChanged` 回读。
4. 用 `runtimeMember(dep, …)` 按部署时冻结的 `dep.Identity` 解析成员。
5. 通过 `SelectionPersister.Persist`／`Delete` 写库，然后按结果处理：

| 写库结果 | 处理 |
|---|---|
| 成功 | — |
| 可重试的失败 | `pendingPut` 记下这次操作 |
| 不可重试的失败：epoch 不一致、Profile 已删除、成员校验失败 | **不写入，也不留 Pending**。回执带 `SelectionNotSaved` 警告，说明原因。引擎已经切换，这是真实状态，回执照实反映 |

例如订阅刷新后，冻结的 NodeID-A 已被删除，就属于"成员校验失败"。这时绝不把它改写成同名的 NodeID-B。

6. `finish()` 在 `c.enter` 内更新 State，并保存 `state.json`（现有逻辑）。

`runtimeSelection` 只在第 2 步短暂进入 `c.enter`，不取 API 闸门。所以锁的顺序仍然只有一个方向：先闸门，再 `c.enter`。

#### 离线设置、删除（`Coordinator.WritePreference`）

API 处理函数在持有闸门时调用 `WritePreference(ctx, profileID, group, sel *Selection)`，它在 `c.enter` 内执行：

1. 目标 Profile 正在运行，或者正在执行的 `start`／`switch` 的目标就是它：返回 `UseSessionSelect`。
2. 结算同组 Pending。失败就按上表拒绝。
3. 通过 `SelectionPersister.WriteOffline` 写入新值。
4. `leave`。

**失败语义**：第 2 步成功、第 3 步失败时，返回 `CatalogWriteFailed`。这时数据库里是刚结算的旧 Pending 值，也就是上一次已确认的选择。**没有选择丢失**，用户看到错误后可以重试。

Session 不导入 catalog，写库只通过 `SelectionPersister` 接口。不新建 Manager，不加全局锁，不加状态机。

### 1.3 并发与崩溃保证

| # | 约束 | 保护什么 |
|---|---|---|
| C1 | 运行中选择只针对当前 Active Profile（`Submit` 对 select／unpin 要求 `s.Active != nil`） | 与离线写入隔离 |
| C2 | 同一时刻只执行一条运行命令（`c.running`） | 运行中选择之间串行 |
| C3 | 离线写入不能修改 Active Profile，也不能修改正在 start／switch 的目标 | 与运行中选择隔离 |
| C4 | Pending 的所有增删都在 `c.enter` 内 | State 修改串行 |
| C5 | 离线 `WritePreference` 与订阅刷新、编辑、备份恢复通过 API 闸门互斥 | 离线写入与其他 Catalog 编辑 |
| C6 | 运行中选择**不依赖** API 闸门 | 并发的 Catalog 变化由冻结的 `DeploymentIdentity` 和 `CatalogEpoch` 处理：身份不会错位，备份恢复会被 epoch 发现，被删除的节点会被成员校验拦下 |
| C7 | 新写入之前，同组的旧 Pending 已经结算到 Catalog，并从磁盘删除 | 旧 Pending 不会越过新操作继续存在 |

**规则**：

- **I1**：每个（Profile, 组）最多一条 Pending。
- **I2**：由 C7 可知，只要磁盘上有某个组的 Pending，它就是这个组最近一次已确认、但还没写进 Catalog 的选择。在它之后，这个组不会有新的写入。
- **I3**：所以结算时只需要检查 epoch 和成员合法性，不需要版本号。

**崩溃场景**：

| 场景 | 结果 |
|---|---|
| 数据库原来是 HK-01，选 JP-01 时写库失败，留下 Pending。之后选 HK-02，在 JP-01 结算完、引擎切换之前被杀 | 数据库是 JP-01，没有 Pending，重启后运行 JP-01。只丢了 HK-02 |
| 同上，但 HK-02 写库成功、`finish()` 之前被杀 | 数据库是 HK-02，没有 Pending |
| 同上，但 JP-01 结算时写库失败 | HK-02 被拒绝，返回 `PendingSelectionUnresolved`。引擎仍是 JP-01，Pending 仍在 |
| JP-01 已结算进 Catalog，但删除 Pending 时保存 `state.json` 失败，然后重启 | 重启时再结算一次，写入同一个值 JP-01。之后这个组的任何写入都要先完成这一步，所以不会覆盖后续操作 |
| 运行中写库失败 → 停止 → 离线改成 HK-01，或删除选择 | 离线写入先结算 JP-01，再写入 HK-01 或执行删除 |
| 选择之后、写库之前订阅刷新 | 用冻结的 NodeID 写入。节点还在：成功。节点已删除：`SelectionNotSaved`，不改写成其他 NodeID |
| 选择之后、写库之前备份恢复 | epoch 不一致，不写入，不留 Pending |
| 同一组连续两次运行中选择 | 由 C2、C7 保证 |

## 2. Pending 的持久化

### 2.1 位置

- Pending 存在 `State.PendingSelectionSync`（`session/model.go:365`）。
- `finish()` 和"结算同组 Pending"都会通过 `c.save()` 把它写进 `state.json`。
- 保存失败会设置 `JournalFault`（`coordinator.go:590`）。
- 下一次保存成功时，`publish()` 清除 `JournalFault`（`coordinator.go:258`）。

### 2.2 保证等级

| 故障窗口 | 行为（验收条件） |
|---|---|
| W1：引擎已切换到新选择，但写库或 `finish()` 保存完成之前进程被杀 | **只丢失这次新选择**。重启后恢复 Catalog 中上一次已确认的选择，这个值已经在 C7 中结算过 |
| W2：写库失败，`finish()` 保存 `state.json` 也失败 | 回执为 `Failed` 加 `volatile`，带 `JournalFailed`。Pending 只在内存中（见 §2.3） |
| W3：写库失败，`state.json` 保存成功 | 在下一个结算点处理 |

不采用"先写意图、崩溃后推断引擎执行到哪一步"的强恢复。

### 2.3 结算点与 JournalFault

| 结算点 | 位置 | 范围 | 失败时 |
|---|---|---|---|
| Open | `coordinator.go:172` | 全部 Pending | 保留，Open 照常完成 |
| 部署（start／switch） | `selection.go:255` | 目标 Profile 的 Pending | 见下 |
| 同组新写入 | §1.2 共用步骤 | 这个组 | 拒绝这次操作 |

**部署时结算失败的处理**：

1. **编译**：Session 把目标 Profile 剩下的 Pending 随部署请求交给编译。编译时，Pending 覆盖数据库中同组的偏好。新部署用的仍然是 JP-01，不会退回到旧值。
2. **部署后**：按现有流程回读确认。Deployment 的 `Selections` 记录实际生效的值。
3. **Pending 的去留**：保留，直到在某个结算点成功为止。部署成功不代表 Pending 已经持久化。回执带 `PendingSelectionUnsynced` 警告。
4. **部署失败**：Pending 保留不变。

**通用规则**：

- 结算使用现有控制调用的超时，不另设重试预算。
- 不做"每条命令前重试"，不做后台轮询。
- stop、repairSystemProxy 不结算 Pending。
- 删除 `sync_pending_selections` 命令（`session/actions.go:38`、`selection.go:226` 的 `syncPending`、`coordinator.go:630`），以及对应的 API 和 UI 入口。

**JournalFault**：

1. 出现 `JournalFault` 时，`Submit` 拒绝 stop 和 repairSystemProxy 以外的所有命令（`coordinator.go:471`）。
2. 下一次成功保存时，`publish()` 清除故障。通常是 stop 的 `Submit` 保存 Accepted 记录时（`coordinator.go:504`）。离线 `WritePreference` 的保存同样会清除。
3. 内存中的 Pending 会随那次保存一起写进 `state.json`，W2 由此转为 W3。
4. 如果保存仍然失败，继续阻止非安全操作。

`PendingSelectionEntry` 只保留 `ProfileID, Group, CatalogEpoch, Member, Fixed, Delete, UpdatedAtUnixMs`。

## 3. 首页主组与路径切换

### 3.1 首页主组（用户裁决）

在 `compiler/compiler.go:resolvePrimaryGroup` 中增加 `auto` 状态。

| 条件 | 状态 | 首页 |
|---|---|---|
| 保存了主组，组存在且类型为 select | `bound` | 显示组名和当前选择 |
| 保存了主组，但组不存在 | `missing` | 保留原记录，提示重新绑定，不回退到自动 |
| 保存了主组，但组类型不是 select | `invalid_type` | 同上 |
| 没有保存，是节点库模板 | `bound` | 模板主组 |
| 没有保存，有效 MATCH 的直接目标是 select 组 | `auto` | 显示组名加「自动」，可以改成别的组 |
| 没有保存，有效 MATCH 指向 DIRECT、REJECT、节点或 url-test，或目标不存在，或没有 MATCH | `unset` | 显示未绑定 |

- **有效 MATCH**：取编译后最终配置（覆写之后）中**第一条**顶层 MATCH。Mihomo 按顺序匹配，后面的 MATCH 不会生效。`sub-rules` 内部的 MATCH 不算。
- **改成别的组**：写入 `primary_group`。**恢复自动**：写入 NULL。
- `auto` 和 `bound` 经过 product API 交给 Flutter 和 OpenWrt 显示。
- SPEC 第 319 行改为：`NULL = 自动取第一条 MATCH 的直接目标（必须是手选组），首页标注「自动」；不是手选组时显示未绑定`。

### 3.2 路径切换（用户裁决）

**1.0.15 的行为**（main `app_state.dart:selectLeaf`）：

- 从主组出发，按成员顺序做广度优先搜索，找最短路径；
- 从内往外切换，已经选中的组跳过；
- 路径上的自动组直接固定。

**算法**：放在无依赖的小包 `controlplane/selectpath`，只有一个纯函数。Session 和 Compiler 都调用它，二者之间没有依赖。cb3d09d 中 Session 不导入任何内部包。

```go
// Shortest 返回从 root 到 leaf 的最短路径上需要切换的组，按从内到外的顺序。
// 只经过 select、url-test、fallback 组；同样长的路径按成员顺序取第一条。
func Shortest(groups map[string]Group, root, leaf string) ([]Step, bool)
```

**地球点击**（Session）：

- **入口**：`select` 命令加上 `path: true`，`group` 填主组，`member` 填被点的节点。如果被点的是直接成员，就只执行一次原生 `PUT`。
- **路径数据**：来自运行时 Observe，包括 Provider 的动态成员。
- **执行**：从内往外**逐组**处理。每个组依次执行下面 4 步，完成后才进入下一组：
  1. 结算这个组的旧 Pending（§1.2）；
  2. 调用 `driver.Select`，自动组则改为固定；
  3. 用 `confirmChanged` 回读；
  4. 写库。可重试的失败会为这个组留下 Pending（`pendingPut` 支持多个组）。
- **范围**：只改路径上的组。
- **中途失败**：在出错的那一步立即停止。
  - 回执为 `Failed`，列出已经改动的组和停在哪一步。
  - 已改动的组不回滚，它们的偏好已经保存，或者已经留下 Pending。
  - 还没处理到的组，旧 Pending 原样保留。
  - **不保证流量没变**：外层如果原本就指向这个子组，切换内层组会立刻改变流量。从内往外切换只能保证外层不会切到一个还没准备好的子组。界面按回执显示"部分完成"。
- **回执**：列出所有改动和固定的组。
- **找不到路径**：不改任何组，返回 `NotReachable`。

**为什么用最短路径**：

- 机场配置里，同一个节点常常既是主组的直接成员，又在地区组里。如果要求"路径唯一"，大多数点击都会被判为歧义。
- 不管走哪条有效路径，流量最终都到达被点的节点。
- 这也是 1.0.15 的行为。

**首选节点 PreferExit**（Compiler）：

- 调用同一个 `selectpath.Shortest`，输入是部署时的静态组成员，只写入计划中的选择。
- 主组为 `unset` 时，沿用 Phase 2 的分支：
  - 恰好一个直接包含首选节点的手选组：用它；
  - 多个或零个：不应用，分别发出 `PreferredNodeAmbiguous`／`PreferredNodeUnapplied`。

## 4. RuntimeProxyRef 与 Provider 来源

### 4.1 数据来源

成员名单来自运行时的 `ProviderStatus.Members`（`adapter/shared/providers.go`），也就是 Mihomo 的 `/providers/proxies`。

### 4.2 选择时记录什么

在 `runtimeSelection` 第 1 步之后读一次 `/providers/proxies`，超时 2 秒。

| 查询结果 | 记录 | 回执 |
|---|---|---|
| 成功，组内恰好一个 Provider 含有这个名字 | `RuntimeProxyRef{Group, Name, ProviderKind: "proxy", Provider}` | — |
| 成功，两个及以上 | `RuntimeProxyRef{Group, Name}` | `AmbiguousRuntimeMember` |
| 成功但没有任何 Provider 含有这个名字，或查询失败、超时 | `RuntimeProxyRef{Group, Name}` | — |

只有确认唯一时才填 Provider。`RuntimeProxyRef` 结构不变（`catalog/model.go:41`）。

### 4.3 恢复与重新判断

**前提**：组引用的**全部** Provider 都已加载、成员查询成功，才判断唯一性。否则记为 `provider_pending`，不根据当前能看到的部分成员下结论。

| 记录 | 前提满足时 |
|---|---|
| 填了 Provider | 名字在该 Provider 中存在，并且在组的全部运行时成员中唯一，才应用；否则报 stale |
| 没填 Provider | 名字在组的全部运行时成员中唯一，才应用；否则报 stale |

**重新判断的入口**：都是现有入口，不新增 Manager，也不新增轮询。

| 入口 | 时机 |
|---|---|
| 每次部署（start／switch） | 编译和激活时按上表判断 |
| `reconcile_providers` 命令（`selection.go:206`） | Provider 加载完成或更新之后（包括缓存世代变化），重放等待中的选择。Flutter、OpenWrt 网页和 CLI 都通过同一个 `/session/submit` 调用它 |

**生命周期中的几种情况**：

| 情况 | 结果 |
|---|---|
| 记录里的 Provider 被删除 | 编译时报 stale（`provider_missing`），不改绑到其他 Provider 里的同名节点 |
| 同名节点从 Provider A 移到 B（记录里写的是 A） | A 里已经没有这个名字，报 stale，用户重新选择 |
| 同上，但记录里没写 Provider | 按唯一性判断：只在 B 里出现，就应用 |
| 缓存世代变化后，名字变得不唯一 | 下一次判断时报 `ambiguous` |

### 4.4 真实引擎实测

在 Mihomo v1.19.34 上配置两个本地文件 Provider，两者都含有 `JP-01`。实测以下三点：

- `/proxies/{group}` 的 `all` 里，`JP-01` 出现几次；
- `PUT` 选中的是哪一个；
- `now` 显示什么。

不预设原生 `PUT` 能区分来自不同 Provider 的同名节点。

## 5. store-selected

**历史**：

- 1.0.x 只在 App 带入选择时才关闭 store-selected。
- V3-B（449e2cf）改为无条件关闭。
- Phase 3 把这个逻辑移到 `adapter/shared/render.go:281`，高级设置也不能打开。

**结论**：保持无条件关闭。理由：

- Mihomo 的缓存按组名存储，不区分 Profile；
- 这个缓存会覆盖 App 带入的选择；
- 在 Android 嵌入的核心里，这个缓存是进程单例。

**SPEC §3.6 第一条修订为**："不使用 mihomo 的 `store-selected`，高级设置也不能打开。选择偏好完全由 App 管理；没有偏好的组不带入任何选择，初始选择由 Mihomo 按原始配置决定，App 读取实际的 `now` 显示。"

## 6. 数据库与状态文件

### 6.1 写库校验（保留）

**设置**：`Persist` 和 `WriteOffline` 在同一个 SQLite 事务内检查以下各项，然后写入。

- 成员恰好是四种类型之一；
- NodeID 属于这个 Profile 的有效存储范围；
- `RuntimeProxyRef.Group` 等于所属组；
- `ProviderKind` 和 `Provider` 要么都填，要么都不填；
- Profile 存在，组名合法；
- `catalog_epoch` 与请求的一致。

**删除**：`Delete` 和 `WriteOffline(nil)` 只检查 Profile 是否存在、epoch 是否一致，**不检查组或节点是否还存在**。

校验失败属于"不可重试"，按 §1.2 处理。

### 6.2 删除的部分

**版本表**：

- 在 `controlSchema` 中，把 `CREATE TABLE IF NOT EXISTS mimox_selection_versions` 换成幂等的 `DROP TABLE IF EXISTS`；
- 删除 `BumpEpoch` 中对这张表的引用（`store.go:197`）；
- `user_version` 不变。

实施时验收：没有任何代码再访问这张表；备份导出和恢复不包含它，也不依赖它。

**`catalog/selections.go` 中删除**：

- `SelectionBase`、`readSelectionBase`
- `WriteSelection`、`ApplyPendingSelection`、`PendingResult`
- `ProfileStructureRevision`、`structureQuery`、`hashQuery`

**旧 `state.json`**：

- 解码时不拒绝未知字段（`statefile/file.go:45`）。
- Open 结算时：
  - 旧 Draft 的 Delete 条目（含 `profileId`、`group`、`catalogEpoch`、`delete`）：按新格式就是合法的删除，通过 `WriteOffline(nil)` 结算。
  - 不是 Delete、且 `Member` 为空的条目：丢弃，并记一行日志。
- 不写迁移代码。

### 6.3 接口

`session.SelectionPersister`：

| 方法 | 用途 |
|---|---|
| `Persist(ctx, dep, group, epoch, intent)` | 运行中选择 |
| `Delete(ctx, dep, group, epoch)` | 运行中取消固定 |
| `WriteOffline(ctx, profileID, group, epoch, sel *Selection)` | 离线写入和 Pending 结算；`nil` 表示删除 |

三个方法都要返回一个错误分类，区分"可重试"和"不可重试"（§1.2）。

删除 `PrepareSelect`、`PrepareUnpin`、`ApplyPending`。

## 7. Phase 3 处理清单

| 项 | 处理 |
|---|---|
| `adapter/shared`（5d5cd7f）、超时与 Provider API、就绪探测（b3a53ad） | 保留 |
| Provider 缓存世代（18ad326）与 flights | 保留 |
| 5bf712a、4ce37c3、f41e583、2b8dcc7、0cecbab、25380a7 | 保留 |
| `runtimeMember`、`confirmChanged` | 保留；补上 Provider 来源 |
| 2f6f7c5 统一 RuntimeProxyRef | 保留，结构不变 |
| `reconcile_providers` 命令 | 保留，作为 Provider 重新判断的入口 |
| 成员合法性校验 | 保留；删除时放宽 |
| `CatalogEpoch` 检查 | 保留 |
| 每组版本号、CAS、tombstone、`ProfileStructureRevision` | 删除 |
| `PendingSelectionSync` | 保留，每组一条；替换前先结算 |
| `sync_pending_selections` 命令、`ApplyPending` 的结算状态 | 删除 |
| 离线 `setSelection` | 改为经过 `Coordinator.WritePreference` |
| `resolvePrimaryGroup` | 增加 `auto` 状态，按第一条 MATCH 判断 |
| 地球路径切换 | 从 Flutter 移到 Go；逐组处理；算法放在 `controlplane/selectpath` |
| `PreferExit` | 恢复 Phase 2 的行为，改为调用 `selectpath` |
| `store-selected=false` | 保持；修订 SPEC |
| DNS 查询接口和页面（64d70af、7ba566f 中的相关部分） | 拆成独立 PR |

## 8. 验收测试

"子进程"指用子进程运行 Coordinator，在指定位置 kill 它，然后重启。

| 编号 | 测试 | 验收要求 |
|---|---|---|
| T1 | 选择之后、写库之前订阅刷新，同名节点改指新的 NodeID，旧节点仍在 | 保存的是部署时冻结的旧 NodeID |
| T1b | 同上，但旧节点已被删除 | 不写入，不留 Pending，回执带 `SelectionNotSaved`；Catalog 中没有新 NodeID |
| T2 | 选择之后、写库之前备份恢复 | epoch 不一致，不写入，不留 Pending |
| T3 | 写库失败、`state.json` 保存成功，然后重启 | Open 结算写入 |
| T3b | 写库失败留下 JP-01 Pending，再 switch 到这个 Profile，结算时数据库被锁；然后重启 | 部署使用 JP-01，回执带 `PendingSelectionUnsynced`，Pending 保留；重启后 Open 结算成功，数据库变为 JP-01 |
| T3c | 子进程：Pending 已结算进 Catalog，删除时保存 `state.json` 前被 kill；重启，再选 HK-02 | 重启时重复结算写入同一个值；HK-02 写入后不再被覆盖 |
| T4a | 写库失败，`state.json` 也保存失败 | 回执为 `Failed` 加 `volatile`，带 `JournalFailed`；普通命令返回 `CleanupRequired`；stop 的 `Submit` 保存成功后故障清除，`state.json` 包含 Pending；重启后 Open 结算成功 |
| T4b | 子进程：引擎已切换，`finish()` 保存之前被 kill | 恢复上一次已确认的选择，没有残留 Pending |
| T4c | 子进程：JP-01 Pending 存在 → 选 HK-02，写库成功后、`finish()` 之前被 kill | 数据库为 HK-02，`state.json` 没有 JP-01 |
| T4f | 子进程：数据库为 HK-01，JP-01 Pending 存在 → 选 HK-02，JP-01 结算并保存后、引擎切换之前被 kill | 重启后数据库与运行都是 JP-01，没有 Pending |
| T4g | JP-01 Pending 存在，结算时数据库被锁，此时选同组 HK-02，再选另一组 | 同组返回 `PendingSelectionUnresolved`，引擎未调用 `PUT`，Pending 保留；另一组正常切换 |
| T4h | Pending 结算时节点已被删除 | 删除这条 Pending，回执带 `PendingSelectionDiscarded`，新操作继续 |
| T5 | 对运行中的 Profile，或正在 start／switch 的目标，调用离线 `setSelection` | 返回 `UseSessionSelect`，Catalog 不变 |
| T6 | 运行中写库失败 → 停止 → 离线设为 HK-01 → 重启 | 结果为 HK-01 |
| T6b | 离线写入：同组 Pending 结算成功，新值写库失败 | 返回 `CatalogWriteFailed`，数据库为结算后的旧 Pending 值 |
| T7 | 同 T6，但离线操作是删除 | 重启后没有选择 |
| T7b | 离线删除一个组已不存在的选择 | 删除成功 |
| T8 | 路径：直接成员、一层子组、两层子组 | 直接成员只调用一次 `PUT`；子组从内往外切换；已选中的组跳过 |
| T8b | 节点既是直接成员，又在地区组内 | 只调用一次 `PUT` |
| T8c | 两条一样长的路径 | 按成员顺序取第一条，结果确定 |
| T8d | 路径中途 `PUT` 失败 | 停止；回执列出已改动的组；它们的偏好已保存；外层组不变 |
| T8e | 真实 Mihomo：路径经过 url-test 和 fallback | `now` 等于目标并处于固定状态；偏好为 `fixed`；重新部署后仍固定；在代理页取消固定后恢复自动 |
| T8f | 三层路径的每个组都有 Pending；第一组成功，第二组 `PUT` 失败 | 第一组的新偏好已写入；第二组的旧 Pending 已结算；第三组的旧 Pending 原样保留 |
| T8g | 路径选择时第二组写库失败 | 第二组留下 Pending；第一组的偏好已写入；回执如实显示 |
| T9 | PreferExit：主组为 `unset`，首选节点所在的直接候选组只有一个，或有多个 | 只有一个时应用；多个时不应用并发出警告 |
| T9b | PreferExit 和地球点击给 `selectpath.Shortest` 相同输入 | 得到相同的路径 |
| T10 | 真实 Mihomo：两个 Provider 都有 JP-01 | 不填 Provider，回执有警告；恢复时报 stale |
| T10b | 选择时 Provider 查询失败，两个 Provider 都有 JP-01 | 恢复时：还有 Provider 没加载完则为 `provider_pending`；全部加载完则为 `ambiguous` |
| T10c | Provider 缓存世代变化后，同名节点出现在第二个 Provider 中，然后执行 `reconcile_providers` | 报 `ambiguous`，不静默绑定 |
| T10d | 记录里的 Provider 被删除 | 报 `provider_missing`，不改绑到其他 Provider |
| T11 | 组引用两个 Provider，节点名只出现在其中一个 | 记录的 Provider 准确 |
| T12a | 首页主组：NULL，MATCH 分别指向 select 组、DIRECT、url-test、不存在的组；以及保存的主组被删除 | 依次为 `auto`、`unset`、`unset`、`unset`、`missing` |
| T12b | 多条 MATCH；覆写改变了第一条 MATCH 的目标 | 取覆写后最终配置中第一条顶层 MATCH 的目标，第二条不起作用 |
| T12c | 首页点击主组的直接成员 | 只调用一次 `PUT /proxies/{主组}` |
| T12d | 真实 Mihomo：地球点击两层深的 JP-01，再经混合端口发起一次真实请求 | `GET /proxies` 中路径上各组的 `now` 正确；`GET /connections` 中这条连接的 `chains` 包含 JP-01。要求：JP-01 用 `type: direct`；目标是本地 HTTP 测试服务；请求关闭 keep-alive，URL 带唯一路径，以便确认是这次新建的连接 |
| T14 | 订阅更新后某个组或成员被删除，然后启动 | 报准确的 stale，启动不被阻断 |
| T15 | 普通 Profile 没有保存主组；节点库单节点模板 | 前者按 §3.1 取第一条 MATCH 指向的 select 组，状态为 `auto`；后者绑定模板主组 |
| T16 | 有 Pending 时执行 stop 和 repairSystemProxy | 不结算 Pending，耗时不受影响 |
| T17 | 代理页 API | 列出全部原生策略组，每个组都能单独控制 |
| T18 | 用 cb3d09d 生成的旧 `state.json` 启动，其中含 Delete 条目和旧格式的选择条目 | 正常打开；Delete 条目经 `WriteOffline(nil)` 删除了数据库中的选择；旧格式选择条目被丢弃，并有日志 |

## 9. 不在本方案内

- Native-First 边界修复放进 PR A：借用规则的未知目标、自引用成员、重复成员、Provider 异常条目、MimoX 生成的空组。
- Android 三 ABI 的 CI 验收、CreateLocalYAML、Relay 迁移各自处理。
- 本方案只覆盖选择系统，不证明 1.0.15 的整体重构已经完成。Go 控制面完整接管、无界面运行和 OpenWrt 验收，由整体架构验收负责。

## 10. 实施与方案的差异

实施分支 `feat/native-first-phase3-trim`。以下几处和正文不同，按实际代码为准：

| 方案 | 实施 | 原因 |
|---|---|---|
| `selectpath.Shortest(groups map[string]Group, …)` | `Shortest(groups map[string][]string, root, leaf)`，返回 `[]Step{Group, Member}` | 算法只用成员名单。组的类型由调用方决定是否固定 |
| PreferExit 在 Compiler 中调用 `selectpath` | 路径由 Compiler 计算（`compiler/preferred.go`，结果在 `Result.PreferredExit`）；Session 的 `Candidate.PreferExit` 只把结果或警告并入计划 | 「这次部署要不要用首选节点」取决于上一次部署，只有 Session 知道；路径本身只取决于编译结果。路径上的 url-test、fallback 组固定 |
| 架构边界 | Session 和 Compiler 都可以导入 `selectpath`；`selectpath` 不导入任何内部包 | `arch_boundary_test.go` 和 `isolation_test.go` 已写明这个例外 |
| `SelectionPersister` 三个方法 | 两个：`Member`、`Write`（`Write` 的 member 为 nil 即删除） | 删除不需要单独的方法 |
| 原因代码 `provider_pending`、`provider_missing` | 沿用现有的 `provider_initial_failed`、`member_missing` | 界面和测试已按现有代码处理 |
| T18：旧格式选择条目丢弃，并有日志 | 按方案实现。日志写在 `settleEntry`，所有丢弃（包括数据库永久拒绝的条目）都会记录 | 打开时和部署前结算的调用方没有地方显示警告 |
| §4.2「查询成功」 | 组里有任何 Provider 还没加载出成员，就不记录来源 | 与恢复时的判断一致：没加载完就不下结论 |

真实 Mihomo 验收：T8e 和 T12d 在 `TestPhase3TrimStockEnginePathSelect`，T10 在 `TestPhase3TrimStockEngineProviderSources`，T10e 在 `TestPhase3TrimStockEngineEmptyProvider`，都已加入 CI 的 stock mihomo 任务。

## 11. 测试矩阵对账

下表把 §8 的每一条对到实际的测试函数。「级别」：单元＝假引擎和假 Persister；Catalog＝真实 SQLite Catalog；真实引擎＝CI 中原版 Mihomo v1.19.34。

| 编号 | 测试 | 级别 | 覆盖说明 |
|---|---|---|---|
| T1 | `api.TestSelectionPersisterKeepsTheFrozenNodeAcrossARefresh` | Catalog | 真实刷新让 Beta 换成新 NodeID、旧节点保留为过期节点；写库仍写冻结的旧 NodeID |
| T1b | 同上；`session.TestSelectRefusedForGoodNeverBecomesPending` | Catalog＋单元 | 旧节点删除后写库被永久拒绝；Session 回执为 `SelectionNotSaved`，不留 Pending |
| T2 | `api.TestSelectionPersisterAfterEpochChange`；`session.TestSelectRefusedForGoodNeverBecomesPending` | Catalog＋单元 | epoch 变化后写库被拒绝且数据库不变；Session 回执为 `StaleEpoch`，不留 Pending |
| T3 | `session.TestPendingSettlesAtOpenAndBeforeTargetCompile` | 单元 | Open 时结算；另一个 Profile 的条目保留 |
| T3b | `session.TestAnUnsettledPendingChoiceStillDecidesTheStart` | 单元 | |
| T3c | `session.TestASettledEntryLeftInTheJournalIsHarmless` | 单元 | 见下方「崩溃测试的做法」 |
| T4a | `session.TestReceiptDurability` | 单元 | |
| T4b | `session.TestKilledBeforeTheSaveLosesOnlyTheNewChoice` | 单元 | 见下方「崩溃测试的做法」 |
| T4c | `session.TestKilledAfterTheNewWriteLeavesNoOlderPending` | 单元 | 同上 |
| T4f | `session.TestKilledAfterTheSettleKeepsTheConfirmedChoice` | 单元 | 同上 |
| T4g | `session.TestUnresolvedPendingRefusesOnlyItsGroup` | 单元 | |
| T4h | `session.TestARefusedPendingChoiceIsDroppedWithAWarning` | 单元 | |
| T5 | `session.TestWritePreferenceRefusesTheRunningProfile` | 单元 | |
| T6、T6b、T7、T7b | `session.TestWritePreferenceSettlesThePendingChoiceFirst` | 单元 | |
| T8 | `selectpath.TestShortestFindsTheShortestPath`；`session.TestPathSelectSwitchesEveryGroupOnThePath`；`session.TestPathSelectSkipsGroupsAlreadySet` | 单元 | 算法与执行两半 |
| T8b | `selectpath.TestShortestFindsTheShortestPath`（shallow）；`session.TestPathSelectOfADirectMemberIsOnePut` | 单元 | 只调用一次 `PUT` |
| T8c | `selectpath.TestShortestFindsTheShortestPath`（JP-2） | 单元 | |
| T8d | `session.TestPathSelectKeepsWhatChangedBeforeAFailure` | 单元 | |
| T8e | `stockengine.TestPhase3TrimStockEnginePathSelect` | 真实引擎 | |
| T8f | `session.TestPathSelectSettlesEachGroupInTurn` | 单元 | |
| T8g | 同上 | 单元 | |
| T9 | `compiler.TestPreferredExit`；`session.TestPhase2PreferExitAppliesTheCompilersChoices` | 单元 | Compiler 计算，Session 应用 |
| T9b | `compiler.TestPreferredExitTakesTheGlobesPath`；`session.TestGlobePathPinsTheAutoGroups` | 单元 | 两边用同一组输入 |
| T9c（新增） | `compiler.TestPreferredExitThroughFallbackGroups` | 单元 | select→fallback→url-test、select→fallback、fallback 套 fallback：自动组都固定，select 组不固定；load-balance 不在路径上 |
| T10 | `stockengine.TestPhase3TrimStockEngineProviderSources` | 真实引擎 | |
| T10b | `session.TestSelectRecordsTheProvidersThatHoldTheProxy`；`api.TestRuntimeMemberRecordsAProviderOnlyWhenUnambiguous`；`shared.TestRuntimeSourceDecidesByTheProvidersThatHoldTheName` | 单元 | |
| T10c、T10d | `shared.TestRuntimeSourceDecidesByTheProvidersThatHoldTheName` | 单元 | 判断函数 `runtimeSource` 由启动回放和 `reconcile_providers` 共用；没有单独的「缓存世代变化后 reconcile」端到端测试 |
| T10e（新增） | `stockengine.TestPhase3TrimStockEngineEmptyProvider` | 真实引擎 | Provider 文件没有节点时 Mihomo 拒绝加载，所以「成员为空」就是「没加载」；只在另一个 Provider 里的节点不记来源，重启时报 `ProviderFailed` |
| T11 | `session.TestSelectRecordsTheProvidersThatHoldTheProxy`；`stockengine.TestPhase3TrimStockEngineProviderSources`（HK-01） | 单元＋真实引擎 | |
| T12a、T12b | `compiler.TestPrimaryGroupFromTheFirstMatch` | 单元 | |
| T12c | `session.TestPathSelectOfADirectMemberIsOnePut` | 单元 | |
| T12d | `stockengine.TestPhase3TrimStockEnginePathSelect` | 真实引擎 | |
| T14 | `session.TestRollbackReplaysTheOldDeploymentWithItsWarnings`；`compiler.TestResolveSelectionsKeepsStaleChoices` | 单元 | 组已不存在：启动成功，警告 `group_missing` |
| T15 | `api.TestPhase2CustomGlobalAndBuiltInTemplateAndBorrowLibrary` | Catalog | |
| T16 | `session.TestStopLeavesPendingChoicesAlone` | 单元 | |
| T17 | `stockengine.TestPhase2StockEngineNativeGroupOrderAndTypes`；`session.TestUnpinOnlyForURLTestAndFallback`；`api` 的 `/v1/session/proxies` 测试 | 真实引擎＋单元 | |
| T18 | `session.TestPendingEntriesOfTheDraftJournal` | 单元 | 检查日志内容 |

**崩溃测试的做法**：§8 写的是「子进程被 kill」。实际实现在同一进程里模拟：`kill()` 之后，日志的保存和 Catalog 的写入都不再生效，再用 `onDisk()` 读出磁盘上剩下的状态，用它重新 Open。这样能精确卡在每个时序点上，但不覆盖操作系统层面的写入中断。`state.json` 由 `statefile` 先写临时文件再改名替换，这一层目前没有专门的测试。

**不在本表的编号**：测试注释里的 T20–T31、`native_first_phase3_test.go` 的 T14/T15、`local_yaml_test.go` 的 T16、`androidhost` 的 T18，来自旧 Phase 3（#76）或 Phase 4 方案的编号，和本表无关。T4e（日志删不掉已结算的条目时拒绝新选择）是本表之外补充的用例。
