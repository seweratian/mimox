import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import 'v3_url_scheme.dart';
import 'v3_controller.dart';

const _wpfReleasesUrl = 'https://github.com/wiresock/ndisapi/releases';

class V3Startup {
  V3Startup(this.exe, {this.reg = runRegistry});
  final String exe;
  final V3RegRunner reg;
  static const key = r'HKCU\Software\Microsoft\Windows\CurrentVersion\Run';
  String get command => '"$exe" --minimized';
  Future<bool> enabled() async {
    final result = await reg(['query', key, '/v', 'MimoX']);
    return result.exitCode == 0 &&
        result.stdout.trimRight().toLowerCase().endsWith(command.toLowerCase());
  }

  Future<bool> set(bool value) async {
    final r = await reg([
      value ? 'add' : 'delete',
      key,
      '/v',
      'MimoX',
      if (value) ...['/t', 'REG_SZ', '/d', command],
      '/f',
    ]);
    return r.exitCode == 0 && await enabled() == value;
  }
}

class StartupTile extends StatefulWidget {
  const StartupTile({super.key});
  @override
  State<StartupTile> createState() => _StartupState();
}

class _StartupState extends State<StartupTile> {
  final startup = V3Startup(Platform.resolvedExecutable);
  bool? enabled;
  @override
  void initState() {
    super.initState();
    refresh();
  }

  Future<void> refresh([bool? value]) async {
    try {
      if (value != null && !await startup.set(value)) {
        throw const FileSystemException();
      }
      final actual = await startup.enabled();
      if (mounted) setState(() => enabled = actual);
    } catch (_) {
      if (mounted) {
        setState(() => enabled = value == false);
        snack(context, tr('无法访问启动项'));
      }
    }
  }

  @override
  Widget build(BuildContext context) => SwitchListTile(
    title: Text(tr('开机启动')),
    subtitle: Text(tr('登录 Windows 后在托盘里启动')),
    secondary: const Icon(Icons.power_settings_new),
    value: enabled ?? false,
    onChanged: enabled == null
        ? null
        : (v) {
            setState(() => enabled = null);
            refresh(v);
          },
  );
}

enum _SetupAction { install, uninstall, openWpf, useTunOnly }

Future<void> _openExternalUrl(String url) async {
  if (!Platform.isWindows) return;
  try {
    await Process.start('cmd', ['/c', 'start', '', url], runInShell: false);
  } on ProcessException {
    // Ignore if shell handler is unavailable.
  }
}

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
              tr(
                'TUN 和进程代理由受限的 Windows 特权服务（mimox-svc）驱动。点击下方按钮可直接请求管理员授权安装服务；进程代理与 TUN 二选一，系统代理可与进程代理共存。',
              ),
            ),
          if (c.canTun && !c.canProxify) ...[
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
          const SizedBox(height: 8),
          if (c.live || c.busy)
            Text(tr('请断开连接后再安装服务。'))
          else if (!serviceReady || mismatch)
            Text(tr('安装会替换本机旧服务。请先退出旧版客户端，并在 Windows 提示时确认。')),
          ExpansionTile(
            tilePadding: EdgeInsets.zero,
            title: Text(tr('安装或卸载服务与驱动')),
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
        if (c.canTun && !c.canProxify && Platform.isWindows && !c.remote)
          FilledButton.tonal(
            onPressed: () => Navigator.pop(ctx, _SetupAction.openWpf),
            child: Text(tr('下载 NDIS 驱动')),
          ),
        if (serviceReady &&
            !c.live &&
            !c.busy &&
            Platform.isWindows &&
            !c.remote)
          OutlinedButton(
            onPressed: () => Navigator.pop(ctx, _SetupAction.uninstall),
            child: Text(tr('卸载服务')),
          ),
        if (!c.live &&
            !c.busy &&
            Platform.isWindows &&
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
    case _SetupAction.openWpf:
      await _openExternalUrl(_wpfReleasesUrl);
      if (context.mounted) {
        snack(
          context,
          tr('已打开 Windows Packet Filter 官方发布页，安装后重启 MimoX 即可启用进程代理'),
        );
      }
      return;
    case _SetupAction.install:
      if (c.live || c.busy) return;
      final exe = File(Platform.resolvedExecutable).parent.uri
          .resolve('mimox-svc.exe');
      try {
        final result = await Process.run(exe.toFilePath(), ['setup']);
        if (result.exitCode == 0) {
          if (context.mounted) {
            snack(context, tr('已请求安装，服务就绪后将自动启用入口。'));
            unawaited(_pollServiceState(context, c, expectReady: true));
          }
          return;
        }
      } on ProcessException {
        // Missing companion executable, e.g. an incomplete portable installation.
      }
      if (context.mounted) snack(context, tr('服务安装未启动，请检查授权和安装文件。'));
      return;
    case _SetupAction.uninstall:
      if (c.live || c.busy) return;
      final exe = File(Platform.resolvedExecutable).parent.uri
          .resolve('mimox-svc.exe');
      try {
        final result = await Process.run(exe.toFilePath(), ['unsetup']);
        if (result.exitCode == 0) {
          if (context.mounted) {
            snack(context, tr('已请求卸载服务，请在授权窗口确认。'));
            unawaited(_pollServiceState(context, c, expectReady: false));
          }
          return;
        }
      } on ProcessException {
        // Missing companion executable.
      }
      if (context.mounted) snack(context, tr('服务卸载未启动，请检查授权和安装文件。'));
      return;
  }
}

String get serviceInstructions => tr(
  '先停止接管。用当前账户运行 whoami /user 复制 SID。在可信的 MimoX 安装目录以管理员身份打开 PowerShell，将 SID 替换为该值。\n安装  .\\mimox-svc.exe install -user SID\n卸载  .\\mimox-svc.exe uninstall\n进程代理还需 Windows Packet Filter (WPF/NDIS)。从 https://github.com/wiresock/ndisapi/releases 安装，卸载请在 Windows 已安装的应用中移除 Windows Packet Filter。完成后重启 MimoX。',
);
