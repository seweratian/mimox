// The compile preview's chain DNS list (chain DNS design §5): for every
// landing domain, whether its policy was generated and why not, through
// which front and upstreams, for which nodes, and whom else it reaches.
// Conflicts, deadlocks and existing policies show here, not only as
// warnings.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Tag;
import '../ui/theme.dart';
import 'v3_client.dart';

/// How a compiler.ChainDNSEntry status reads.
String chainDnsStatusLabel(String status) => switch (status) {
  'generated' => tr('已生成'),
  'no_domains' => tr('无需解析'),
  'invalid' => tr('设置不合格'),
  'covered' => tr('已有策略覆盖'),
  'conflict' => tr('冲突'),
  'cycle' => tr('死锁或成环'),
  'front_unlisted' => tr('前置无法列全'),
  'unanalyzable' => tr('依赖无法静态分析'),
  'dns_disabled' => tr('DNS 关闭'),
  'no_proxy_server_nameserver' => tr('缺 proxy-server-nameserver'),
  'opaque_policy' => tr('无法判断已有策略'),
  'front_not_proxy' => tr('前置不是代理'),
  _ => status,
};

class V3ChainDnsPreview extends StatelessWidget {
  const V3ChainDnsPreview(this.entries, {super.key});

  final List<V3ChainDnsEntry> entries;

  @override
  Widget build(BuildContext context) => Column(
    key: const Key('v3-chain-dns-preview'),
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Padding(
        padding: const EdgeInsets.only(top: 10, bottom: 4),
        child: Text(
          tr('落地域名解析'),
          style: const TextStyle(fontWeight: FontWeight.w600),
        ),
      ),
      for (final e in entries) _entry(context, e),
    ],
  );

  Widget _entry(BuildContext context, V3ChainDnsEntry e) {
    final m = Mimo.of(context);
    final color = switch (e.status) {
      'generated' => m.good,
      // An existing policy already sends the name somewhere: not a failure.
      'no_domains' || 'covered' => m.muted,
      _ => m.bad,
    };
    final small = TextStyle(fontSize: 12.5, color: m.muted);
    Widget line(String s) => Text(s, style: small);
    return Padding(
      key: Key(
        'v3-chain-dns-${e.domain.isEmpty ? e.nodes.join(',') : e.domain}',
      ),
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Flexible(
                child: Text(
                  e.domain.isNotEmpty
                      ? e.domain
                      : tr('节点 {0}', [e.nodes.join(tr('、'))]),
                ),
              ),
              const SizedBox(width: 8),
              Tag(chainDnsStatusLabel(e.status), color: color),
            ],
          ),
          if (e.front.isNotEmpty) line(tr('前置：{0}', [e.front])),
          if (e.nameservers.isNotEmpty)
            line(tr('上游：{0}', [e.nameservers.join(' ')])),
          if (e.domain.isNotEmpty && e.nodes.isNotEmpty)
            line(tr('开启的节点：{0}', [e.nodes.join(tr('、'))])),
          if (e.affected.isNotEmpty)
            line(tr('也受影响的其他节点：{0}', [e.affected.join(tr('、'))])),
          if (e.providers.isNotEmpty)
            line(tr('无法列出的代理集合：{0}', [e.providers.join(tr('、'))])),
          if (e.reason.isNotEmpty) line(e.reason),
          for (final n in e.notes) line(n),
        ],
      ),
    );
  }
}
