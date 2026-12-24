import 'dart:async' show unawaited;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/exit_batch.dart';

/// Update intervals offered as chips, in minutes.
const subscriptionIntervalPresets = [60, 360, 720, 1440];

String _presetLabel(int mins) => switch (mins) {
  60 => tr('1 小时'),
  360 => tr('6 小时'),
  720 => tr('12 小时'),
  1440 => tr('24 小时'),
  _ => tr('{0} 分钟', [mins]),
};

/// The update interval typed in [text]: null minutes when blank (the
/// default), or an error.
({int? minutes, String? error}) parseUpdateInterval(String text) {
  final t = text.trim();
  if (t.isEmpty) return (minutes: null, error: null);
  final v = int.tryParse(t);
  if (v == null || v < 5 || v > 525600) {
    return (minutes: null, error: tr('更新间隔需为不小于 5 的整数分钟'));
  }
  return (minutes: v, error: null);
}

/// Auto update with its interval, and update through the proxy; shared by
/// the import and edit dialogs. Keys start with [keyPrefix].
class SubscriptionUpdateFields extends StatelessWidget {
  const SubscriptionUpdateFields({
    super.key,
    required this.keyPrefix,
    required this.autoUpdate,
    required this.onAutoUpdate,
    required this.interval,
    required this.onInterval,
    required this.useProxy,
    required this.onUseProxy,
  });

  final String keyPrefix;
  final bool autoUpdate;
  final ValueChanged<bool> onAutoUpdate;
  final TextEditingController interval;

  /// The interval text changed (typed or a chip).
  final VoidCallback onInterval;
  final bool useProxy;
  final ValueChanged<bool> onUseProxy;

  @override
  Widget build(BuildContext context) {
    final current = int.tryParse(interval.text.trim());
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        SwitchListTile(
          key: Key('$keyPrefix-auto'),
          contentPadding: EdgeInsets.zero,
          title: Text(tr('自动更新')),
          value: autoUpdate,
          onChanged: onAutoUpdate,
        ),
        if (autoUpdate) ...[
          Wrap(
            spacing: 8,
            runSpacing: 6,
            children: [
              for (final mins in subscriptionIntervalPresets)
                ChoiceChip(
                  label: Text(_presetLabel(mins)),
                  selected: current == mins,
                  onSelected: (_) {
                    interval.text = '$mins';
                    onInterval();
                  },
                ),
            ],
          ),
          const SizedBox(height: 8),
          TextField(
            key: Key('$keyPrefix-interval'),
            controller: interval,
            keyboardType: TextInputType.number,
            decoration: InputDecoration(
              labelText: tr('更新间隔（分钟，留空使用默认）'),
              hintText: '720',
            ),
            onChanged: (_) => onInterval(),
          ),
        ],
        SwitchListTile(
          key: Key('$keyPrefix-proxy'),
          contentPadding: EdgeInsets.zero,
          title: Text(tr('通过代理更新')),
          subtitle: Text(tr('直连无法更新订阅时开启；首次导入始终直连')),
          value: useProxy,
          onChanged: onUseProxy,
        ),
      ],
    );
  }
}

/// What the import dialog chose.
typedef SubscriptionImport = ({
  String url,
  String? name,
  String? userAgent,
  bool autoUpdate,
  int? intervalMin,
  bool useProxy,
  ExitProbeScope? probe,
});

/// The profile fields that differ from what an import sets (auto update
/// on, the default interval, no proxy).
Map<String, Object?> importSettingsPatch(SubscriptionImport o) => {
  if (!o.autoUpdate) 'autoUpdate': false,
  if (o.autoUpdate && o.intervalMin != null)
    'updateIntervalMin': '${o.intervalMin}',
  if (o.useProxy) 'useProxyUpdate': true,
};

/// Asks for a subscription's settings before importing it; [url] null
/// asks for the address too.
class SubscriptionImportDialog extends StatefulWidget {
  const SubscriptionImportDialog({super.key, this.url, this.name});

  final String? url;
  final String? name;

  @override
  State<SubscriptionImportDialog> createState() =>
      _SubscriptionImportDialogState();
}

class _SubscriptionImportDialogState extends State<SubscriptionImportDialog> {
  final _url = TextEditingController();
  late final _name = TextEditingController(text: widget.name ?? '');
  final _interval = TextEditingController();
  final _userAgent = TextEditingController();
  var _autoUpdate = true;
  var _useProxy = false;
  var _probe = false;
  var _scope = ExitProbeScope.unrecognized;
  String? _error;

  @override
  void dispose() {
    _url.dispose();
    _name.dispose();
    _interval.dispose();
    _userAgent.dispose();
    super.dispose();
  }

  void _submit() {
    final url = (widget.url ?? _url.text).trim();
    final uri = Uri.tryParse(url);
    if (uri == null ||
        (uri.scheme != 'http' && uri.scheme != 'https') ||
        uri.host.isEmpty) {
      setState(() => _error = tr('请输入有效的 http(s) 订阅链接'));
      return;
    }
    final interval = parseUpdateInterval(_interval.text);
    if (_autoUpdate && interval.error != null) {
      setState(() => _error = interval.error);
      return;
    }
    final name = _name.text.trim();
    final ua = _userAgent.text.trim();
    Navigator.pop<SubscriptionImport>(context, (
      url: url,
      name: name.isEmpty ? null : name,
      userAgent: ua.isEmpty ? null : ua,
      autoUpdate: _autoUpdate,
      intervalMin: interval.minutes,
      useProxy: _useProxy,
      probe: _probe ? _scope : null,
    ));
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const Key('sub-import-dialog'),
    title: Text(tr('导入订阅')),
    content: SizedBox(
      width: 440,
      child: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (widget.url case final url?) ...[
              SelectableText(url),
              const SizedBox(height: 4),
              Text(
                tr('确认后才会下载并保存这个订阅'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ] else
              TextField(
                key: const Key('import-url-field'),
                controller: _url,
                autofocus: true,
                decoration: InputDecoration(
                  labelText: tr('订阅链接'),
                  hintText: 'https://',
                ),
                onChanged: (_) => setState(() => _error = null),
              ),
            const SizedBox(height: 8),
            TextField(
              key: const Key('sub-import-name'),
              controller: _name,
              decoration: InputDecoration(
                labelText: tr('名称（可选）'),
                hintText: tr('留空使用订阅自带的名称'),
              ),
            ),
            const SizedBox(height: 8),
            SubscriptionUpdateFields(
              keyPrefix: 'sub-import',
              autoUpdate: _autoUpdate,
              onAutoUpdate: (v) => setState(() => _autoUpdate = v),
              interval: _interval,
              onInterval: () => setState(() => _error = null),
              useProxy: _useProxy,
              onUseProxy: (v) => setState(() => _useProxy = v),
            ),
            TextField(
              key: const Key('sub-import-ua'),
              controller: _userAgent,
              decoration: InputDecoration(
                labelText: tr('自定义 User-Agent（可选）'),
                hintText: 'clash.meta',
              ),
            ),
            const SizedBox(height: 4),
            SwitchListTile(
              key: const Key('sub-import-probe'),
              contentPadding: EdgeInsets.zero,
              title: Text(tr('导入后检测落地')),
              subtitle: Text(tr('节点数在导入后才知道；{0}', [exitProbeNote()])),
              value: _probe,
              onChanged: (v) => setState(() => _probe = v),
            ),
            if (_probe)
              ExitProbeScopePicker(
                value: _scope,
                onChanged: (v) => setState(() => _scope = v),
              ),
            if (_error case final e?)
              Padding(
                padding: const EdgeInsets.only(top: 8),
                child: Text(
                  e,
                  key: const Key('sub-import-error'),
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
          ],
        ),
      ),
    ),
    actions: [
      TextButton(
        key: const Key('sub-import-cancel'),
        onPressed: () => Navigator.pop(context),
        child: Text(tr('取消')),
      ),
      FilledButton(
        key: const Key('sub-import-ok'),
        onPressed: _submit,
        child: Text(tr('导入')),
      ),
    ],
  );
}

/// Asks for the settings of the subscription at [url] (null: asks for the
/// address too), imports it, saves the settings that differ from an
/// import's, and probes its exits when asked. A failed settings save keeps
/// the subscription.
Future<void> importSubscription(
  BuildContext context,
  AppController c, {
  String? url,
  String? name,
}) async {
  // Outlives the page the import started on.
  final navigator = Navigator.of(context, rootNavigator: true);
  final o = await showDialog<SubscriptionImport>(
    context: context,
    builder: (_) => SubscriptionImportDialog(url: url, name: name),
  );
  if (o == null || !context.mounted) return;
  final p = await c.importUrl(o.url, name: o.name, userAgent: o.userAgent);
  if (p == null) return;
  final patch = importSettingsPatch(o);
  if (patch.isNotEmpty &&
      !await c.editor.saveImported(p.id, patch) &&
      navigator.mounted) {
    await showDialog<void>(
      context: navigator.context,
      builder: (d) => AlertDialog(
        key: const Key('sub-import-settings-failed'),
        title: Text(tr('订阅已导入')),
        content: Text(tr('更新设置没有保存，可在编辑订阅里重新设置。')),
        actions: [
          FilledButton(
            onPressed: () => Navigator.pop(d),
            child: Text(tr('知道了')),
          ),
        ],
      ),
    );
  }
  if (o.probe case final scope? when context.mounted) {
    // The import is done; the probe reports in its own snack bar.
    unawaited(probeProfileExits(context, c, p.id, scope));
  }
}
