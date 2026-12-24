import 'dart:async';
import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/common.dart' show fmtBytes, fmtRate;
import '../ui/desktop_visibility.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';

// ---------------------------------------------------------------- pro stats

/// The advanced half of the dashboard, in the spirit of Surge / Loon:
/// running time, connections, traffic and peaks, the mode, the core, every
/// group's choice and the connections moving the most data.
class ProStats extends StatelessWidget {
  const ProStats({
    super.key,
    required this.c,
    this.columns = 2,
    this.onOpenConnections,
  });
  final AppController c;
  final int columns;
  final VoidCallback? onOpenConnections;

  static String _duration(Duration d) {
    final h = d.inHours, m = d.inMinutes % 60, s = d.inSeconds % 60;
    String two(int v) => v.toString().padLeft(2, '0');
    return h > 0 ? '$h:${two(m)}:${two(s)}' : '${two(m)}:${two(s)}';
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    if (!c.running) {
      return Panel(
        key: const Key('pro-stats'),
        child: Row(
          children: [
            IconBadge(Icons.space_dashboard_outlined, color: m.muted),
            const SizedBox(width: 12),
            Expanded(
              child: Text(
                tr('连接后这里显示运行时长、连接、流量、策略组和流量最多的连接'),
                style: TextStyle(color: m.muted, fontSize: 13),
              ),
            ),
          ],
        ),
      );
    }
    final since = c.servingSince;
    final hist = c.telemetry.history;
    final peakUp = hist.isEmpty ? 0 : hist.map((t) => t.up).reduce(math.max);
    final peakDown = hist.isEmpty
        ? 0
        : hist.map((t) => t.down).reduce(math.max);
    final conns = c.telemetry.connections?.connections ?? const [];
    final tcp = conns.where((x) => x.network.toLowerCase() == 'tcp').length;
    final up = c.telemetry.connections?.uploadTotalBytes ?? 0;
    final down = c.telemetry.connections?.downloadTotalBytes ?? 0;
    final modeLabel = switch (c.runMode) {
      'global' => tr('全局'),
      'direct' => tr('直连'),
      _ => tr('规则'),
    };

    final tiles = <Widget>[
      _Stat(
        Icons.timer_outlined,
        tr('运行时长'),
        since == null ? '—' : _duration(DateTime.now().difference(since)),
        since == null
            ? null
            : tr('自 {0}', [
                '${since.hour.toString().padLeft(2, '0')}:'
                    '${since.minute.toString().padLeft(2, '0')}',
              ]),
      ),
      _Stat(
        Icons.swap_vert_rounded,
        tr('活跃连接'),
        '${conns.length}',
        tr('TCP {0} · UDP {1}', [tcp, conns.length - tcp]),
      ),
      _Stat(
        Icons.data_usage_rounded,
        tr('本次流量'),
        fmtBytes(up + down),
        '↑ ${fmtBytes(up)}  ↓ ${fmtBytes(down)}',
      ),
      _Stat(
        Icons.speed_rounded,
        tr('峰值速率'),
        fmtRate(peakDown),
        tr('上行峰值 {0}', [fmtRate(peakUp)]),
      ),
      _Stat(
        Icons.alt_route_rounded,
        tr('出站模式'),
        modeLabel,
        c.sessionSnapshot?.capture.observed == 'on'
            ? (c.captureIsVpn
                  ? tr('VPN 已开启')
                  : c.remote
                  ? tr('网关接管已开启')
                  : tr('系统代理已开启'))
            : null,
      ),
      _KernelStat(c),
    ];

    final groups = c.proxyGroups
        .where((g) => g.name != 'GLOBAL')
        .take(10)
        .toList();
    final top =
        ([...conns]..sort(
              (a, b) => (b.uploadBytes + b.downloadBytes).compareTo(
                a.uploadBytes + a.downloadBytes,
              ),
            ))
            .take(6)
            .toList();

    return Column(
      key: const Key('pro-stats'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _Header(tr('仪表盘')),
        LayoutBuilder(
          builder: (context, box) {
            final w = (box.maxWidth - 10 * (columns - 1)) / columns;
            return Wrap(
              spacing: 10,
              runSpacing: 10,
              children: [for (final t in tiles) SizedBox(width: w, child: t)],
            );
          },
        ),
        if (groups.isNotEmpty) ...[
          const SizedBox(height: 14),
          _Header(tr('策略组')),
          Panel(
            padding: const EdgeInsets.symmetric(vertical: 6),
            child: Column(
              children: [
                for (final g in groups)
                  Builder(
                    builder: (context) {
                      final chain = c.chainOf(g.name);
                      final leaf = chain.isEmpty ? null : chain.last;
                      return ListTile(
                        dense: true,
                        title: Text(
                          g.name,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        subtitle: Text(
                          chain.isEmpty ? '—' : chain.join(' → '),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                        trailing: leaf == null
                            ? null
                            : DelayPill(
                                c.delayOf(leaf),
                                testing: c.probes.testing.contains(leaf),
                                onTap: c.probes.available
                                    ? () => c.probes.test(leaf)
                                    : null,
                              ),
                      );
                    },
                  ),
              ],
            ),
          ),
        ],
        const SizedBox(height: 14),
        _Header(
          tr('流量最多的连接'),
          action: onOpenConnections == null
              ? null
              : TextButton(
                  onPressed: onOpenConnections,
                  child: Text(tr('全部连接')),
                ),
        ),
        Panel(
          padding: const EdgeInsets.symmetric(vertical: 6),
          child: top.isEmpty
              ? Padding(
                  padding: const EdgeInsets.all(14),
                  child: Text(tr('还没有连接'), style: TextStyle(color: m.muted)),
                )
              : Column(
                  children: [
                    for (final x in top)
                      ListTile(
                        dense: true,
                        leading: Icon(
                          x.network.toLowerCase() == 'udp'
                              ? Icons.graphic_eq_rounded
                              : Icons.http_rounded,
                          size: 20,
                          color: m.muted,
                        ),
                        title: Text(
                          x.targetLabel,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        subtitle: Text(
                          [
                            if (x.chains.isNotEmpty) x.chains.first,
                            if (x.rule.isNotEmpty) x.rule,
                          ].join(' · '),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                        trailing: Text(
                          fmtBytes(x.uploadBytes + x.downloadBytes),
                          style: const TextStyle(
                            fontWeight: FontWeight.w700,
                            fontFeatures: [FontFeature.tabularFigures()],
                          ),
                        ),
                      ),
                  ],
                ),
        ),
      ],
    );
  }
}

class _Header extends StatelessWidget {
  const _Header(this.text, {this.action});
  final String text;
  final Widget? action;
  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.fromLTRB(4, 0, 0, 8),
    child: Row(
      children: [
        Expanded(
          child: Text(
            text.toUpperCase(),
            style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w700,
              letterSpacing: 0.6,
              color: Mimo.of(context).muted,
            ),
          ),
        ),
        ?action,
      ],
    ),
  );
}

/// One metric tile: label, big value, small detail line.
/// The engine with the memory mihomo holds, read every ten seconds while the
/// dashboard shows.
class _KernelStat extends StatefulWidget {
  const _KernelStat(this.c);
  final AppController c;

  @override
  State<_KernelStat> createState() => _KernelStatState();
}

class _KernelStatState extends State<_KernelStat> {
  int? _memory;
  late final Timer _timer;

  @override
  void initState() {
    super.initState();
    _timer = Timer.periodic(const Duration(seconds: 10), (_) => _read());
    unawaited(_read());
  }

  @override
  void dispose() {
    _timer.cancel();
    super.dispose();
  }

  Future<void> _read() async {
    final c = widget.c;
    if (c.paused ||
        desktopWindowHidden.value ||
        !c.supports('session.memory')) {
      return;
    }
    int? memory;
    try {
      memory = await c.api.memory();
    } on ApiException {
      // Unknown until the next read: the session may just have changed.
    }
    if (mounted) setState(() => _memory = memory);
  }

  @override
  Widget build(BuildContext context) {
    final xray = widget.c.sessionSnapshot?.active?.xrayActive ?? false;
    return _Stat(
      Icons.developer_board_rounded,
      tr('内核'),
      'mihomo',
      [
        if (_memory case final memory?) tr('内存 {0}', [fmtBytes(memory)]),
        xray ? tr('Xray 运行中') : tr('Xray 未使用'),
      ].join(' · '),
    );
  }
}

class _Stat extends StatelessWidget {
  const _Stat(this.icon, this.label, this.value, this.detail);
  final IconData icon;
  final String label, value;
  final String? detail;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Panel(
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Icon(icon, size: 15, color: Mimo.violet),
              const SizedBox(width: 6),
              Expanded(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: m.muted, fontSize: 12),
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          // Numbers change every second: switch them smoothly, not by jumps.
          AnimatedSwitcher(
            duration: const Duration(milliseconds: 260),
            switchInCurve: Curves.easeOutCubic,
            switchOutCurve: Curves.easeInCubic,
            layoutBuilder: (cur, prev) => Stack(
              alignment: Alignment.centerLeft,
              children: [...prev, ?cur],
            ),
            child: Text(
              value,
              key: ValueKey(value),
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: const TextStyle(
                fontSize: 19,
                fontWeight: FontWeight.w800,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
          ),
          const SizedBox(height: 2),
          Text(
            detail ?? ' ',
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(color: m.muted, fontSize: 11.5),
          ),
        ],
      ),
    );
  }
}
