// The live connections page: a compact summary bar
// (count, live and total traffic, search, close all) over one card per
// connection with its target, matched rule, exit chain and traffic.

import 'dart:math' show max;

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart' show Empty, Tag, fmtBytes, fmtRate, snack;
import '../ui/segments.dart';
import '../ui/theme.dart';

class ConnectionsPage extends StatefulWidget {
  const ConnectionsPage(this.c, {super.key});

  final AppController c;

  @override
  State<ConnectionsPage> createState() => _ConnectionsPageState();
}

class _ConnectionsPageState extends State<ConnectionsPage> {
  final _search = TextEditingController();
  var _query = '';
  String view = 'all';

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    if (!c.serving) {
      return Empty(Icons.link_off_rounded, tr('连接后才能查看实时连接'));
    }
    final snap = c.telemetry.connections;
    final all = snap?.connections ?? const <EngineConnection>[];
    final q = _query.trim().toLowerCase();
    final showPrograms = !c.remote && c.hostBridge == null;
    final activeView = showPrograms ? view : 'all';
    final filtered = [
      for (final conn in all)
        if ((activeView != 'processProxy' || conn.processProxy) &&
            (q.isEmpty ||
                [
                  conn.host,
                  conn.destinationIP,
                  conn.rule,
                  conn.rulePayload,
                  conn.processPath,
                  ...conn.chains,
                ].any((text) => text.toLowerCase().contains(q))))
          conn,
    ];
    final byPath = <String, List<EngineConnection>>{};
    if (activeView == 'programs') {
      for (final conn in filtered) {
        (byPath[conn.processPath] ??= []).add(conn);
      }
    }
    final paths = byPath.keys.toList()
      ..sort((a, b) => byPath[b]!.length.compareTo(byPath[a]!.length));
    final canClose = !c.busy && c.allows('session.closeConnection');
    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 8),
          child: _Summary(
            c: c,
            shown: filtered.length,
            search: TextField(
              key: const Key('conn-search'),
              controller: _search,
              decoration: InputDecoration(
                prefixIcon: const Icon(Icons.search_rounded),
                hintText: tr('按域名、规则或链路搜索'),
                isDense: true,
              ),
              onChanged: (v) => setState(() => _query = v),
            ),
            onRefresh: c.busy ? null : c.telemetry.refreshConnections,
            onCloseAll: !canClose || all.isEmpty
                ? null
                : c.telemetry.closeAllConnections,
          ),
        ),
        if (showPrograms)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
            child: SlidingSegments<String>(
              height: 34,
              radius: 12,
              fontSize: 13,
              segments: [
                Segment('all', tr('全部连接'), icon: Icons.link),
                Segment('programs', tr('按程序'), icon: Icons.apps_rounded),
                Segment(
                  'processProxy',
                  tr('进程代理'),
                  icon: Icons.filter_alt_rounded,
                ),
              ],
              selected: activeView,
              onChanged: (v) => setState(() => view = v),
            ),
          ),
        Expanded(
          child: filtered.isEmpty
              ? Empty(Icons.swap_vert_rounded, tr('暂无匹配连接'))
              : activeView == 'programs'
              ? ListView.builder(
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  itemCount: paths.length,
                  itemBuilder: (_, i) {
                    final path = paths[i], items = byPath[path]!;
                    return ExpansionTile(
                      key: PageStorageKey(path),
                      leading: const Icon(Icons.apps),
                      title: Text(
                        "${path.isEmpty ? tr('未知程序') : path.split(RegExp(r'[/\\]')).last} (${items.length})",
                      ),
                      subtitle: Text(
                        '↑ ${fmtBytes(items.fold<int>(0, (s, n) => s + n.uploadBytes))}  ↓ ${fmtBytes(items.fold<int>(0, (s, n) => s + n.downloadBytes))}',
                      ),
                      children: [
                        if (path.isNotEmpty) SelectableText(path),
                        for (final conn in items)
                          _ConnCard(
                            conn,
                            onClose: canClose && !conn.id.startsWith('svc-')
                                ? () => c.telemetry.closeConnection(conn.id)
                                : null,
                            onCreateRule: c.supports('rule.upsert') && !c.busy
                                ? () => _createRuleFromConn(context, c, conn)
                                : null,
                          ),
                      ],
                    );
                  },
                )
              : ListView.builder(
                  padding: const EdgeInsets.fromLTRB(16, 4, 16, 24),
                  itemCount: filtered.length,
                  itemBuilder: (context, index) {
                    final conn = filtered[index];
                    return Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: _ConnCard(
                        conn,
                        onClose: canClose && !conn.id.startsWith('svc-')
                            ? () => c.telemetry.closeConnection(conn.id)
                            : null,
                        onCreateRule: c.supports('rule.upsert') && !c.busy
                            ? () => _createRuleFromConn(context, c, conn)
                            : null,
                      ),
                    );
                  },
                ),
        ),
      ],
    );
  }
}

/// Count, live rates and session totals; search and the bulk actions.
class _Summary extends StatelessWidget {
  const _Summary({
    required this.c,
    required this.shown,
    required this.search,
    required this.onRefresh,
    required this.onCloseAll,
  });
  final AppController c;
  final int shown;
  final Widget search;
  final VoidCallback? onRefresh, onCloseAll;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final snap = c.telemetry.connections;
    final rate = c.telemetry.traffic;
    const num = TextStyle(
      fontSize: 12.5,
      fontWeight: FontWeight.w600,
      fontFeatures: [FontFeature.tabularFigures()],
    );
    Widget stat(IconData icon, Color color, String live, String total) => Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(icon, size: 14, color: color),
        const SizedBox(width: 3),
        Text(live, style: num),
        Text('  $total', style: TextStyle(fontSize: 11.5, color: m.muted)),
      ],
    );
    return Container(
      key: const Key('conn-summary'),
      padding: const EdgeInsets.fromLTRB(14, 12, 8, 12),
      decoration: BoxDecoration(
        color: m.panel,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(color: m.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Wrap(
            spacing: 14,
            runSpacing: 6,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              Text(
                tr('活跃连接 {0} · 累计 ↑ {1} · ↓ {2}', [
                  shown,
                  fmtBytes(snap?.uploadTotalBytes ?? 0),
                  fmtBytes(snap?.downloadTotalBytes ?? 0),
                ]),
                style: const TextStyle(
                  fontSize: 13,
                  fontWeight: FontWeight.w700,
                ),
              ),
              // Both rates on one line when they do not fit beside the total.
              Row(
                mainAxisSize: MainAxisSize.min,
                spacing: 14,
                children: [
                  stat(
                    Icons.arrow_upward_rounded,
                    Mimo.cyan,
                    fmtRate(rate?.upBytes ?? 0),
                    tr('实时'),
                  ),
                  stat(
                    Icons.arrow_downward_rounded,
                    Mimo.violet,
                    fmtRate(rate?.downBytes ?? 0),
                    tr('实时'),
                  ),
                ],
              ),
            ],
          ),
          const SizedBox(height: 10),
          Row(
            children: [
              Expanded(child: search),
              IconButton(
                key: const Key('conn-refresh'),
                tooltip: tr('刷新'),
                icon: const Icon(Icons.refresh_rounded),
                onPressed: onRefresh,
              ),
              IconButton(
                key: const Key('conn-close-all'),
                tooltip: tr('全部断开'),
                icon: const Icon(Icons.clear_all_rounded),
                onPressed: onCloseAll,
              ),
            ],
          ),
        ],
      ),
    );
  }
}

class _ConnCard extends StatelessWidget {
  const _ConnCard(this.conn, {required this.onClose, this.onCreateRule});
  final EngineConnection conn;
  final VoidCallback? onClose;
  final VoidCallback? onCreateRule;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final rule = conn.rulePayload.isEmpty
        ? conn.rule
        : tr('{0}（{1}）', [conn.rule, conn.rulePayload]);
    // mihomo lists the chain from the node outwards; show it group → node.
    final chain = conn.chains.reversed.join(' → ');
    final process = conn.processPath.split(RegExp(r'[\\/]')).last;
    final small = TextStyle(fontSize: 12, color: m.muted);
    return Container(
      padding: const EdgeInsets.fromLTRB(14, 10, 4, 10),
      decoration: BoxDecoration(
        color: m.panel,
        borderRadius: BorderRadius.circular(kRadiusSmall),
        border: Border.all(color: m.border),
      ),
      child: Row(
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  conn.targetLabel.isEmpty ? conn.id : conn.targetLabel,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontSize: 14,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(height: 3),
                Text(
                  tr('规则：{0}', [rule]),
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: small,
                ),
                if (chain.isNotEmpty)
                  Text(
                    tr('出口：{0}', [chain]),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: cs.primary),
                  ),
                const SizedBox(height: 4),
                Wrap(
                  spacing: 6,
                  runSpacing: 4,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    if (conn.network.isNotEmpty)
                      Tag(conn.network.toUpperCase()),
                    if (conn.type.isNotEmpty) Tag(conn.type, color: m.muted),
                    if (process.isNotEmpty) Tag(process, color: Mimo.cyan),
                    Text(
                      '↑ ${fmtBytes(conn.uploadBytes)}  ↓ ${fmtBytes(conn.downloadBytes)}',
                      style: small,
                    ),
                  ],
                ),
              ],
            ),
          ),
          if (onCreateRule != null)
            IconButton(
              key: Key('conn-rule-${conn.id}'),
              tooltip: tr('生成规则'),
              icon: const Icon(Icons.rule_rounded, size: 19),
              onPressed: onCreateRule,
            ),
          IconButton(
            key: Key('conn-close-${conn.id}'),
            tooltip: tr('断开连接'),
            icon: const Icon(Icons.close_rounded),
            onPressed: onClose,
          ),
        ],
      ),
    );
  }
}

/// The domain a suffix rule made from [host] covers: its last two labels, or
/// three where a country's own registry sells names one level down
/// (`example.co.uk`), so the rule never takes in every site of `co.uk`.
/// Without a list of registries a short name such as `x.qq.cn` keeps its
/// third label too, which only makes the rule narrower.
@visibleForTesting
String ruleSuffix(String host) {
  final labels = host.split('.');
  final registry =
      labels.length > 2 &&
      labels.last.length == 2 &&
      labels[labels.length - 2].length <= 3;
  final keep = registry ? 3 : 2;
  return labels.skip(max(0, labels.length - keep)).join('.');
}

/// Saves the rule for the running profile, whose policy groups it offers:
/// another profile may have no such group and would not start.
Future<void> _createRuleFromConn(
  BuildContext context,
  AppController c,
  EngineConnection conn,
) async {
  final profileId = c.shownProfileId;
  final options = <(String, String)>[];
  final host = conn.host.trim();
  if (host.isNotEmpty) {
    options.add((tr('精确域名'), 'DOMAIN,$host'));
    options.add((tr('域名后缀'), 'DOMAIN-SUFFIX,${ruleSuffix(host)}'));
  }
  final ip = conn.destinationIP.trim();
  if (ip.isNotEmpty) {
    final suffix = ip.contains(':') ? '/128' : '/32';
    options.add((tr('目标 IP'), 'IP-CIDR,$ip$suffix,no-resolve'));
  }
  final proc = conn.processPath.split(RegExp(r'[\\/]')).last.trim();
  if (proc.isNotEmpty && !c.remote && c.hostBridge == null) {
    options.add((tr('进程名'), 'PROCESS-NAME,$proc'));
  }
  if (options.isEmpty) {
    snack(context, tr('这条连接没有可用于生成规则的域名或 IP'));
    return;
  }
  final targets = <String>[
    'DIRECT',
    'REJECT',
    for (final g in c.proxyGroups)
      if (g.name != 'GLOBAL') g.name,
  ];
  var pickedRule = options.first.$2;
  var pickedTarget = targets.first;
  final confirmed = await showDialog<String>(
    context: context,
    builder: (ctx) => StatefulBuilder(
      builder: (ctx, setState) {
        final full = pickedRule.endsWith(',no-resolve')
            ? '${pickedRule.substring(0, pickedRule.length - ',no-resolve'.length)},$pickedTarget,no-resolve'
            : '$pickedRule,$pickedTarget';
        return AlertDialog(
          title: Text(tr('从连接生成规则')),
          content: SizedBox(
            width: 380,
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                DropdownButtonFormField<String>(
                  isExpanded: true,
                  initialValue: pickedRule,
                  decoration: InputDecoration(labelText: tr('匹配条件')),
                  items: [
                    for (final o in options)
                      DropdownMenuItem(
                        value: o.$2,
                        child: Text(
                          '${o.$1}: ${o.$2}',
                          overflow: TextOverflow.ellipsis,
                        ),
                      ),
                  ],
                  onChanged: (v) {
                    if (v != null) setState(() => pickedRule = v);
                  },
                ),
                const SizedBox(height: 12),
                DropdownButtonFormField<String>(
                  isExpanded: true,
                  initialValue: pickedTarget,
                  decoration: InputDecoration(labelText: tr('目标策略')),
                  items: [
                    for (final t in targets)
                      DropdownMenuItem(value: t, child: Text(t)),
                  ],
                  onChanged: (v) {
                    if (v != null) setState(() => pickedTarget = v);
                  },
                ),
                const SizedBox(height: 12),
                SelectableText(
                  full,
                  style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
                ),
              ],
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(ctx),
              child: Text(tr('取消')),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(ctx, full),
              child: Text(tr('添加到规则')),
            ),
          ],
        );
      },
    ),
  );
  if (confirmed == null || !context.mounted) return;
  final saved = await c.editor.saveRules(RuleSet.user, [
    CatalogRule(profileId: profileId, position: 'prepend', raw: confirmed),
  ]);
  if (!context.mounted) return;
  snack(context, saved > 0 ? tr('已添加到当前配置的规则，重新连接后生效') : tr('保存规则失败'));
}
