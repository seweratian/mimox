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
    return c.profiles.where((p) => p.id == id).firstOrNull?.name ?? id;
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
        onTap: c.busy || !c.profiles.any((p) => _can(p))
            ? null
            : () => _pick(context),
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

  /// The library keeps the single node it runs.
  bool _can(V3Profile p) => c.canActivateProfile(p, soloNode: p.soloNode);

  Future<void> _pick(BuildContext context) async {
    final current = c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;
    final id = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: Text(tr('选择配置')),
        children: [
          for (final p in c.profiles)
            ListTile(
              key: Key('v3-profile-pick-${p.id}'),
              leading: Icon(
                p.id == current
                    ? Icons.radio_button_checked_rounded
                    : Icons.radio_button_off_rounded,
                size: 20,
              ),
              title: Text(p.name, overflow: TextOverflow.ellipsis),
              enabled: !c.busy && _can(p),
              onTap: () => Navigator.pop(context, p.id),
            ),
        ],
      ),
    );
    if (id == null || id == current) return;
    // Switching profiles preserves the library’s preferred exit.
    final p = c.profiles.where((p) => p.id == id).firstOrNull;
    await c.useProfile(id, soloNode: p?.soloNode);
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

/// The node in use and the groups leading to it; tap to pick another.
class V3ExitTile extends StatelessWidget {
  const V3ExitTile(this.c, {super.key});
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final g = c.primaryGroup;
    final chain = g == null ? const <String>[] : c.chainOf(g.name);
    final leaf = c.exitNode;
    return Panel(
      onTap: c.homeLeaves.isEmpty ? null : () => showV3NodePicker(context, c),
      child: Row(
        children: [
          const IconBadge(Icons.route_rounded, filled: true, size: 42),
          const SizedBox(width: 14),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  tr('当前出口'),
                  style: TextStyle(color: m.muted, fontSize: 12),
                ),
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
                if (g != null && chain.isNotEmpty)
                  Text(
                    [g.name, ...chain.take(chain.length - 1)].join(' → '),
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

/// The exit group's nodes; tap one to use it.
Future<void> showV3NodePicker(
  BuildContext context,
  V3Controller c,
) => showDialog<void>(
  context: context,
  builder: (context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final g = c.primaryGroup;
      final leaves = c.homeLeaves;
      final cur = c.exitNode;
      final m = Mimo.of(context);

      return Dialog(
        insetPadding: const EdgeInsets.all(12),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420, maxHeight: 520),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(18, 12, 8, 4),
                child: Row(
                  children: [
                    Expanded(
                      child: Text(
                        g?.name ?? tr('节点库'),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: Theme.of(context).textTheme.titleMedium,
                      ),
                    ),
                    TextButton.icon(
                      onPressed: c.canProbe ? () => c.testMany(leaves) : null,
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
                  itemCount: leaves.length,
                  itemBuilder: (context, i) {
                    final n = leaves[i];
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
                              if (await c.selectLeaf(n) && context.mounted) {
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
);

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
