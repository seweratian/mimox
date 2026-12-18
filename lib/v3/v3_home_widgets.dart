// The controls every home view shares, in MimoX's own look: the profile
// chip, the rule mode capsule, the exit tile, the takeover pills and the
// node picker. Each acts through the V3Controller's commands.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/segments.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_rules_page.dart';
import 'v3_home_model.dart';
import 'v3_startup.dart';

/// The profile in use (or the one the button starts); tap to pick another.
/// While connected, picking one switches to it.
class V3ProfileChip extends StatelessWidget {
  const V3ProfileChip(this.c, {super.key, this.onDark = false});
  final V3Controller c;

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
      key: const Key('v3-profile-chip'),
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

  bool _can(V3Profile p) =>
      c.canActivateProfile(p) ||
      p.isLibrary && (c.libraryDetail?.ownNodes ?? const []).any(_canAlone);

  bool _canAlone(V3Node n) =>
      c.library != null && c.canActivateProfile(c.library!, soloNode: n.id);

  /// Three choices: the whole node library, one own node alone, or a
  /// subscription.
  Future<void> _pick(BuildContext context) async {
    final current = c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;
    final lib = c.library;
    final own = c.libraryDetail?.ownNodes ?? const <V3Node>[];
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
          key: Key('v3-profile-section-$key'),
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
                key: Key('v3-profile-pick-${lib.id}'),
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
                    key: Key('v3-profile-own-${n.id}'),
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
                    key: Key('v3-profile-pick-${p.id}'),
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
class V3ModeSwitch extends StatelessWidget {
  const V3ModeSwitch(
    this.c, {
    super.key,
    this.height = 52,
    this.radius = 18,
    this.fontSize = 14,
    this.onDark = false,
  });
  final V3Controller c;
  final double height, radius, fontSize;
  final bool onDark;

  @override
  Widget build(BuildContext context) {
    final cur = c.runMode;
    return SlidingSegments<String>(
      key: const Key('v3-mode-switch'),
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

/// The node in use and the groups leading to it; tap to pick another or bind
/// a primary control group when unset/missing/invalid_type.
class V3ExitTile extends StatelessWidget {
  const V3ExitTile(this.c, {super.key, this.onOpenProxies});
  final V3Controller c;
  final VoidCallback? onOpenProxies;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final g = c.primaryGroup;
    final chain = g == null ? const <String>[] : c.chainOf(g.name);
    final leaf = c.exitNode;
    final heading = c.runMode == 'global'
        ? tr('全局出口（GLOBAL）')
        : c.isDirect
        ? tr('当前出口')
        : g != null
        ? '${tr('当前出口')} · ${g.name}'
        : tr('首页控制组');
    return Panel(
      onTap: c.canOpenHomePicker
          ? () => showV3NodePicker(context, c, onOpenProxies: onOpenProxies)
          : null,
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
                if (g != null && chain.isNotEmpty && !c.isDirect)
                  Text(
                    [
                      g.name,
                      ...leaf == null ? chain : chain.take(chain.length - 1),
                      if (!c.isLiveGroups) tr('离线预览'),
                    ].join(' → '),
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
              testing: c.testing.contains(leaf),
              onTap: c.canProbe ? () => c.testDelay(leaf) : null,
            ),
          const SizedBox(width: 4),
          Icon(Icons.chevron_right_rounded, color: m.muted),
        ],
      ),
    );
  }
}

/// Lets the user explicitly bind, rebind, or clear the profile's home
/// `primary_group` (Selector groups only).
Future<void> showV3PrimaryGroupPicker(
  BuildContext context,
  V3Controller c, {
  VoidCallback? onOpenProxies,
}) => showDialog<void>(
  context: context,
  builder: (context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final m = Mimo.of(context);
      final profile = c.currentProfile;
      final status = c.primaryGroupStatus;
      final saved = c.savedPrimaryGroupName;
      final candidates = c.selectablePrimaryGroups;
      final canEdit = profile != null && !c.busy && c.allows('profile.update');
      final notice = switch (status) {
        'missing' => tr('原首页控制组「{0}」在当前配置中不存在，请重新选择或恢复自动。', [saved]),
        'invalid_type' => tr('原首页控制组「{0}」已不再是手动选择组（Selector），请重新选择。', [saved]),
        'bound' => tr('当前已绑定首页控制组「{0}」，可随时切换为其他手动选择组。', [saved]),
        'auto' => tr('当前自动使用兜底规则（MATCH）指向的「{0}」，可改成其他手动选择组。', [saved]),
        _ => tr('尚未指定首页控制组。请选择一个手动选择（Selector）策略组，或在代理页管理全部策略组。'),
      };
      return Dialog(
        key: const Key('v3-primary-group-picker'),
        insetPadding: const EdgeInsets.all(12),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420, maxHeight: 520),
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
                      tr('选择首页控制组'),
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
                  child: ListView.builder(
                    shrinkWrap: true,
                    padding: const EdgeInsets.fromLTRB(8, 0, 8, 8),
                    itemCount: candidates.length,
                    itemBuilder: (context, i) {
                      final g = candidates[i];
                      final selected =
                          (status == 'bound' || status == 'auto') &&
                          saved == g.name;
                      return ListTile(
                        key: Key('v3-bind-primary-${g.name}'),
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
                          '${g.current.isEmpty ? '-' : g.current} · ${tr('{0} 项', [g.options.length])}',
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                        onTap: canEdit
                            ? () async {
                                final ok = await c.setPrimaryGroup(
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
                        key: const Key('v3-clear-primary-group'),
                        onPressed: () async {
                          final ok = await c.setPrimaryGroup(profile.id, null);
                          if (ok && context.mounted) Navigator.pop(context);
                        },
                        child: Text(tr('恢复自动')),
                      ),
                    if (onOpenProxies != null)
                      TextButton(
                        key: const Key('v3-open-proxies-from-picker'),
                        onPressed: () {
                          Navigator.pop(context);
                          onOpenProxies();
                        },
                        child: Text(tr('前往代理页')),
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

/// Plan A direct-member picker with sub-group navigation. When no primary group
/// is bound (and not an idle uncompiled library), opens the explicit binding
/// picker instead of guessing.
Future<void> showV3NodePicker(
  BuildContext context,
  V3Controller c, {
  VoidCallback? onOpenProxies,
}) {
  if (c.primaryGroup == null && c.homeMembers.isEmpty) {
    return showV3PrimaryGroupPicker(context, c, onOpenProxies: onOpenProxies);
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
                            onPressed: c.canProbe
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
                              testing: c.testing.contains(n),
                              onTap: c.canProbe ? () => c.testDelay(n) : null,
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
              if (c.groupNamed(mem) == null &&
                  !const {
                    'DIRECT',
                    'REJECT',
                    'REJECT-DROP',
                    'PASS',
                    'COMPATIBLE',
                  }.contains(mem))
                mem,
          ];
          final modeTag = c.isLiveGroups ? tr('运行中') : tr('离线预览');

          return Dialog(
            key: const Key('v3-plan-a-node-picker'),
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
                            key: const Key('v3-picker-back'),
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
                            key: Key('v3-picker-unpin-${g.name}'),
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
                            key: const Key('v3-picker-rebind-primary'),
                            tooltip: tr('更换首页控制组'),
                            icon: const Icon(
                              Icons.swap_horiz_rounded,
                              size: 20,
                            ),
                            onPressed: () {
                              Navigator.pop(context);
                              showV3PrimaryGroupPicker(
                                context,
                                c,
                                onOpenProxies: onOpenProxies,
                              );
                            },
                          ),
                        TextButton.icon(
                          onPressed: c.canProbe && probeTargets.isNotEmpty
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
                        final isBuiltin = const {
                          'DIRECT',
                          'REJECT',
                          'REJECT-DROP',
                          'PASS',
                          'COMPATIBLE',
                        }.contains(mem);
                        final sel = !g.isLoadBalance && mem == g.current;
                        final canTap = c.canSelectDirectMember(g.name, mem);
                        return ListTile(
                          key: Key('v3-picker-member-${g.name}-$mem'),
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
                                  testing: c.testing.contains(mem),
                                  onTap: c.canProbe
                                      ? () => c.testDelay(mem)
                                      : null,
                                ),
                              if (sub != null)
                                IconButton(
                                  key: Key('v3-picker-enter-$mem'),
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

/// The privileged takeover this device runs: off, tun, tun_only or proxify.
String v3PrivilegedMode(V3Resource? r) {
  if (r == null || r.observed != 'on') return 'off';
  return _modeOf(r.target);
}

String _modeOf(String target) {
  for (final mode in const ['tun_only', 'tun', 'proxify']) {
    if (target == mode || target.startsWith('$mode:')) return mode;
  }
  return 'off';
}

/// What this device takes over: 系统代理 apart, 进程 and TUN sharing one
/// track (only one of them can run). Outlined with a light tint = chosen,
/// not in effect (also before connecting: the choice goes with the start);
/// accent gradient with white text = in effect. Hidden for a router and
/// where nothing applies.
class V3TakeoverModes extends StatelessWidget {
  const V3TakeoverModes(this.c, {super.key, this.dense = false});
  final V3Controller c;

  /// One thin row (the sidebar card and short panels).
  final bool dense;

  /// Whether any pill would show for [c].
  static bool available(V3Controller c) =>
      !c.remote &&
      ((c.capabilities.systemProxySupported && !c.forceSystemProxy) ||
          c.localCapture != null);

  @override
  Widget build(BuildContext context) {
    if (!available(c)) return const SizedBox.shrink();
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final s = c.sessionSnapshot;
    final live = c.live;
    final idle = !c.busy && (s?.operation == null);
    final proxy = s?.systemProxy;
    final active = v3PrivilegedMode(s?.privileged);
    final r = s?.privileged;
    final want = live
        ? (r != null && r.requested ? _modeOf(r.target) : 'off')
        : c.preselectedPrivileged;
    final canPriv = idle && c.allows('session.set_privileged');
    final showSys = c.capabilities.systemProxySupported && !c.forceSystemProxy;
    final h = dense ? 24.0 : 34.0;

    Widget pill(
      String key,
      String label,
      bool want,
      bool active,
      VoidCallback? onTap, {
      BorderRadius? radius,
      bool framed = true,
    }) => GestureDetector(
      key: Key('v3-takeover-$key'),
      behavior: HitTestBehavior.opaque,
      onTap: onTap,
      child: Semantics(
        button: true,
        selected: want,
        label: label,
        value: active ? tr('生效中') : (want ? tr('已选') : null),
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 200),
          height: framed ? h : h - 2,
          alignment: Alignment.center,
          decoration: BoxDecoration(
            gradient: want && active ? m.accent : null,
            color: want && active
                ? null
                : (want
                      ? cs.primary.withValues(alpha: 0.08)
                      : Colors.transparent),
            borderRadius: radius ?? BorderRadius.circular(dense ? 8 : 12),
            border: want && !active
                ? Border.all(color: cs.primary, width: 1.2)
                : framed
                ? Border.all(color: want ? Colors.transparent : m.border)
                : null,
          ),
          child: Text(
            label,
            maxLines: 1,
            overflow: TextOverflow.fade,
            softWrap: false,
            style: TextStyle(
              fontSize: dense ? 11 : 13,
              fontWeight: FontWeight.w700,
              color: want ? (active ? Colors.white : cs.primary) : m.muted,
            ),
          ),
        ),
      ),
    );

    final sysWant = c.wantSystemProxy;
    final sys = showSys
        ? pill(
            'sys',
            tr('系统代理'),
            sysWant,
            live && proxy?.observed == 'on',
            !idle || !c.allows('session.setSystemProxy')
                ? null
                : live
                ? () => c.setSystemProxy(!sysWant)
                : () => c.preselectSystemProxy(!sysWant),
          )
        : null;
    Widget? capture;
    if (c.localCapture != null) {
      final procMode = c.canProxify ? 'proxify' : 'tun_only';
      final procWant = want == 'proxify' || want == 'tun_only';
      final procOn = active == 'proxify' || active == 'tun_only';
      void choose(String mode) =>
          live ? c.setPrivilegedMode(mode) : c.preselectPrivileged(mode);
      VoidCallback? tap(bool chosen, String mode, {bool isProcess = false}) =>
          !c.canTun && !c.canProxify
          ? () => showServiceSetup(context, c, wantProcess: isProcess)
          : canPriv
          ? () => choose(chosen ? 'off' : mode)
          : null;
      final inner = BorderRadius.circular(dense ? 7 : 11);
      capture = Container(
        height: h,
        padding: const EdgeInsets.all(1),
        decoration: BoxDecoration(
          borderRadius: BorderRadius.circular(dense ? 8 : 12),
          border: Border.all(color: m.border),
        ),
        child: Row(
          children: [
            Expanded(
              child: pill(
                'proc',
                !c.canProxify && c.canTun ? tr('仅规则进程 TUN') : tr('进程'),
                procWant,
                procOn,
                tap(procWant, procMode, isProcess: true),
                radius: inner,
                framed: false,
              ),
            ),
            if (c.canTun || !c.canProxify)
              Expanded(
                child: pill(
                  'tun',
                  'TUN',
                  want == 'tun',
                  active == 'tun',
                  tap(want == 'tun', 'tun'),
                  radius: inner,
                  framed: false,
                ),
              ),
          ],
        ),
      );
    }
    final activePort = s?.active?.mixedPort ?? 0;
    final sysOn = live && proxy?.observed == 'on';
    final privOn = active != 'off';
    final noTakeoverLive =
        live && !sysOn && !privOn && showSys && activePort > 0;
    final repairNeeded = live && (proxy?.needsRepair ?? false);
    final row = Row(
      children: [
        if (sys != null) Expanded(child: sys),
        if (sys != null && capture != null) const SizedBox(width: 8),
        if (capture != null) Expanded(flex: 2, child: capture),
        if (capture != null && c.canConfigureProcesses)
          Builder(
            builder: (context) => IconButton(
              tooltip: tr('选择程序'),
              visualDensity: VisualDensity.compact,
              onPressed: () => showProgramRules(context, c),
              icon: const Icon(Icons.apps_rounded, size: 18),
            ),
          ),
      ],
    );
    if (dense || (!noTakeoverLive && !repairNeeded)) return row;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        row,
        const SizedBox(height: 6),
        if (repairNeeded)
          InkWell(
            key: const Key('v3-takeover-repair-hint'),
            borderRadius: BorderRadius.circular(8),
            onTap: idle && c.allows('session.repairSystemProxy')
                ? () => c.repairSystemProxy(restore: true)
                : null,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
              child: Row(
                children: [
                  Icon(Icons.warning_amber_rounded, size: 14, color: m.fair),
                  const SizedBox(width: 5),
                  Expanded(
                    child: Text(
                      tr('系统代理被外部程序修改，点此恢复'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11.5, color: m.fair),
                    ),
                  ),
                ],
              ),
            ),
          )
        else if (noTakeoverLive)
          InkWell(
            key: const Key('v3-takeover-local-hint'),
            borderRadius: BorderRadius.circular(8),
            onTap: idle && c.allows('session.setSystemProxy')
                ? () => c.setSystemProxy(true)
                : null,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
              child: Row(
                children: [
                  Icon(Icons.info_outline_rounded, size: 14, color: m.fair),
                  const SizedBox(width: 5),
                  Expanded(
                    child: Text(
                      tr('仅开启本地端口 127.0.0.1:{0}，点此开启系统代理', [activePort]),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11.5, color: m.fair),
                    ),
                  ),
                ],
              ),
            ),
          ),
      ],
    );
  }
}
