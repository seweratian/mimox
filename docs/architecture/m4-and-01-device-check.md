# M4-AND-01 真机/模拟器核对：UI 重新附着

> **历史归档（2026-12-23 标注）。** 旧内核启动路径、`mimox/core` 与 `mimox/core/state` 通道及其会话事实帧已从 Android 端删除，本清单不能再执行。现行真机签收见 [V3 发布与真机验收清单](../V3-RELEASE-CHECKLIST.md)。

本文件是 [M4-AND-01](implementation.md) 的人工验证清单。世代与实例的取舍（同一对象只收同代或更新的推送、换对象时世代取新帧自己的值、断开后旧对象迟到的推送丢弃）已由 `test/core_bridge/android_session_test.dart` 与 `android_core_session_test.dart` 覆盖，这里不再重复。真机要看的是**实际的 UI 重新附着**：UI 进程被杀或重开后，`MainActivity` 重新绑定 `:core`，从服务拿到的会话事实是否就是正在运行的那个服务对象和那一代，并且附着本身不启动、不停止、不重载 VPN。

本片只读：没有任何入口按这些事实做决定，VPN 写权与 FD 移交没有改动。

## 准备

- 用 PR #10 当前 HEAD 构建的 APK，记下完整提交 SHA 与 APK 的 SHA-256（`Get-FileHash -Algorithm SHA256 app-debug.apk`），以及 `adb shell getprop ro.build.version.release`、`ro.build.version.sdk`、`ro.product.model`。杀 `:core` 进程的步骤需要 `run-as`（debug 构建）或 `adb root`（模拟器）；只有 release 构建时第 3 步标“未做”。
- **通知卡片设为「普通通知」**（「设置 → VPN → 通知栏控制卡片」）后再做第 1—7 步。默认的控制卡片与媒体卡片在断开（包括被撤权后的停止）时要生成带「连接」按钮的空闲卡片，旧代码在那里调用 `VpnService.prepare()`，对以前授权过的 MimoX，这一调用会把 VPN 从另一个应用拿回。那是旧通知卡片的路径，归 M4-AND-02，不是附着的行为；第 8 步单独记录。
- 准备一份能连接的配置。
- 另开一个终端只看会话事实（`MainActivity` 每次把状态帧交给 Dart 时写一行，不含 secret）：

```powershell
adb logcat -c; adb logcat -s MimoXSession
```

每行形如 `push link=bound state=RUNNING instance=… generation=… auth=granted coreRun=…`。开头的词是这一帧怎么来的：`listen`（Dart 开始监听，交出最后一帧）、`push`（服务推送）、`disconnected`（`:core` 进程退出）。

- 进程号：

```powershell
adb shell pidof io.github.seweratian.mimox
```

```powershell
adb shell pidof io.github.seweratian.mimox:core
```

## 步骤

| # | 操作 | 预期 |
| --- | --- | --- |
| 1 | 打开应用，连接 | logcat 出现 `push link=bound state=RUNNING`，记下 `instance`（下称 I1）、`generation`（G1）、`coreRun`；`auth=granted`；`coreRun` 等于 G1；之前的 `STARTING` 帧 `generation=G1`、`coreRun=-1`、`auth=null`（从未连接时；内核尚未运行） |
| 2 | **UI 重新附着（重点）**：连接状态下从最近任务里划掉应用，确认 UI 进程号消失、`:core` 进程号不变；等 10 秒后再打开应用 | 首页显示已连接，配置与划掉前相同，没有弹 VPN 授权；logcat 出现 `listen` 与 `push link=bound state=RUNNING instance=I1 generation=G1`（两者先后取决于绑定与监听谁先完成；`listen` 若在推送之前，带的是 `link=unbound`），即同一对象、同一代，`coreRun` 不变；重新打开前后没有新的 `STARTING`／`STOPPING` 帧，通知栏的连接没有中断 |
| 3 | `:core` 被杀：UI 打开时结束 `:core` 进程（`adb shell run-as io.github.seweratian.mimox kill <pid>`，或 root 后 `adb shell kill <pid>`） | logcat 出现 `disconnected link=disconnected state=IDLE`；首页显示未连接，不再显示 I1 的状态。之后（系统重建服务，或再次连接）出现的推送带新的 `instance`（I2 ≠ I1），首页以它为准；之后没有任何一行再带 I1 |
| 4 | UI 与服务都换过之后再附着：在第 3 步之后重新连接（I2 或更新的对象），再按第 2 步划掉并重开 | 同第 2 步，`instance` 与 `generation` 为重开前最后一条的值 |
| 5 | 撤销授权：连接状态下打开另一个 VPN 应用并让它连接（授权转给它；只在系统设置里断开不会收回 MimoX 的授权，不算）；然后划掉并重开应用 | 撤销后的推送 `auth=revoked`；另一个 VPN 应用**保持连接**；重开后，服务对象没换时仍为 `auth=revoked`，换了新对象时为 `auth=null`（未知），任何情况下都不是 `granted`，直到再次连接；重开本身不发起连接 |
| 6 | 断开后重开：断开连接，划掉并重开应用 | 首页未连接；`push` 帧 `state=IDLE`，`coreRun=-1`，`auth=null`；不出现 `STARTING` |
| 7 | **附着不夺取授权（重点）**：MimoX 以前授权过、现在未连接；先让另一个 VPN 应用连接，再打开 MimoX 停留 30 秒，然后结束 `:core`（第 3 步的命令）让它重建，再停留 30 秒 | 另一个 VPN 应用始终保持连接、没有收到撤销；MimoX 的帧 `auth=null`、`coreRun=-1`；没有弹授权对话框，也没有 `STARTING` |
| 8 | **旧通知卡片撤权后的行为（只记录，归 M4-AND-02）**：卡片改回默认的「通知栏控制卡片」，MimoX 连接，再让另一个 VPN 应用连接（撤权） | 记录撤权后 30 秒内另一个 VPN 应用是否被断开、MimoX 是否重新出现 VPN 钥匙图标、logcat 的帧。若另一个 VPN 被断开，这是旧卡片路径 `buildIdleNotification` 调用 `prepare()` 所致，记入 M4-AND-02，不判本 PR 失败；第 5、7 步（普通通知）中另一个 VPN 必须保持连接 |

## 需要带回的结果

每步的 `MimoXSession` logcat 输出（整段即可）、两个进程号、第 2、3、5、7、8 步的首页截图（第 5、7、8 步连同另一个 VPN 应用的连接状态），APK 的源码 SHA 与 SHA-256，以及机型和 Android 版本（上面三条 `getprop`）。任何一步出现以下情况都停下并带回材料：重开后首页与 logcat 最后一帧不一致；重开后附着引起了新的连接或断开；第 3 步之后又出现带 I1 的帧；第 5、7 步（普通通知）中另一个 VPN 应用被断开。
