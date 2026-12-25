// After a subscription update (1.0.x patch_review): the nodes the update
// changed while they carried the user's edits wait for review (待确认).
// Each can be confirmed as it is, or opened in the editor.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Tag;
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_errors.dart';
import 'v3_node_detail_page.dart';

/// Shows the review for [nodes] of a refresh; returns when the user closes
/// it.
Future<void> showV3PatchReview(
  BuildContext context,
  V3Controller c,
  List<V3Node> nodes,
) => showDialog<void>(
  context: context,
  builder: (_) => V3PatchReviewDialog(c: c, nodes: nodes),
);

class V3PatchReviewDialog extends StatefulWidget {
  const V3PatchReviewDialog({super.key, required this.c, required this.nodes});

  final V3Controller c;
  final List<V3Node> nodes;

  @override
  State<V3PatchReviewDialog> createState() => _V3PatchReviewDialogState();
}

class _V3PatchReviewDialogState extends State<V3PatchReviewDialog> {
  final _confirmed = <String>{};
  String? _error;

  V3Controller get c => widget.c;

  Future<void> _confirm(V3Node n) async {
    if (!c.editor.canEditNodes) return;
    final ok = await c.editor.updateNode(n.id, needsReview: false);
    if (!mounted) return;
    setState(() {
      if (ok) _confirmed.add(n.id);
      _error = ok ? null : c.displayError;
    });
  }

  Future<void> _edit(V3Node n) async {
    if (!c.editor.canEditNodes) return;
    await Navigator.of(
      context,
    ).push(MaterialPageRoute<void>(builder: (_) => V3NodeDetailPage(c, n.id)));
    // It may have been confirmed or edited there.
    final owner = n.ownerProfileId;
    if (owner == null || !mounted) return;
    final List<V3Node> now;
    try {
      now = await c.nodesOf(owner, [n.id]);
    } on V3ApiException catch (e) {
      if (mounted) setState(() => _error = v3ErrorText(e.toString()));
      return;
    }
    if (mounted && now.length == 1 && !now.single.needsReview) {
      setState(() => _confirmed.add(n.id));
    }
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final left = widget.nodes.where((n) => !_confirmed.contains(n.id)).length;
    // Confirming is an administrator's: anyone else only sees the list.
    final canEdit = c.editor.canEditNodes;
    return AlertDialog(
      key: const Key('v3-patch-review'),
      title: Text(tr('保留你对节点的修改？')),
      content: SizedBox(
        width: 460,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(
              tr('这次更新改动了 {0} 个你修改过的节点。你的修改仍然生效；看一下参数，没问题就确认。', [
                widget.nodes.length,
              ]),
            ),
            if (!canEdit) ...[
              const SizedBox(height: 8),
              Text(
                tr('需要管理员在节点编辑器里确认'),
                key: const Key('v3-patch-review-readonly'),
                style: TextStyle(color: m.fair),
              ),
            ],
            if (_error != null) ...[
              const SizedBox(height: 8),
              Text(_error!, style: TextStyle(color: m.bad)),
            ],
            const SizedBox(height: 8),
            Flexible(
              child: ListView(
                shrinkWrap: true,
                children: [
                  for (final n in widget.nodes)
                    ListTile(
                      key: Key('v3-review-node-${n.id}'),
                      contentPadding: EdgeInsets.zero,
                      title: Text(
                        n.label,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                      ),
                      subtitle: Text(n.type),
                      trailing: _confirmed.contains(n.id)
                          ? Tag(tr('已确认'), color: m.good)
                          : !canEdit
                          ? Tag(tr('待确认'), color: m.fair)
                          : Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                TextButton(
                                  key: Key('v3-review-edit-${n.id}'),
                                  onPressed: () => _edit(n),
                                  child: Text(tr('去编辑')),
                                ),
                                FilledButton.tonal(
                                  key: Key('v3-review-confirm-${n.id}'),
                                  onPressed: c.busy ? null : () => _confirm(n),
                                  child: Text(tr('确认无误')),
                                ),
                              ],
                            ),
                    ),
                ],
              ),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          key: const Key('v3-patch-review-close'),
          onPressed: () => Navigator.pop(context),
          child: Text(left == 0 ? tr('完成') : tr('稍后处理')),
        ),
      ],
    );
  }
}
