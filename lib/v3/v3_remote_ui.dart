// Remote control UI: the pairing confirmation, the target switcher shown
// once a router is saved, the "controlling a remote device" banner and the
// settings card. Nothing here touches this device's VPN, system proxy or
// daemon.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Tag;
import '../ui/widgets.dart' show IconBadge;
import 'v3_client.dart';
import 'v3_remote_devices.dart';
import 'v3_widgets.dart';

/// Checks a router before it is saved: its hello over the pinned endpoint.
typedef V3RemoteTester = Future<V3Hello> Function(V3RemoteDevice device);

Future<V3Hello> testV3Remote(V3RemoteDevice device) async {
  final client = V3Client(device.endpoint);
  try {
    return await client.hello();
  } finally {
    client.close();
  }
}

String v3RoleLabel(String? role) => switch (role) {
  'admin' => tr('管理员'),
  'operator' => tr('操作员'),
  'readonly' => tr('只读'),
  _ => tr('未知角色'),
};

/// What the workbench needs to offer remote targets. [current] is null while
/// this device is shown.
class V3RemoteTargets {
  const V3RemoteTargets({
    required this.devices,
    required this.current,
    required this.onSelect,
    required this.onAdd,
    required this.onRemove,
    this.tester = testV3Remote,
  });

  final List<V3RemoteDevice> devices;
  final V3RemoteDevice? current;

  /// Null switches back to this device.
  final void Function(String? id) onSelect;

  /// Saves a confirmed device and switches to it.
  final Future<void> Function(V3RemoteDevice device) onAdd;
  final Future<void> Function(String id) onRemove;
  final V3RemoteTester tester;
}

/// Asks before a router is saved or contacted. Returns true for
/// "add and connect"; "test connection" only reads its hello.
Future<bool> confirmV3Pairing(
  BuildContext context,
  V3RemoteDevice device,
  V3RemoteTester tester,
) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (context) => _PairingDialog(device: device, tester: tester),
  );
  return ok == true;
}

class _PairingDialog extends StatefulWidget {
  const _PairingDialog({required this.device, required this.tester});

  final V3RemoteDevice device;
  final V3RemoteTester tester;

  @override
  State<_PairingDialog> createState() => _PairingDialogState();
}

class _PairingDialogState extends State<_PairingDialog> {
  var _testing = false;
  String? _result;
  var _failed = false;

  Future<void> _test() async {
    setState(() {
      _testing = true;
      _result = null;
    });
    String result;
    var failed = false;
    try {
      final hello = await widget.tester(widget.device);
      if (!hello.remote) {
        failed = true;
        result = tr('这不是 MimoX 远程控制端口');
      } else {
        result = tr('连接成功：{0}，协议 {1}', [
          v3RoleLabel(hello.role),
          hello.version,
        ]);
      }
    } on V3ApiException catch (e) {
      failed = true;
      result = e.status == 401
          ? tr('令牌无效或已撤销')
          : e.code == 'Transport'
          ? tr('无法连接，或证书指纹不符：{0}', [e.message])
          : '$e';
    }
    if (!mounted) return;
    setState(() {
      _testing = false;
      _result = result;
      _failed = failed;
    });
  }

  @override
  Widget build(BuildContext context) {
    final d = widget.device;
    return AlertDialog(
      key: const Key('v3-remote-pair-dialog'),
      title: Text(tr('添加远程设备')),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(tr('名称：{0}', [d.name])),
          Text(tr('地址：{0}', [d.address])),
          Text(tr('证书指纹：{0}…', [d.shortFingerprint])),
          const SizedBox(height: 8),
          Text(
            tr('请核对指纹与路由器页面显示的一致。确认后才会保存并连接。'),
            style: Theme.of(context).textTheme.bodySmall,
          ),
          if (_result != null) ...[
            const SizedBox(height: 8),
            Text(
              _result!,
              key: const Key('v3-remote-test-result'),
              style: TextStyle(
                color: _failed ? Theme.of(context).colorScheme.error : null,
              ),
            ),
          ],
        ],
      ),
      actions: [
        TextButton(
          key: const Key('v3-remote-test'),
          onPressed: _testing ? null : _test,
          child: Text(_testing ? tr('正在测试...') : tr('测试连接')),
        ),
        TextButton(
          key: const Key('v3-remote-cancel'),
          onPressed: () => Navigator.pop(context, false),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-remote-add'),
          onPressed: () => Navigator.pop(context, true),
          child: Text(tr('添加并连接')),
        ),
      ],
    );
  }
}

/// Chooses between this device and the saved routers. Only shown while at
/// least one router is saved.
class V3TargetSwitcher extends StatelessWidget {
  const V3TargetSwitcher(this.targets, {super.key, this.expanded = false});

  final V3RemoteTargets targets;

  /// Fills a fixed width (the sidebar), eliding long router names.
  final bool expanded;

  @override
  Widget build(BuildContext context) => DropdownButton<String>(
    key: const Key('v3-target-switcher'),
    value: targets.current?.id ?? '',
    isDense: true,
    isExpanded: expanded,
    underline: const SizedBox.shrink(),
    onChanged: (id) => targets.onSelect(id == null || id.isEmpty ? null : id),
    items: [
      DropdownMenuItem(
        value: '',
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            const Icon(Icons.computer, size: 18),
            const SizedBox(width: 6),
            Flexible(child: Text(tr('本机'), overflow: TextOverflow.ellipsis)),
          ],
        ),
      ),
      for (final d in targets.devices)
        DropdownMenuItem(
          value: d.id,
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              const Icon(Icons.router_outlined, size: 18),
              const SizedBox(width: 6),
              Flexible(
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 160),
                  child: Text(d.name, overflow: TextOverflow.ellipsis),
                ),
              ),
            ],
          ),
        ),
    ],
  );
}

/// Always visible while a router is controlled, so its commands are never
/// mistaken for this device's.
class V3RemoteBanner extends StatelessWidget {
  const V3RemoteBanner({
    super.key,
    required this.device,
    required this.role,
    required this.onBack,
  });

  final V3RemoteDevice device;
  final String? role;
  final VoidCallback onBack;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      key: const Key('v3-remote-banner'),
      color: scheme.tertiaryContainer,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
        child: Row(
          children: [
            Icon(Icons.router, color: scheme.onTertiaryContainer, size: 20),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                tr('正在控制远程设备：{0}（{1} · {2}）', [
                  device.name,
                  device.address,
                  v3RoleLabel(role ?? device.role),
                ]),
                style: TextStyle(color: scheme.onTertiaryContainer),
              ),
            ),
            TextButton(
              key: const Key('v3-remote-back'),
              onPressed: onBack,
              child: Text(tr('切回本机')),
            ),
          ],
        ),
      ),
    );
  }
}

/// The settings entry: saved routers and how to add one.
class V3RemoteDevicesCard extends StatelessWidget {
  const V3RemoteDevicesCard(this.targets, {super.key});

  final V3RemoteTargets targets;

  Future<void> _add(BuildContext context) async {
    final device = await showDialog<V3RemoteDevice>(
      context: context,
      builder: (context) => const _AddRemoteDialog(),
    );
    if (device == null || !context.mounted) return;
    if (await confirmV3Pairing(context, device, targets.tester)) {
      await targets.onAdd(device);
    }
  }

  @override
  Widget build(BuildContext context) => V3Section(
    key: const Key('v3-remote-card'),
    title: tr('远程设备（OpenWrt）'),
    children: [
      Text(
        tr('在路由器的 LuCI 页面生成配对链接后，可在此控制路由器上的 MimoX'),
        style: Theme.of(context).textTheme.bodySmall,
      ),
      for (final d in targets.devices)
        ListTile(
          contentPadding: EdgeInsets.zero,
          leading: const IconBadge(Icons.router_rounded, size: 32),
          title: Row(
            children: [
              Flexible(child: Text(d.name, overflow: TextOverflow.ellipsis)),
              if (targets.current?.id == d.id) ...[
                const SizedBox(width: 6),
                Tag(tr('当前')),
              ],
            ],
          ),
          subtitle: Text('${d.address} · ${v3RoleLabel(d.role)}'),
          trailing: IconButton(
            key: Key('v3-remote-remove-${d.id}'),
            tooltip: tr('删除'),
            icon: const Icon(Icons.delete_outline),
            onPressed: () => targets.onRemove(d.id),
          ),
        ),
      const SizedBox(height: 8),
      OutlinedButton.icon(
        key: const Key('v3-remote-add-button'),
        icon: const Icon(Icons.add),
        label: Text(tr('添加远程设备')),
        onPressed: () => _add(context),
      ),
    ],
  );
}

/// Takes a pairing link, or the four values by hand.
class _AddRemoteDialog extends StatefulWidget {
  const _AddRemoteDialog();

  @override
  State<_AddRemoteDialog> createState() => _AddRemoteDialogState();
}

class _AddRemoteDialogState extends State<_AddRemoteDialog> {
  final _link = TextEditingController();
  final _name = TextEditingController();
  final _address = TextEditingController();
  final _fingerprint = TextEditingController();
  final _token = TextEditingController();
  var _manual = false;
  String? _error;

  @override
  void dispose() {
    for (final c in [_link, _name, _address, _fingerprint, _token]) {
      c.dispose();
    }
    super.dispose();
  }

  void _submit() {
    V3RemoteDevice? device;
    if (_manual) {
      try {
        device = V3RemoteDevice.create(
          name: _name.text,
          address: _address.text.trim(),
          certSha256: _fingerprint.text.trim().toLowerCase(),
          token: _token.text.trim(),
        );
      } on FormatException {
        device = null;
      }
    } else {
      device = parseV3RemoteLink(_link.text);
    }
    if (device == null) {
      setState(
        () => _error = _manual
            ? tr('请检查地址（主机:端口）、64 位指纹和令牌')
            : tr('不是有效的 mimox://remote 配对链接'),
      );
      return;
    }
    Navigator.pop(context, device);
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const Key('v3-remote-add-dialog'),
    title: Text(tr('添加远程设备')),
    content: SingleChildScrollView(
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            key: const Key('v3-remote-link'),
            controller: _link,
            enabled: !_manual,
            decoration: InputDecoration(
              labelText: tr('粘贴配对链接 mimox://remote?...'),
            ),
          ),
          TextButton(
            key: const Key('v3-remote-manual'),
            onPressed: () => setState(() => _manual = !_manual),
            child: Text(_manual ? tr('改为粘贴链接') : tr('手动填写')),
          ),
          if (_manual) ...[
            TextField(
              controller: _name,
              decoration: InputDecoration(labelText: tr('名称')),
            ),
            TextField(
              key: const Key('v3-remote-address'),
              controller: _address,
              decoration: InputDecoration(
                labelText: tr('地址（如 192.168.1.1:8443）'),
              ),
            ),
            TextField(
              key: const Key('v3-remote-fingerprint'),
              controller: _fingerprint,
              decoration: InputDecoration(labelText: tr('证书 SHA-256 指纹')),
            ),
            TextField(
              key: const Key('v3-remote-token'),
              controller: _token,
              obscureText: true,
              decoration: InputDecoration(labelText: tr('令牌')),
            ),
          ],
          if (_error != null) ...[
            const SizedBox(height: 8),
            Text(
              _error!,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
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
      FilledButton(
        key: const Key('v3-remote-next'),
        onPressed: _submit,
        child: Text(tr('下一步')),
      ),
    ],
  );
}

/// Runs [onAdd] after the user confirms [device]; used for pairing links.
Future<void> pairV3Remote(
  BuildContext context,
  V3RemoteDevice device,
  V3RemoteTargets targets,
) async {
  if (await confirmV3Pairing(context, device, targets.tester)) {
    await targets.onAdd(device);
  }
}
