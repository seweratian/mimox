# M4-WIN-02 Windows 真机/VM 核对步骤

本文件是 [M4-WIN-02](m4-task-cards.md)（捕获写入归宿主）的人工验收清单。开发机上的自动测试只用假服务和假管道，不安装 `mimox-svc`、不开真实 TUN；以下步骤由用户在 Windows 真机或 VM 上、**同一个登录会话**里执行。结果决定是否评估启用 `session.hostCapture`（默认关闭）。

## 候选构建

| 项 | 值 |
| --- | --- |
| 源码 | `refactor/m4-win-02-followup` 的 `035910226440d8fe867d48ede25814aa01d71ea5`（PR #14：合并提交 `8489122` 之上的 P2 收尾 `b34db6c` 与本清单）。之后只改文档的提交不影响这个构建 |
| 包 | [草稿预发布 `m4-win-02-acc-0359102`](https://github.com/seweratian/mimox/releases/tag/untagged-25fc7c510d3fe2e57d9c) 的 `mimox-m4-win-02-acc-0359102.zip`，76,233,149 字节，SHA-256 `DAD0B62F48CD7BA4E7CDC670FEF3F803BE3CEFF4C524ABD0F0C980D389A37A2D`（草稿只有仓库协作者能下载） |
| 应用 `mimox.exe` | `CE80277AB18BF26368FDC6B46E6D1F0B9F7463B856687457D859D2E88B42B97F`（Flutter 启动器，与上一候选相同） |
| 应用 `data\app.so` | `D97F46B4F7AD679FCCFDCA72D4B5F91049398D4838D022A4E14942C718AAF2A0`（Dart 代码） |
| 内核 `mimox-core.exe` | `8E160E11183E0421429F787741B6A02A1862DDA1C7F4C30490034448B8BE4B5F`，mihomo v1.19.34 |
| 服务 `mimox-svc.exe` | `465E8918F8313FD5607852F9D8F7653E17DDE567925589BF39FEF17DB45AE5F8`，服务构建号 1.0.15 |

上一候选（合并提交 `8489122`，不含 P2 收尾）已作废。

开始前在设备上核对哈希：

```powershell
Get-FileHash -Algorithm SHA256 .\mimox.exe, .\data\app.so, .\mimox-core.exe, .\mimox-svc.exe | ForEach-Object { '{0}  {1}' -f $_.Hash, (Split-Path $_.Path -Leaf) }
```

## 准备

- 解压到一个新目录，从该目录运行。先退出平时安装的 MimoX：两者共用数据目录、会话锁和服务。
- 在「进程代理与 TUN → 服务」里安装候选包里的 MimoX 服务（Windows 会弹一次管理员授权）。构建号不能区分新旧：旧候选包（`8489122`）与本候选包的服务都报 1.0.15，应用可能认为已是最新而不提示更新。所以用干净 VM，或先在「进程代理与 TUN → 服务」里**卸载服务**，再从本候选包**安装服务**；然后按下面的「同版本服务核对」确认 Windows 实际加载的是本候选包的服务文件。
- 进程代理步骤需要 Windows Packet Filter 驱动（PowerShell 里运行 `sc.exe query ndisrd` 能查到；`sc` 在 PowerShell 里是 `Set-Content` 的别名，必须写 `sc.exe`）。第 6 步需要**没有**这个驱动的状态：用另一台设备，或在本步前卸载驱动并重启，做完再装回。
- 在「高级设置 → 实验」里打开「单一会话宿主（M3）」，除第 10 步按步骤关闭外全程保持打开。「捕获写入归宿主（M4）」在第 1 步保持**关闭**，第 2 步起打开。
- 准备一个能用的配置；记下应用的混合端口（下文写作 `<port>`）。

### 同版本服务核对

在**管理员** PowerShell 里运行（只读）：

```powershell
$svc = Get-CimInstance Win32_Service -Filter "Name='MimoXSvc'"
$svc | Select-Object Name, State, StartMode, ProcessId, PathName | Format-List
# 服务配置指向的文件
$exe = ($svc.PathName -replace '^"([^"]+)".*$', '$1') -replace '^(\S+\.exe).*$', '$1'
(Get-FileHash -Algorithm SHA256 $exe).Hash
# 正在运行的服务进程实际加载的文件
$run = (Get-CimInstance Win32_Process -Filter "ProcessId=$($svc.ProcessId)").ExecutablePath
$run; (Get-FileHash -Algorithm SHA256 $run).Hash
# 回读里的构建号
.\mimox-core.exe svc --% {\"cmd\":\"status\"}
```

期望：`State` 为 `Running`；`PathName` 与运行进程的路径都是 `C:\Program Files\MimoX\mimox-svc.exe`；两个哈希都等于候选表里 `mimox-svc.exe` 的 `465E8918F8313FD5607852F9D8F7653E17DDE567925589BF39FEF17DB45AE5F8`；回读的 `build` 为 `1.0.15`。哈希不符（例如仍是旧候选的 `DAFDBEF6B42EA11D…`）就停下，先卸载重装，不开始后面的步骤。

### 只读回读命令

在解压目录里运行，不改动任何状态：

```powershell
# 服务实际回读（M4 宿主也只读这一条）
.\mimox-core.exe svc --% {\"cmd\":\"status\"}

# 宿主日志：最近的回执与交接
$h = Get-Content "$env:APPDATA\io.github.seweratian\mimox\session\host.json" -Raw | ConvertFrom-Json
$h.receipts | Select-Object -Last 3 | ForEach-Object {
  [pscustomobject]@{ gen = $_.generation; cmd = $_.command; status = $_.status; error = $_.error
    writes = ($_.captureWrites | ConvertTo-Json -Compress -Depth 6); after = ($_.after | ConvertTo-Json -Compress) } } | Format-List
$h.handoffs | Select-Object -Last 1 | ConvertTo-Json -Depth 6
$h.captureHold; $h.captureReleases | Select-Object -Last 1 | ConvertTo-Json -Depth 6

# 本机代理是否可用（不经系统代理）
curl.exe -s -o NUL -w "%{http_code}`n" -x http://127.0.0.1:<port> https://www.gstatic.com/generate_204
```

`host.json` 里只有配置编号、代次、实例号、资源状态和服务回复的摘要；回复里的凭据已在适配层换成 `***`。

## 读回执

- 每条回执的 `captureWrites` 按发出顺序列出捕获写入：`op`（服务命令名）、`role`（`apply`、`switch`、`release`、`retry`、`compensate`）、`want`、`target`、`read`（写后立即回读的捕获）和 `readEvidence`。
- 正常发出并有回复的步骤没有 `sent` 字段。`sent: false` 表示确定没有送达服务（附原因），`sent: "unknown"` 表示可能已送达。
- 先停后启的那一步带 `gapMs`。
- 回执的 `status` 按这次写入的目标结算，`error` 写明原因和实际读数。

## 步骤与期望

| # | 操作 | 期望（界面 + 服务回读 + 回执） |
| --- | --- | --- |
| 1 | 「单一会话宿主（M3）」**打开**、「捕获写入归宿主（M4）」**关闭**，选 TUN，连接、断开 | 捕获写入走旧路径，与 M3 宿主下的上一版本相同；服务回读连接后 `running: true`、断开后 `running: false`；`connect`／`disconnect` 回执 `succeeded`，但都没有 `captureWrites` |
| 2 | 打开 M4，选 TUN，连接 | 首页显示 TUN 已启用；服务回读 `running: true`；`connect` 回执 `succeeded`，一步 `start`／`apply`、`read: tun` |
| 3 | 连接状态下把 TUN 切到进程代理 | 切换成功；服务回读 `proxify: true`、`running: false`；`internal:capture` 回执 `succeeded`，依次为 `stop`／`switch`、`read: off` 和 `proxify`／`apply`、`read: proxify`，后一步带 `gapMs` |
| 4 | 再从进程代理切回 TUN | 服务回读 `running: true`、无 `proxify`；回执依次为 `proxify_stop`／`switch`、`read: off` 和 `start`／`apply`、`read: tun` |
| 5 | 断开 | 服务回读 `running: false`；`disconnect` 回执 `succeeded`，一步 `stop`／`release`、`read: off`；本机代理随内核一起停止 |
| 6 | **没有驱动**时：选 TUN 连接，然后切到进程代理 | 提示「进程代理需要 Windows Packet Filter 驱动」；`internal:capture` 回执 `failed`，`error` 为 `capture to proxify: the Windows Packet Filter driver is not installed (reads off, wanted proxify)`，只有一步 `stop`（`target: proxify`、`read: off`），没有 `proxify` 写入；服务回读 `running: false`、无 `proxify`；**内核仍在运行**，`curl` 经本机代理返回 `204` |
| 7 | 没有驱动时，TUN 与进程代理都不选，连接后再选进程代理 | 提示需要驱动；仍落一张 `failed` 的 `internal:capture` 回执，没有捕获写入，`after.capture: off`；内核运行，`curl` 返回 `204` |
| 8 | （装回驱动后）M4 打开，TUN 连接中从托盘点「退出」 | 进程结束；之后服务回读 `running: false`；`exit` 回执 `succeeded`，一步 `stop`／`release`、`read: off`；`handoffs` 末条 `to: exit`，`observed.capture: off`，`error` 为 null |
| 9 | 进程代理连接中退出 | 同第 8 步，步骤为 `proxify_stop`；服务回读无 `proxify` |
| 10 | M4 打开，TUN 连接中关闭「单一会话宿主（M3）」（交回旧路径） | `handoffs` 末条 `from: host:…`、`to: legacy`、`observed.capture: tun`、`error` 为 null；TUN 继续运行（服务回读 `running: true`）；之后用旧路径断开，服务回读 `running: false` |
| 11 | 交回后再打开 M3 与 M4，连接，再关闭「捕获写入归宿主（M4）」，然后断开 | 关闭 M4 后的写入按旧路径执行（回执不再有 `captureWrites`）；断开后服务回读 `running: false` |
| 12 | 任一步后检查 `captureHold` | 正常情况下为空。若有值，带回它与 `captureReleases` 末条；在它解除之前切换和交回应被拒绝 |

## 不在本轮

- 第二个登录会话里的窗口：沿用 M3 的约定，只在单登录会话里核对，由 `m3_session_host_test.dart` 的第二窗口回归覆盖。
- 外部写入者同时操作服务、写入超时后迟到落地、旧急停与重连交错：设备上无法可靠制造，由 `m4_win_02_capture_write_test.dart` 与 `tun_service_capture_test.dart` 覆盖。

## 需要带回的结果

- 设备上四个文件的哈希（上面的核对命令）。
- 「同版本服务核对」的完整输出（服务路径、两个哈希、回读的 `build`），以及 VM 是否干净或是否经过卸载重装。
- 每一步的服务回读输出、回执摘要（上面的命令）、首页截图（如有「部分生效」面板一并截图）。
- 第 8、9、10 步后的 `handoffs` 末条。

以下情况暂停评估启用，并附上材料：
- 服务回读与界面不一致；
- 回执的 `read` 与随后的服务回读不一致；
- 退出后服务仍在捕获；
- 第 6、7 步内核没有继续运行；
- 出现两条以上未落定的回执。
