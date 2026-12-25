import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../platform/startup.dart';
import '../profiles/rules_page.dart';
import '../session/controller.dart';
import '../ui/theme.dart';

/// The privileged takeover this device runs: off, tun, tun_only or proxify.
String privilegedModeOf(ResourceState? r) {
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
class TakeoverModes extends StatelessWidget {
  const TakeoverModes(this.c, {super.key, this.dense = false});
  final AppController c;

  /// One thin row (the sidebar card and short panels).
  final bool dense;

  /// Whether any pill would show for [c].
  static bool available(AppController c) =>
      !c.remote &&
      ((c.capabilities.captureSupported && !c.captureIsVpn) ||
          c.localCapture != null);

  @override
  Widget build(BuildContext context) {
    if (!available(c)) return const SizedBox.shrink();
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final s = c.sessionSnapshot;
    final live = c.live;
    final idle = !c.busy && (s?.operation == null);
    final proxy = s?.capture;
    final active = privilegedModeOf(s?.privileged);
    final r = s?.privileged;
    final want = live
        ? (r != null && r.requested ? _modeOf(r.target) : 'off')
        : c.preselectedPrivileged;
    final canPriv = idle && c.allows('session.set_privileged');
    final showSys = c.capabilities.captureSupported && !c.captureIsVpn;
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
      key: Key('takeover-$key'),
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

    final sysWant = c.wantCapture;
    final sys = showSys
        ? pill(
            'sys',
            tr('系统代理'),
            sysWant,
            live && proxy?.observed == 'on',
            !idle || !c.allows('session.setSystemProxy')
                ? null
                : live
                ? () => c.setCapture(!sysWant)
                : () => c.preselectCapture(!sysWant),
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
    final blocked = privOn ? s?.blockedPrograms.length ?? 0 : 0;
    if (dense || (!noTakeoverLive && !repairNeeded && blocked == 0)) return row;
    return Column(
      mainAxisSize: MainAxisSize.min,
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        row,
        const SizedBox(height: 6),
        if (repairNeeded)
          _Hint(
            key: const Key('takeover-repair-hint'),
            icon: Icons.warning_amber_rounded,
            text: tr('系统代理被外部程序修改，点此恢复'),
            onTap: idle && c.allows('session.repairSystemProxy')
                ? () => c.repairCapture(restore: true)
                : null,
          )
        else if (blocked > 0)
          _Hint(
            key: const Key('takeover-blocked-hint'),
            icon: Icons.warning_amber_rounded,
            text: tr('{0} 条程序规则的策略组不在当前配置，这些程序已停止联网，点此重选', [blocked]),
            onTap: c.canConfigureProcesses
                ? () => showProgramRules(context, c)
                : null,
          )
        else if (noTakeoverLive)
          _Hint(
            key: const Key('takeover-local-hint'),
            icon: Icons.info_outline_rounded,
            text: tr('仅开启本地端口 127.0.0.1:{0}，点此开启系统代理', [activePort]),
            onTap: idle && c.allows('session.setSystemProxy')
                ? () => c.setCapture(true)
                : null,
          ),
      ],
    );
  }
}

/// One line under the takeover row: what needs the user, and what a tap does.
class _Hint extends StatelessWidget {
  const _Hint({
    super.key,
    required this.icon,
    required this.text,
    required this.onTap,
  });
  final IconData icon;
  final String text;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final color = Mimo.of(context).fair;
    return InkWell(
      borderRadius: BorderRadius.circular(8),
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 4, vertical: 2),
        child: Row(
          children: [
            Icon(icon, size: 14, color: color),
            const SizedBox(width: 5),
            Expanded(
              child: Text(
                text,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(fontSize: 11.5, color: color),
              ),
            ),
          ],
        ),
      ),
    );
  }
}
