# macOS 已知问题（暂定平台）

用户 2026-12-19 决定：macOS 版暂不发布，标为**暂定**。之后发现的 macOS 问题只记在这里，不修复，直到用户决定恢复。

- 只在 macOS 上出现的问题：记一行，写明日期、版本或提交、现象、如何重现。
- 同时影响其他平台的问题：照常修复，不算在内。
- CI 的 `Desktop package (macos-15)` 仍会运行，失败时不算整次 CI 失败，也不挡合并；确认是 macOS 独有的原因后记到这里。
- 恢复 macOS 时，去掉 `ci.yml` 里这个作业的 `continue-on-error`，先逐条处理本页，再做[发布清单](V3-RELEASE-CHECKLIST.md)第 5b 节的真机签收。

## 记录

| 日期 | 版本／提交 | 问题 |
|---|---|---|
| 2026-12-19 | `94b5daf` | 只有 ad hoc 签名，没有公证，首次打开要在「隐私与安全性」里放行。需要付费的 Apple 开发者账号。 |
| 2026-12-19 | `94b5daf` | 用 Developer ID 签名时内核文件也要重签，哈希改变后 `InstalledVersions` 会认成未验证。 |
| 2026-12-19 | `94b5daf` | TUN 用 LaunchDaemon 加 utun，不是[平台宿主](architecture/platform-hosts.md)第 2 节的 System Extension，待 Astra 裁决。 |
| 2026-12-19 | `94b5daf` | 没有做过真机签收；只有 Apple 芯片的构建。 |
