import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import '../ui/mimo_dropdown.dart';

String _format(Object? v) => const JsonEncoder.withIndent('  ').convert(v);

class DnsPage extends StatefulWidget {
  const DnsPage(this.c, {super.key});
  final AppController c;
  @override
  State<DnsPage> createState() => _DnsPageState();
}

class _DnsPageState extends State<DnsPage> {
  final _dns = TextEditingController();
  Map<String, Map<String, dynamic>> _presets = const {};

  /// The preset the text holds, until the user edits it.
  String _preset = '';
  String? _dnsError;

  @override
  void initState() {
    super.initState();
    _load();
  }

  /// A 3.0.x router has no presets: only what is saved is shown.
  Future<void> _load() async {
    final c = widget.c;
    if (!c.supports('settings.dns')) {
      if (c.settings.dns case final dns?) _dns.text = _format(dns);
      return;
    }
    try {
      final dns = await c.api.dnsSettings();
      if (!mounted) return;
      setState(() {
        _presets = dns.presets;
        _preset = dns.current;
        _dns.text = _format(dns.config);
      });
    } on ApiException catch (e) {
      if (mounted) setState(() => _dnsError = describeError('$e'));
    }
  }

  void _applyPreset(String id) => setState(() {
    _dnsError = null;
    _preset = id;
    _dns.text = _format(_presets[id]);
  });

  @override
  void dispose() {
    _dns.dispose();
    super.dispose();
  }

  Future<void> _save(Map<String, Object?> patch) async {
    final c = widget.c;
    if (c.busy || !c.supports('settings.set')) return;
    await c.saveSettings(patch);
    if (!mounted) return;
    if (c.displayError == null && c.live && c.allows('session.submit')) {
      await c.applyPending();
    }
    if (mounted) snack(context, c.displayError ?? tr('已保存'));
  }

  Future<void> _saveDns() async {
    final c = widget.c;
    if (c.busy) return;
    Object dns = _dns.text;
    try {
      dns = jsonDecode(_dns.text) as Object;
    } catch (_) {
      // Not JSON: the daemon reads it as YAML.
    }
    setState(() => _dnsError = null);
    await _save({'dns': dns});
    if (!mounted) return;
    if (c.lastErrorCode == 'InvalidDNS') {
      setState(() => _dnsError = c.displayError);
    } else if (c.displayError == null) {
      await _load();
    }
  }

  void _repair() {
    final Object? values;
    try {
      values = jsonDecode(_dns.text);
    } on FormatException {
      setState(() => _dnsError = tr('请检查 DNS 格式，必须为键值对且不能禁用 DNS'));
      return;
    }
    if (values is! Map<String, dynamic>) return;
    const key = 'proxy-server-nameserver';
    values[key] = _presets['cnDoh']![key];
    setState(() {
      _dns.text = _format(values);
      _preset = '';
      _dnsError = null;
    });
    snack(context, tr('已填入国内 DoH，请确认后保存 DNS'));
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: widget.c,
    builder: (context, _) {
      final st = widget.c.settings;
      return Scaffold(
        appBar: AppBar(
          title: Text(
            widget.c.localCapture != null ? tr('DNS 与 TUN') : tr('DNS'),
          ),
        ),
        body: AdaptiveListView(
          // Room to scroll the save button clear of a snack bar.
          padding: const EdgeInsets.only(top: 8, bottom: 88),
          children: [
            SettingsGroup(
              title: tr('解析'),
              children: [
                if (widget.c.supports('dns_guard.status'))
                  _Guard(
                    widget.c,
                    onRepair: _presets.containsKey('cnDoh') ? _repair : null,
                  ),
                if (widget.c.serving && widget.c.supports('session.dnsQuery'))
                  _DnsQuery(widget.c.api),
                SwitchListTile(
                  secondary: IconBadge(
                    Icons.push_pin_outlined,
                    size: 32,
                    color: Mimo.indigo,
                  ),
                  title: SettingTitle(
                    tr('总是使用下面的 DNS'),
                    help: tr(
                      '很多订阅自带 DNS 设置。关闭时优先用订阅的，没有才用你在下面写的；开启后不管订阅怎么写，都用下面的。\n\n订阅的 DNS 导致网页打不开时，可以打开它。DNS 由 mihomo 处理，对两种内核的节点都有效。',
                    ),
                  ),
                  subtitle: Text(
                    st.dnsForce
                        ? tr('订阅自带的 DNS 设置会被替换')
                        : tr('订阅自带 DNS 时用订阅的；没有时（节点库、Base64 订阅、借用规则）用下面的'),
                  ),
                  value: st.dnsForce,
                  onChanged: (v) async {
                    await _save({'dnsForce': v});
                  },
                ),
              ],
            ),
            SettingsGroup(
              title: tr('DNS 配置'),
              children: [
                Padding(
                  padding: const EdgeInsets.symmetric(vertical: 14),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      if (_presets.isNotEmpty)
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 0, 16, 16),
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                tr('快速预设（点选后点「保存 DNS」生效）'),
                                style: Theme.of(context).textTheme.bodySmall
                                    ?.copyWith(
                                      color: Theme.of(context)
                                          .colorScheme
                                          .onSurfaceVariant,
                                    ),
                              ),
                              const SizedBox(height: 8),
                              Wrap(
                                spacing: 8,
                                runSpacing: 8,
                                children: [
                                  for (final entry in [
                                    ('system', tr('跟随系统 / 路由器（默认）')),
                                    ('cnDoh', tr('国内防劫持 DoH')),
                                    ('overseasDoh', tr('海外 DoH')),
                                  ])
                                    if (_presets.containsKey(entry.$1))
                                      ChoiceChip(
                                        label: Text(entry.$2),
                                        selected: _preset == entry.$1,
                                        onSelected: (_) =>
                                            _applyPreset(entry.$1),
                                      ),
                                ],
                              ),
                            ],
                          ),
                        ),
                      Padding(
                        padding: const EdgeInsets.symmetric(horizontal: 16),
                        child: TextField(
                          controller: _dns,
                          onChanged: (_) => setState(() => _preset = ''),
                          maxLines: 15,
                          minLines: 10,
                          style: const TextStyle(
                            fontFamily: 'monospace',
                            fontSize: 12.5,
                          ),
                          decoration: InputDecoration(
                            hintText: tr('dns（JSON / YAML）'),
                            errorText: _dnsError,
                            errorMaxLines: 3,
                          ),
                        ),
                      ),
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 12, 16, 0),
                        child: Row(
                          children: [
                            if (_presets.isNotEmpty)
                              TextButton(
                                onPressed: () =>
                                    _applyPreset(_presets.keys.first),
                                child: Text(tr('恢复默认')),
                              ),
                            const Spacer(),
                            FilledButton(
                              onPressed: _saveDns,
                              child: Text(tr('保存 DNS')),
                            ),
                          ],
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
            if (widget.c.localCapture != null)
              SettingsGroup(
                title: 'TUN',
                children: [
                  if (!widget.c.canTun)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
                      child: Text(
                        tr('配置会先保存，安装 mimox-svc 服务并开启 TUN 后生效'),
                        style: Theme.of(context).textTheme.bodySmall?.copyWith(
                          color: Theme.of(context).colorScheme.onSurfaceVariant,
                        ),
                      ),
                    ),
                  ListTile(
                    leading: IconBadge(
                      Icons.layers_outlined,
                      size: 32,
                      color: Mimo.cyan,
                    ),
                    title: SettingTitle(
                      tr('协议栈'),
                      help: tr(
                        'TUN 处理网络数据的方式，对两种内核的节点都有效。\n\ngVisor：兼容性最好\nSystem：用系统自己的网络功能，通常更快，但可能被防火墙拦截\nMixed：TCP 用 System，UDP 用 gVisor\n\n开启 TUN 后上不了网时，换一个试试。',
                      ),
                    ),
                    trailing: MimoDropdown<String>(
                      value: st.tunStack,
                      items: const [
                        DropdownMenuItem(
                          value: 'gvisor',
                          child: Text('gVisor'),
                        ),
                        DropdownMenuItem(value: 'mixed', child: Text('Mixed')),
                        DropdownMenuItem(
                          value: 'system',
                          child: Text('System'),
                        ),
                      ],
                      onChanged: (v) async {
                        await _save({'tunStack': v!});
                      },
                    ),
                  ),
                  ListTile(
                    leading: IconBadge(
                      Icons.straighten_rounded,
                      size: 32,
                      color: Mimo.cyan,
                    ),
                    title: SettingTitle(
                      'MTU',
                      help: tr(
                        'TUN 虚拟网卡一次能传的最大数据包，对两种内核的节点都有效。\n\n数值大通常更快。开启 TUN 后有些网站打不开或传到一半卡住时，可以改成 1500 或 1400 试试。',
                      ),
                    ),
                    subtitle: Text('${st.tunMtu}'),
                    onTap: () async {
                      final v = await promptText(
                        context,
                        tr('MTU（1280–9000）'),
                        initial: '${st.tunMtu}',
                      );
                      final n = int.tryParse(v ?? '');
                      if (n == null) return;
                      if (n < 1280 || n > 9000) {
                        if (context.mounted) {
                          snack(context, tr('MTU 要在 1280 到 9000 之间'));
                        }
                        return;
                      }
                      await _save({'tunMtu': n});
                    },
                  ),
                ],
              ),
          ],
        ),
      );
    },
  );
}

/// Asks the running engine's own resolver, with its cache and nameserver
/// policy, so the answer is the one connections get.
class _DnsQuery extends StatefulWidget {
  const _DnsQuery(this.api);
  final DaemonApi api;
  @override
  State<_DnsQuery> createState() => _DnsQueryState();
}

class _DnsQueryState extends State<_DnsQuery> {
  final _name = TextEditingController();
  var _type = 'A';
  var _busy = false;
  String? _result;

  @override
  void dispose() {
    _name.dispose();
    super.dispose();
  }

  Future<void> _query() async {
    final name = _name.text.trim();
    if (name.isEmpty || _busy) return;
    setState(() => _busy = true);
    String result;
    try {
      final a = await widget.api.dnsQuery(name, _type);
      result = a.dnsDisabled
          ? tr('当前配置未启用 DNS，域名由系统解析')
          : a.rcode != 0
          ? tr('{0}：解析失败（代码 {1}）', [a.name, a.rcode])
          : a.records.isEmpty
          ? tr('{0}：没有记录', [a.name])
          : '${a.name}\n${a.records.join('\n')}';
    } on ApiException catch (e) {
      result = switch (e.code) {
        'InvalidDomain' => tr('域名格式不正确'),
        'TooManyQueries' => tr('查询过多，请稍后再试'),
        'ProbeTimeout' => tr('查询超时'),
        _ => tr('查询失败'),
      };
    }
    if (mounted) {
      setState(() {
        _busy = false;
        _result = result;
      });
    }
  }

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(16),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Expanded(
              child: TextField(
                key: const Key('dns-query-name'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('用内核查询域名')),
                onSubmitted: (_) => _query(),
              ),
            ),
            const SizedBox(width: 8),
            MimoDropdown<String>(
              value: _type,
              items: [
                for (final t in const [
                  'A',
                  'AAAA',
                  'CNAME',
                  'HTTPS',
                  'MX',
                  'NS',
                  'SRV',
                  'TXT',
                ])
                  DropdownMenuItem(value: t, child: Text(t)),
              ],
              onChanged: (v) => setState(() => _type = v ?? 'A'),
            ),
            IconButton(
              key: const Key('dns-query-run'),
              tooltip: tr('查询'),
              onPressed: _busy ? null : _query,
              icon: const Icon(Icons.search_rounded),
            ),
          ],
        ),
        if (_result case final r?)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: SelectableText(
              r,
              key: const Key('dns-query-result'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
      ],
    ),
  );
}

class _Guard extends StatefulWidget {
  const _Guard(this.c, {required this.onRepair});
  final AppController c;
  final VoidCallback? onRepair;
  @override
  State<_Guard> createState() => _GuardState();
}

class _GuardState extends State<_Guard> {
  String status = 'not_probed';
  String? node;
  bool busy = false;
  @override
  void initState() {
    super.initState();
    check();
  }

  Future<void> check([String? id]) async {
    setState(() => busy = true);
    try {
      status = await widget.c.api.dnsStatus(nodeId: id);
    } catch (_) {
      status = 'inconclusive';
    }
    if (mounted) setState(() => busy = false);
  }

  Future<void> choose() async {
    final c = widget.c;
    final pid = c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;
    if (pid == null) {
      snack(context, tr('未选择配置'));
      return;
    }
    setState(() => busy = true);
    try {
      final d = await c.api.profileDetail(pid);
      if (!mounted) return;
      final nodes = d.nodes
          .where((n) => n.ipFamily.isEmpty && !n.stale)
          .toList();
      if (nodes.isEmpty) {
        snack(context, tr('此配置没有可检测的域名节点'));
        return;
      }
      final selected = await showDialog<CatalogNode>(
        context: context,
        builder: (context) => SimpleDialog(
          title: Text(tr('选择节点')),
          children: [
            for (final n in nodes)
              SimpleDialogOption(
                onPressed: () => Navigator.pop(context, n),
                child: Text(n.label),
              ),
          ],
        ),
      );
      if (!mounted || selected == null) return;
      if (!await confirm(
            context,
            tr('DNS 检测'),
            tr('将通过系统 DNS 和 Google DoH 解析所选节点的域名。继续吗？'),
          ) ||
          !mounted) {
        return;
      }
      node = selected.label;
      await check(selected.id);
    } catch (_) {
      status = 'inconclusive';
    } finally {
      if (mounted) setState(() => busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final message = switch (status) {
      'not_probed' => tr('检测系统 DNS 与加密解析结果'),
      'consistent' => tr('解析结果一致'),
      'different' => tr('公网结果不同，可能是 CDN 调度差异'),
      'fake_ip' => tr('检测到 Fake IP，可能由 TUN 接管'),
      'system_failed' => tr('系统解析失败，加密解析成功'),
      'suspected_hijack' => tr('疑似 DNS 劫持，建议检查节点解析设置'),
      'not_applicable' => tr('此节点无需公网域名解析'),
      _ => tr('证据不足，请稍后重试'),
    };
    return Column(
      children: [
        ListTile(
          leading: IconBadge(
            Icons.shield_outlined,
            size: 32,
            color: Mimo.indigo,
          ),
          title: SettingTitle(
            tr('DNS 防护'),
            help: tr(
              '比较系统 DNS 和加密 DNS 对节点域名的回答，看你的网络有没有篡改结果。\n\n节点全部超时的时候可以用它判断是不是 DNS 的问题。',
            ),
          ),
          subtitle: Text([?node, message].join(' · ')),
          trailing: TextButton(
            onPressed: busy ? null : choose,
            child: Text(tr('检测')),
          ),
        ),
        if (widget.onRepair != null &&
            ['system_failed', 'suspected_hijack'].contains(status))
          TextButton.icon(
            onPressed: widget.onRepair,
            icon: const Icon(Icons.healing),
            label: Text(tr('仅替换节点解析为国内 DoH')),
          ),
      ],
    );
  }
}
