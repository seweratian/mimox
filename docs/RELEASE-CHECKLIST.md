# 发布与真机验收清单

本清单用于打包发布 并记录真机签收。3.0.0 的构建号为 `3.0.0+319`。产品负责人试用 beta.19、beta.20 后于 2026-12-19 决定发布正式版；第 4 至 7 节未打钩的项当时尚未逐项签收，发布后继续补签，问题在后续版本修复。

**3.0.0 发行范围**

- **正式发行**：Windows（x64）；Android（arm64-v8a、armeabi-v7a、x86_64）；OpenWrt（x86_64 与指定的一款 ARM64 机型）。
- **暂定，暂不发布**：macOS 桌面版。代码和 CI 作业保留，问题只记录在 [macOS 已知问题](MACOS-KNOWN-ISSUES.md)，不修复。
- **3.0.3 起发行**：Linux 桌面版（x86_64，`.deb` 与 `.tar.gz`），真机签收仍按第 5b 节补签。
- **不随 3.0.0 发行**：Linux 桌面版。代码、安装包和 CI 作业已有，真机签收（第 5b 节）之前只出测试包。Linux 无头控制面（`mimoxd`／`mimoxctl`）与 CI 端到端仍持续验证。

架构依据见[五平台架构设计书](ARCHITECTURE.md)、[运行时契约](architecture/runtime-contract.md)与[原版内核契约](architecture/upstream-engines.md)。

## 1. 交付能力矩阵

“已由 CI 验证”逐项对应 `.github/workflows/ci.yml` 的作业（括号内为作业名与运行器），每次推送都执行；未列出的一律不算 CI 已验证。“待签收”指只能在真实设备或真实系统资源上确认。

| 平台 | 3.0.0 | 已由 CI 验证 | 待真机签收 | 已知限制 |
|---|---|---|---|---|
| Windows | 正式发行（x64） | 控制面 vet、darwin/arm64 vet、android/arm64 vet、无 cgo 单测（`go-controlplane`，windows-latest）；core 的 `engine`、`tools`、`svc`、`procmatch` vet 与单测；`proxifier`、`cmd/mimox-setup` vet 与单测；`cmd/mimox-svc` 按发布标签 vet 与构建；`cmd/mimox-setup` 构建（`go-core`，windows-latest）；按第 2 节的命令打出安装包，安装包内的应用能启动并带起 `mimoxd`（`windows-package`，windows-2022） | 安装、升级、卸载；系统代理接管与恢复；`mimox-svc` v6 TUN／进程代理；托盘与退出；`mimox://`、`clash://` 协议 | `mimox-svc` 须为 v6；旧 UI 不能驱动 v6 服务的 TUN（见第 3 节）；`mimox-svc` 只面向单交互桌面用户（见第 4 节） |
| Android | 正式发行（arm64-v8a、armeabi-v7a、x86_64） | Kotlin 编译与 JVM 单测（`android-kotlin`，ubuntu-latest）；arm64-v8a、armeabi-v7a 的 release APK，用一次性密钥签名且不留存（`android-package`，windows-2022）；控制面 android/arm64 vet（`go-controlplane`） | VpnService 授权、撤权、重建；APK 安装升级；分应用代理 | release APK 须用正式 keystore 签名（见第 2 节）；旧版 debug 签名的 APK 不能覆盖升级 |
| Linux | 桌面版测试包与无头控制面，不随 3.0.0 发行 | 控制面 gofmt、vet、无 cgo 单测与竞态测试（`go-controlplane`，ubuntu-latest）；原版 mihomo、Xray 端到端 `TestStockEnginesE2E`、`TestSystemProxyCaptureE2E` 与双内核协议验收 `TestStockProtocols`，不允许跳过（`v3-b-e2e`）；`mimoxd`／`mimoxctl` linux/amd64、arm64 交叉编译（`go-controlplane-cross`）；core vet 与单测，WireGuard 双栈竞态测试（`go-core`，ubuntu-latest）；`.deb` 打包、安装、启动、真实 TUN、卸载（`desktop`，ubuntu-22.04） | 第 5b 节 | 无图形会话或会话总线时只提供本地代理端口 |
| macOS | 暂定，暂不发布（Apple 芯片） | 控制面 darwin/arm64 vet（`go-controlplane`）；`mimoxd`／`mimoxctl` darwin/arm64 交叉编译（`go-controlplane-cross`）；`.dmg` 打包、安装、启动、真实 TUN、卸载（`desktop`，macos-15） | 恢复后再做第 5b 节 | 见 [macOS 已知问题](MACOS-KNOWN-ISSUES.md) |
| 共享界面（Dart） | 随发行平台 | `dart format` 检查、`flutter analyze`、`flutter test`，以及连真实 `mimoxd` 的 `daemon_live_test`，不允许跳过（`flutter`，ubuntu-latest） | 各平台界面走查 | — |
| OpenWrt | 正式发行（x86_64、指定 ARM64 机型） | `packaging/openwrt/check.sh`：脚本语法、ACL JSON 与备份暂存路径校验、linux amd64／arm64 构建；私有网络命名空间内真实 nftables 规则（`openwrt-packaging`，ubuntu-latest） | 真实板卡安装、网关接管、断网冷启动、sysupgrade；远程控制配对与角色（第 6 节）；网关助手、自动重连、热插拔对账（第 7 节） | 仅 x86_64 与一款 ARM64 板为首批目标，见 [OpenWrt 独立版](architecture/openwrt.md) |

上游内核只用 [`controlplane/upstream-manifest.json`](../controlplane/upstream-manifest.json) 锁定的原版：mihomo `v1.19.35`（GPL-3.0）、Xray-core `v26.12.22`（MPL-2.0），零补丁。

- CI 用同一来源、提交与参数构建，`TestUpstreamManifestMatchesCI` 防止两者漂移。
- 发行用的 8 个制品（4 个平台 × mihomo、xray）由手动运行的 `Build upstream engines`（`.github/workflows/build-upstream-engines.yml`）构建。它只从清单读取参数，`TestUpstreamEngineWorkflowBuildsFromTheManifest` 防止工作流写死版本。
- 锁版步骤见第 8 节。

## 2. 构建与打包命令

### Windows 桌面

开发运行：

```powershell
powershell -File tools\build_desktop.ps1 -Mihomo <mihomo.exe> -Xray <xray.exe>
flutter run -d windows
```

安装包（发行目录须含 `mimox.exe`、`mimoxd.exe`、`mimoxctl.exe`、`mihomo.exe`、`xray.exe`、`mimox-svc.exe`，缺任何一个时脚本拒绝打包，并打印每个核心文件的 SHA-256）：

```powershell
flutter build windows --release
powershell -File tools\build_desktop.ps1 -OutDir build\windows\x64\runner\Release -BuildSvc -Mihomo <mihomo.exe> -Xray <xray.exe> -VerifyChecksums
powershell -File tools\build_installer.ps1
```

`<mihomo.exe>`、`<xray.exe>` 取自第 8 节 `Build upstream engines` 产物的 `windows-amd64` 目录。`-VerifyChecksums` 要求清单里已填 `windows/amd64` 的 `sha256`，空值或不一致都拒绝通过；本地临时验证可用 `-Manifest <另一份清单>` 覆盖。产物为 `dist\MimoX-<版本>-setup.exe`。

### Android

APK 内每个 ABI 含三个库，分三步构建，ABI 列表三步一致。本地或 Beta 单机型快测三步都传 `-Abis arm64-v8a`；开发用 debug APK 第 3 步不加 `-Release`：

```powershell
pwsh tools/build_android.ps1 -Abis arm64-v8a
```

正式 release APK 先准备签名。首次发版生成 keystore，并与口令一起离线备份；丢失后已安装用户无法覆盖升级：

```powershell
keytool -genkeypair -v -keystore mimox-release.jks -keyalg RSA -keysize 4096 -validity 10000 -alias mimox
```

两种方式任选一种，均不得提交仓库（`android/.gitignore` 已忽略 `key.properties`、`*.jks`、`*.keystore`）：

- 复制 `android/key.properties.example` 为 `android/key.properties` 并填写 `storeFile`（相对 `android/` 或绝对路径）、`storePassword`、`keyAlias`、`keyPassword`；
- 不放该文件时设置环境变量 `MIMOX_KEYSTORE_PATH`、`MIMOX_KEYSTORE_PASSWORD`、`MIMOX_KEY_ALIAS`、`MIMOX_KEY_PASSWORD`（CI 用机密注入）。

正式发版三 ABI 完整构建，按顺序执行：

1. 内核 `libmimox_core.so`（写入 `android/app/src/main/jniLibs/<abi>/`）：

   ```powershell
   pwsh core/build_android.ps1 -Abis arm64-v8a,armeabi-v7a,x86_64
   ```

2. Xray 插件 `libxray.so`（写入 `android/app/src/main/jniLibs/<abi>/libxray.so`）：

   ```powershell
   pwsh plugins/xray/build.ps1 -Abis arm64-v8a,armeabi-v7a,x86_64
   ```

3. 控制面 `libmimox_controlplane.so`，并打包正式签名的 APK：

   ```powershell
   pwsh tools/build_android.ps1 -Abis arm64-v8a,armeabi-v7a,x86_64 -Release
   ```

第 3 步校验 `app-release.apk` 中每个 ABI 的 `libmimox_core.so`、`libmimox_controlplane.so`、`libxray.so`（三 ABI 共 9 个 `.so`，缺一个即失败），并打印体积与 SHA-256。Gradle 在 release 打包任务（`assembleRelease`、`bundleRelease`、`packageRelease` 等）开始前检查：缺 `build/daemon/android/jniLibs`、缺签名凭据或 keystore 文件不存在时直接失败，不会回退 debug 签名。debug 构建与单测不受影响。

改动 JNI 签名后须重编所有 ABI 的 `libmimox_controlplane.so`，避免旧库被打进 APK。

### Linux 与 macOS

在对应的系统上运行（需要 Flutter、Go、git、jq；Linux 另需 `clang cmake ninja-build pkg-config libgtk-3-dev libepoxy-dev libx11-dev libxi-dev`）：

```sh
bash tools/package_desktop.sh   # 产物在 build/dist
```

Linux 得到 `.tar.gz` 与 `.deb`，macOS 得到 `.dmg`（仅 Apple 芯片）。两个内核按清单固定的提交构建，或取自 `MIMOX_MIHOMO_BIN`／`MIMOX_XRAY_BIN`，SHA-256 与清单不符即失败。CI 的 `desktop` 作业打包后会安装、启动应用、用真实 mihomo 跑一次 TUN 再卸载，并留下安装包和截图。

Linux 在检测到 Mesa llvmpipe 时使用 Skia OpenGL。验收时用 `G_MESSAGES_DEBUG=all mimox` 确认日志包含 `llvmpipe detected, using Skia OpenGL`。退出应用后用 `MIMOX_LINUX_RENDERER=impeller mimox` 复测默认路径。每次冷启动用独立空目录作为 `MESA_SHADER_CACHE_DIR`，分别记录导航栏出现、完整地球出现、点击设置到页面显示的时间。检查地球缩放、文字和渐变。硬件加速环境应保留默认渲染器。

macOS 包只有 ad hoc 签名，没有公证。用 Developer ID 签名时内核文件也要重签，哈希随之改变，`InstalledVersions` 会把它们认成未验证；拿到账号后先解决这一点。

### OpenWrt

```sh
sh packaging/openwrt/check.sh
```

正式包用对应固件系列的 OpenWrt SDK 编译 `packaging/openwrt/` 下的 `mimox-controlplane`、`mimox-gateway`、`luci-app-mimox`。

远程控制默认关闭。开启与配对（详见 [OpenWrt 独立版第 6 节](architecture/openwrt.md)）：

```sh
uci set mimox.main.remote_enabled=1
uci set mimox.main.remote_listen=192.168.1.1:8443
uci commit mimox && /etc/init.d/mimox restart
mimoxctl remote status
mimoxctl remote pair --role operator --name "test phone"
```

## 3. 升级与回退

- **`mimox-svc` 必须升级到 v6。** MimoX 遇到其他版本一律报 `ProtocolMismatch`，不启动 TUN 或进程代理。安装新版后在概览页确认“服务状态：已连接（协议 v6）”。3.0.x 带的 v6 服务不认识“强制走指定策略组”和“不代理局域网”，用到时报 `ServiceOutdated`，在“安装或卸载服务与驱动”里更新即可。
- **应急回退。** 源码已不含旧 UI，回退只能安装上一版（1.0.x）安装包或 APK。v6 服务拒绝不带 `expected_run_id` 的命令，而旧 UI 不发这个字段：回退后只能用系统代理；需要 TUN 或进程代理时，必须同时重装旧版 `mimox-svc`。
- **Android 签名切换。** 1.0.x 用 debug 签名，3.0.0 起用正式 keystore，签名不同无法覆盖安装：首次升级须先卸载旧版（应用数据随之清除，先在旧版导出备份）。此后的版本用同一 keystore 覆盖升级。
- **资料。** MimoX 使用独立的 `<应用数据>/v3`。首次启动不探测旧数据库，用户可主动导入资料或恢复备份。

## 4. Windows 真机签收

记录机型、Windows 版本、安装包版本与 SHA-256：________

3.0.0 范围：mimox-svc 面向单交互桌面用户场景，暂不承诺多用户并发跨会话仲裁（P2-01 后续路线图）。同一台机器上多个已登录用户同时使用 TUN 或进程代理不在本次签收内。

- [ ] 全新安装：开始菜单与桌面快捷方式可用；首次启动自动拉起 `mimoxd`
- [ ] 覆盖升级：运行中的 `mimox.exe`、`mimoxd.exe`、`mihomo.exe`、`xray.exe` 都被提示退出，旧文件被替换
- [ ] 卸载：安装目录中的程序文件被删除，用户数据保留，`mimox://` 被移除，被备份的其他客户端 `clash://` 被还原
- [ ] 导入订阅、刷新、切换节点、延迟测试
- [ ] 系统代理：开启后浏览器生效；退出后恢复原值（含之前已有的 PAC／手动代理）
- [ ] 异常退出：结束 `mimox.exe` 后重新启动，系统代理与进程状态被正确对账
- [ ] `mimox-svc` v6 安装；TUN 开启与关闭；进程代理（NDIS）开启与关闭；打开“不代理局域网”后，被代理的程序访问局域网设备不经过代理
- [ ] 其他客户端占用 `mimox-svc` 时，MimoX 报外部接管且不停止它
- [ ] 托盘：关闭到托盘、托盘菜单切换、退出时释放全部资源
- [ ] `mimox://` 链接导入；安装器接管 `clash://` 前备份其他客户端的注册，卸载时还原；应用启动时自行补注册，但不抢占其他客户端的 `clash://`
- [ ] 全新安装不扫描旧数据库，也不显示迁移提示。验证本地加密备份和 WebDAV 恢复。
- [ ] 回退到上一版安装包后系统代理可用

签收人／日期：________

## 5. Android 真机签收

记录机型、Android 版本、APK 版本与 SHA-256：________

- [ ] 安装、首次 VPN 授权、连接
- [ ] 系统撤权（另一 VPN 应用接管）：MimoX 停止且不自行恢复
- [ ] 重新授权后连接
- [ ] 网络切换（Wi-Fi ↔ 移动数据）后流量恢复
- [ ] 分应用代理：允许名单与排除名单
- [ ] 磁贴与通知开关；普通通知显示当前节点和网速
- [ ] 桌面小组件：从设置和桌面各添加一次；小米、OPPO、vivo、华为等先不给「桌面快捷方式」权限点添加，确认有提示，再按引导允许后重试；连接、断开、切换节点后显示跟着变；点按钮能连接和断开，深色模式下看得清
- [ ] 流量统计：过了零点后记在新的一天，日期与手机时区一致
- [ ] 开机后自动连接：开启后重启并解锁，不打开应用即已连接；小米、OPPO、vivo、华为等先在系统设置里允许 MimoX「自启动」；关闭后重启不连接
- [ ] 进程被杀后重新打开，界面只附着、不重复建 VPN
- [ ] release APK 签名证书为正式 keystore（`apksigner verify --print-certs`）；用同一 keystore 签名的新版覆盖升级后资料保留
- [ ] 订阅导入、刷新、节点切换

签收人／日期：________

## 5b. Linux 与 macOS 真机签收

macOS 为暂定平台，其中的 macOS 项等恢复后再签收。

记录系统版本、桌面环境（GNOME／KDE，X11／Wayland）、安装包版本与 SHA-256：________

- [ ] 安装、首次启动；macOS 在「隐私与安全性」放行后能打开
- [ ] 自绘标题栏：拖动、双击、最大化、最小化、关闭；缩小进入简洁卡片，拉大后恢复；macOS 上没有多出系统自带的三个按钮
- [ ] 中文字形正确；高分屏清晰
- [ ] 托盘图标、菜单切换、关闭到托盘、再次启动时唤出窗口
- [ ] 开机启动：开启后重新登录，应用在托盘里；关闭后不再启动
- [ ] `mimox://` 链接与拖入文件能导入；装有其他 Clash 客户端时 `clash://` 不被抢占（Linux 查询后才注册，macOS 不注册）
- [ ] 系统代理：开启后浏览器生效，退出后恢复原值（GNOME、KDE、macOS 分别测）
- [ ] 应用内安装 `mimox-svc`（系统弹出授权）；TUN 开启与关闭；DNS 恢复；按程序分流；卸载
- [ ] TUN 开启时睡眠唤醒、切换 Wi-Fi 后流量恢复
- [ ] 程序选择器：已安装与正在运行的程序

签收人／日期：________

## 6. OpenWrt 远程控制签收

记录路由器型号、OpenWrt 版本、包版本；客户端平台与版本：________

- [ ] 默认安装后远程端口不监听；`remote_enabled=1` 且 `remote_listen` 为 LAN 地址时监听，WAN 侧扫描不到该端口
- [ ] `remote_listen` 填 `0.0.0.0:8443` 或公网地址时 `mimoxd` 拒绝启动，日志说明原因
- [ ] `mimoxctl remote status` 显示的指纹与 LuCI 一致；重启后指纹不变；改监听地址后重新签发
- [ ] LuCI 生成配对链接，点击「在 MimoX 中打开」（英文界面为“Open in MimoX”）唤起 Windows 与 Android 客户端，确认框指纹前 16 位与 LuCI 一致；取消后无记录
- [ ] `mimoxctl remote pair` 生成的链接可手动粘贴配对
- [ ] 替换路由器证书（删除 `remote/` 后重启）后，客户端报指纹不符、不发令牌
- [ ] 只读令牌：能看状态与资料，所有写入按钮不可用；用 curl 直接调写入接口返回 403
- [ ] 操作员令牌：能连接、切点、开关网关接管；不能导入资料或导出备份
- [ ] 管理员令牌：能导入资料、改设置、导出备份；仍不能远程关闭 `mimoxd`
- [ ] LuCI 撤销令牌后，该客户端下一次请求即 401 并提示令牌已撤销
- [ ] 连续输错令牌后返回 429，约 1 分钟后恢复；其他客户端不受影响
- [ ] 开启网关接管后远程控制仍可达
- [ ] Android 客户端控制路由器时不弹 VPN 授权、不建 VPN；Windows 客户端不改本机系统代理
- [ ] 客户端切回本机、关闭应用后，路由器上的会话继续运行
- [ ] 删除全部远程设备后切换器消失，界面与未配对时相同
- [ ] 无 `luci-app-mimox-remote` 权限的 LuCI 账号看不到远程控制区块

签收人／日期：________

## 7. OpenWrt 网关助手与自动重连签收

记录路由器型号、OpenWrt 版本、包版本（3.0.0）：________

- [ ] `gateway_enabled=1`、`router_self=0`、`run_user=mimox`：`ps` 中 `mimoxd`、`mihomo` 属 `mimox`，只有 `mimox-gateway` 属 root；`/var/run/mimox/gateway.sock` 为 0600、属主 `mimox`
- [ ] 以上配置开启接管后 LAN 设备经代理访问；`nft list table inet mimox_gateway` 有表，`inet fw4` 未被改动；mihomo 配置无 `routing-mark`
- [ ] `router_self=1` 且 `run_user=mimox` 时 `/etc/init.d/mimox start` 拒绝启动并写日志；改 `run_user=root` 后路由器自身流量被接管且不回环
- [ ] 以其他非 root 用户连接助手套接字被立即断开，`logread` 无请求内容
- [ ] `kill` 掉 `mimox-gateway`：procd 重新拉起；概览显示接管缺失，重新开启后恢复；`mimoxd` 未崩溃
- [ ] `fw4 reload` 后 30 秒内表恢复；发 `ubus call service signal '{"name":"mimox","instance":"mimoxd","signal":1}'` 立即恢复；引擎 PID 不变
- [ ] `ifdown lan; ifup lan` 后接管立即对账（日志或状态刷新），`mimoxd` PID 不变
- [ ] `auto_reconnect=1`：连接并开启接管后断电冷启动，开机后自动恢复同一资料与接管状态
- [ ] `auto_reconnect=1`：先断开再重启，开机后保持空闲
- [ ] `auto_reconnect=1`：恢复一份备份（资料代次变化）后重启，保持空闲并在日志说明原因
- [ ] `auto_reconnect=1`：断网且无缓存时重启，日志说明启动失败，LuCI 与 `mimoxctl` 照常可用；联网后手动连接成功
- [ ] 全屏面板：一个节点「检测落地」后地球上的位置更新，手动改位置与恢复自动生效；单独使用一个自建节点后连接正常；mihomo 连不上、Xray 能通的节点测速后自动换 Xray
- [ ] `opkg remove mimox-gateway` 后表被删除、`gateway_enabled` 被置 0，`mimoxd` 以无接管模式继续运行

签收人／日期：________

## 8. 发版步骤

1. 第 4、5、6、7 节签收全部打钩，发版分支的 CI 全绿；`python tools/audit.py files --strict` 与 `python tools/audit.py features --strict` 都通过（见[审计记录](architecture/coding-standards.md#9-验证命令与自动化边界)）。
2. 锁定上游内核哈希。只在清单的版本或提交变化后，或清单尚有空 `sha256` 时需要做；版本未变且已锁定的发版只需第 5 步复核。
   1. 在 GitHub Actions 手动运行 `Build upstream engines`：分支选 `main`，`require_pinned` 保持 `false`。
   2. 工作流在干净的 runner 上用清单的 Go 版本（`GOTOOLCHAIN=local`）、`CGO_ENABLED=0` 和清单 `flags`，在锁定提交上零补丁构建 8 个制品。已填的 `sha256` 与重建结果不一致时直接失败。
   3. 下载产物 `upstream-engines`，内含二进制、`SHA256SUMS.txt` 与 `upstream-manifest.pinned.json`。
3. 核对锁版候选：
   - `upstream-manifest.pinned.json` 与清单只差各平台的 `sha256`（日志末尾打印差异）；
   - `SHA256SUMS.txt` 与日志中每个 `go version -m` 的提交、`-trimpath` 一致。
4. 用 `upstream-manifest.pinned.json` 替换 `controlplane/upstream-manifest.json`，单独提交（例如 `chore: pin upstream engine sha256`），经评审合入 `main`。
5. 对合入后的 `main` 再运行一次 `Build upstream engines`，`require_pinned` 选 `true`。这次独立重建必须全部 `matches manifest`：任一平台为空或不一致，工作流都失败，就不能发版。
6. 取本次产物的 `windows-amd64` 二进制（上传会丢失可执行位，Linux／macOS 使用前需 `chmod +x`），按第 2 节以 `-VerifyChecksums` 运行 `tools\build_desktop.ps1`；空的或不一致的 `sha256` 都会让脚本拒绝。
7. 经评审合入 `main`（不直接提交 `main`）。
8. 在合入后的 `main` 提交上打标签并推送：

   ```powershell
   git tag -a v3.0.0 -m "MimoX 3.0.0"
   git push origin v3.0.0
   ```

9. 按第 2 节构建 Windows 安装包与 Android release APK，发布时附上各产物的 SHA-256 和上游内核的 `SHA256SUMS.txt`。
