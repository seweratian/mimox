<div align="center">

<img src="docs/images/icon.png" width="96" alt="MimoX">

# MimoX

**基于 [mihomo](https://github.com/MetaCubeX/mihomo) 内核的 Windows / Android / Linux 代理客户端，另有 OpenWrt 独立版；macOS 版暂定**

地球主页 · 节点库 · 进程代理 · TUN · 双内核（mihomo + Xray）

[下载](https://github.com/seweratian/mimox/releases/latest) · [功能](#功能) · [截图](#截图) · [从源码构建](#从源码构建)

<img src="docs/images/resize.gif" width="840" alt="窗口一步步缩小：地球跟着滑到新位置，最后变成简洁卡片，拉大后弹回完整界面">

</div>

## 功能

### 🌍 地球主页
节点按城市落在一颗可以拖动的地球上，延迟用颜色标出。点地标就能在这个地区里选节点，当前出口和你所在位置之间连着一条弧线。城市优先取检测到的出口 IP，没有检测过就看节点名称，是推断出来的；不对时可以手动改。窗口变窄、变矮时界面会自动重新排版；缩到很小，会变成一张只有开关、节点、模式和网速的**简洁卡片**，拉大一点又弹回完整界面。

另有「标准」和「高级」两种界面，分别是常见的仪表盘布局和带连接、规则、日志页的完整布局。

### 📚 节点库
- **自建节点**：粘贴分享链接，或者用表单填写。支持 VLESS、VMess、Trojan、Shadowsocks、Hysteria2、TUIC、AnyTLS、WireGuard、SOCKS5、HTTP，每一种组合都会用两种内核检验能否运行。
- **从订阅挑选**：把订阅里的节点拖进节点库，订阅更新后它们也跟着更新。
- **借用规则**：节点库可以用内置的规则模板（如绕过大陆），也可以直接借用某个机场订阅的整套规则和策略组。借用时，订阅里原本默认直连的组（如「国内网站」）仍然直连。
- **单独使用自建节点**：在右上角的配置切换里选「自建节点」，从展开的列表里点一个。这时只有这一个节点，默认走内置的绕过大陆规则，也可以在设置里换成别的。在节点库里点同一个节点，走的是节点库的规则。
- 每个节点都能收藏、隐藏，也能看它是用哪个内核运行的。

### 🧩 双内核：mihomo + Xray
mihomo 不支持的节点（例如部分 XHTTP、REALITY 组合）会自动交给内置的 Xray 插件运行。用哪个内核按节点自动选择，也可以手动指定。自动选择的节点用 mihomo 连不上时，会再用 Xray 单独测一次，通了就换过去并提示你。

### 🎯 进程代理（Windows）
只让你选中的程序走代理，其他程序照常直连，**不建虚拟网卡**。
- 基于 [Windows Packet Filter](https://github.com/wiresock/ndisapi) 驱动（ProxiFyre 也用它）。在「安装或卸载服务与驱动」里点一下，MimoX 会从官方发布页下载安装包、校验数字签名并打开安装程序；卸载也在同一个地方。
- 每个程序可以走「按配置规则」、指定的策略组、直连或拒绝。
- 可以「包含子进程」：启动器拉起的游戏本体会跟着同一条规则走。
- 连接页可以「按程序」查看每个程序的连接和去向。

### 🛡️ TUN 与系统代理（桌面）
- **TUN**：由一个受限的系统服务运行，只接受你这个账户的几条固定命令，接管所有程序，也能按程序指定去向。在应用里安装和卸载，需要管理员授权；Linux 需要 systemd。
- **系统代理**：浏览器等遵循系统代理设置的程序走 MimoX，断开或退出时恢复原来的设置。
- 几种方式在首页、侧栏和设置里用同一套按钮：**描边**表示已选择、连接后生效，**高亮**表示正在生效。

### 📱 Android
- 基于 VpnService，支持分应用代理（全部应用 / 黑名单 / 白名单）、绕过局域网、附加 HTTP 代理。
- 通知栏可以显示**媒体卡片**：固定在通知栏第一页，⏮ ⏭ 切换节点，中间的按钮连接或断开；也可以换成只显示网速的普通通知。
- 快捷设置开关（下拉通知栏一键连接），并针对小米、OPPO / 一加 / 真我、vivo / iQOO、华为 / 荣耀给出添加步骤和自启动设置入口。

### 🐧 Linux 与 macOS（macOS 暂定）
和 Windows 是同一套界面：地球主页、简洁卡片、托盘、自绘标题栏、链接导入、开机启动都一样。区别在于不建虚拟网卡的进程代理只有 Windows 有，另外两个系统用 TUN 按程序分流。目前没有应用内更新。

### 🧰 更多
- 导入订阅链接、分享链接、整篇 Clash YAML、Xray JSON；订阅可以按间隔自动更新。
- 代理页支持搜索、按延迟或名称排序、隐藏超时节点。
- 覆写：在订阅配置之上追加规则、修改策略组。
- 加密备份与恢复，包含全部配置、节点、覆写和设置。
- 应用内更新（Windows、Android）：从本仓库的 Releases 下载新版本。
- Windows 安装器：默认安装在 C 盘，可以自选位置，不需要管理员权限。
- 中文 / English 界面，深浅色主题与多种配色。

## 截图

| 地球主页 | 简洁模式 |
|:---:|:---:|
| <img src="docs/images/earth.png" width="520"> | <img src="docs/images/compact.png" width="300"> |

| 代理 | 节点库 |
|:---:|:---:|
| <img src="docs/images/proxies.png" width="420"> | <img src="docs/images/profiles.png" width="420"> |

| 进程代理：选择程序 | 设置 |
|:---:|:---:|
| <img src="docs/images/programs.png" width="420"> | <img src="docs/images/settings.png" width="420"> |

> 截图来自 1.0.x 版的演示模式，3.0 界面待更新。

## 下载

到 [Releases](https://github.com/seweratian/mimox/releases/latest) 下载：

| 平台 | 文件 |
|---|---|
| Windows（推荐） | `MimoX-<版本>-setup.exe`：安装器 |
| Windows（免安装） | `MimoX-<版本>-windows-x64.zip`：解压后运行 `mimox.exe` |
| Linux（Debian / Ubuntu） | `mimox_<版本>_amd64.deb` |
| Linux（其他发行版） | `mimox-<版本>-linux-amd64.tar.gz`：解压后运行 `mimox` |
| macOS（Apple 芯片，暂定，暂不发布） | `MimoX-<版本>-macos-arm64.dmg` |
| Android（大多数手机） | `MimoX-<版本>-android-arm64-v8a.apk` |
| Android（老机型） | `MimoX-<版本>-android-armeabi-v7a.apk` |
| Android 模拟器 | `MimoX-<版本>-android-x86_64.apk` |

系统要求：Windows 10 / 11（x64），Android 8.0 及以上，Ubuntu 22.04 或同期的发行版（x64，GTK 3），macOS 12 及以上（Apple 芯片）。

Linux 版还没有正式发布，目前只有测试包。macOS 版为暂定，暂不发布，[已知问题](docs/MACOS-KNOWN-ISSUES.md)只记录、不修复。自行构建的 macOS 包没有 Apple 公证，第一次打开要到「系统设置 → 隐私与安全性」里放行。GNOME 要有 AppIndicator 扩展才显示托盘图标（Ubuntu 自带）；看不到图标时，再启动一次 MimoX 就会打开窗口。

进程代理需要另外安装 Windows Packet Filter 驱动。它的授权不允许随软件打包，由 MimoX 引导你下载安装。

## 从源码构建

需要：Flutter（stable）、Go 1.27+、Android SDK + NDK，Windows 上还需要 Visual Studio（C++ 桌面开发）。

构建、打包、签名与真机签收步骤见 [V3 发布与真机验收清单](docs/V3-RELEASE-CHECKLIST.md)：Windows 用 `tools/build_v3_desktop.ps1` 与 `tools/build_installer.ps1`，Android 用 `tools/build_v3_android.ps1`（正式包加 `-Release`），Linux 与 macOS 在各自的系统上用 `tools/package_desktop.sh`。

Windows 上请在不含中文等非 ASCII 字符的路径里构建（Android Gradle 插件不接受这样的路径）。

测试：`flutter test`；`controlplane/` 与 `core/` 里运行 `go test ./...`。

架构与开发入口：[五平台架构设计书](docs/ARCHITECTURE.md) · [原版内核集成](docs/architecture/upstream-engines.md) · [OpenWrt 独立版设计](docs/architecture/openwrt.md) · [工程与代码规范](docs/architecture/coding-standards.md)。设计书区分目标能力与已发布平台，Windows／Android 既有工单见[实施记录](docs/architecture/implementation.md)。

## 发布

版本号只写在 `pubspec.yaml`（`version: X.Y.Z+N`）。合入 `main` 后打 `vX.Y.Z` 标签并在 GitHub 创建 Release，附上安装包、APK 与各自的 SHA-256，步骤见[发布清单](docs/V3-RELEASE-CHECKLIST.md)。应用内更新读取最新的 Release，并按附带的校验值核对下载。

## 许可

GPL-3.0，见 [LICENSE](LICENSE)。

地球贴图：NASA Blue Marble / Black Marble（公有领域）；云层：Solar System Scope（CC BY 4.0）。进程代理使用的 Windows Packet Filter 驱动由 NT Kernel Resources 提供，用户自行安装，其用户态库 [ndisapi-go](https://github.com/wiresock/ndisapi-go) 为 MIT 许可。
