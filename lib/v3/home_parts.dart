import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtRate;
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_controller.dart';
import 'v3_home_model.dart';
import 'v3_widgets.dart' show v3StatusLabel;
import 'node_picker.dart';

/// Wide windows (desktop, tablets in landscape) get the sidebar layout.
bool isWideLayout(BuildContext context) =>
    MediaQuery.sizeOf(context).width >= 900;

final miniKey = GlobalKey();

String homeStatusText(V3Controller c) {
  if (c.working) return tr('正在处理…');
  final status = c.sessionSnapshot?.status ?? 'Idle';
  return v3StatusLabel(status);
}

class NodeButton extends StatelessWidget {
  const NodeButton(this.c, {super.key});
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final leaf = c.exitNode;
    return Material(
      color: m.panelHigh,
      shape: StadiumBorder(side: BorderSide(color: m.border)),
      child: InkWell(
        customBorder: const StadiumBorder(),
        onTap: c.canOpenHomePicker ? () => showV3NodePicker(context, c) : null,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 7, 8, 7),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  leaf ?? c.homePlaceholder,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontSize: 13,
                    fontWeight: FontWeight.w600,
                  ),
                ),
              ),
              if (leaf != null) ...[
                const SizedBox(width: 6),
                DelayPill(
                  c.delayOf(leaf),
                  testing: c.probes.testing.contains(leaf),
                  onTap: c.probes.available ? () => c.probes.test(leaf) : null,
                ),
              ],
              Icon(Icons.unfold_more_rounded, size: 16, color: m.muted),
            ],
          ),
        ),
      ),
    );
  }
}

class SpeedStrip extends StatelessWidget {
  const SpeedStrip(this.c, {super.key});
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    Widget rate(IconData i, Color color, String v) => Expanded(
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          Icon(i, size: 14, color: color),
          const SizedBox(width: 4),
          Flexible(
            child: Text(
              v,
              maxLines: 1,
              overflow: TextOverflow.fade,
              softWrap: false,
              style: const TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w700,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
          ),
        ],
      ),
    );
    return Container(
      height: 32,
      decoration: BoxDecoration(
        color: m.panelHigh,
        borderRadius: BorderRadius.circular(999),
        border: Border.all(color: m.border),
      ),
      child: Row(
        children: [
          rate(
            Icons.arrow_upward_rounded,
            Mimo.cyan,
            fmtRate(c.telemetry.traffic?.upBytes ?? 0),
          ),
          rate(
            Icons.arrow_downward_rounded,
            Mimo.violet,
            fmtRate(c.telemetry.traffic?.downBytes ?? 0),
          ),
          rate(
            Icons.swap_vert_rounded,
            m.good,
            '${c.telemetry.connections?.connections.length ?? 0}',
          ),
        ],
      ),
    );
  }
}

/// Degraded, recovering, a fault, or a system proxy changed behind MimoX's
/// back: said at the top, with a re-check and, for the proxy, the repair.
class HealthAlert extends StatelessWidget {
  const HealthAlert(this.c, {super.key});
  final V3Controller c;

  static bool wanted(V3Controller c) {
    final s = c.sessionSnapshot;
    if (s == null) return false;
    return s.status == 'Degraded' ||
        s.status == 'Recovering' ||
        s.fault != null ||
        s.systemProxy.needsRepair;
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final s = c.sessionSnapshot!;
    final repair =
        s.systemProxy.needsRepair && c.allows('session.repairSystemProxy');
    return Container(
      key: const Key('v3-health-alert'),
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(
        color: m.bad.withValues(alpha: 0.12),
        borderRadius: BorderRadius.circular(kRadiusSmall),
        border: Border.all(color: m.bad.withValues(alpha: 0.35)),
      ),
      child: Row(
        children: [
          Icon(Icons.error_outline_rounded, color: m.bad, size: 20),
          const SizedBox(width: 10),
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  v3StatusLabel(s.status),
                  style: TextStyle(color: m.bad, fontWeight: FontWeight.w700),
                ),
                Text(
                  s.fault != null
                      ? '${s.fault!.code}: ${s.fault!.message}'
                      : s.systemProxy.needsRepair
                      ? (c.forceSystemProxy
                            ? tr('VPN 权限被其他应用接管或已撤销。')
                            : tr('另一个程序修改了系统代理，MimoX 没有覆盖它。'))
                      : tr('MimoX 正在核对实际状态'),
                  style: TextStyle(color: m.bad, fontSize: 13),
                ),
              ],
            ),
          ),
          TextButton(
            key: const Key('v3-health-recheck'),
            onPressed: c.refreshSession,
            child: Text(tr('重新检查')),
          ),
          if (repair)
            FilledButton.tonal(
              key: const Key('v3-health-restore'),
              onPressed: c.busy
                  ? null
                  : () => c.repairSystemProxy(restore: true),
              child: Text(c.forceSystemProxy ? tr('释放 VPN') : tr('恢复原代理')),
            ),
        ],
      ),
    );
  }
}
