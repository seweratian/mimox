// Sharing the local proxy with other devices on the same network: one
// switch, then the address to enter elsewhere and the devices using it.
import 'dart:async';
import 'dart:convert';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_widgets.dart' show v3FormatBytes;

/// Another device using the proxy now, summed over its open connections.
typedef LanDevice = ({String ip, int connections, int bytes});

/// The devices behind [connections], the busiest first.
List<LanDevice> lanDevices(Iterable<V3Connection> connections) {
  final byIp = <String, LanDevice>{};
  for (final c in connections) {
    if (!c.lan || c.sourceIP.isEmpty) continue;
    final d = byIp[c.sourceIP];
    byIp[c.sourceIP] = (
      ip: c.sourceIP,
      connections: (d?.connections ?? 0) + 1,
      bytes: (d?.bytes ?? 0) + c.uploadBytes + c.downloadBytes,
    );
  }
  return byIp.values.toList()..sort((a, b) {
    final n = b.connections.compareTo(a.connections);
    return n != 0 ? n : a.ip.compareTo(b.ip);
  });
}

class LanSharingTile extends StatefulWidget {
  const LanSharingTile(this.c, {super.key});
  final V3Controller c;

  @override
  State<LanSharingTile> createState() => _LanSharingTileState();
}

class _LanSharingTileState extends State<LanSharingTile> {
  V3Controller get c => widget.c;

  /// The controller this tile asked to poll connections, if it did.
  V3Controller? _watched;

  bool get _enabled => c.managedSettings['allowLan'] == true;

  @override
  void initState() {
    super.initState();
    // The network may have changed since the settings were read.
    if (_enabled) unawaited(c.refreshSettings());
    _watch();
  }

  @override
  void didUpdateWidget(LanSharingTile old) {
    super.didUpdateWidget(old);
    _watch();
  }

  @override
  void dispose() {
    _watched?.unwatchConnections();
    super.dispose();
  }

  void _watch() {
    final want = _enabled ? c : null;
    if (identical(want, _watched)) return;
    _watched?.unwatchConnections();
    _watched = want?..watchConnections();
  }

  List<String> get _addresses =>
      (c.managedSettings['lanAddresses'] as List? ?? const [])
          .whereType<String>()
          .toList();

  /// Where sharing would listen after a connect; empty when it cannot.
  String get _next {
    final chosen = c.managedSettings['lanAddress'] as String? ?? '';
    if (chosen.isEmpty) {
      return c.managedSettings['lanAutoAddress'] as String? ?? '';
    }
    final all = _addresses;
    return all.isEmpty || all.contains(chosen) ? chosen : '';
  }

  Future<void> _toggle(bool on) {
    if (!on) return _save({'allowLan': false});
    final s = c.managedSettings;
    final chosen = s['lanAddress'] as String? ?? '';
    return _save({
      'allowLan': true,
      // What an earlier network or version left must not stop one tap.
      if (chosen.isNotEmpty && !_addresses.contains(chosen)) 'lanAddress': '',
      if (s['hasLanPassword'] != true) ...{
        'lanUser': null,
        'lanPassword': null,
      },
    });
  }

  Future<void> _more() async {
    final patch = await showDialog<Map<String, Object?>>(
      context: context,
      builder: (_) => _LanOptions(c.managedSettings, _addresses),
    );
    if (patch != null && mounted) await _save(patch);
  }

  Future<void> _save(Map<String, Object?> patch) async {
    await c.saveSettings(patch);
    if (!mounted) return;
    if (c.displayError != null) return snack(context, c.displayError!);
    if (!c.live) return;
    if (!c.allows('session.submit')) {
      return snack(context, tr('重新连接后生效'));
    }
    await c.applyPending();
    if (mounted && c.displayError != null) {
      snack(context, tr('应用失败，请断开连接并检查监听地址和端口'));
    }
  }

  @override
  Widget build(BuildContext context) {
    final editable = !c.busy && c.allows('settings.set');
    return Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        SwitchListTile(
          secondary: IconBadge(
            Icons.wifi_tethering_rounded,
            size: 32,
            color: Mimo.indigo,
          ),
          title: Text(tr('允许局域网连接')),
          subtitle: Text(tr('同一网络的其他设备可以使用本机代理，仅在可信网络开启')),
          value: _enabled,
          onChanged: editable ? _toggle : null,
        ),
        if (_enabled) ...[
          _address(context),
          _devices(context),
          ListTile(
            leading: const SizedBox(width: 32),
            title: Text(tr('更多设置')),
            subtitle: Text(
              c.managedSettings['hasLanPassword'] == true
                  ? tr('已设置密码')
                  : tr('未设置密码'),
            ),
            trailing: const Icon(Icons.chevron_right_rounded),
            onTap: editable ? _more : null,
          ),
        ],
      ],
    );
  }

  Widget _address(BuildContext context) {
    final active = c.sessionSnapshot?.active;
    final listening = active?.lanAddress ?? '';
    final next = _next;
    final chosen = c.managedSettings['lanAddress'] as String? ?? '';
    // Nothing to copy until a session listens there. The automatic address
    // may differ while a TUN holds the default route; the running one stays
    // right as long as this machine still has it.
    if (listening.isEmpty ||
        !(chosen.isEmpty
            ? _addresses.contains(listening)
            : listening == next)) {
      return ListTile(
        leading: const SizedBox(width: 32),
        title: Text(
          next.isEmpty
              ? tr('没有可用的局域网地址')
              : active == null
              ? tr('连接后可用')
              : tr('重新连接后生效'),
        ),
        subtitle: Text(
          next.isEmpty ? tr('请先连接 Wi-Fi 或有线网络') : tr('本机地址：{0}', [next]),
        ),
      );
    }
    final address = '$listening:${active!.mixedPort}';
    return ListTile(
      key: const Key('v3-lan-address'),
      leading: const SizedBox(width: 32),
      title: Text(address),
      subtitle: Text(
        [
          tr('在其他设备的 Wi-Fi 代理里填写这个地址和端口'),
          if (Platform.isWindows && !c.remote)
            tr('连不上时，请在 Windows 防火墙中允许 MimoX'),
        ].join('\n'),
      ),
      trailing: const Icon(Icons.copy_rounded, size: 18),
      onTap: () => copyText(context, address, what: tr('地址')),
    );
  }

  Widget _devices(BuildContext context) {
    if (!c.serving || (c.sessionSnapshot?.active?.lanAddress ?? '').isEmpty) {
      return const SizedBox.shrink();
    }
    final devices = lanDevices(c.connectionsSnapshot?.connections ?? const []);
    return ListTile(
      key: const Key('v3-lan-devices'),
      leading: const SizedBox(width: 32),
      title: Text(
        devices.isEmpty ? tr('暂无设备连接') : tr('{0} 台设备正在使用', [devices.length]),
      ),
      subtitle: devices.isEmpty
          ? null
          : Text(
              [
                for (final d in devices)
                  '${d.ip} · ${tr('{0} 个连接', [d.connections])} · ${v3FormatBytes(d.bytes)}',
              ].join('\n'),
            ),
    );
  }
}

/// The optional parts: which adapter, and an account. Pops the settings
/// patch.
class _LanOptions extends StatefulWidget {
  const _LanOptions(this.settings, this.addresses);
  final Map<String, dynamic> settings;
  final List<String> addresses;

  @override
  State<_LanOptions> createState() => _LanOptionsState();
}

class _LanOptionsState extends State<_LanOptions> {
  final _form = GlobalKey<FormState>();
  late final bool _hadPassword = widget.settings['hasLanPassword'] == true;
  late bool _account = _hadPassword;
  late String _address = widget.settings['lanAddress'] as String? ?? '';
  late String _user = widget.settings['lanUser'] as String? ?? 'mimox';
  String _password = '';

  String? _check(String value) =>
      value.trim().isEmpty || utf8.encode(value).length > 255
      ? tr('不能为空或超过 255 字节')
      : null;

  void _done() {
    if (!_form.currentState!.validate()) return;
    Navigator.pop(context, <String, Object?>{
      'lanAddress': _address,
      'lanUser': _account ? _user.trim() : null,
      if (!_account)
        'lanPassword': null
      else if (_password.isNotEmpty)
        'lanPassword': _password,
    });
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    scrollable: true,
    title: Text(tr('局域网连接')),
    content: Form(
      key: _form,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          DropdownButtonFormField<String>(
            initialValue: _address,
            isExpanded: true,
            decoration: InputDecoration(labelText: tr('本机地址')),
            items: [
              DropdownMenuItem(value: '', child: Text(tr('自动选择（推荐）'))),
              for (final a in {
                ...widget.addresses,
                if (_address.isNotEmpty) _address,
              })
                DropdownMenuItem(value: a, child: Text(a)),
            ],
            onChanged: (v) => _address = v ?? '',
          ),
          SwitchListTile(
            contentPadding: EdgeInsets.zero,
            title: Text(tr('需要密码')),
            subtitle: Text(tr('部分电视和游戏机不支持密码')),
            value: _account,
            onChanged: (v) => setState(() => _account = v),
          ),
          if (_account) ...[
            TextFormField(
              initialValue: _user,
              decoration: InputDecoration(labelText: tr('用户名')),
              validator: (v) => v!.contains(':') ? tr('用户名不能包含冒号') : _check(v),
              onChanged: (v) => _user = v,
            ),
            TextFormField(
              obscureText: true,
              decoration: InputDecoration(
                labelText: tr('密码'),
                helperText: _hadPassword ? tr('留空保留原密码') : null,
              ),
              validator: (v) => _hadPassword && v!.isEmpty ? null : _check(v!),
              onChanged: (v) => _password = v,
            ),
          ],
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(tr('取消')),
      ),
      FilledButton(onPressed: _done, child: Text(tr('保存'))),
    ],
  );
}
