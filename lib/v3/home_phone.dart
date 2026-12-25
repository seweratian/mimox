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
import 'home_desktop.dart';
import 'home_stats.dart';
import 'takeover_modes.dart';
import 'home_parts.dart';
import 'v3_home_page.dart';

// ---------------------------------------------------------------- pro, phone

class PhoneHome extends StatelessWidget {
  const PhoneHome({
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
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 8, 0, 16),
            child: Row(
              children: [
                const LogoMark(size: 32),
                const SizedBox(width: 10),
                const GradientText(
                  'MimoX',
                  style: TextStyle(
                    fontSize: 26,
                    fontWeight: FontWeight.w800,
                    letterSpacing: -0.6,
                  ),
                ),
                Expanded(
                  child: Align(
                    alignment: Alignment.centerRight,
                    child: V3ProfileChip(c),
                  ),
                ),
                V3HomeViewMenu(prefs),
              ],
            ),
          ),
          if (HealthAlert.wanted(c)) ...[
            HealthAlert(c),
            const SizedBox(height: 12),
          ],
          _HeroCard(c),
          const SizedBox(height: 14),
          V3ModeSwitch(c),
          const SizedBox(height: 14),
          V3ExitTile(c),
          if (V3TakeoverModes.available(c)) ...[
            const SizedBox(height: 14),
            Panel(child: V3TakeoverModes(c)),
          ],
          const SizedBox(height: 18),
          Titled(tr('会话详情'), V3SessionDetails(c)),
          const SizedBox(height: 18),
          V3ProStats(c: c, columns: 2, onOpenConnections: onOpenConnections),
          if (!c.running)
            Padding(
              padding: const EdgeInsets.all(12),
              child: Text(
                tr('点击右上角切换配置，点击开关连接'),
                textAlign: TextAlign.center,
                style: TextStyle(color: m.muted, fontSize: 12),
              ),
            ),
        ],
      ),
    );
  }
}

/// Gradient card with the connect orb, live rates and a sparkline.
class _HeroCard extends StatelessWidget {
  const _HeroCard(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    final busy = c.working;
    final fg = on ? Colors.white : Theme.of(context).colorScheme.onSurface;
    final sub = on ? Colors.white.withValues(alpha: 0.78) : m.muted;
    return AnimatedContainer(
      curve: Curves.easeOutCubic,
      duration: const Duration(milliseconds: 400),
      decoration: BoxDecoration(
        gradient: on ? m.accent : null,
        color: on ? null : m.panel,
        borderRadius: BorderRadius.circular(28),
        border: on ? null : Border.all(color: m.border),
        boxShadow: on
            ? [
                BoxShadow(
                  color: Mimo.violet.withValues(alpha: 0.35),
                  blurRadius: 30,
                  offset: const Offset(0, 12),
                ),
              ]
            : null,
      ),
      padding: const EdgeInsets.fromLTRB(20, 20, 16, 16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      homeStatusText(c),
                      style: TextStyle(
                        fontSize: 26,
                        fontWeight: FontWeight.w800,
                        color: fg,
                        letterSpacing: -0.5,
                      ),
                    ),
                    const SizedBox(height: 4),
                    Text(
                      on ? tr('流量正在经过 MimoX') : tr('轻点右侧按钮开始'),
                      style: TextStyle(color: sub, fontSize: 13),
                    ),
                    const SizedBox(height: 18),
                    Row(
                      children: [
                        _Rate(
                          Icons.arrow_upward_rounded,
                          fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                          tr('上传'),
                          on,
                        ),
                        const SizedBox(width: 22),
                        _Rate(
                          Icons.arrow_downward_rounded,
                          fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                          tr('下载'),
                          on,
                        ),
                      ],
                    ),
                  ],
                ),
              ),
              _WhiteOrb(on: on, busy: busy, onTap: c.togglePower),
            ],
          ),
          if (on) ...[
            const SizedBox(height: 12),
            RateChart(
              c.telemetry.history,
              height: 56,
              showGrid: false,
              onAccent: true,
            ),
          ],
        ],
      ),
    );
  }
}

class _Rate extends StatelessWidget {
  const _Rate(this.icon, this.value, this.label, this.on);
  final IconData icon;
  final String value, label;
  final bool on;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final fg = on ? Colors.white : Theme.of(context).colorScheme.onSurface;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Row(
          children: [
            Icon(icon, size: 14, color: on ? Colors.white70 : m.muted),
            const SizedBox(width: 3),
            Text(
              label,
              style: TextStyle(
                fontSize: 11,
                color: on ? Colors.white70 : m.muted,
              ),
            ),
          ],
        ),
        const SizedBox(height: 2),
        Text(
          value,
          style: TextStyle(
            fontSize: 16,
            fontWeight: FontWeight.w700,
            color: fg,
            fontFeatures: const [FontFeature.tabularFigures()],
          ),
        ),
      ],
    );
  }
}

/// The orb on the gradient card: frosted white when on.
class _WhiteOrb extends StatelessWidget {
  const _WhiteOrb({required this.on, required this.busy, required this.onTap});
  final bool on, busy;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    if (!on) {
      return PowerOrb(
        key: const Key('v3-power'),
        on: false,
        busy: busy,
        onTap: onTap,
        size: 96,
      );
    }
    return SizedBox.square(
      key: const Key('v3-power'),
      dimension: 96,
      child: Center(
        child: Material(
          color: Colors.white.withValues(alpha: 0.22),
          shape: CircleBorder(
            side: BorderSide(
              color: Colors.white.withValues(alpha: 0.5),
              width: 1.5,
            ),
          ),
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: onTap,
            child: SizedBox.square(
              dimension: 72,
              child: busy
                  ? const Padding(
                      padding: EdgeInsets.all(24),
                      child: CircularProgressIndicator(
                        strokeWidth: 2.5,
                        color: Colors.white,
                      ),
                    )
                  : const Icon(
                      Icons.power_settings_new_rounded,
                      color: Colors.white,
                      size: 32,
                    ),
            ),
          ),
        ),
      ),
    );
  }
}
