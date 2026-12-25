import 'dart:math' show max;

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart' show fmtBytes;
import '../ui/theme.dart';
import '../ui/widgets.dart' show Panel;

/// The traffic of each of the last 31 days, with the sums of today, a week
/// and all of them.
class TrafficDaysPage extends StatefulWidget {
  const TrafficDaysPage(this.c, {super.key});
  final AppController c;

  @override
  State<TrafficDaysPage> createState() => _TrafficDaysPageState();
}

class _TrafficDaysPageState extends State<TrafficDaysPage> {
  late Future<TrafficDays> _days = widget.c.api.trafficDays();

  void _load() => setState(() => _days = widget.c.api.trafficDays());

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(
      title: Text(tr('流量统计')),
      actions: [
        IconButton(
          tooltip: tr('刷新'),
          onPressed: _load,
          icon: const Icon(Icons.refresh),
        ),
      ],
    ),
    body: FutureBuilder(
      future: _days,
      builder: (context, read) => switch (read) {
        AsyncSnapshot(hasError: true) => Center(
          child: TextButton(onPressed: _load, child: Text(tr('读取失败，点击重试'))),
        ),
        AsyncSnapshot(:final data?) => _list(context, data),
        _ => const Center(child: CircularProgressIndicator()),
      },
    ),
  );

  Widget _list(BuildContext context, TrafficDays data) {
    final m = Mimo.of(context);
    final days = data.last(31);
    final busiest = days.map((d) => d.up + d.down).reduce(max);
    return AdaptiveListView(
      padding: const EdgeInsets.all(16),
      children: [
        Row(
          spacing: 10,
          children: [
            for (final (label, count) in [
              (tr('今天'), 1),
              (tr('最近 7 天'), 7),
              (tr('最近 31 天'), 31),
            ])
              Expanded(
                child: Panel(
                  padding: const EdgeInsets.all(12),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        label,
                        style: TextStyle(color: m.muted, fontSize: 12),
                      ),
                      const SizedBox(height: 4),
                      FittedBox(
                        child: Text(
                          fmtBytes(
                            days
                                .take(count)
                                .fold<int>(0, (sum, d) => sum + d.up + d.down),
                          ),
                          key: Key('traffic-$count'),
                          style: const TextStyle(
                            fontSize: 18,
                            fontWeight: FontWeight.w800,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
          ],
        ),
        const SizedBox(height: 8),
        Text(
          tr('经过 MimoX 内核的流量，直连的也算在内。'),
          style: TextStyle(color: m.muted, fontSize: 12),
        ),
        const SizedBox(height: 12),
        for (final d in days)
          if (d.up + d.down > 0)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 6),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                spacing: 4,
                children: [
                  Row(
                    children: [
                      Expanded(child: Text('${d.day.month}-${d.day.day}')),
                      Text(
                        '↑ ${fmtBytes(d.up)}  ↓ ${fmtBytes(d.down)}',
                        style: TextStyle(color: m.muted, fontSize: 12),
                      ),
                    ],
                  ),
                  LinearProgressIndicator(
                    value: (d.up + d.down) / busiest,
                    borderRadius: BorderRadius.circular(3),
                  ),
                ],
              ),
            ),
      ],
    );
  }
}
