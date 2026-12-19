import 'dart:convert' show HtmlEscape, HtmlEscapeMode;
import 'dart:io';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import 'v3_linux_desktop.dart';
import 'v3_url_scheme.dart';

/// Starts MimoX in the tray when the user signs in, per user.
abstract interface class V3Startup {
  factory V3Startup.of(String exe) {
    if (Platform.isWindows) return V3RegistryStartup(exe);
    final home = Platform.environment['HOME'] ?? '';
    return Platform.isMacOS
        ? V3FileStartup.launchAgent(exe, home)
        : V3FileStartup.autostart(exe, xdgConfigHome());
  }

  Future<bool> enabled();

  /// Whether the change took effect.
  Future<bool> set(bool value);
}

/// Windows: the `HKCU` Run key.
class V3RegistryStartup implements V3Startup {
  V3RegistryStartup(this.exe, {this.reg = runRegistry});
  final String exe;
  final V3RegRunner reg;
  static const key = r'HKCU\Software\Microsoft\Windows\CurrentVersion\Run';
  String get command => '"$exe" --minimized';
  @override
  Future<bool> enabled() async {
    final result = await reg(['query', key, '/v', 'MimoX']);
    return result.exitCode == 0 &&
        result.stdout.trimRight().toLowerCase().endsWith(command.toLowerCase());
  }

  @override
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

/// macOS and Linux: one file the desktop reads at sign-in. A file that
/// differs (another copy of MimoX, or switched off by the desktop's own
/// settings) counts as off.
class V3FileStartup implements V3Startup {
  const V3FileStartup(this.path, this.content);

  factory V3FileStartup.autostart(String exe, String configHome) =>
      V3FileStartup(
        '$configHome/autostart/$linuxAppId.desktop',
        '[Desktop Entry]\nType=Application\nName=MimoX\n'
            'TryExec=${desktopEntryString(exe)}\n'
            'Exec=${desktopEntryCommand(exe)} --minimized\n',
      );

  factory V3FileStartup.launchAgent(String exe, String home) {
    const id = 'io.github.seweratian.mimox';
    final path = const HtmlEscape(HtmlEscapeMode.element).convert(exe);
    return V3FileStartup(
      '$home/Library/LaunchAgents/$id.plist',
      '<?xml version="1.0" encoding="UTF-8"?>\n'
          '<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" '
          '"http://www.apple.com/DTDs/PropertyList-1.0.dtd">\n'
          '<plist version="1.0"><dict>\n'
          '<key>Label</key><string>$id</string>\n'
          '<key>ProgramArguments</key><array>'
          '<string>$path</string><string>--minimized</string></array>\n'
          '<key>RunAtLoad</key><true/>\n'
          '</dict></plist>\n',
    );
  }

  final String path;
  final String content;

  @override
  Future<bool> enabled() async {
    final file = File(path);
    return await file.exists() && await file.readAsString() == content;
  }

  @override
  Future<bool> set(bool value) async {
    final file = File(path);
    if (value) {
      await file.parent.create(recursive: true);
      await file.writeAsString(content, flush: true);
    } else if (await file.exists()) {
      await file.delete();
    }
    return await enabled() == value;
  }
}

class StartupTile extends StatefulWidget {
  const StartupTile({super.key});
  @override
  State<StartupTile> createState() => _StartupState();
}

class _StartupState extends State<StartupTile> {
  final startup = V3Startup.of(Platform.resolvedExecutable);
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
    subtitle: Text(tr('登录系统后在托盘里启动')),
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
