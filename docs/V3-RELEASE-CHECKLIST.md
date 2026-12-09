# V3 发布与真机验收清单

本清单用于打包 V3.0.0（`pubspec.yaml` 版本 `3.0.0+300`）正式版、记录真机签收。V3-E2 已退役旧 Dart 业务层（`lib/app/`、`lib/core_bridge/`、`lib/data/`、`lib/domain/`、`lib/m0/` 与旧页面），也移除了 `--dart-define=MIMOX_V3_DAEMON=false` 回退开关；应用只有 V3 入口。架构依据见[五平台架构设计书](ARCHITECTURE.md)、[运行时契约](architecture/runtime-contract.md)与[原版内核契约](architecture/upstream-engines.md)。

## 1. 交付能力矩阵

“CI”指 `.github/workflows/ci.yml` 每次运行都验证；“待签收”指只能在真实设备或真实系统资源上确认。

| 平台 | 已由 CI 验证 | 待真机签收 | 已知限制 |
|---|---|---|---|
| Windows | 控制面单测与 vet；`mimoxd`／`mimoxctl` 构建；core（含 `mimox-svc` v6）单测；Flutter analyze 与测试 | 安装、升级、卸载；系统代理接管与恢复；`mimox-svc` v6 TUN／进程代理；托盘与退出；`mimox://`、`clash://` 协议 | `mimox-svc` 须为 v6；旧 UI 不能驱动 v6 服务的 TUN（见第 3 节） |
| Android | Kotlin 编译与 JVM 单测；控制面 android/arm64 vet | VpnService 授权、撤权、重建；APK 安装升级；分应用代理 | release APK 须用正式 keystore 签名（见第 2 节）；旧版 debug 签名的 APK 不能覆盖升级 |
| Linux | 控制面单测与竞态测试；原版 mihomo、Xray 端到端（`TestStockEnginesE2E`、`TestSystemProxyCaptureE2E`）；linux/amd64、arm64 交叉编译 | GNOME／KDE 系统代理接管；桌面运行 | 无图形会话或会话总线时只提供本地代理端口 |
| macOS | 控制面 vet；darwin/arm64 交叉编译 | 全部运行行为 | 尚无签名、公证或安装包 |
| OpenWrt | 打包脚本语法、ACL 校验；linux amd64／arm64 构建；命名空间内真实 nftables 规则 | 真实板卡安装、网关接管、断网冷启动、sysupgrade | 仅 x86_64 与一款 ARM64 板为首批目标，见 [OpenWrt 独立版](architecture/openwrt.md) |

上游内核只用 [`controlplane/upstream-manifest.json`](../controlplane/upstream-manifest.json) 锁定的原版：mihomo `v1.19.34`（GPL-3.0）、Xray-core `v1.260327.0`（MPL-2.0），零补丁。CI 用同一来源、提交与参数构建，`TestUpstreamManifestMatchesCI` 防止两者漂移。

## 2. 构建与打包命令

### Windows 桌面

开发运行：

```powershell
powershell -File tools\build_v3_desktop.ps1 -Mihomo <mihomo.exe> -Xray <xray.exe>
flutter run -d windows
```

安装包（发行目录须含 `mimox.exe`、`mimoxd.exe`、`mimoxctl.exe`、`mihomo.exe`、`xray.exe`、`mimox-svc.exe`，缺任何一个时脚本拒绝打包，并打印每个核心文件的 SHA-256）：

```powershell
flutter build windows --release
powershell -File tools\build_v3_desktop.ps1 -OutDir build\windows\x64\runner\Release -BuildSvc -Mihomo <mihomo.exe> -Xray <xray.exe> -VerifyChecksums
powershell -File tools\build_installer.ps1
```

`-VerifyChecksums` 要求清单里已填 `windows/amd64` 的 `sha256`；本地临时验证可用 `-Manifest <另一份清单>` 覆盖。产物为 `dist\MimoX-<版本>-setup.exe`。

### Android

开发用 debug APK：

```powershell
pwsh tools/build_v3_android.ps1 -Abis arm64-v8a
```

正式 release APK 先准备签名。首次发版生成 keystore，并与口令一起离线备份；丢失后已安装用户无法覆盖升级：

```powershell
keytool -genkeypair -v -keystore mimox-release.jks -keyalg RSA -keysize 4096 -validity 10000 -alias mimox
```

两种方式任选一种，均不得提交仓库（`android/.gitignore` 已忽略 `key.properties`、`*.jks`、`*.keystore`）：

- 复制 `android/key.properties.example` 为 `android/key.properties` 并填写 `storeFile`（相对 `android/` 或绝对路径）、`storePassword`、`keyAlias`、`keyPassword`；
- 不放该文件时设置环境变量 `MIMOX_KEYSTORE_PATH`、`MIMOX_KEYSTORE_PASSWORD`、`MIMOX_KEY_ALIAS`、`MIMOX_KEY_PASSWORD`（CI 用机密注入）。

```powershell
pwsh tools/build_v3_android.ps1 -Abis arm64-v8a -Release
```

脚本校验 `app-release.apk` 中每个 ABI 的 `libmimox_core.so`、`libmimox_controlplane.so`、`libxray.so`，并打印体积与 SHA-256。Gradle 在 release 打包任务（`assembleRelease`、`bundleRelease`、`packageRelease` 等）开始前检查：缺 `build/v3/android/jniLibs`、缺签名凭据或 keystore 文件不存在时直接失败，不会回退 debug 签名。debug 构建与单测不受影响。

改动 JNI 签名后须重编所有 ABI 的 `libmimox_controlplane.so`，避免旧库被打进 APK。

### Linux 与 macOS

```sh
cd controlplane
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=readonly -trimpath -o ../build/v3/ ./cmd/mimoxd ./cmd/mimoxctl
# macOS：GOOS=darwin GOARCH=arm64
cd .. && flutter run -d linux   # 或 -d macos
```

`build/v3/` 里还需放入按清单构建的 `mihomo`、`xray`，或设置 `MIMOX_MIHOMO_BIN`／`MIMOX_XRAY_BIN`。

### OpenWrt

```sh
sh packaging/openwrt/check.sh
```

正式包用对应固件系列的 OpenWrt SDK 编译 `packaging/openwrt/` 下的 `mimox-controlplane`、`mimox-gateway`、`luci-app-mimox`。

## 3. 升级与回退

- **`mimox-svc` 必须升级到 v6。** V3 遇到其他版本一律报 `ProtocolMismatch`，不启动 TUN 或进程代理。安装新版后在概览页确认“服务状态：已连接（协议 v6）”。
- **升级前的运行。** 旧回执没有 `run_id`；升级时若 TUN 正在运行，V3 报 `OwnershipUnverified`，且不会停止它。先在旧版里断开，或在升级后手动停一次服务。
- **应急回退。** 源码已不含旧 UI，回退只能安装上一版（1.0.x）安装包或 APK。v6 服务拒绝不带 `expected_run_id` 的命令，而旧 UI 不发这个字段：回退后只能用系统代理；需要 TUN 或进程代理时，必须同时重装旧版 `mimox-svc`。
- **Android 签名切换。** 1.0.x 用 debug 签名，3.0.0 起用正式 keystore，签名不同无法覆盖安装：首次升级须先卸载旧版（应用数据随之清除，先在旧版导出备份）。此后的版本用同一 keystore 覆盖升级。
- **资料。** V3 数据在 `<应用数据>/v3`，不与旧库共用。旧库迁移遇到非空目录时，会先备份到 `backups/pre-migration-*.zip` 再覆盖。

## 4. Windows 真机签收

记录机型、Windows 版本、安装包版本与 SHA-256：________

- [ ] 全新安装：开始菜单与桌面快捷方式可用；首次启动自动拉起 `mimoxd`
- [ ] 覆盖升级：运行中的 `mimox.exe`、`mimoxd.exe`、`mihomo.exe`、`xray.exe` 都被提示退出，旧文件被替换
- [ ] 卸载：安装目录中的程序文件被删除，用户数据保留，`mimox://` 被移除，被备份的其他客户端 `clash://` 被还原
- [ ] 导入订阅、刷新、切换节点、延迟测试
- [ ] 系统代理：开启后浏览器生效；退出后恢复原值（含之前已有的 PAC／手动代理）
- [ ] 异常退出：结束 `mimox.exe` 后重新启动，系统代理与进程状态被正确对账
- [ ] `mimox-svc` v6 安装；TUN 开启与关闭；进程代理（NDIS）开启与关闭
- [ ] 其他客户端占用 `mimox-svc` 时，V3 报外部接管且不停止它
- [ ] 托盘：关闭到托盘、托盘菜单切换、退出时释放全部资源
- [ ] `mimox://` 链接导入；安装器接管 `clash://` 前备份其他客户端的注册，卸载时还原；应用启动时自行补注册，但不抢占其他客户端的 `clash://`
- [ ] 旧库迁移（空目录直接迁移；非空目录先备份再覆盖）
- [ ] 回退到上一版安装包后系统代理可用

签收人／日期：________

## 5. Android 真机签收

记录机型、Android 版本、APK 版本与 SHA-256：________

- [ ] 安装、首次 VPN 授权、连接
- [ ] 系统撤权（另一 VPN 应用接管）：V3 停止且不自行恢复
- [ ] 重新授权后连接
- [ ] 网络切换（Wi-Fi ↔ 移动数据）后流量恢复
- [ ] 分应用代理：允许名单与排除名单
- [ ] 磁贴与通知开关
- [ ] 进程被杀后重新打开，界面只附着、不重复建 VPN
- [ ] release APK 签名证书为正式 keystore（`apksigner verify --print-certs`）；用同一 keystore 签名的新版覆盖升级后资料保留
- [ ] 订阅导入、刷新、节点切换

签收人／日期：________

## 6. 发版步骤

1. 第 4、5 节签收全部打钩，发版分支的 CI 全绿。
2. 经评审合入 `main`（不直接提交 `main`）。
3. 在合入后的 `main` 提交上打标签并推送：

   ```powershell
   git tag -a v3.0.0 -m "MimoX 3.0.0"
   git push origin v3.0.0
   ```

4. 按第 2 节构建 Windows 安装包与 Android release APK，发布时附上各产物的 SHA-256。
