import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../ui/common.dart' show Tag;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, menuEntry;
import 'node_actions.dart';

/// A node being dragged, and the list it was lifted from.
class NodeDrag {
  const NodeDrag(this.node, this.list);
  final CatalogNode node;
  final String list;
}

/// Nodes of one list. Long-press lifts a row: drop it on another row of the
/// same list to move it there ([onReorder]), or on the library to add it.
class NodeList extends StatelessWidget {
  const NodeList({
    super.key,
    required this.list,
    required this.nodes,
    required this.actions,
    required this.canDrag,
    required this.onDrag,
    this.onTap,
    this.onReorder,
    this.activeId,
    this.star = false,
  });

  /// `lib`, `own` or `sub:<id>`.
  final String list;
  final List<CatalogNode> nodes;
  final NodeActions actions;
  final bool canDrag;
  final ValueChanged<NodeDrag?> onDrag;

  /// What a tap on a node does; null for none.
  final VoidCallback? Function(CatalogNode)? onTap;
  final ValueChanged<List<String>>? onReorder;
  final String? activeId;

  /// A star beside each node puts it in the library or takes it out.
  final bool star;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Column(
      children: [
        for (final (i, n) in nodes.indexed) ...[
          if (i > 0) Divider(height: 1, indent: 60, color: m.border),
          DragTarget<NodeDrag>(
            onWillAcceptWithDetails: (d) =>
                onReorder != null &&
                d.data.list == list &&
                d.data.node.id != n.id,
            onAcceptWithDetails: (d) {
              final ids = [
                for (final x in nodes)
                  if (x.id != d.data.node.id) x.id,
              ];
              ids.insert(ids.indexOf(n.id), d.data.node.id);
              onReorder!(ids);
            },
            builder: (context, cand, _) => LongPressDraggable<NodeDrag>(
              key: Key('node-drag-$list-${n.id}'),
              data: NodeDrag(n, list),
              maxSimultaneousDrags: canDrag ? 1 : 0,
              onDragStarted: () => onDrag(NodeDrag(n, list)),
              onDragEnd: (_) => onDrag(null),
              feedback: Material(
                elevation: 10,
                borderRadius: BorderRadius.circular(kRadiusSmall),
                color: m.panelHigh,
                child: SizedBox(
                  width: 300,
                  child: ListTile(
                    leading: const IconBadge(
                      Icons.drag_indicator_rounded,
                      size: 30,
                      filled: true,
                    ),
                    title: Text(
                      n.label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ),
              ),
              childWhenDragging: Opacity(
                opacity: 0.35,
                child: _row(context, n),
              ),
              child: Container(
                decoration: BoxDecoration(
                  border: cand.isNotEmpty
                      ? Border(
                          top: BorderSide(
                            color: Theme.of(context).colorScheme.primary,
                            width: 2.5,
                          ),
                        )
                      : null,
                ),
                child: _row(context, n),
              ),
            ),
          ),
        ],
      ],
    );
  }

  Widget _row(BuildContext context, CatalogNode n) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final active = n.id == activeId;
    final menu = <PopupMenuEntry<ValueChanged<CatalogNode>>>[
      if (actions.canOpen)
        menuEntry(
          key: Key('node-open-$list-${n.id}'),
          actions.open,
          Icons.edit_outlined,
          tr('详情与编辑'),
        ),
      if (!star && actions.canPick)
        n.inLibrary
            ? menuEntry(actions.remove, Icons.star_rounded, tr('移出节点库'))
            : menuEntry(actions.add, Icons.star_outline_rounded, tr('加入节点库')),
      if (actions.canExport) ...[
        menuEntry(actions.copyLink, Icons.link_rounded, tr('复制分享链接')),
        menuEntry(
          key: Key('node-qr-${n.id}'),
          actions.showQr,
          Icons.qr_code_rounded,
          tr('显示二维码'),
        ),
        menuEntry(actions.copyYaml, Icons.code_rounded, tr('复制 YAML')),
      ],
    ];
    if (actions.canDelete(n)) {
      if (menu.isNotEmpty) menu.add(const PopupMenuDivider());
      menu.add(
        menuEntry(
          actions.delete,
          Icons.delete_outline,
          tr('删除'),
          color: cs.error,
        ),
      );
    }
    return Material(
      key: Key('$list-node-${n.id}'),
      color: active ? cs.primary.withValues(alpha: 0.12) : Colors.transparent,
      child: ListTile(
        dense: true,
        leading: IconBadge(
          active ? Icons.radio_button_checked_rounded : Icons.dns_rounded,
          size: 30,
          color: n.stale ? m.muted : null,
        ),
        title: Text(
          n.label,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontWeight: active ? FontWeight.w700 : FontWeight.w500,
            color: n.stale ? m.muted : null,
          ),
        ),
        subtitle: Text(
          [
            n.type,
            if (n.ipFamily.isNotEmpty) n.ipFamily,
            if (n.source == 'user' && list == 'lib') tr('自建'),
          ].join(' · '),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (n.needsReview) ...[
              Tag(
                key: Key('node-review-${n.id}'),
                n.source == 'user' && n.type == 'openvpn'
                    ? tr('待补凭证')
                    : tr('待确认'),
                color: m.fair,
              ),
              const SizedBox(width: 4),
            ],
            if (list == 'own' && !n.inLibrary) Tag(tr('不在库中'), color: m.muted),
            if (n.stale) ...[
              const SizedBox(width: 4),
              Tag(tr('已移除'), color: m.muted),
            ],
            if (star)
              IconButton(
                key: Key('node-star-${n.id}'),
                tooltip: n.inLibrary ? tr('移出节点库') : tr('加入节点库'),
                onPressed: actions.canPick
                    ? () => n.inLibrary ? actions.remove(n) : actions.add(n)
                    : null,
                icon: Icon(
                  n.inLibrary ? Icons.star_rounded : Icons.star_border_rounded,
                  color: n.inLibrary ? cs.primary : m.muted,
                  size: 20,
                ),
              ),
            if (menu.isNotEmpty)
              PopupMenuButton<ValueChanged<CatalogNode>>(
                key: Key('node-menu-$list-${n.id}'),
                icon: Icon(Icons.more_vert_rounded, color: m.muted, size: 20),
                onSelected: (action) => action(n),
                itemBuilder: (_) => menu,
              ),
          ],
        ),
        onTap: onTap?.call(n),
      ),
    );
  }
}
