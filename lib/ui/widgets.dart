// MimoX's own visual building blocks: panels,
// badges, the brand mark, the connect orb and the live rate chart.

import 'dart:io' show Platform;
import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'ambient_ticker.dart';
import 'common.dart';
import 'theme.dart';

/// One second of traffic for [RateChart]: bytes per second each way.
typedef RateSample = ({int up, int down});

/// Whether this build animates at all: not under `flutter test`, where an
/// animation that never ends would keep every pumpAndSettle waiting. A test
/// of the motion itself may turn it on.
bool motionAllowed = !Platform.environment.containsKey('FLUTTER_TEST');

/// The app's switch for endless ambient motion: off in light mode, while the
/// app is in the background and while a desktop window lacks the focus. Widgets with such motion listen to it.
final ambientMotionEnabled = ValueNotifier<bool>(true);

/// Endless ambient motion (the orb's glow and arc, the globe's drift) runs
/// now; when it does not, everything is drawn, only still.
bool get ambientMotion => motionAllowed && ambientMotionEnabled.value;

/// Rounded surface with a hairline border: the building block of every page.
class Panel extends StatelessWidget {
  const Panel({
    super.key,
    required this.child,
    this.padding = const EdgeInsets.all(16),
    this.onTap,
    this.gradient,
    this.color,
    this.radius = kRadius,
    this.margin,
  });
  final Widget child;
  final EdgeInsetsGeometry padding;
  final EdgeInsetsGeometry? margin;
  final VoidCallback? onTap;
  final Gradient? gradient;
  final Color? color;
  final double radius;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final r = BorderRadius.circular(radius);
    return Container(
      margin: margin,
      // Content flush to the edges (lists) follows the rounded corners, so a
      // highlighted first or last row is not drawn as a square.
      clipBehavior: padding == EdgeInsets.zero ? Clip.antiAlias : Clip.none,
      decoration: BoxDecoration(
        color: gradient == null ? (color ?? m.panel) : null,
        gradient: gradient,
        borderRadius: r,
        border: gradient == null ? Border.all(color: m.border) : null,
      ),
      child: Material(
        type: MaterialType.transparency,
        child: InkWell(
          borderRadius: r,
          onTap: onTap,
          child: Padding(padding: padding, child: child),
        ),
      ),
    );
  }
}

/// Icon inside a tinted rounded square (Stash / Loon list style).
class IconBadge extends StatelessWidget {
  const IconBadge(
    this.icon, {
    super.key,
    this.color,
    this.size = 36,
    this.filled = false,
  });
  final IconData icon;
  final Color? color;
  final double size;
  final bool filled;

  @override
  Widget build(BuildContext context) {
    final c = color ?? Theme.of(context).colorScheme.primary;
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: filled ? null : c.withValues(alpha: 0.14),
        gradient: filled ? Mimo.of(context).accent : null,
        borderRadius: BorderRadius.circular(size * 0.32),
      ),
      child: Icon(icon, size: size * 0.55, color: filled ? Colors.white : c),
    );
  }
}

/// Brand mark using the app icon.
class LogoMark extends StatelessWidget {
  const LogoMark({super.key, this.size = 36});

  final double size;
  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    decoration: BoxDecoration(
      borderRadius: BorderRadius.circular(size * 0.225),
      boxShadow: [
        BoxShadow(
          color: Mimo.violet.withValues(alpha: 0.35),
          blurRadius: size * 0.4,
          offset: Offset(0, size * 0.1),
        ),
      ],
    ),
    child: Image.asset(
      // Use the same prefiltered artwork as the macOS icon. Keep at least
      // 2x the physical resolution and share it across all small marks.
      size * MediaQuery.devicePixelRatioOf(context) <= 128
          ? 'assets/icon/icon_256.png'
          : 'assets/icon/icon_1024.png',
      width: size,
      height: size,
      filterQuality: FilterQuality.medium,
    ),
  );
}

/// Brand wordmark with gradient fill.
class GradientText extends StatelessWidget {
  const GradientText(this.text, {super.key, this.style});
  final String text;
  final TextStyle? style;
  @override
  Widget build(BuildContext context) => ShaderMask(
    blendMode: BlendMode.srcIn,
    shaderCallback: (r) => Mimo.of(context).accent.createShader(r),
    child: Text(text, style: style),
  );
}

class StatusDot extends StatelessWidget {
  const StatusDot({super.key, required this.on, this.size = 8});
  final bool on;
  final double size;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final c = on ? m.good : m.muted;
    return Container(
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: c,
        shape: BoxShape.circle,
        boxShadow: on
            ? [BoxShadow(color: c.withValues(alpha: 0.6), blurRadius: size)]
            : null,
      ),
    );
  }
}

/// Delay as a coloured pill: -1 = timeout, null = not tested.
class DelayPill extends StatelessWidget {
  const DelayPill(this.ms, {super.key, this.testing = false, this.onTap});
  final int? ms;
  final bool testing;
  final VoidCallback? onTap;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final c = m.delay(ms);
    final Widget label = testing
        ? SizedBox.square(
            dimension: 10,
            child: CircularProgressIndicator(strokeWidth: 1.6, color: m.muted),
          )
        : ms == null
        ? Icon(Icons.bolt, size: 13, color: m.muted)
        : Text(
            ms! < 0 ? tr('超时') : '$ms',
            style: TextStyle(
              fontSize: 11.5,
              fontWeight: FontWeight.w700,
              color: c,
              height: 1.1,
            ),
          );
    return InkWell(
      borderRadius: BorderRadius.circular(8),
      onTap: onTap,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 3),
        decoration: BoxDecoration(
          color: c.withValues(alpha: 0.13),
          borderRadius: BorderRadius.circular(8),
        ),
        child: label,
      ),
    );
  }
}

/// The connect button: a glowing orb, gradient when connected, a spinning
/// arc while starting or stopping.
class PowerOrb extends StatefulWidget {
  const PowerOrb({
    super.key,
    required this.on,
    required this.busy,
    required this.onTap,
    this.size = 120,
  });
  final bool on, busy;
  final VoidCallback? onTap;
  final double size;
  @override
  State<PowerOrb> createState() => _PowerOrbState();
}

class _PowerOrbState extends State<PowerOrb>
    with SingleTickerProviderStateMixin {
  /// How far round the arc is, 0 to 1; once round takes 2.4 s.
  final _spin = ValueNotifier<double>(0);
  late final _ticker = AmbientTicker(
    this,
    (dt) => _spin.value = (_spin.value + dt / 2.4) % 1,
  );
  bool _enabled = false;

  /// Turning on or off.
  static const _change = Duration(milliseconds: 350);

  @override
  void initState() {
    super.initState();
    ambientMotionEnabled.addListener(_sync);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _enabled = TickerMode.valuesOf(context).enabled;
    _sync();
  }

  @override
  void didUpdateWidget(PowerOrb old) {
    super.didUpdateWidget(old);
    _sync();
  }

  /// Spins while working (progress, even in light mode) and glows while
  /// connected (ambient).
  void _sync() => _ticker.run(
    smooth: _enabled && motionAllowed && widget.busy,
    ambient: _enabled && ambientMotion && widget.on,
  );

  @override
  void dispose() {
    ambientMotionEnabled.removeListener(_sync);
    _ticker.dispose();
    _spin.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final s = widget.size;
    return SizedBox.square(
      dimension: s,
      // The ring and glow animate continuously. Keep their repaint local
      // and reuse the interactive subtree between ticks.
      child: RepaintBoundary(
        child: AnimatedBuilder(
          animation: _spin,
          // Rebuilt with every tick, it would start its transition again and
          // so animate at every frame.
          child: AnimatedContainer(
            curve: Curves.easeOutCubic,
            duration: _change,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              gradient: widget.on ? m.accent : null,
              color: widget.on ? null : m.panelHigh,
              border: widget.on
                  ? null
                  : Border.all(color: m.border, width: 1.5),
            ),
            child: Material(
              type: MaterialType.transparency,
              shape: const CircleBorder(),
              clipBehavior: Clip.antiAlias,
              child: InkWell(
                onTap: widget.onTap,
                child: Icon(
                  Icons.power_settings_new_rounded,
                  size: s * 0.3,
                  color: widget.on ? Colors.white : m.muted,
                ),
              ),
            ),
          ),
          builder: (context, button) => CustomPaint(
            painter: _OrbRing(
              t: _spin.value,
              on: widget.on,
              busy: widget.busy,
              m: m,
            ),
            child: Center(
              child: SizedBox.square(
                dimension: s * 0.7,
                child: Stack(
                  fit: StackFit.expand,
                  children: [
                    AnimatedOpacity(
                      opacity: widget.on ? 1 : 0,
                      curve: Curves.easeOutCubic,
                      duration: _change,
                      child: DecoratedBox(
                        decoration: BoxDecoration(
                          shape: BoxShape.circle,
                          boxShadow: [
                            BoxShadow(
                              color: Mimo.violet.withValues(
                                alpha:
                                    0.45 +
                                    0.15 * math.sin(_spin.value * 2 * math.pi),
                              ),
                              blurRadius: s * 0.28,
                              spreadRadius: s * 0.02,
                            ),
                          ],
                        ),
                      ),
                    ),
                    button!,
                  ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _OrbRing extends CustomPainter {
  _OrbRing({
    required this.t,
    required this.on,
    required this.busy,
    required this.m,
  });
  final double t;
  final bool on, busy;
  final Mimo m;

  @override
  void paint(Canvas canvas, Size size) {
    final c = size.center(Offset.zero);
    final r = size.width / 2 - 3;
    canvas.drawCircle(
      c,
      r,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.5
        ..color = (on ? Mimo.violet : m.border).withValues(
          alpha: on ? 0.35 : 1,
        ),
    );
    if (busy || on) {
      final rect = Rect.fromCircle(center: c, radius: r);
      final p = Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = busy ? 3 : 2
        ..strokeCap = StrokeCap.round
        ..shader = SweepGradient(
          colors: [const Color(0x00FFFFFF), Mimo.cyan, Mimo.violet],
          transform: GradientRotation(t * 2 * math.pi),
        ).createShader(rect);
      canvas.drawArc(rect, t * 2 * math.pi, busy ? 2.2 : 1.2, false, p);
    }
  }

  @override
  bool shouldRepaint(covariant _OrbRing old) => true;
}

/// Smooth upload / download area chart.
class RateChart extends StatelessWidget {
  const RateChart(
    this.samples, {
    super.key,
    this.height = 120,
    this.showGrid = true,
    this.onAccent = false,
  });
  final List<RateSample> samples;
  final double height;
  final bool showGrid;

  /// Drawn on the accent gradient: white lines.
  final bool onAccent;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return SizedBox(
      height: height,
      width: double.infinity,
      child: CustomPaint(
        painter: _RatePainter(List.of(samples), m, showGrid, onAccent),
      ),
    );
  }
}

class _RatePainter extends CustomPainter {
  _RatePainter(this.samples, this.m, this.grid, this.onAccent);
  final List<RateSample> samples;
  final Mimo m;
  final bool grid, onAccent;

  @override
  void paint(Canvas canvas, Size size) {
    if (grid) {
      final gp = Paint()
        ..color = m.border
        ..strokeWidth = 1;
      for (var i = 1; i <= 3; i++) {
        final y = size.height * i / 4;
        for (var x = 0.0; x < size.width; x += 8) {
          canvas.drawLine(Offset(x, y), Offset(x + 3, y), gp);
        }
      }
    }
    if (samples.length < 2) return;
    final peak =
        math.max(
          1024,
          samples.fold<int>(0, (v, t) => math.max(v, math.max(t.up, t.down))),
        ) *
        1.15;
    Path curve(int Function(RateSample) v) {
      final pts = [
        for (var i = 0; i < samples.length; i++)
          Offset(
            size.width * (i + 60 - samples.length) / 59,
            size.height - size.height * v(samples[i]) / peak,
          ),
      ];
      final path = Path()..moveTo(pts.first.dx, pts.first.dy);
      for (var i = 1; i < pts.length; i++) {
        final a = pts[i - 1], b = pts[i];
        final mx = (a.dx + b.dx) / 2;
        path.cubicTo(mx, a.dy, mx, b.dy, b.dx, b.dy);
      }
      return path;
    }

    void draw(int Function(RateSample) v, Color c) {
      final line = curve(v);
      final first = size.width * (60 - samples.length) / 59;
      final area = Path.from(line)
        ..lineTo(size.width, size.height)
        ..lineTo(first, size.height)
        ..close();
      canvas.drawPath(
        area,
        Paint()
          ..shader = LinearGradient(
            begin: Alignment.topCenter,
            end: Alignment.bottomCenter,
            colors: [c.withValues(alpha: 0.35), c.withValues(alpha: 0)],
          ).createShader(Offset.zero & size),
      );
      canvas.drawPath(
        line,
        Paint()
          ..color = c
          ..style = PaintingStyle.stroke
          ..strokeWidth = 2.2
          ..strokeCap = StrokeCap.round,
      );
    }

    draw((t) => t.down, onAccent ? Colors.white : Mimo.violet);
    draw((t) => t.up, onAccent ? const Color(0xFFA5F3FC) : Mimo.cyan);
  }

  @override
  bool shouldRepaint(covariant _RatePainter old) => true;
}

/// The small muted caption over a rounded group.
class GroupCaption extends StatelessWidget {
  const GroupCaption(
    this.title, {
    super.key,
    this.trailing,
    this.help,
    this.mihomoOnly = false,
  });
  final String title;
  final String? help;
  final bool mihomoOnly;
  final Widget? trailing;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.fromLTRB(6, 4, 6, 8),
    child: Row(
      children: [
        Expanded(
          child: SettingTitle(
            title.toUpperCase(),
            help: help,
            mihomoOnly: mihomoOnly,
            style: TextStyle(
              fontSize: 12,
              fontWeight: FontWeight.w700,
              letterSpacing: 0.6,
              color: Mimo.of(context).muted,
            ),
          ),
        ),
        ?trailing,
      ],
    ),
  );
}

/// iOS-style inset group (Stash): a title above one rounded panel whose
/// children are separated by hairlines.
class SettingsGroup extends StatelessWidget {
  const SettingsGroup({
    super.key,
    this.title,
    this.help,
    this.mihomoOnly = false,
    required this.children,
    this.margin = const EdgeInsets.fromLTRB(16, 0, 16, 16),
  });
  final String? title, help;
  final bool mihomoOnly;
  final List<Widget> children;
  final EdgeInsetsGeometry margin;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final items = <Widget>[];
    for (var i = 0; i < children.length; i++) {
      if (i > 0) items.add(Divider(height: 1, indent: 56, color: m.border));
      items.add(children[i]);
    }
    return Padding(
      padding: margin,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          if (title != null)
            GroupCaption(title!, help: help, mihomoOnly: mihomoOnly),
          Container(
            decoration: BoxDecoration(
              color: m.panel,
              borderRadius: BorderRadius.circular(kRadius),
              border: Border.all(color: m.border),
            ),
            clipBehavior: Clip.antiAlias,
            child: Material(
              type: MaterialType.transparency,
              child: Column(children: items),
            ),
          ),
        ],
      ),
    );
  }
}

/// The name of a setting, marked when it only concerns the mihomo engine, with
/// a small ? that explains it.
class SettingTitle extends StatelessWidget {
  const SettingTitle(
    this.label, {
    super.key,
    this.help,
    this.mihomoOnly = false,
    this.style,
  });
  final String label;
  final String? help;
  final bool mihomoOnly;
  final TextStyle? style;

  @override
  Widget build(BuildContext context) => Row(
    children: [
      Flexible(child: Text(label, style: style)),
      if (mihomoOnly) ...[
        const SizedBox(width: 6),
        Tag('mihomo', color: Mimo.violet),
      ],
      if (help case final help?)
        HelpButton(label, help, mihomoOnly: mihomoOnly),
    ],
  );
}

/// The small ? beside a setting: what it does and where it applies.
class HelpButton extends StatelessWidget {
  const HelpButton(this.title, this.text, {super.key, this.mihomoOnly = false});
  final String title, text;
  final bool mihomoOnly;

  @override
  Widget build(BuildContext context) => Tooltip(
    message: tr('这个设置是什么？'),
    child: InkResponse(
      radius: 18,
      onTap: () => showDialog<void>(
        context: context,
        builder: (context) => AlertDialog(
          scrollable: true,
          title: SettingTitle(title, mihomoOnly: mihomoOnly),
          content: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 420),
            child: Text(
              [
                text,
                if (mihomoOnly) tr('只对 mihomo 内核有效，用 Xray 内核连接的节点不受影响。'),
              ].join('\n\n'),
              style: const TextStyle(height: 1.6),
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context),
              child: Text(tr('知道了')),
            ),
          ],
        ),
      ),
      child: Padding(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
        child: Icon(
          Icons.help_outline_rounded,
          size: 17,
          color: Mimo.of(context).muted,
        ),
      ),
    ),
  );
}

/// Large page title with optional subtitle and actions (mobile pages and
/// the desktop content header).
class PageHeader extends StatelessWidget {
  const PageHeader(
    this.title, {
    super.key,
    this.subtitle,
    this.actions = const [],
    this.padding = const EdgeInsets.fromLTRB(20, 16, 12, 8),
  });
  final String title;
  final String? subtitle;
  final List<Widget> actions;
  final EdgeInsetsGeometry padding;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    return Padding(
      padding: padding,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.center,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  style: t.textTheme.headlineMedium?.copyWith(fontSize: 28),
                ),
                if (subtitle != null) ...[
                  const SizedBox(height: 2),
                  Text(
                    subtitle!,
                    style: TextStyle(
                      color: Mimo.of(context).muted,
                      fontSize: 13,
                    ),
                  ),
                ],
              ],
            ),
          ),
          ...actions,
        ],
      ),
    );
  }
}

/// Small key / value metric used on dashboards.
class Metric extends StatelessWidget {
  const Metric({
    super.key,
    required this.icon,
    required this.label,
    required this.value,
    this.color,
  });
  final IconData icon;
  final String label, value;
  final Color? color;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Row(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(icon, size: 15, color: color ?? m.muted),
        const SizedBox(width: 5),
        Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          mainAxisSize: MainAxisSize.min,
          children: [
            Text(
              value,
              style: const TextStyle(
                fontWeight: FontWeight.w700,
                fontSize: 15,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
            Text(label, style: TextStyle(color: m.muted, fontSize: 11)),
          ],
        ),
      ],
    );
  }
}

/// A popup menu row: an icon and a title.
PopupMenuItem<T> menuEntry<T>(
  T value,
  IconData icon,
  String title, {
  Key? key,
  Color? color,
}) => PopupMenuItem(
  key: key,
  value: value,
  child: ListTile(
    dense: true,
    contentPadding: EdgeInsets.zero,
    leading: Icon(icon, size: 18, color: color),
    title: Text(title, style: TextStyle(color: color)),
  ),
);
