import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import 'v3_controller.dart';
import 'v3_desktop_shell.dart' show V3DesktopShell;
import 'v3_wpf_driver.dart';

enum _SetupAction { install, uninstall, useTunOnly }

Future<void> _pollServiceState(
  BuildContext context,
  V3Controller c, {
  required bool expectReady,
}) async {
  for (var i = 0; i < 30; i++) {
    await Future<void>.delayed(const Duration(milliseconds: 500));
    await c.refreshSession();
    final ready = c.canTun || c.canProxify;
    if (ready == expectReady) {
      if (context.mounted) {
        snack(
          context,
          expectReady ? tr('MimoX 服务已就绪，现在可以开启 TUN 或进程代理') : tr('MimoX 服务已卸载'),
        );
      }
      return;
    }
  }
}

Future<void> showServiceSetup(
  BuildContext context,
  V3Controller c, {
  bool wantProcess = false,
}) async {
  final caps = c.localCapture;
  final mismatch = caps?.reason == 'ProtocolMismatch';
  final serviceReady = c.canTun || c.canProxify;
  final needWpf = wantProcess && c.canTun && !c.canProxify;
  final action = await showDialog<_SetupAction>(
    context: context,
    builder: (ctx) => AlertDialog(
      key: const Key('v3-service-setup'),
      scrollable: true,
      title: Text(tr('进程代理与 TUN')),
      content: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        mainAxisSize: MainAxisSize.min,
        children: [
          Text(
            mismatch
                ? tr('当前服务协议为 v{0}，与此版本不兼容。', [caps!.serviceVersion])
                : caps?.reason == 'AccessDenied'
                ? tr('无权访问 mimox-svc 管道（请以安装服务的账户运行）')
                : serviceReady
                ? tr('服务已就绪')
                : tr('未安装或未运行 mimox-svc 特权服务'),
            style: const TextStyle(fontWeight: FontWeight.w600),
          ),
          const SizedBox(height: 6),
          if (!serviceReady)
            Text(
              Platform.isWindows
                  ? tr(
                      'TUN 和进程代理由受限的 Windows 特权服务（mimox-svc）驱动。点击下方按钮可直接请求管理员授权安装服务；进程代理与 TUN 二选一，系统代理可与进程代理共存。',
                    )
                  : tr(
                      'TUN 和按程序分流由受限的特权服务（mimox-svc）驱动，只接受当前用户的固定命令。点击下方按钮后，系统会要求输入管理员密码。',
                    ),
            ),
          if (Platform.isWindows && c.canTun && !c.canProxify) ...[
            const SizedBox(height: 6),
            Text(tr('未检测到 Windows Packet Filter (NDIS) 驱动')),
            const SizedBox(height: 4),
            Text(
              tr('进程代理（不建虚拟网卡）需要安装 Windows Packet Filter 驱动，或可先使用「仅规则进程 TUN」。'),
            ),
          ] else if (c.canProxify) ...[
            const SizedBox(height: 4),
            Text(tr('NDIS 驱动：已就绪')),
          ],
          if (Platform.isWindows && !c.remote)
            V3WpfDriverTile(
              state: c,
              proxyPort: () =>
                  c.serving ? c.sessionSnapshot?.active?.mixedPort : null,
              driver: V3WpfDriver(connected: () => c.live || c.busy),
              disconnect: c.disconnect,
              onChanged: c.refreshSession,
            ),
          const SizedBox(height: 8),
          if (c.live || c.busy)
            Text(tr('请断开连接后再安装服务。'))
          else if (!serviceReady || mismatch)
            Text(tr('安装会替换本机旧服务。请先退出旧版客户端，并在系统提示时确认。')),
          ExpansionTile(
            tilePadding: EdgeInsets.zero,
            title: Text(serviceSetupTitle),
            children: [SelectableText(serviceInstructions)],
          ),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(ctx), child: Text(tr('关闭'))),
        if (needWpf && !c.busy && c.allows('session.set_privileged'))
          OutlinedButton(
            onPressed: () => Navigator.pop(ctx, _SetupAction.useTunOnly),
            child: Text(tr('仅规则进程 TUN')),
          ),
        if (serviceReady &&
            !c.live &&
            !c.busy &&
            V3DesktopShell.supported &&
            !c.remote)
          OutlinedButton(
            onPressed: () => Navigator.pop(ctx, _SetupAction.uninstall),
            child: Text(tr('卸载服务')),
          ),
        if (!c.live &&
            !c.busy &&
            V3DesktopShell.supported &&
            !c.remote &&
            caps?.reason != 'AccessDenied')
          FilledButton(
            onPressed: () => Navigator.pop(ctx, _SetupAction.install),
            child: Text(tr('安装或更新服务')),
          ),
      ],
    ),
  );
  if (action == null || !context.mounted) return;
  switch (action) {
    case _SetupAction.useTunOnly:
      if (c.live) {
        await c.setPrivilegedMode('tun_only');
      } else {
        c.preselectPrivileged('tun_only');
      }
      return;
    case _SetupAction.install:
      if (c.live || c.busy) return;
      final error = await _runService('setup');
      if (!context.mounted) return;
      if (error == null) {
        snack(context, tr('已请求安装，服务就绪后将自动启用入口。'));
        unawaited(_pollServiceState(context, c, expectReady: true));
      } else {
        snack(context, [tr('服务安装未启动，请检查授权和安装文件。'), error].join('\n'));
      }
    case _SetupAction.uninstall:
      if (c.live || c.busy) return;
      final error = await _runService('unsetup');
      if (!context.mounted) return;
      if (error == null) {
        snack(context, tr('已请求卸载服务，请在授权窗口确认。'));
        unawaited(_pollServiceState(context, c, expectReady: false));
      } else {
        snack(context, [tr('服务卸载未启动，请检查授权和安装文件。'), error].join('\n'));
      }
  }
}

/// Runs mimox-svc next to the app; it asks for the administrator itself.
/// Returns what went wrong, as the service says it.
Future<String?> _runService(String command) async {
  final exe = File(Platform.resolvedExecutable).parent.uri
      .resolve(Platform.isWindows ? 'mimox-svc.exe' : 'mimox-svc');
  try {
    final result = await Process.run(exe.toFilePath(), [command]);
    return result.exitCode == 0 ? null : '${result.stderr}'.trim();
  } on ProcessException catch (e) {
    return e.message; // no companion executable, e.g. an incomplete copy
  }
}

String get serviceSetupTitle =>
    Platform.isWindows ? tr('安装或卸载服务与驱动') : tr('安装或卸载服务');

String get serviceInstructions => Platform.isWindows
    ? tr(
        '先停止接管。用当前账户运行 whoami /user 复制 SID。在可信的 MimoX 安装目录以管理员身份打开 PowerShell，将 SID 替换为该值。\n安装  .\\mimox-svc.exe install -user SID\n卸载  .\\mimox-svc.exe uninstall\n进程代理还需 Windows Packet Filter (WPF/NDIS)。从 https://github.com/wiresock/ndisapi/releases 安装，卸载请在 Windows 已安装的应用中移除 Windows Packet Filter。完成后重启 MimoX。',
      )
    : tr(
        '先停止接管，再在终端进入 MimoX 的程序目录。\n安装  sudo ./mimox-svc install -user \$(id -u)\n卸载  sudo ./mimox-svc uninstall',
      );
