// The controls every home view shares, in MimoX's own look: the profile
// chip, the rule mode capsule, the exit tile, the takeover pills and the
// node picker. Each acts through the AppController's commands.

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../nodes/node_picker.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/segments.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';

/// The profile in use (or the one the button starts); tap to pick another.
/// While connected, picking one switches to it.
class ProfileChip extends StatelessWidget {
  const ProfileChip(this.c, {super.key, this.onDark = false});
  final AppController c;

  /// Over the globe: glassy and white.
  final bool onDark;

  String get _label {
    final id = c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;
    if (id == null) return tr('未选择配置');
    final p = c.profiles.where((p) => p.id == id).firstOrNull;
    return p == null ? id : c.nameInUse(p);
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final fg = onDark ? Colors.white : Theme.of(context).colorScheme.onSurface;
    return Material(
      key: const Key('profile-chip'),
      color: onDark ? Colors.white.withValues(alpha: 0.08) : m.panel,
      shape: StadiumBorder(
        side: BorderSide(
          color: onDark ? Colors.white.withValues(alpha: 0.14) : m.border,
        ),
      ),
      child: InkWell(
        customBorder: const StadiumBorder(),
        // Closed while a command runs or when nothing could be picked.
        onTap: c.busy || !c.profiles.any(_can) ? null : () => _pick(context),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(
                Icons.layers_outlined,
                size: 16,
                color: onDark
                    ? Colors.white70
                    : Theme.of(context).colorScheme.primary,
              ),
              const SizedBox(width: 6),
              Flexible(
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 150),
                  child: Text(
                    _label,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(
                      fontWeight: FontWeight.w600,
                      fontSize: 13,
                      color: fg,
                    ),
                  ),
                ),
              ),
              Icon(
                Icons.expand_more_rounded,
                size: 18,
                color: onDark ? Colors.white54 : m.muted,
              ),
            ],
          ),
        ),
      ),
    );
  }

  bool _can(Profile p) =>
      c.canActivateProfile(p) ||
      p.isLibrary && (c.libraryDetail?.ownNodes ?? const []).any(_canAlone);

  bool _canAlone(CatalogNode n) =>
      c.library != null && c.canActivateProfile(c.library!, soloNode: n.id);

  /// Three choices: the whole node library, one own node alone, or a
  /// subscription.
  Future<void> _pick(BuildContext context) async {
    final current = c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;
    final lib = c.library;
    final own = c.libraryDetail?.ownNodes ?? const <CatalogNode>[];
    final subs = c.profiles.where((p) => !p.isLibrary).toList();
    final solo = lib != null && lib.id == current ? lib.soloNode : null;
    final pick = await showDialog<(String, String?)>(
      context: context,
      builder: (context) {
        Icon radio(bool on) => Icon(
          on
              ? Icons.radio_button_checked_rounded
              : Icons.radio_button_off_rounded,
          size: 20,
        );
        Widget section(
          String key,
          IconData icon,
          String title,
          bool open,
          List<Widget> children,
        ) => ExpansionTile(
          key: Key('profile-section-$key'),
          leading: Icon(icon, size: 20),
          title: Text(title),
          shape: const Border(),
          initiallyExpanded: open,
          childrenPadding: const EdgeInsets.only(left: 16),
          children: children,
        );
        return SimpleDialog(
          title: Text(tr('选择配置')),
          children: [
            if (lib != null)
              ListTile(
                key: Key('profile-pick-${lib.id}'),
                leading: radio(lib.id == current && solo == null),
                title: Text(tr('节点库')),
                subtitle: Text(tr('{0} 个节点', [lib.nodeCount ?? 0])),
                enabled: c.canActivateProfile(lib),
                onTap: () => Navigator.pop(context, (lib.id, null)),
              ),
            if (lib != null && own.isNotEmpty)
              section('own', Icons.dns_outlined, tr('自建节点'), solo != null, [
                for (final n in own)
                  ListTile(
                    key: Key('profile-own-${n.id}'),
                    leading: radio(n.id == solo),
                    title: Text(n.label, overflow: TextOverflow.ellipsis),
                    enabled: _canAlone(n),
                    onTap: () => Navigator.pop(context, (lib.id, n.id)),
                  ),
              ]),
            if (subs.isNotEmpty)
              section('subs', Icons.cloud_outlined, tr('订阅'), solo == null, [
                for (final p in subs)
                  ListTile(
                    key: Key('profile-pick-${p.id}'),
                    leading: radio(p.id == current),
                    title: Text(p.name, overflow: TextOverflow.ellipsis),
                    enabled: c.canActivateProfile(p),
                    onTap: () => Navigator.pop(context, (p.id, null)),
                  ),
              ]),
          ],
        );
      },
    );
    if (pick == null || pick == (current, solo)) return;
    await c.useProfile(pick.$1, soloNode: pick.$2);
  }
}

/// Rule / global / direct as one sliding capsule.
class ModeSwitch extends StatelessWidget {
  const ModeSwitch(
    this.c, {
    super.key,
    this.height = 52,
    this.radius = 18,
    this.fontSize = 14,
    this.onDark = false,
  });
  final AppController c;
  final double height, radius, fontSize;
  final bool onDark;

  @override
  Widget build(BuildContext context) {
    final cur = c.runMode;
    return SlidingSegments<String>(
      key: const Key('mode-switch'),
      height: height,
      radius: radius,
      fontSize: fontSize,
      onDark: onDark,
      segments: [
        Segment('rule', tr('规则'), icon: Icons.alt_route_rounded),
        Segment('global', tr('全局'), icon: Icons.public_rounded),
        Segment('direct', tr('直连'), icon: Icons.east_rounded),
      ],
      selected: cur,
      onChanged: c.busy || !c.allows('session.mode')
          ? null
          : (id) => id == cur ? null : c.setRunMode(id),
    );
  }
}

/// The group whose nodes the home page shows, and how many groups go direct:
/// what the engine reports, for the user to act on. [dense] is one line.
class GroupTile extends StatelessWidget {
  const GroupTile(this.c, {super.key, this.dense = false});
  final AppController c;
  final bool dense;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final name = Text(
      c.primaryGroup!.name,
      maxLines: 1,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(fontSize: dense ? 13 : 16, fontWeight: FontWeight.w700),
    );
    final label = Text(
      tr('分组'),
      style: TextStyle(color: m.muted, fontSize: 12),
    );
    final direct = c.directGroups.length;
    final count = Text(
      tr('{0} 个分组走直连', [direct]),
      style: TextStyle(color: m.muted, fontSize: 12),
    );
    void open() => showPrimaryGroupPicker(context, c);
    void openDirect() => showPrimaryGroupPicker(context, c, directOnly: true);
    if (dense) {
      return Material(
        color: m.panelHigh,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: BorderSide(color: m.border),
        ),
        clipBehavior: Clip.antiAlias,
        child: Row(
          children: [
            Expanded(
              child: InkWell(
                key: const Key('home-group'),
                onTap: open,
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(12, 8, 8, 8),
                  child: Row(
                    children: [
                      label,
                      const SizedBox(width: 8),
                      Flexible(child: name),
                      Icon(Icons.expand_more_rounded, size: 18, color: m.muted),
                    ],
                  ),
                ),
              ),
            ),
            if (direct > 0)
              InkWell(
                key: const Key('home-direct-groups'),
                onTap: openDirect,
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(8, 9, 12, 9),
                  child: count,
                ),
              ),
          ],
        ),
      );
    }
    return Panel(
      padding: EdgeInsets.zero,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          InkWell(
            key: const Key('home-group'),
            onTap: open,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
              child: Row(
                children: [
                  const IconBadge(Icons.workspaces_outline, size: 42),
                  const SizedBox(width: 14),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [label, const SizedBox(height: 2), name],
                    ),
                  ),
                  Icon(Icons.expand_more_rounded, color: m.muted),
                ],
              ),
            ),
          ),
          if (direct > 0) ...[
            Divider(height: 1, color: m.border),
            InkWell(
              key: const Key('home-direct-groups'),
              onTap: openDirect,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(16, 9, 16, 9),
                child: Row(
                  children: [
                    Expanded(child: count),
                    Icon(Icons.chevron_right_rounded, size: 18, color: m.muted),
                  ],
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

/// The node in use, under the group it was chosen in where the profile has
/// several; tap to pick another or bind a primary control group when
/// unset/missing/invalid_type.
class ExitTile extends StatelessWidget {
  const ExitTile(this.c, {super.key});
  final AppController c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final g = c.primaryGroup;
    final chain = g == null ? const <String>[] : c.chainOf(g.name);
    final leaf = c.exitNode;
    final path = g == null || chain.isEmpty || c.isDirect
        ? const <String>[]
        : [
            if (!c.showsHomeGroup) g.name,
            ...c.chosenNode == null ? chain : chain.take(chain.length - 1),
            if (!c.isLiveGroups) tr('离线预览'),
          ];
    final heading = c.runMode == 'global'
        ? tr('全局出口（GLOBAL）')
        : c.isDirect
        ? tr('当前出口')
        : c.showsHomeGroup
        ? tr('这个分组的节点')
        : g != null
        ? '${tr('当前出口')} · ${g.name}'
        : tr('首页控制组');
    final node = Panel(
      onTap: c.canOpenHomePicker ? () => showNodePicker(context, c) : null,
      child: Row(
        children: [
          const IconBadge(Icons.route_rounded, filled: true, size: 42),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(heading, style: TextStyle(color: m.muted, fontSize: 12)),
                const SizedBox(height: 2),
                Text(
                  leaf ?? c.homePlaceholder,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontSize: 16,
                    fontWeight: FontWeight.w700,
                  ),
                ),
                if (path.isNotEmpty)
                  Text(
                    path.join(' → '),
                    maxLines: 1,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(color: m.muted, fontSize: 12),
                  ),
              ],
            ),
          ),
          if (leaf != null)
            DelayPill(
              c.delayOf(leaf),
              testing: c.probes.testing.contains(leaf),
              onTap: c.probes.available ? () => c.probes.test(leaf) : null,
            ),
          const SizedBox(width: 4),
          Icon(Icons.chevron_right_rounded, color: m.muted),
        ],
      ),
    );
    if (!c.showsHomeGroup) return node;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [GroupTile(c), const SizedBox(height: 10), node],
    );
  }
}
