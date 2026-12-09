// The live connections page: search, refresh and closing connections.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_widgets.dart';

class V3ConnectionsPage extends StatefulWidget {
  const V3ConnectionsPage(this.c, {super.key});

  final V3Controller c;

  @override
  State<V3ConnectionsPage> createState() => _ConnectionsPageState();
}

class _ConnectionsPageState extends State<V3ConnectionsPage> {
  final _search = TextEditingController();
  var _query = '';

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    if (!c.serving) {
      return Center(child: Text(tr('连接后才能查看实时连接')));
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
    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              ConstrainedBox(
                constraints: const BoxConstraints(minWidth: 200, maxWidth: 360),
                child: TextField(
                  key: const Key('v3-conn-search'),
                  controller: _search,
                  decoration: InputDecoration(
                    prefixIcon: const Icon(Icons.search),
                    hintText: tr('按域名、规则或链路搜索'),
                    isDense: true,
                  ),
                  onChanged: (v) => setState(() => _query = v),
                ),
              ),
              IconButton(
                key: const Key('v3-conn-refresh'),
                tooltip: tr('刷新'),
                icon: const Icon(Icons.refresh),
                onPressed: c.busy ? null : c.refreshConnections,
              ),
              OutlinedButton.icon(
                key: const Key('v3-conn-close-all'),
                icon: const Icon(Icons.close_fullscreen, size: 18),
                label: Text(tr('全部断开')),
                onPressed:
                    c.busy ||
                        all.isEmpty ||
                        !c.allows('session.closeConnection')
                    ? null
                    : c.closeAllConnections,
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          child: Align(
            alignment: Alignment.centerLeft,
            child: Text(
              tr('活跃连接 {0} · 累计 ↑ {1} · ↓ {2}', [
                filtered.length,
                v3FormatBytes(snap?.uploadTotalBytes ?? 0),
                v3FormatBytes(snap?.downloadTotalBytes ?? 0),
              ]),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
        ),
        Expanded(
          child: filtered.isEmpty
              ? Center(child: Text(tr('暂无匹配连接')))
              : ListView.separated(
                  padding: const EdgeInsets.all(16),
                  itemCount: filtered.length,
                  separatorBuilder: (_, _) => const Divider(height: 1),
                  itemBuilder: (context, index) {
                    final conn = filtered[index];
                    final ruleText = conn.rulePayload.isEmpty
                        ? conn.rule
                        : '${conn.rule}(${conn.rulePayload})';
                    final chainText = conn.chains.join(' → ');
                    return ListTile(
                      contentPadding: EdgeInsets.zero,
                      title: Text(
                        conn.targetLabel.isEmpty ? conn.id : conn.targetLabel,
                        overflow: TextOverflow.ellipsis,
                      ),
                      subtitle: Text(
                        '${conn.network.toUpperCase()} · $ruleText · $chainText\n↑ ${v3FormatBytes(conn.uploadBytes)}  ↓ ${v3FormatBytes(conn.downloadBytes)}',
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                      ),
                      trailing: IconButton(
                        key: Key('v3-conn-close-${conn.id}'),
                        tooltip: tr('断开连接'),
                        icon: const Icon(Icons.close),
                        onPressed:
                            c.busy || !c.allows('session.closeConnection')
                            ? null
                            : () => c.closeConnection(conn.id),
                      ),
                    );
                  },
                ),
        ),
      ],
    );
  }
}
