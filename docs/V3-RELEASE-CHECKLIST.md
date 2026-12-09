# V3 发布与真机验收清单

本清单用于打包 V3 候选版、记录真机签收。Windows 与 Android 两张签收表全部打钩后，才启动 V3-E2：退役旧 Dart 业务层（`lib/app/`、`lib/data/`、`lib/domain/`、`lib/core_bridge/`）并配置 Android release 签名。架构依据见[五平台架构设计书](ARCHITECTURE.md)、[运行时契约](architecture/runtime-contract.md)与[原版内核契约](architecture/upstream-engines.md)。

## 1. 交付能力矩阵

“CI”指 `.github/workflows/ci.yml` 每次运行都验证；“待签收”指只能在真实设备或真实系统资源上确认。

| 平台 | 已由 CI 验证 | 待真机签收 | 已知限制 |
|---|---|---|---|
| Windows | 控制面单测与 vet；`mimoxd`／`mimoxctl` 构建；core（含 `mimox-svc` v6）单测；Flutter analyze 与测试 | 安装、升级、卸载；系统代理接管与恢复；`mimox-svc` v6 TUN／进程代理；托盘与退出；`mimox://`、`clash://` 协议 | `mimox-svc` 须为 v6；旧 UI 不能驱动 v6 服务的 TUN（见第 3 节） |
| Android | Kotlin 编译与 JVM 单测；控制面 android/arm64 vet | VpnService 授权、撤权、重建；APK 安装升级；分应用代理 | 目前只有 debug APK；release 签名留给 V3-E2 |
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

### Android（V3 debug APK）

```powershell
pwsh tools/build_v3_android.ps1 -Abis arm64-v8a
```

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
- **应急回退旧 UI：**

  ```powershell
  flutter run -d windows --dart-define=MIMOX_V3_DAEMON=false
  ```

  发行包回退请安装上一版安装包。
- **回退限制。** v6 服务拒绝不带 `expected_run_id` 的命令，而旧 UI 不发这个字段。安装 v6 服务后回退旧 UI，只能用系统代理；需要 TUN 或进程代理时，必须同时重装旧版 `mimox-svc`。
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
- [ ] 回退旧 UI 的系统代理可用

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
- [ ] 覆盖升级 APK 后资料保留
- [ ] 订阅导入、刷新、节点切换

签收人／日期：________
