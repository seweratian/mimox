import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';

/// Lets the user explicitly bind, rebind, or clear the profile's home
/// `primary_group` (Selector groups only), with what each group uses now and
/// how many others follow it.
Future<void> showPrimaryGroupPicker(BuildContext context, AppController c) =>
    showDialog<void>(
      context: context,
      builder: (context) => ListenableBuilder(
        listenable: c,
        builder: (context, _) {
          final m = Mimo.of(context);
          final profile = c.currentProfile;
          final status = c.primaryGroupStatus;
          final saved = c.savedPrimaryGroupName;
          final candidates = c.selectablePrimaryGroups;
          final followers = c.groupFollowers;
          final canEdit =
              profile != null && !c.busy && c.allows('profile.update');
          final notice = switch (status) {
            'missing' => tr('原来的分组「{0}」在当前配置中不存在，请重新选择。', [saved]),
            'invalid_type' => tr('原来的分组「{0}」已不能手动选择，请重新选择。', [saved]),
            'bound' => tr('首页显示的是「{0}」。换分组只换显示哪一组，不改动已选的节点。', [saved]),
            'auto' => tr('现在显示的是兜底规则（MATCH）指向的「{0}」，可以换成别的分组。', [saved]),
            _ => tr('这份配置有多个分组，请选一个在首页显示。只换显示，不改动已选的节点。'),
          };
          return Dialog(
            key: const Key('primary-group-picker'),
            insetPadding: const EdgeInsets.all(12),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 420, maxHeight: 560),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(18, 16, 12, 8),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          tr('选择分组'),
                          style: Theme.of(context).textTheme.titleMedium,
                        ),
                        const SizedBox(height: 6),
                        Text(
                          notice,
                          style: TextStyle(color: m.muted, fontSize: 12.5),
                        ),
                      ],
                    ),
                  ),
                  if (candidates.isEmpty)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(18, 12, 18, 16),
                      child: Text(
                        tr('当前配置没有可绑定的手动选择（Selector）策略组。'),
                        style: TextStyle(color: m.muted),
                      ),
                    )
                  else
                    Flexible(
                      child: _GroupList(
                        count: candidates.length,
                        builder: (context, i) {
                          final g = candidates[i];
                          final selected =
                              (status == 'bound' || status == 'auto') &&
                              saved == g.name;
                          return ListTile(
                            key: Key('bind-primary-${g.name}'),
                            dense: true,
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                            ),
                            selected: selected,
                            leading: Icon(
                              selected
                                  ? Icons.radio_button_checked_rounded
                                  : Icons.radio_button_off_rounded,
                              size: 18,
                              color: selected ? null : m.muted,
                            ),
                            title: Text(
                              g.name,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            subtitle: Text(
                              [
                                if (followers[g.name] case final n?)
                                  tr('{0} 个分组跟随它', [n]),
                                if (c.groupNamed(g.current) != null)
                                  tr('跟随 {0}', [g.current]),
                                if (g.current.isEmpty) '-',
                                tr('{0} 项', [g.options.length]),
                              ].join(' · '),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(color: m.muted, fontSize: 12),
                            ),
                            trailing: ConstrainedBox(
                              constraints: const BoxConstraints(maxWidth: 130),
                              child: _ExitOf(c, g),
                            ),
                            onTap: canEdit
                                ? () async {
                                    final ok = await c.editor.setPrimaryGroup(
                                      profile.id,
                                      g.name,
                                    );
                                    if (ok && context.mounted) {
                                      Navigator.pop(context);
                                    }
                                  }
                                : null,
                          );
                        },
                      ),
                    ),
                  Padding(
                    padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
                    child: Row(
                      mainAxisAlignment: MainAxisAlignment.end,
                      children: [
                        if (canEdit &&
                            profile.primaryGroup != null &&
                            profile.primaryGroup!.isNotEmpty)
                          TextButton(
                            key: const Key('clear-primary-group'),
                            onPressed: () async {
                              final ok = await c.editor.setPrimaryGroup(
                                profile.id,
                                null,
                              );
                              if (ok && context.mounted) Navigator.pop(context);
                            },
                            child: Text(tr('取消选择')),
                          ),
                        TextButton(
                          onPressed: () => Navigator.pop(context),
                          child: Text(tr('关闭')),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          );
        },
      ),
    );

/// Direct-member picker with sub-group navigation. When no primary group
/// is bound (and not an idle uncompiled library), opens the explicit binding
/// picker instead of guessing.
Future<void> showNodePicker(BuildContext context, AppController c) {
  if (c.primaryGroup == null && c.homeMembers.isEmpty) {
    return showPrimaryGroupPicker(context, c);
  }
  final stack = <String>[if (c.primaryGroup != null) c.primaryGroup!.name];
  return showDialog<void>(
    context: context,
    builder: (context) => StatefulBuilder(
      builder: (context, setDialogState) => ListenableBuilder(
        listenable: c,
        builder: (context, _) {
          final m = Mimo.of(context);
          final root = c.primaryGroup;
          // Idle uncompiled library fallback (no compiled policy groups yet).
          if (root == null) {
            final nodes = c.homeMembers;
            final cur = c.chosenNode;
            return Dialog(
              insetPadding: const EdgeInsets.all(12),
              child: ConstrainedBox(
                constraints: const BoxConstraints(
                  maxWidth: 420,
                  maxHeight: 520,
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Padding(
                      padding: const EdgeInsets.fromLTRB(18, 12, 8, 4),
                      child: Row(
                        children: [
                          Expanded(
                            child: Text(
                              tr('节点库'),
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: Theme.of(context).textTheme.titleMedium,
                            ),
                          ),
                          TextButton.icon(
                            onPressed: c.probes.available
                                ? () => c.testMany(nodes)
                                : null,
                            icon: const Icon(Icons.bolt_rounded, size: 16),
                            label: Text(tr('测速')),
                          ),
                        ],
                      ),
                    ),
                    Flexible(
                      child: ListView.builder(
                        shrinkWrap: true,
                        padding: const EdgeInsets.fromLTRB(8, 0, 8, 10),
                        itemCount: nodes.length,
                        itemBuilder: (context, i) {
                          final n = nodes[i];
                          final sel = n == cur;
                          return ListTile(
                            dense: true,
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                            ),
                            selected: sel,
                            leading: Icon(
                              sel
                                  ? Icons.radio_button_checked_rounded
                                  : Icons.radio_button_off_rounded,
                              size: 18,
                              color: sel ? null : m.muted,
                            ),
                            title: Text(
                              n,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                            ),
                            trailing: DelayPill(
                              c.delayOf(n),
                              testing: c.probes.testing.contains(n),
                              onTap: c.probes.available
                                  ? () => c.probes.test(n)
                                  : null,
                            ),
                            onTap: c.canSelectLeaf(n)
                                ? () async {
                                    if (await c.selectLeaf(n) &&
                                        context.mounted) {
                                      Navigator.pop(context);
                                    }
                                  }
                                : null,
                          );
                        },
                      ),
                    ),
                  ],
                ),
              ),
            );
          }

          if (stack.isEmpty || c.groupNamed(stack.last) == null) {
            stack
              ..clear()
              ..add(root.name);
          }
          final g = c.groupNamed(stack.last) ?? root;
          final directMembers = g.options;
          final probeTargets = [
            for (final mem in directMembers)
              if (c.groupNamed(mem) == null && !builtinProxies.contains(mem))
                mem,
          ];
          final modeTag = c.isLiveGroups ? tr('运行中') : tr('离线预览');

          return Dialog(
            key: const Key('node-picker'),
            insetPadding: const EdgeInsets.all(12),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 440, maxHeight: 540),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Padding(
                    padding: const EdgeInsets.fromLTRB(12, 10, 8, 4),
                    child: Row(
                      children: [
                        if (stack.length > 1)
                          IconButton(
                            key: const Key('picker-back'),
                            icon: const Icon(
                              Icons.arrow_back_rounded,
                              size: 20,
                            ),
                            tooltip: tr('返回上一级'),
                            onPressed: () =>
                                setDialogState(() => stack.removeLast()),
                          )
                        else
                          const SizedBox(width: 6),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.start,
                            children: [
                              Text(
                                g.name,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: Theme.of(context).textTheme.titleMedium,
                              ),
                              Text(
                                stack.length > 1
                                    ? '${stack.join(' → ')} · $modeTag'
                                    : '${g.type} · $modeTag',
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: TextStyle(
                                  color: m.muted,
                                  fontSize: 11.5,
                                ),
                              ),
                            ],
                          ),
                        ),
                        if (g.isAutoGroup &&
                            g.fixed.isNotEmpty &&
                            c.isLiveGroups &&
                            c.supports('session.unpin') &&
                            c.allows('session.unpin'))
                          TextButton(
                            key: Key('picker-unpin-${g.name}'),
                            onPressed: c.busy
                                ? null
                                : () => c.unpinProxy(g.name),
                            child: Text(tr('恢复自动')),
                          ),
                        if (stack.length == 1 &&
                            c.runMode != 'global' &&
                            c.allows('profile.update') &&
                            c.selectablePrimaryGroups.isNotEmpty)
                          IconButton(
                            key: const Key('picker-rebind-primary'),
                            tooltip: tr('更换首页控制组'),
                            icon: const Icon(
                              Icons.swap_horiz_rounded,
                              size: 20,
                            ),
                            onPressed: () {
                              Navigator.pop(context);
                              showPrimaryGroupPicker(context, c);
                            },
                          ),
                        TextButton.icon(
                          onPressed:
                              c.probes.available && probeTargets.isNotEmpty
                              ? () => c.testMany(probeTargets)
                              : null,
                          icon: const Icon(Icons.bolt_rounded, size: 16),
                          label: Text(tr('测速')),
                        ),
                      ],
                    ),
                  ),
                  if (g.isLoadBalance)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(18, 0, 18, 6),
                      child: Align(
                        alignment: Alignment.centerLeft,
                        child: Text(
                          tr('负载均衡组为只读模式，由 Mihomo 自动分配流量。'),
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                      ),
                    ),
                  Flexible(
                    child: ListView.builder(
                      shrinkWrap: true,
                      padding: const EdgeInsets.fromLTRB(8, 0, 8, 10),
                      itemCount: directMembers.length,
                      itemBuilder: (context, i) {
                        final mem = directMembers[i];
                        final sub = c.groupNamed(mem);
                        final isBuiltin = builtinProxies.contains(mem);
                        final sel = !g.isLoadBalance && mem == g.current;
                        final canTap = c.canSelectDirectMember(g.name, mem);
                        return ListTile(
                          key: Key('picker-member-${g.name}-$mem'),
                          dense: true,
                          shape: RoundedRectangleBorder(
                            borderRadius: BorderRadius.circular(12),
                          ),
                          selected: sel,
                          leading: Icon(
                            g.isLoadBalance
                                ? Icons.balance_rounded
                                : sel
                                ? Icons.radio_button_checked_rounded
                                : Icons.radio_button_off_rounded,
                            size: 18,
                            color: sel ? null : m.muted,
                          ),
                          title: Text(
                            mem,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                          ),
                          subtitle: sub == null
                              ? null
                              : Text(
                                  sub.isLoadBalance
                                      ? tr('{0} · 负载均衡（只读）', [sub.type])
                                      : '${sub.type} · ${sub.current.isEmpty ? '-' : sub.current}',
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: TextStyle(
                                    color: m.muted,
                                    fontSize: 12,
                                  ),
                                ),
                          trailing: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              if (sub == null && !isBuiltin)
                                DelayPill(
                                  c.delayOf(mem),
                                  testing: c.probes.testing.contains(mem),
                                  onTap: c.probes.available
                                      ? () => c.probes.test(mem)
                                      : null,
                                ),
                              if (sub != null)
                                IconButton(
                                  key: Key('picker-enter-$mem'),
                                  tooltip: tr('进入子组'),
                                  icon: Icon(
                                    Icons.chevron_right_rounded,
                                    color: m.muted,
                                  ),
                                  onPressed: () =>
                                      setDialogState(() => stack.add(mem)),
                                ),
                            ],
                          ),
                          onTap: canTap
                              ? () async {
                                  final ok = await c.selectDirectMember(
                                    g.name,
                                    mem,
                                  );
                                  if (ok &&
                                      sub == null &&
                                      stack.length == 1 &&
                                      context.mounted) {
                                    Navigator.pop(context);
                                  }
                                }
                              : null,
                        );
                      },
                    ),
                  ),
                ],
              ),
            ),
          );
        },
      ),
    ),
  );
}

/// The groups, with a scrollbar that tells there are more.
class _GroupList extends StatefulWidget {
  const _GroupList({required this.count, required this.builder});
  final int count;
  final IndexedWidgetBuilder builder;

  @override
  State<_GroupList> createState() => _GroupListState();
}

class _GroupListState extends State<_GroupList> {
  final _scroll = ScrollController();

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Scrollbar(
    controller: _scroll,
    thumbVisibility: true,
    child: ListView.builder(
      controller: _scroll,
      shrinkWrap: true,
      padding: const EdgeInsets.fromLTRB(8, 0, 8, 8),
      itemCount: widget.count,
      itemBuilder: widget.builder,
    ),
  );
}

/// Where a group's choices end now: a node, or direct.
class _ExitOf extends StatelessWidget {
  const _ExitOf(this.c, this.group);
  final AppController c;
  final ProxyGroup group;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final end = c.chainOf(group.name).lastOrNull;
    final direct = end == 'DIRECT';
    return Text(
      direct ? tr('直连') : end ?? '',
      maxLines: 1,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(
        color: direct ? m.fair : m.muted,
        fontSize: 12,
        fontWeight: direct ? FontWeight.w700 : null,
      ),
    );
  }
}
