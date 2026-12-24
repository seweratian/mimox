import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show copyText;
import 'v3_client.dart';
import 'v3_subscription_import.dart';

/// Edits the name, address and update options of a profile; pops the fields
/// that changed.

class ProfileEditDialog extends StatefulWidget {
  const ProfileEditDialog({
    super.key,
    required this.profile,
    this.detail,
    this.url,
  });

  final V3Profile profile;
  final V3ProfileDetail? detail;

  /// The address now, when known.
  final String? url;

  @override
  State<ProfileEditDialog> createState() => _ProfileEditDialogState();
}

class _ProfileEditDialogState extends State<ProfileEditDialog> {
  late final TextEditingController _name;
  late final _url = TextEditingController(text: widget.url);
  final _interval = TextEditingController();
  final _userAgent = TextEditingController();
  late bool _autoUpdate;
  late bool _useProxyUpdate;
  String? _primaryGroup;
  bool _clearUserAgent = false;
  String? _error;

  bool get _isSubscription => widget.profile.kind == 'subscription';

  @override
  void initState() {
    super.initState();
    final d = widget.detail;
    _name = TextEditingController(text: widget.profile.name);
    _autoUpdate = d?.autoUpdate ?? true;
    _useProxyUpdate = d?.useProxyUpdate ?? false;
    _primaryGroup = d?.primaryGroup ?? widget.profile.primaryGroup;
    final mins = d?.updateIntervalMin;
    if (mins != null && mins > 0) {
      _interval.text = '$mins';
    }
  }

  @override
  void dispose() {
    _name.dispose();
    _url.dispose();
    _interval.dispose();
    _userAgent.dispose();
    super.dispose();
  }

  void _submit() {
    final name = _name.text.trim();
    if (name.isEmpty) {
      setState(() => _error = tr('名称不能为空'));
      return;
    }
    final patch = <String, Object?>{};
    if (name != widget.profile.name) {
      patch['name'] = name;
    }
    if (_isSubscription) {
      final urlText = _url.text.trim();
      if (urlText.isNotEmpty) {
        final uri = Uri.tryParse(urlText);
        if (uri == null ||
            (uri.scheme != 'http' && uri.scheme != 'https') ||
            uri.host.isEmpty) {
          setState(() => _error = tr('请输入有效的 http(s) 订阅链接'));
          return;
        }
        if (urlText != widget.url) patch['url'] = urlText;
      }
      final prevAuto = widget.detail?.autoUpdate ?? true;
      if (_autoUpdate != prevAuto) {
        patch['autoUpdate'] = _autoUpdate;
      }
      final prevProxy = widget.detail?.useProxyUpdate ?? false;
      if (_useProxyUpdate != prevProxy) {
        patch['useProxyUpdate'] = _useProxyUpdate;
      }
      final interval = parseUpdateInterval(_interval.text);
      if (interval.error != null) {
        setState(() => _error = interval.error);
        return;
      }
      final parsedInterval = interval.minutes;
      if (parsedInterval != widget.detail?.updateIntervalMin) {
        patch['updateIntervalMin'] = parsedInterval == null
            ? null
            : '$parsedInterval';
      }
      final uaText = _userAgent.text.trim();
      if (_clearUserAgent) {
        patch['userAgent'] = null;
      } else if (uaText.isNotEmpty) {
        patch['userAgent'] = uaText;
      }
    }
    final prevPrimary =
        widget.detail?.primaryGroup ?? widget.profile.primaryGroup;
    if (_primaryGroup != prevPrimary) {
      patch['primaryGroup'] = _primaryGroup;
    }
    Navigator.pop(context, patch);
  }

  @override
  Widget build(BuildContext context) {
    final d = widget.detail;
    final cs = Theme.of(context).colorScheme;
    return AlertDialog(
      key: const Key('v3-profile-edit-dialog'),
      title: Text(_isSubscription ? tr('编辑订阅') : tr('编辑配置')),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('v3-profile-edit-name'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('名称')),
              ),
              if (_isSubscription) ...[
                const SizedBox(height: 12),
                TextField(
                  key: const Key('v3-profile-edit-url'),
                  controller: _url,
                  decoration: InputDecoration(
                    labelText: widget.url == null
                        ? tr('订阅地址（留空保留原地址）')
                        : tr('订阅地址'),
                    suffixIcon: widget.url == null
                        ? null
                        : IconButton(
                            key: const Key('v3-profile-edit-url-copy'),
                            tooltip: tr('复制'),
                            icon: const Icon(Icons.copy_rounded),
                            onPressed: () => copyText(
                              context,
                              _url.text.trim(),
                              what: tr('订阅地址'),
                            ),
                          ),
                    hintText: d != null && d.urlOrigin.isNotEmpty
                        ? '${d.urlOrigin}/…'
                        : 'https://',
                  ),
                ),
                const SizedBox(height: 8),
                SubscriptionUpdateFields(
                  keyPrefix: 'v3-profile-edit',
                  autoUpdate: _autoUpdate,
                  onAutoUpdate: (v) => setState(() => _autoUpdate = v),
                  interval: _interval,
                  onInterval: () => setState(() => _error = null),
                  useProxy: _useProxyUpdate,
                  onUseProxy: (v) => setState(() => _useProxyUpdate = v),
                ),
                const SizedBox(height: 4),
                TextField(
                  key: const Key('v3-profile-edit-ua'),
                  controller: _userAgent,
                  enabled: !_clearUserAgent,
                  decoration: InputDecoration(
                    labelText: tr('自定义 User-Agent（可选）'),
                    hintText: d?.hasUserAgent == true
                        ? tr('已自定义；留空保持不变')
                        : 'clash.meta',
                  ),
                ),
                if (d?.hasUserAgent == true)
                  CheckboxListTile(
                    contentPadding: EdgeInsets.zero,
                    dense: true,
                    controlAffinity: ListTileControlAffinity.leading,
                    title: Text(tr('恢复默认 User-Agent')),
                    value: _clearUserAgent,
                    onChanged: (v) =>
                        setState(() => _clearUserAgent = v == true),
                  ),
              ],
              if (d != null &&
                  (d.selectorGroups.isNotEmpty || _primaryGroup != null)) ...[
                const SizedBox(height: 12),
                Builder(
                  builder: (context) {
                    final choices = <String>[...d.selectorGroups];
                    final missingSaved =
                        _primaryGroup != null &&
                        !choices.contains(_primaryGroup);
                    if (missingSaved) {
                      choices.insert(0, _primaryGroup!);
                    }
                    return DropdownButtonFormField<String?>(
                      key: const Key('v3-profile-edit-primary-group'),
                      initialValue: _primaryGroup,
                      isExpanded: true,
                      decoration: InputDecoration(
                        labelText: tr('首页控制组（仅手动选择组）'),
                      ),
                      items: [
                        DropdownMenuItem<String?>(
                          value: null,
                          child: Text(tr('未指定（不猜测）')),
                        ),
                        for (final g in choices)
                          DropdownMenuItem<String?>(
                            value: g,
                            child: Text(
                              missingSaved && g == _primaryGroup
                                  ? tr('{0}（当前已失效）', [g])
                                  : g,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                      ],
                      onChanged: (v) => setState(() => _primaryGroup = v),
                    );
                  },
                ),
              ],
              if (_error != null) ...[
                const SizedBox(height: 8),
                Text(
                  _error!,
                  style: TextStyle(color: cs.error, fontSize: 12.5),
                ),
              ],
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-profile-edit-save'),
          onPressed: _submit,
          child: Text(tr('保存')),
        ),
      ],
    );
  }
}
