import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_rules_page.dart';
import 'v3_startup.dart';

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
          child: FittedBox(
            fit: BoxFit.scaleDown,
            child: Text(
              label,
              style: TextStyle(
                fontSize: dense ? 11 : 13,
                fontWeight: FontWeight.w700,
                color: want ? (active ? Colors.white : cs.primary) : m.muted,
              ),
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
                !c.canProxify && c.canTun ? tr('进程 TUN') : tr('进程'),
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
