# MimoX 实施入口

架构与重构先读[五平台架构设计书](docs/ARCHITECTURE.md)。五端共享业务与新平台从该书的 V3-A 至 V3-E 选取切片；维护 Windows／Android 已有迁移时再查 [M 系列实施记录](docs/architecture/implementation.md)。功能工作按[产品规格](docs/SPEC.md)与已有回归样例核对用户行为。

- 变更内核构建、配置后端、插件或数据包入口时，先核对[原版内核契约](docs/architecture/upstream-engines.md)。上游源码零补丁，每种制品形态独立验收。
- 变更系统级进程、权限、签名、打包或升级时，按[平台宿主](docs/architecture/platform-hosts.md)或 [OpenWrt 独立版](docs/architecture/openwrt.md)选择目标。OpenWrt 完整功能必须能在设备上脱离 Flutter 运行。

- 编写、审查、构建或发布代码时，执行[工程与代码规范](docs/architecture/coding-standards.md)中对应语言与平台的检查。
- 涉及连接、切换、接管、系统资源、跨进程协议或异常退出时，按[运行时契约](docs/architecture/runtime-contract.md)确认写入者、回执和恢复规则。
- 涉及导入、订阅、节点身份、策略、覆写、引擎扩展、数据库或备份时，按[资料与配置契约](docs/architecture/data-contract.md)确认版本与兼容样例。
- 将新增行为从真实产品入口接通，列出实际运行的测试及跳过项。目标架构的未实施能力按待办跟踪。
