import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtRate;
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_controller.dart';
import 'v3_home_model.dart';
import 'v3_home_widgets.dart';
import 'v3_session_details.dart';
import 'v3_ui_prefs.dart';
import 'home_stats.dart';
import 'takeover_modes.dart';
import 'home_parts.dart';
import 'v3_home_page.dart';

// ---------------------------------------------------------------- pro, desktop

class DesktopHome extends StatelessWidget {
  const DesktopHome({
    super.key,
    required this.c,
    required this.prefs,
    this.onOpenConnections,
  });
  final V3Controller c;
  final V3UiPrefs prefs;
  final VoidCallback? onOpenConnections;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return SingleChildScrollView(
      padding: const EdgeInsets.fromLTRB(28, 22, 28, 28),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      tr('仪表盘'),
                      style: Theme.of(context).textTheme.headlineMedium
                          ?.copyWith(fontSize: 28),
                    ),
                    const SizedBox(height: 2),
                    Text(
                      c.running
                          ? tr('运行中 · {0} 个策略组', [c.proxyGroups.length])
                          : tr('未连接'),
                      style: TextStyle(color: m.muted, fontSize: 13),
                    ),
                  ],
                ),
              ),
              V3HomeViewMenu(prefs),
              const SizedBox(width: 8),
              V3ProfileChip(c),
            ],
          ),
          const SizedBox(height: 20),
          if (HealthAlert.wanted(c)) ...[
            HealthAlert(c),
            const SizedBox(height: 16),
          ],
          LayoutBuilder(
            builder: (context, box) {
              final hero = _DesktopHero(c);
              final rate = _RatePanel(c);
              if (box.maxWidth < 980) {
                return Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [hero, const SizedBox(height: 16), rate],
                );
              }
              return IntrinsicHeight(
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    SizedBox(width: 340, child: hero),
                    const SizedBox(width: 16),
                    Expanded(child: rate),
                  ],
                ),
              );
            },
          ),
          const SizedBox(height: 16),
          LayoutBuilder(
            builder: (context, box) {
              final cols = box.maxWidth >= 1100 ? 3 : 2;
              final w = (box.maxWidth - 16 * (cols - 1)) / cols;
              return Wrap(
                spacing: 16,
                runSpacing: 16,
                children: [
                  SizedBox(
                    width: w,
                    child: Titled(tr('出站模式'), V3ModeSwitch(c)),
                  ),
                  if (V3TakeoverModes.available(c))
                    SizedBox(
                      width: w,
                      child: Titled(
                        tr('接管方式'),
                        Panel(child: V3TakeoverModes(c)),
                      ),
                    ),
                  SizedBox(width: w, child: Titled(tr('出口'), V3ExitTile(c))),
                ],
              );
            },
          ),
          const SizedBox(height: 24),
          Titled(tr('会话详情'), V3SessionDetails(c)),
          const SizedBox(height: 12),
          LayoutBuilder(
            builder: (context, box) => V3ProStats(
              c: c,
              columns: box.maxWidth >= 1100 ? 4 : 3,
              onOpenConnections: onOpenConnections,
            ),
          ),
        ],
      ),
    );
  }
}

class Titled extends StatelessWidget {
  const Titled(this.title, this.child, {super.key});
  final String title;
  final Widget child;

  @override
  Widget build(BuildContext context) => Column(
    crossAxisAlignment: CrossAxisAlignment.stretch,
    children: [
      Padding(
        padding: const EdgeInsets.only(left: 4, bottom: 8),
        child: Text(
          title,
          style: TextStyle(
            fontSize: 12,
            fontWeight: FontWeight.w700,
            color: Mimo.of(context).muted,
            letterSpacing: 0.4,
          ),
        ),
      ),
      child,
    ],
  );
}

class _DesktopHero extends StatelessWidget {
  const _DesktopHero(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    final port = c.sessionSnapshot?.active?.mixedPort ?? c.settings.mixedPort;
    return Panel(
      padding: const EdgeInsets.all(24),
      child: Column(
        children: [
          PowerOrb(
            key: const Key('v3-power'),
            on: on,
            busy: c.working,
            onTap: c.togglePower,
            size: 150,
          ),
          const SizedBox(height: 16),
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              StatusDot(on: on, size: 9),
              const SizedBox(width: 8),
              Text(
                homeStatusText(c),
                style: const TextStyle(
                  fontSize: 22,
                  fontWeight: FontWeight.w800,
                ),
              ),
            ],
          ),
          const SizedBox(height: 6),
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              Icon(Icons.layers_outlined, size: 15, color: m.muted),
              const SizedBox(width: 6),
              Flexible(
                child: Text(
                  c.activeProfileName.isEmpty ? tr('未连接') : c.activeProfileName,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: m.muted),
                ),
              ),
            ],
          ),
          const SizedBox(height: 4),
          Text(
            tr('本地端口 {0}', [port]),
            style: TextStyle(color: m.muted, fontSize: 12),
          ),
        ],
      ),
    );
  }
}

class _RatePanel extends StatelessWidget {
  const _RatePanel(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    Widget big(String label, String v, Color color) => Row(
      children: [
        Container(
          width: 10,
          height: 10,
          decoration: BoxDecoration(
            color: color,
            borderRadius: BorderRadius.circular(3),
          ),
        ),
        const SizedBox(width: 8),
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(label, style: TextStyle(color: m.muted, fontSize: 12)),
            Text(
              v,
              style: const TextStyle(
                fontSize: 24,
                fontWeight: FontWeight.w800,
                letterSpacing: -0.5,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
      ],
    );
    return Panel(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 20),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Text(
                tr('实时速率'),
                style: const TextStyle(
                  fontWeight: FontWeight.w700,
                  fontSize: 15,
                ),
              ),
              const Spacer(),
              Text(
                tr('最近 60 秒'),
                style: TextStyle(color: m.muted, fontSize: 12),
              ),
            ],
          ),
          const SizedBox(height: 16),
          Row(
            children: [
              big(
                tr('上传'),
                fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                Mimo.cyan,
              ),
              const SizedBox(width: 40),
              big(
                tr('下载'),
                fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                Mimo.violet,
              ),
            ],
          ),
          const SizedBox(height: 16),
          RateChart(c.telemetry.history, height: 150),
        ],
      ),
    );
  }
}
