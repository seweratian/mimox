import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/theme.dart';

/// Node text to import, and the file it came from when it is one of several.
typedef NodeText = ({String? file, String text});

/// What the user agreed to import: [texts], into [target]. [failed] is what
/// they were already told cannot be.
typedef NodeImport = ({
  List<String> texts,
  ImportTarget target,
  Set<String> failed,
});

/// Shows what [sources] hold and asks where it goes; null when the user
/// leaves it. A daemon that cannot preview imports them unasked, into the
/// library with [pick].
Future<NodeImport?> askNodeImport(
  BuildContext context,
  AppController c,
  List<NodeText> sources, {
  bool pick = false,
}) async {
  if (!c.supports('library.preview')) {
    return (
      texts: [for (final s in sources) s.text],
      target: ImportTarget(pick: pick),
      failed: const <String>{},
    );
  }
  final previews = await c.previewLinks([for (final s in sources) s.text]);
  if (previews == null || !context.mounted) return null;
  final target = await showDialog<ImportTarget>(
    context: context,
    builder: (_) => _ImportPreviewDialog(
      profile: c.currentProfile,
      groups: c.previewProxyGroups,
      nodes: [for (final p in previews) ...p.nodes],
      failed: [
        for (final (i, p) in previews.indexed)
          for (final reason in p.failed) [?sources[i].file, reason].join(' · '),
      ],
      ignored: {for (final p in previews) ...p.ignored},
    ),
  );
  if (target == null) return null;
  return (
    texts: [
      for (final (i, p) in previews.indexed)
        if (p.nodes.isNotEmpty) sources[i].text,
    ],
    target: target,
    failed: {for (final p in previews) ...p.failed},
  );
}

enum _Place { group, library, alone }

class _ImportPreviewDialog extends StatefulWidget {
  const _ImportPreviewDialog({
    required this.profile,
    required this.groups,
    required this.nodes,
    required this.failed,
    required this.ignored,
  });

  /// The profile in use and its groups: the first target offered, unless it
  /// is the library, whose members already join its groups.
  final Profile? profile;
  final List<ProxyGroup> groups;
  final List<ImportPreviewNode> nodes;
  final List<String> failed;
  final Set<String> ignored;

  @override
  State<_ImportPreviewDialog> createState() => _ImportPreviewDialogState();
}

class _ImportPreviewDialogState extends State<_ImportPreviewDialog> {
  late final _profile =
      widget.groups.isEmpty || (widget.profile?.isLibrary ?? true)
      ? null
      : widget.profile;
  late final _groups = {
    ?widget.groups.where((g) => g.selectable).firstOrNull?.name,
  };
  late var _place = _profile == null ? _Place.library : _Place.group;

  ImportTarget get _target => switch (_place) {
    _Place.group => ImportTarget(
      profileId: _profile!.id,
      groups: _groups.toList(),
    ),
    _Place.library => const ImportTarget(pick: true),
    _Place.alone => const ImportTarget(),
  };

  @override
  Widget build(BuildContext context) {
    final duplicates = widget.nodes.where((n) => n.duplicateOf != null).length;
    final ready =
        widget.nodes.isNotEmpty &&
        (_place != _Place.group || _groups.isNotEmpty);
    return AlertDialog(
      key: const Key('import-preview'),
      title: Text(tr('导入预览')),
      content: SizedBox(
        width: 480,
        // All of it scrolls, so that it fits a small screen, and the items
        // are built as they come into view: a text can hold thousands.
        child: CustomScrollView(
          shrinkWrap: true,
          slivers: [
            SliverToBoxAdapter(
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    tr('新增 {0} · 重复 {1} · 失败 {2}', [
                      widget.nodes.length - duplicates,
                      duplicates,
                      widget.failed.length,
                    ]),
                  ),
                  const SizedBox(height: 8),
                  if (widget.ignored.isNotEmpty) ...[
                    Text(
                      tr('只导入节点，配置里的这些内容不会导入：{0}', [widget.ignored.join('、')]),
                      key: const Key('import-ignored'),
                      style: TextStyle(
                        fontSize: 12,
                        color: Mimo.of(context).fair,
                      ),
                    ),
                    const SizedBox(height: 8),
                  ],
                  if (widget.nodes.isNotEmpty) ...[
                    _where(),
                    const SizedBox(height: 8),
                  ],
                ],
              ),
            ),
            _items(context),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('import-preview-ok'),
          onPressed: ready ? () => Navigator.pop(context, _target) : null,
          child: Text(tr('导入')),
        ),
      ],
    );
  }

  Widget _items(BuildContext context) {
    final m = Mimo.of(context);
    final error = Theme.of(context).colorScheme.error;
    return SliverList.builder(
      itemCount: widget.failed.length + widget.nodes.length,
      itemBuilder: (_, i) {
        if (i < widget.failed.length) {
          return _Item(
            icon: Icons.error_outline_rounded,
            color: error,
            title: tr('无法导入'),
            detail: widget.failed[i],
          );
        }
        final n = widget.nodes[i - widget.failed.length];
        final duplicate = n.duplicateOf;
        return _Item(
          icon: duplicate == null
              ? Icons.add_circle_outline_rounded
              : Icons.copy_rounded,
          color: duplicate == null ? m.good : m.muted,
          title: n.name,
          detail: [
            n.type,
            if (duplicate != null) tr('与「{0}」重复', [duplicate]),
            if (n.needsReview) tr('导入后需要补上用户名和密码'),
          ].join(' · '),
        );
      },
    );
  }

  Widget _where() => Column(
    crossAxisAlignment: CrossAxisAlignment.start,
    children: [
      Wrap(
        spacing: 8,
        runSpacing: 4,
        children: [
          for (final (place, label) in [
            if (_profile != null) (_Place.group, tr('加入策略组')),
            (_Place.library, tr('加入节点库')),
            (_Place.alone, tr('仅保存')),
          ])
            ChoiceChip(
              key: Key('import-to-${place.name}'),
              label: Text(label),
              selected: _place == place,
              onSelected: (_) => setState(() => _place = place),
            ),
        ],
      ),
      if (_place == _Place.group) ...[
        const SizedBox(height: 8),
        Text(tr('「{0}」的策略组，可多选：', [_profile!.name])),
        const SizedBox(height: 4),
        ConstrainedBox(
          constraints: const BoxConstraints(maxHeight: 120),
          child: SingleChildScrollView(
            child: Wrap(
              spacing: 8,
              runSpacing: 4,
              children: [
                for (final g in widget.groups)
                  FilterChip(
                    key: Key('import-group-${g.name}'),
                    label: Text(g.name),
                    selected: _groups.contains(g.name),
                    onSelected: (on) => setState(
                      () => on ? _groups.add(g.name) : _groups.remove(g.name),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ],
    ],
  );
}

class _Item extends StatelessWidget {
  const _Item({
    required this.icon,
    required this.color,
    required this.title,
    required this.detail,
  });
  final IconData icon;
  final Color color;
  final String title, detail;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.symmetric(vertical: 4),
    child: Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Icon(icon, size: 18, color: color),
        const SizedBox(width: 8),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(title, maxLines: 1, overflow: TextOverflow.ellipsis),
              Text(
                detail,
                style: TextStyle(fontSize: 12, color: Mimo.of(context).muted),
              ),
            ],
          ),
        ),
      ],
    ),
  );
}
