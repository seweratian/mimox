import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import 'v3_url_scheme.dart';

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

String get serviceInstructions => tr(
  '先停止接管。用当前账户运行 whoami /user 复制 SID。在可信的 MimoX 安装目录以管理员身份打开 PowerShell，将 SID 替换为该值。\n安装  .\\mimox-svc.exe install -user SID\n卸载  .\\mimox-svc.exe uninstall\n进程代理还需 Windows Packet Filter (WPF/NDIS)。从 https://github.com/wiresock/ndisapi/releases 安装，卸载请在 Windows 已安装的应用中移除 Windows Packet Filter。完成后重启 MimoX。',
);
