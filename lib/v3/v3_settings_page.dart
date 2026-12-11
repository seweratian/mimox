// The settings page: network and mode, desktop behaviour and backups.

import 'dart:async';

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_controller.dart';
import 'v3_remote_ui.dart';
import 'v3_widgets.dart';

class V3SettingsPage extends StatefulWidget {
  const V3SettingsPage(
    this.c, {
    super.key,
    required this.showCloseToTray,
    this.onCloseToTrayChanged,
    this.remoteTargets,
  });

  final V3Controller c;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  /// Saved routers: the remote devices card at the bottom, when given.
  final V3RemoteTargets? remoteTargets;

  @override
  State<V3SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<V3SettingsPage> {
  final _port = TextEditingController();
  final _pass = TextEditingController();
  Map<String, dynamic>? _shown;

  @override
  void dispose() {
    _port.dispose();
    _pass.dispose();
    super.dispose();
  }

  void _show(String message) {
    if (mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(message)));
    }
  }

  Future<void> _savePort() async {
    final port = int.tryParse(_port.text.trim());
    if (port == null || port < 1 || port > 65535) {
      _show(tr('端口应为 1 到 65535'));
      return;
    }
    await widget.c.saveSettings({'mixedPort': port});
    if (widget.c.lastError == null) _show(tr('已保存，重新连接后生效'));
  }

  Future<void> _export() async {
    final pass = _pass.text;
    final data = await widget.c.exportBackup(passphrase: pass);
    if (data == null || !mounted) return;
    final stamp = DateTime.now().toIso8601String().substring(0, 10);
    final saved = await FilePicker.saveFile(
      dialogTitle: tr('保存备份'),
      fileName: 'MimoX-v3-$stamp.${pass.isEmpty ? 'zip' : 'mimoxbak'}',
      bytes: data,
    );
    _show(saved == null ? tr('已取消') : tr('备份已保存'));
  }

  Future<void> _import() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择备份'));
    if (file == null) return;
    final bytes = await file.readAsBytes();
    if (!mounted) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('恢复备份')),
        content: Text(tr('恢复会先断开连接，并替换全部配置和设置。继续？')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('恢复')),
          ),
        ],
      ),
    );
    if (ok != true) return;
    if (await widget.c.importBackup(bytes, passphrase: _pass.text)) {
      _show(tr('已恢复'));
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.managedSettings;
    if (!identical(_shown, s)) {
      _shown = s;
      _port.text = '${s['mixedPort'] ?? ''}';
    }
    final mode = s['mode'] is String ? s['mode'] as String : 'rule';
    Widget toggle(String key, String title) => SwitchListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      value: s[key] == true,
      onChanged: c.busy || !c.allows('settings.set')
          ? null
          : (v) => c.saveSettings({key: v}),
    );
    return SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          V3Section(
            title: tr('网络'),
            children: [
              Row(
                children: [
                  Expanded(
                    child: TextField(
                      controller: _port,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: tr('混合端口')),
                      onSubmitted: (_) => _savePort(),
                    ),
                  ),
                  const SizedBox(width: 8),
                  FilledButton.tonal(
                    onPressed: c.busy || !c.allows('settings.set')
                        ? null
                        : _savePort,
                    child: Text(tr('保存')),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Text(tr('代理模式')),
                  const SizedBox(width: 16),
                  DropdownButton<String>(
                    value: const ['rule', 'global', 'direct'].contains(mode)
                        ? mode
                        : 'rule',
                    onChanged: c.busy || !c.allows('session.mode')
                        ? null
                        : (v) => c.setRunMode(v!),
                    items: [
                      DropdownMenuItem(value: 'rule', child: Text(tr('规则'))),
                      DropdownMenuItem(value: 'global', child: Text(tr('全局'))),
                      DropdownMenuItem(value: 'direct', child: Text(tr('直连'))),
                    ],
                  ),
                ],
              ),
              toggle('allowLan', tr('允许局域网连接')),
              toggle('ipv6', 'IPv6'),
              toggle('sniffer', tr('域名嗅探')),
              Text(
                tr('代理模式立即生效，其他设置在下次连接或切换时生效'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ),
          if (widget.showCloseToTray && !c.remote)
            V3Section(
              title: tr('桌面行为'),
              children: [
                SwitchListTile(
                  key: const Key('v3-close-to-tray-switch'),
                  contentPadding: EdgeInsets.zero,
                  title: Text(tr('关闭窗口时最小化到托盘')),
                  subtitle: Text(tr('开启后点击窗口关闭按钮会隐藏到系统托盘；可在托盘菜单中选择退出')),
                  value: c.closeToTray,
                  onChanged: (v) {
                    c.setCloseToTray(v);
                    final cb = widget.onCloseToTrayChanged;
                    if (cb != null) unawaited(Future.value(cb(v)));
                  },
                ),
              ],
            ),
          if (c.allows('backup.export') || c.allows('backup.import'))
            V3Section(
              title: tr('备份'),
              children: [
                TextField(
                  controller: _pass,
                  obscureText: true,
                  decoration: InputDecoration(
                    labelText: tr('口令（可选，加密为 .mimoxbak）'),
                  ),
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    FilledButton(
                      onPressed: c.busy || !c.allows('backup.export')
                          ? null
                          : _export,
                      child: Text(tr('导出备份')),
                    ),
                    OutlinedButton(
                      onPressed: c.busy || !c.allows('backup.import')
                          ? null
                          : _import,
                      child: Text(tr('恢复备份')),
                    ),
                  ],
                ),
              ],
            ),
          V3Section(
            title: tr('关于'),
            children: [
              Text(
                tr('守护进程协议 {0}', [c.hello?.version ?? '?']),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ),
          if (widget.remoteTargets != null)
            V3RemoteDevicesCard(widget.remoteTargets!),
        ],
      ),
    );
  }
}
