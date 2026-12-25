import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart' show fmtBytes, fmtRate;
import '../ui/theme.dart';
import '../ui/widgets.dart';

/// Stacked layout: four glass chips under the status line.
class StatsStrip extends StatelessWidget {
  const StatsStrip(this.c, {super.key});
  final AppController c;

  @override
  Widget build(BuildContext context) {
    final conns = c.telemetry.connections;
    Widget chip(IconData icon, Color color, String v, String label) => Expanded(
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 8),
        decoration: BoxDecoration(
          color: Colors.white.withValues(alpha: 0.06),
          borderRadius: BorderRadius.circular(14),
          border: Border.all(color: Colors.white.withValues(alpha: 0.09)),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(icon, size: 12, color: color),
                const SizedBox(width: 3),
                Flexible(
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.fade,
                    softWrap: false,
                    style: TextStyle(
                      fontSize: 10.5,
                      color: Colors.white.withValues(alpha: 0.55),
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 2),
            Text(
              v,
              maxLines: 1,
              overflow: TextOverflow.fade,
              softWrap: false,
              style: const TextStyle(
                color: Colors.white,
                fontSize: 13,
                fontWeight: FontWeight.w700,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
      ),
    );
    return Row(
      children: [
        chip(
          Icons.arrow_upward_rounded,
          Mimo.cyan,
          fmtRate(c.telemetry.traffic?.upBytes ?? 0),
          tr('上传'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.arrow_downward_rounded,
          Mimo.violet,
          fmtRate(c.telemetry.traffic?.downBytes ?? 0),
          tr('下载'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.data_usage_rounded,
          Mimo.indigo,
          fmtBytes(
            (conns?.uploadTotalBytes ?? 0) + (conns?.downloadTotalBytes ?? 0),
          ),
          tr('本次流量'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.swap_vert_rounded,
          Mimo.of(context).good,
          '${conns?.connections.length ?? 0}',
          tr('连接'),
        ),
      ],
    );
  }
}

/// Side by side: rate chart and session totals.
class EarthStatsCard extends StatelessWidget {
  const EarthStatsCard(this.c, {super.key});
  final AppController c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final conns = c.telemetry.connections;
    Widget metric(String label, String v, Color color) => Expanded(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Container(
                width: 7,
                height: 7,
                decoration: BoxDecoration(
                  color: color,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
              const SizedBox(width: 5),
              Flexible(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: m.muted, fontSize: 11.5),
                ),
              ),
            ],
          ),
          const SizedBox(height: 2),
          Text(
            v,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
              fontSize: 15,
              fontWeight: FontWeight.w700,
              fontFeatures: [FontFeature.tabularFigures()],
            ),
          ),
        ],
      ),
    );
    return Panel(
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              metric(
                tr('上传'),
                fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                Mimo.cyan,
              ),
              metric(
                tr('下载'),
                fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                Mimo.violet,
              ),
            ],
          ),
          const SizedBox(height: 10),
          RateChart(c.telemetry.history, height: 64, showGrid: false),
          const SizedBox(height: 10),
          Row(
            children: [
              metric(
                tr('本次上传'),
                fmtBytes(conns?.uploadTotalBytes ?? 0),
                Mimo.cyan,
              ),
              metric(
                tr('本次下载'),
                fmtBytes(conns?.downloadTotalBytes ?? 0),
                Mimo.violet,
              ),
              metric(tr('连接'), '${conns?.connections.length ?? 0}', m.good),
            ],
          ),
        ],
      ),
    );
  }
}
