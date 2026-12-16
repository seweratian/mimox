import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/mimo_dropdown.dart';
import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_dns_text.dart';

class _DnsSettings {
  _DnsSettings(this.c);
  final V3Controller c;
  bool get ipv6 => c.managedSettings['ipv6'] != false;
  bool get dnsForce => c.managedSettings['dnsForce'] == true;
  bool get sniffer => c.managedSettings['sniffer'] != false;
  String get tunStack => c.managedSettings['tunStack'] ?? 'gvisor';
  int get tunMtu => c.managedSettings['tunMtu'] ?? 1500;
}

String _format(Object? v) => const JsonEncoder.withIndent('  ').convert(v);

enum DnsPreset {
  /// Follow OS / router DNS (Windows adapters, Android LinkProperties via
  /// UpdateSystemDNS) with overseas DoH fallback routed via proxy. Avoids
  /// hardcoding mainland DoH servers that can poison endpoints behind a
  /// flipped router or on overseas networks.
  system,

  /// Mainland China encrypted DoH (AliDNS / DNSPod) for ISPs that hijack
  /// plaintext UDP/53 DNS, with overseas DoH fallback routed via proxy.
  cnDoh,

  /// Pure overseas encrypted DoH (Cloudflare / Google) for overseas networks
  /// or routers where 1.1.1.1 / 8.8.8.8 are directly reachable.
  overseasDoh,
}

/// Rule-based fake-ip filter: keeps Google/overseas domains on fake-ip (zero
/// CN DNS pollution) while returning real IPs for private/LAN and `geosite:cn`
/// (WeChat, Xiaohongshu, Weibo, QQ, Alipay, etc.) so domestic apps never cache
/// `198.18.x.x` fake-IPs that blackhole into `GEOIP,private,DIRECT`.
const _defaultFakeIpFilter = [
  'DOMAIN-SUFFIX,google.cn,fake-ip',
  'DOMAIN-SUFFIX,g.cn,fake-ip',
  'DOMAIN-SUFFIX,googleapis.cn,fake-ip',
  'DOMAIN-SUFFIX,xn--ngstr-lra8j.com,fake-ip',
  'GEOSITE,google,fake-ip',
  'GEOSITE,private,real-ip',
  'GEOSITE,cn,real-ip',
  'DOMAIN-SUFFIX,lan,real-ip',
  'DOMAIN-SUFFIX,local,real-ip',
  'DOMAIN-SUFFIX,localdomain,real-ip',
  'DOMAIN-SUFFIX,msftconnecttest.com,real-ip',
  'DOMAIN-SUFFIX,msftncsi.com,real-ip',
  'DOMAIN-WILDCARD,time.*.com,real-ip',
  'DOMAIN-WILDCARD,ntp.*.com,real-ip',
  'DOMAIN-SUFFIX,pool.ntp.org,real-ip',
  'DOMAIN-WILDCARD,*.stun.*.*,real-ip',
  'DOMAIN-WILDCARD,*.stun.*.*.*,real-ip',
  'DOMAIN,localhost.ptlogin2.qq.com,real-ip',
  'MATCH,fake-ip',
];

const _defaultFallbackFilter = {
  'geoip': true,
  'geoip-code': 'CN',
  'ipcidr': ['240.0.0.0/4', '0.0.0.0/32', '203.208.32.0/19'],
  'domain': [
    '+.google.com',
    '+.google.cn',
    '+.g.cn',
    '+.googleapis.com',
    '+.googleapis.cn',
    '+.xn--ngstr-lra8j.com',
    '+.gvt1.com',
  ],
};

/// Builds a mihomo `dns:` map for [preset].
Map<String, Object?> dnsPresetConfig(DnsPreset preset, {bool ipv6 = true}) {
  final base = <String, Object?>{
    'enable': true,
    'ipv6': ipv6,
    'enhanced-mode': 'fake-ip',
    'fake-ip-range': '198.18.0.1/16',
    'fake-ip-filter-mode': 'rule',
    'fake-ip-filter': List<String>.from(_defaultFakeIpFilter),
    'respect-rules': true,
  };
  switch (preset) {
    case DnsPreset.system:
      // Proxy server endpoints follow OS / router DNS (`system`) so flipped
      // routers and overseas networks never race against mainland DoH, while
      // domestic `direct-nameserver` / `nameserver` keep battle-tested mainland
      // DoH so WeChat / Xiaohongshu / Weibo CDNs stay fast and immune to
      // Android carrier UDP/53 glitches or roaming-SIM overseas CDN routing.
      return {
        ...base,
        'default-nameserver': ['223.5.5.5', '119.29.29.29', 'system'],
        'proxy-server-nameserver': ['system'],
        'direct-nameserver': [
          'https://223.5.5.5/dns-query',
          'https://doh.pub/dns-query',
        ],
        'nameserver': [
          'https://223.5.5.5/dns-query',
          'https://doh.pub/dns-query',
        ],
        'fallback': ['https://1.1.1.1/dns-query', 'https://8.8.8.8/dns-query'],
        'fallback-filter': _defaultFallbackFilter,
      };
    case DnsPreset.cnDoh:
      return {
        ...base,
        'default-nameserver': ['223.5.5.5', '119.29.29.29'],
        'proxy-server-nameserver': [
          'https://223.5.5.5/dns-query',
          'https://doh.pub/dns-query',
        ],
        'direct-nameserver': [
          'https://223.5.5.5/dns-query',
          'https://doh.pub/dns-query',
        ],
        'nameserver': [
          'https://223.5.5.5/dns-query',
          'https://doh.pub/dns-query',
        ],
        'fallback': ['https://1.1.1.1/dns-query', 'https://8.8.8.8/dns-query'],
        'fallback-filter': _defaultFallbackFilter,
      };
    case DnsPreset.overseasDoh:
      return {
        ...base,
        'default-nameserver': ['1.1.1.1', '8.8.8.8'],
        'proxy-server-nameserver': [
          'https://1.1.1.1/dns-query',
          'https://8.8.8.8/dns-query',
        ],
        'direct-nameserver': [
          'https://1.1.1.1/dns-query',
          'https://8.8.8.8/dns-query',
        ],
        'nameserver': [
          'https://1.1.1.1/dns-query',
          'https://8.8.8.8/dns-query',
        ],
      };
  }
}

class DnsPage extends StatefulWidget {
  const DnsPage(this.c, {super.key});
  final V3Controller c;
  @override
  State<DnsPage> createState() => _DnsPageState();
}

class _DnsPageState extends State<DnsPage> {
  late final _dns = TextEditingController(
    text: _format(
      widget.c.managedSettings['dns'] ??
          dnsPresetConfig(DnsPreset.system, ipv6: _DnsSettings(widget.c).ipv6),
    ),
  )..addListener(_onDnsEdited);
  String? _dnsError;

  void _onDnsEdited() {
    if (mounted) setState(() {});
  }

  DnsPreset? _matchedPreset(bool ipv6) {
    final text = _dns.text.trim();
    for (final p in DnsPreset.values) {
      if (text == _format(dnsPresetConfig(p, ipv6: ipv6)).trim()) return p;
    }
    return null;
  }

  void _applyPreset(DnsPreset preset, bool ipv6) {
    setState(() {
      _dnsError = null;
      _dns.text = _format(dnsPresetConfig(preset, ipv6: ipv6));
    });
  }

  @override
  void dispose() {
    _dns.removeListener(_onDnsEdited);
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
    try {
      final dns = parseDnsText(_dns.text);
      if (dns['enable'] == false) {
        throw FormatException(tr('enable: false 会导致无法解析域名'));
      }
      setState(() => _dnsError = null);
      await _save({
        'dns': _matchedPreset(_DnsSettings(widget.c).ipv6) == DnsPreset.system
            ? null
            : dns,
      });
    } on FormatException {
      setState(() => _dnsError = tr('请检查 DNS 格式，必须为键值对且不能禁用 DNS'));
    }
  }

  void _repair() {
    try {
      final values = parseDnsText(_dns.text);
      values['proxy-server-nameserver'] = dnsPresetConfig(
        DnsPreset.cnDoh,
      )['proxy-server-nameserver'];
      setState(() {
        _dns.text = _format(values);
        _dnsError = null;
      });
      snack(context, tr('已填入国内 DoH，请确认后保存 DNS'));
    } on FormatException {
      setState(() => _dnsError = tr('请检查 DNS 格式，必须为键值对且不能禁用 DNS'));
    }
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: widget.c,
    builder: (context, _) {
      final st = _DnsSettings(widget.c);
      return Scaffold(
        appBar: AppBar(
          title: Text(
            widget.c.localCapture != null ? tr('DNS 与 TUN') : tr('DNS'),
          ),
        ),
        body: AdaptiveListView(
          padding: const EdgeInsets.only(bottom: 32),
          children: [
            const SectionTitle('DNS'),
            if (widget.c.supports('dns_guard.status'))
              _Guard(widget.c, onRepair: _repair),
            if (widget.c.api case final V3DiagnosticsApi api
                when widget.c.serving &&
                    widget.c.supports('session.dnsQuery') &&
                    widget.c.allows('session.dnsQuery'))
              _DnsQuery(api),
            SwitchListTile(
              title: Text(tr('总是使用下面的 DNS')),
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
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 10),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    tr('快速预设（点选后点「保存 DNS」生效）'),
                    style: Theme.of(context).textTheme.bodySmall?.copyWith(
                      color: Theme.of(context).colorScheme.onSurfaceVariant,
                    ),
                  ),
                  const SizedBox(height: 8),
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      for (final entry in [
                        (DnsPreset.system, tr('跟随系统 / 路由器（默认）')),
                        (DnsPreset.cnDoh, tr('国内防劫持 DoH')),
                        (DnsPreset.overseasDoh, tr('海外 DoH')),
                      ])
                        ChoiceChip(
                          label: Text(entry.$2),
                          selected: _matchedPreset(st.ipv6) == entry.$1,
                          onSelected: (_) => _applyPreset(entry.$1, st.ipv6),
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
                maxLines: 15,
                minLines: 10,
                style: const TextStyle(fontFamily: 'monospace', fontSize: 12.5),
                decoration: InputDecoration(
                  border: const OutlineInputBorder(),
                  labelText: tr('dns（JSON / YAML）'),
                  alignLabelWithHint: true,
                  errorText: _dnsError,
                  errorMaxLines: 3,
                ),
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
              child: Row(
                children: [
                  TextButton(
                    onPressed: () => setState(
                      () => _dns.text = _format(
                        dnsPresetConfig(DnsPreset.system, ipv6: st.ipv6),
                      ),
                    ),
                    child: Text(tr('恢复默认')),
                  ),
                  const Spacer(),
                  FilledButton(onPressed: _saveDns, child: Text(tr('保存 DNS'))),
                ],
              ),
            ),
            SectionTitle(tr('嗅探')),
            SwitchListTile(
              title: Text(tr('域名嗅探')),
              subtitle: Text(
                tr(
                  '从 TLS / HTTP / QUIC 里识别域名，让按域名的规则对直连 IP 的应用也生效；订阅自带 sniffer 时以订阅为准',
                ),
              ),
              value: st.sniffer,
              onChanged: (v) async {
                await _save({'sniffer': v});
              },
            ),
            if (widget.c.localCapture != null) ...[
              const SectionTitle('TUN'),
              if (!widget.c.canTun)
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                  child: Text(
                    tr('配置会先保存，安装 mimox-svc 服务并开启 TUN 后生效'),
                    style: Theme.of(context).textTheme.bodySmall?.copyWith(
                      color: Theme.of(context).colorScheme.onSurfaceVariant,
                    ),
                  ),
                ),
              ListTile(
                title: Text(tr('协议栈')),
                trailing: MimoDropdown<String>(
                  value: st.tunStack,
                  items: const [
                    DropdownMenuItem(value: 'gvisor', child: Text('gVisor')),
                    DropdownMenuItem(value: 'mixed', child: Text('Mixed')),
                    DropdownMenuItem(value: 'system', child: Text('System')),
                  ],
                  onChanged: (v) async {
                    await _save({'tunStack': v!});
                  },
                ),
              ),
              ListTile(
                title: const Text('MTU'),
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
  final V3DiagnosticsApi api;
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
    } on V3ApiException catch (e) {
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
    padding: const EdgeInsets.fromLTRB(16, 4, 16, 10),
    child: Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Expanded(
              child: TextField(
                key: const Key('v3-dns-query-name'),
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
              key: const Key('v3-dns-query-run'),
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
              key: const Key('v3-dns-query-result'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
      ],
    ),
  );
}

class _Guard extends StatefulWidget {
  const _Guard(this.c, {required this.onRepair});
  final V3Controller c;
  final VoidCallback onRepair;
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
      final selected = await showDialog<V3Node>(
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
          title: Text(tr('DNS 防护')),
          subtitle: Text([?node, message].join(' · ')),
          trailing: TextButton(
            onPressed: busy ? null : choose,
            child: Text(tr('检测')),
          ),
        ),
        if (['system_failed', 'suspected_hijack'].contains(status))
          TextButton.icon(
            onPressed: widget.onRepair,
            icon: const Icon(Icons.healing),
            label: Text(tr('仅替换节点解析为国内 DoH')),
          ),
      ],
    );
  }
}
