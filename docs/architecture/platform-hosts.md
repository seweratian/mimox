# 桌面与移动端的运行宿主

本章规定各平台的宿主及能力放行条件。macOS 和通用 Linux 的条目是设计与验收任务。Linux 无头服务器和 OpenWrt 网关共享 Go 控制面的业务用例；各自的设备权限、部署单元及恢复边界分别实现。[总设计](../ARCHITECTURE.md) · [路由器宿主](openwrt.md) · [上游内核契约](upstream-engines.md) · [桌面 TUN 的层数](desktop-tun.md)

## 1. 平台间真正能够共享的部分

每次部署由控制面生成一份计划。平台宿主接收结构化请求，返回每项能力的作用范围、前置条件、最后一次检查结果和释放责任人。至少区分三项事实：用户在本次会话请求了什么，当前安装制品具备什么能力，操作系统此刻确认哪些资源已生效。端口可连接只证明该监听可用。涉及多个用户、网络服务或网络命名空间的能力必须说明具体作用域。

| 能力 | Windows | Android | macOS | 通用 Linux |
| --- | --- | --- | --- | --- |
| UI 消失后执行 | 退出与隐藏托盘沿用产品语义 | 已授权的原生服务、磁贴及通知入口 | 用户代理进程，以及由系统管理的已授权扩展；退出与注销分别对账 | 用户服务按会话策略运行；机器服务可在无人登录时运行 |
| 监听与出站 | 普通用户态上游引擎 | 受包执行与 VpnService 生命周期约束的适配器 | 首条交付路径为签名包中的用户态引擎与回环监听 | 普通账户引擎，供桌面或 CLI 使用 |
| 系统代理设置 | 复用现有设置所有权与恢复回执 | 按 VPN 配置暴露可用项 | 按网络服务及实际权限读写和回读 | GNOME 等桌面各自适配；无桌面时只报告显式本地代理 |
| 系统级流量 | TUN 或受支持的进程捕获 | 系统建立的 VPN 接口、授权范围和分应用列表 | 流代理与远端 IP 隧道分别建模，使用匹配的 Network Extension 类型 | 按权限支持主机 TUN 或范围受限的系统捕获；容器与宿主机分别报告 |
| 无法满足请求 | 明示驱动、服务或所有者问题 | 等待授权或报告系统撤销 | 明示签名渠道、系统批准或协议适配缺项 | 明示内核模块、权限、桌面后端及命名空间缺项 |

Windows 继续通过受限服务管理机器资源，跨登录会话须仲裁。Android 以用户或工作资料为授权范围；系统可撤销 VPN，服务负责 FD 所有权及外连 socket 的保护。普通二进制能在某个 CPU 上编译成功，不足以证明它能接管该平台。原生适配器通过已验证的上游接口或明确的代理协议组合，适配结果须经设备验证。[当前 Windows 服务](../../core/svc/server.go) · [当前 Android VPN 宿主](../../android/app/src/main/kotlin/io/github/seweratian/mimox/core/CoreVpnService.kt) · [Android VPN 服务及授权](https://developer.android.com/develop/connectivity/vpn)

## 2. macOS：按用户会话与系统扩展划分权限

**第一条产品路径。** 菜单栏或窗口作为客户端；本用户控制面运行资料、编译及监督。应用提供显式回环代理端口。可选系统代理适配器按网络服务记录协议、端口、旁路与 PAC 的旧值、施加值及回读结果。用户切换网络配置或其他管理软件接管时，重新观察，保留外部变更。用户选择后台运行时，关闭窗口仍能由 CLI 查询会话。明确退出时结束该用户拥有的部署。

**系统级接管的选择。** 混合代理规则需要按流处理时优先验证 `NETransparentProxyProvider`，设计中把匹配条件、TCP/UDP 转发、应交还系统的流及 DNS 处理分别声明。真正的远端 IP 隧道可用 `NEPacketTunnelProvider`：Swift 宿主经 `packetFlow` 读写数据包，隧道两端保证远端收发。Apple 对此类 provider 有明确适用范围；本地代理监听属于用户态引擎，不能把通用分流代理原样放进 packet tunnel provider。透明代理扩大到某种应用范围前，各自验证操作系统允许的匹配语义。[Apple 的适用范围](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers) · [透明代理](https://developer.apple.com/documentation/networkextension/netransparentproxyprovider) · [Packet Tunnel API](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider)

**进程与签名。** 首选 Developer ID 直接分发，签名并公证整个应用与内嵌制品。用于上述两种 provider 的直发形态是 System Extension；Apple 部署表将 macOS 上的对应 App Extension 形态列为 Mac App Store 专用。两种形态的作用域、生命周期和授权分别建档。容器应用请求安装／激活，macOS 决定是否批准、何时启动。构建清单验证实际分发证书、Team ID、对应 profile 和 entitlement；App Store 渠道须另测沙箱与打包条件。普通代理模式在扩展禁用时仍可独立工作。[Apple 部署表 TN3134](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment) · [System Extensions](https://developer.apple.com/documentation/systemextensions/) · [macOS 公证](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)

**数据与引擎边界。** 用户库归该用户的 Go 控制面。特权或全局上下文的扩展通过经过身份校验的窄 IPC 收取获准的部署及作用域，不能依赖某个用户的 home 路径。App Group 可供符合资格、共享 entitlement 的目标传递有限的状态或只读快照；每种分发形态分别验证容器可达性和用户隔离。扩展只使用系统支持的公开包／流接口和签入制品的适配代码，不依赖私有 FD、临时下载可执行文件或从受限宿主随意启动子进程。需要连普通用户引擎时，先用公开接口验证连接边界、对端身份和生命周期；确实需要进程内引擎时按[上游内核契约](upstream-engines.md)验证受支持入口。适配失败只影响对应捕获能力。[App Groups](https://developer.apple.com/documentation/xcode/configuring-app-groups) · [容器保护](https://developer.apple.com/documentation/xcode/protecting-local-app-data-using-containers)

## 3. 通用 Linux：两种部署单元

| 部署配置 | 进程及所有者 | 资料、控制入口和生命周期 |
| --- | --- | --- |
| 桌面用户会话 | 普通 UID 的控制面和引擎；GUI 与 CLI 都是客户端。GNOME、KDE 等桌面后端分别检测 | 资料及历史状态遵循 XDG 用户目录。会话 socket 位于该 UID 的私有运行目录；注销或重启后重新取得。系统代理快照按已识别的桌面设置后端回读。 |
| 独立无头主机 | 专用服务账户的控制面、引擎及 CLI。首个正式发行配置使用 systemd 系统服务，程序本身支持前台运行供其他管理器监督 | 配置、状态、缓存及运行目录按服务分离。冷启动能导入、刷新、编译和恢复，无需显示服务器、用户 session bus 或桌面密钥环。需要自动解锁的秘密显式配置服务可用的凭据来源。 |

桌面实例与机器实例使用不同身份、目录和控制 socket。CLI 明确选择作用域。系统资源管理器按调用方身份、权限、主机或目标网络命名空间发放租约，即使两个实例请求相同配置，也要拒绝冲突占用。收到停止时先撤销自身接管，确认后再释放内核与监听。服务管理器重启、桌面注销、网络服务重启和外部修改分别触发资源重新对账。[XDG 目录规范](https://specifications.freedesktop.org/basedir/) · [systemd 服务执行环境](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)

Linux TUN 需要目标内核支持及可用的 TUN 设备；创建设备或附接非本用户拥有的设备通常需要 `CAP_NET_ADMIN`。系统适配器取得最小必要权限并只接受白名单参数，普通资料服务与 UI 继续以低权限运行。原版引擎如能通过公开接口附接受托资源，应将接口、FD 归属及权限列入制品能力清单；需要引擎自行创建或配置网络设备的组合必须单独评估并限制其运行域。使用了网络命名空间时，成功回执注明具体命名空间。路由与 DNS 按对象、接口及实际后端核实，防止误将容器内探活写成全系统接管。[Linux TUN/TAP 驱动](https://docs.kernel.org/networking/tuntap.html) · [systemd 权限与目录隔离](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html)

**发行版维护。** Go 控制面与内核适配器共享配置语义；systemd 初始化、桌面集成和系统包各自独立。每一项受支持组合固定 CPU、指令集基线、发行版版本、libc、原生依赖和服务管理器。若使用 cgo，验证目标系统的加载器和 ABI。完整发布包须在干净系统实际安装、启动与升级。使用 systemd 的通用 Linux 包与 OpenWrt 的原生包分别构建和验收。

**当前实现（2026-12-18，待真机；macOS 自 2026-12-19 起为暂定平台，暂不发布）。** 两个系统都用 `mimox-svc` 提供 TUN：它与 Windows 版是同一份代码和协议 v6，由 systemd 或 launchd 以 root 运行，套接字归安装它的用户所有、权限 0600，只接受白名单参数，用户的内核仍以普通权限运行。Linux 的单元只保留 TUN、识别进程和移交套接字所需的 capability。macOS 没有走第 2 节的 System Extension：那需要 Apple 开发者账号；LaunchDaemon 加 utun 不需要，DNS 由上游 sing-tun 写入动态存储，进程退出即撤销。拿到账号后再按第 2 节评估。系统里只装一份服务，不仲裁多用户并发。

## 4. 新平台能力晋级验收

| 编号 | 运行环境与注入 | 放行证据 |
| --- | --- | --- |
| HOST-MAC-01 | macOS 干净账户；分别用计划支持的 Apple Silicon 与 Intel 制品 | 可安装、签名与公证校验成功；普通账户导入、连接、切换及断开，系统代理外部变更保留 |
| HOST-MAC-02 | 对应分发渠道的真实签名包；扩展激活、拒绝、撤销、升级、睡眠恢复和注销 | 系统确认的 provider 形态、作用域与回执对应；扩展缺失时普通模式仍可用；两个用户轮流登录不会读到对方资料 |
| HOST-MAC-03 | 每种拟发布的透明流／远端隧道分别运行受控双栈端点样例与 DNS 场景 | TCP/UDP、DNS、回退、进程重启各有可观察结果；记录上游制品版本、桥接方式和设备结果 |
| HOST-LNX-01 | 每个发行目标在干净 VM 分别跑桌面用户与无头系统服务；删除图形环境依赖后再跑 CLI | 首次配置、导入、自动刷新、切换、重启、导出与恢复通过；用户退出后机器服务仍可被管理员查询 |
| HOST-LNX-02 | TUN 不存在／权限不足、服务重启、容器只见独立命名空间、双用户同时申请 | 返回可定位的能力或冲突错误；已确认资源仍可查询；未影响其他用户的系统设置 |
| HOST-ALL-01 | Windows VM、Android 真机、Mac 及 Linux 上对同一计划执行相同命令轨迹 | 比较业务结果、明确的平台能力差异、故障时的补偿顺序及接管回读；模拟事件、交叉编译和设备验收分别记录 |

每个宿主产物记录发行渠道、版本、上游引擎摘要、权限声明、能力探测结果与最近通过的用例。UI、CLI 和 Web 均消费这份能力与状态契约；后续新增宿主只需补自身的绑定、包装及测试证据。
