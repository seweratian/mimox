// The live connections page, as 1.0.x drew it: a compact summary bar
// (count, live and total traffic, search, close all) over one card per
// connection with its target, matched rule, exit chain and traffic.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Empty, Tag, fmtBytes, fmtRate;
import '../ui/theme.dart';
import '../ui/segments.dart';
import 'v3_client.dart';
import 'v3_controller.dart';

class V3ConnectionsPage extends StatefulWidget {
  const V3ConnectionsPage(this.c, {super.key});

  final V3Controller c;

  @override
  State<V3ConnectionsPage> createState() => _ConnectionsPageState();
}

class _ConnectionsPageState extends State<V3ConnectionsPage> {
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
    final snap = c.connectionsSnapshot;
    final all = snap?.connections ?? const <V3Connection>[];
    final q = _query.trim().toLowerCase();
    final filtered = q.isEmpty
        ? all
        : all.where((conn) {
            return conn.host.toLowerCase().contains(q) ||
                conn.destinationIP.toLowerCase().contains(q) ||
                conn.rule.toLowerCase().contains(q) ||
                conn.rulePayload.toLowerCase().contains(q) ||
                conn.chains.any((ch) => ch.toLowerCase().contains(q)) ||
                conn.processPath.toLowerCase().contains(q);
          }).toList();
    final byPath = <String, List<V3Connection>>{};
    if (view == 'programs') {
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
              key: const Key('v3-conn-search'),
              controller: _search,
              decoration: InputDecoration(
                prefixIcon: const Icon(Icons.search_rounded),
                hintText: tr('按域名、规则或链路搜索'),
                isDense: true,
              ),
              onChanged: (v) => setState(() => _query = v),
            ),
            onRefresh: c.busy ? null : c.refreshConnections,
            onCloseAll: !canClose || all.isEmpty ? null : c.closeAllConnections,
          ),
        ),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          child: SlidingSegments<String>(
            height: 34,
            radius: 12,
            fontSize: 13,
            segments: [
              Segment('all', tr('全部连接'), icon: Icons.link),
              Segment('programs', tr('按程序'), icon: Icons.apps_rounded),
            ],
            selected: view,
            onChanged: (v) => setState(() => view = v),
          ),
        ),
        Expanded(
          child: filtered.isEmpty
              ? Empty(Icons.swap_vert_rounded, tr('暂无匹配连接'))
              : view == 'programs'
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
                            onClose: canClose
                                ? () => c.closeConnection(conn.id)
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
                        onClose: canClose
                            ? () => c.closeConnection(conn.id)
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
  final V3Controller c;
  final int shown;
  final Widget search;
  final VoidCallback? onRefresh, onCloseAll;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final snap = c.connectionsSnapshot;
    final rate = c.trafficSnapshot;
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
      key: const Key('v3-conn-summary'),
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
          const SizedBox(height: 10),
          Row(
            children: [
              Expanded(child: search),
              IconButton(
                key: const Key('v3-conn-refresh'),
                tooltip: tr('刷新'),
                icon: const Icon(Icons.refresh_rounded),
                onPressed: onRefresh,
              ),
              IconButton(
                key: const Key('v3-conn-close-all'),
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
  const _ConnCard(this.conn, {required this.onClose});
  final V3Connection conn;
  final VoidCallback? onClose;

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
          IconButton(
            key: Key('v3-conn-close-${conn.id}'),
            tooltip: tr('断开连接'),
            icon: const Icon(Icons.close_rounded),
            onPressed: onClose,
          ),
        ],
      ),
    );
  }
}
