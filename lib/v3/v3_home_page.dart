// The home page in MimoX's own look (restored from 1.0.x): one compact
// card, the dashboard, or the globe. Every number is read from the
// V3Controller; every action is one of its commands.

import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtBytes, fmtRate;
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_controller.dart';
import 'v3_compact.dart';
import 'v3_earth_page.dart';
import 'v3_home_model.dart';
import 'v3_home_widgets.dart';
import 'v3_session_details.dart';
import 'v3_ui_prefs.dart';
import 'v3_widgets.dart' show v3StatusLabel;

/// Wide windows (desktop, tablets in landscape) get the sidebar layout.
bool isWideLayout(BuildContext context) =>
    MediaQuery.sizeOf(context).width >= 900;

class V3HomePage extends StatelessWidget {
  const V3HomePage({
    super.key,
    required this.c,
    required this.prefs,
    this.banners = const [],
    this.onOpenConnections,
  });

  final V3Controller c;
  final V3UiPrefs prefs;

  /// Shown above the home (the migration offer).
  final List<Widget> banners;
  final VoidCallback? onOpenConnections;

  @override
  Widget build(BuildContext context) {
    final view = prefs.homeView;
    final Widget page = switch (view) {
      V3HomeView.earth => V3EarthPage(
        c: c,
        onBack: () => prefs.homeView = prefs.panelView,
      ),
      V3HomeView.simple => _CompactHome(c: c, prefs: prefs, banners: banners),
      V3HomeView.pro =>
        isWideLayout(context)
            ? _Desktop(
                c: c,
                prefs: prefs,
                banners: banners,
                onOpenConnections: onOpenConnections,
              )
            : _Phone(
                c: c,
                prefs: prefs,
                banners: banners,
                onOpenConnections: onOpenConnections,
              ),
    };
    // A new view turns the home over like a card.
    return AnimatedSwitcher(
      duration: const Duration(milliseconds: 620),
      switchInCurve: Curves.easeOutCubic,
      switchOutCurve: Curves.easeInCubic,
      transitionBuilder: (child, a) => _CardFlip(animation: a, child: child),
      layoutBuilder: (current, previous) =>
          Stack(fit: StackFit.expand, children: [...previous, ?current]),
      child: KeyedSubtree(
        key: ValueKey(
          view == V3HomeView.earth ? 'earth' : 'panel/${view.name}',
        ),
        child: page,
      ),
    );
  }
}

/// Turns about the vertical axis: the outgoing side rotates away to edge-on,
/// then the incoming one carries on the turn from the other edge.
class _CardFlip extends StatelessWidget {
  const _CardFlip({required this.animation, required this.child});
  final Animation<double> animation;
  final Widget child;

  @override
  Widget build(BuildContext context) => AnimatedBuilder(
    animation: animation,
    child: child,
    builder: (context, child) {
      final t = animation.value;
      // Hidden past edge-on; each side shows only its own half of the turn.
      if (t < 0.5) return const SizedBox.shrink();
      final leaving = animation.status == AnimationStatus.reverse;
      final angle = (1 - t) * math.pi * (leaving ? 1 : -1);
      return Transform(
        alignment: Alignment.center,
        transform: Matrix4.identity()
          ..setEntry(3, 2, 0.0012)
          ..rotateY(angle),
        child: child,
      );
    },
  );
}

/// Simple, dashboard or globe; a menu on the home's header.
class V3HomeViewMenu extends StatelessWidget {
  const V3HomeViewMenu(this.prefs, {super.key, this.onDark = false});
  final V3UiPrefs prefs;
  final bool onDark;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return PopupMenuButton<V3HomeView>(
      key: const Key('v3-home-view'),
      tooltip: tr('首页视图'),
      initialValue: prefs.homeView,
      onSelected: (v) => prefs.homeView = v,
      icon: Icon(
        Icons.dashboard_customize_outlined,
        color: onDark ? Colors.white70 : m.muted,
      ),
      itemBuilder: (context) => [
        for (final (v, icon, label) in [
          (V3HomeView.simple, Icons.crop_square_rounded, tr('简洁')),
          (V3HomeView.pro, Icons.space_dashboard_outlined, tr('专业仪表盘')),
          (V3HomeView.earth, Icons.public_rounded, tr('3D 地球')),
        ])
          PopupMenuItem(
            key: Key('v3-view-${v.name}'),
            value: v,
            child: Row(
              children: [
                Icon(icon, size: 18),
                const SizedBox(width: 10),
                Text(label),
              ],
            ),
          ),
      ],
    );
  }
}

// ---------------------------------------------------------------- simple

/// One card in the middle: the switch, the node, the rule mode, the
/// takeover and the speed.
Widget miniHome(V3Controller c, V3UiPrefs prefs) => Material(
  child: ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final pad = MediaQuery.paddingOf(context);
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final h = _miniKey.currentContext?.size?.height;
        if (h != null) {
          compactWindowSize.value = Size(
            compactCardWidth + 24,
            (pad.vertical + h + 24).ceilToDouble(),
          );
        }
      });
      return SafeArea(
        child: _CompactHome(c: c, prefs: prefs, banners: const [], mini: true),
      );
    },
  ),
);
final _miniKey = GlobalKey();

class _CompactHome extends StatelessWidget {
  final bool mini;
  const _CompactHome({
    this.mini = false,
    required this.c,
    required this.prefs,
    required this.banners,
  });
  final V3Controller c;
  final V3UiPrefs prefs;
  final List<Widget> banners;

  static const _cardWidth = 360.0;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(12),
        child: SizedBox(
          width: _cardWidth,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (!mini) ...[
                ...banners,
                Row(
                  children: [
                    Expanded(
                      child: Align(
                        alignment: Alignment.centerLeft,
                        child: V3ProfileChip(c),
                      ),
                    ),
                    V3HomeViewMenu(prefs),
                  ],
                ),
                const SizedBox(height: 8),
              ],
              Container(
                key: mini ? _miniKey : const Key('v3-compact-card'),
                padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
                decoration: BoxDecoration(
                  color: m.panel,
                  borderRadius: BorderRadius.circular(22),
                  border: Border.all(color: m.border),
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Row(
                      children: [
                        PowerOrb(
                          key: const Key('v3-power'),
                          on: on,
                          busy: c.working,
                          onTap: c.togglePower,
                          size: 64,
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              Row(
                                children: [
                                  if (mini)
                                    IconButton(
                                      onPressed: () =>
                                          expandCompactRequest.value++,
                                      tooltip: tr('展开'),
                                      visualDensity: VisualDensity.compact,
                                      icon: const Icon(
                                        Icons.open_in_full,
                                        size: 16,
                                      ),
                                    ),
                                  StatusDot(on: on),
                                  const SizedBox(width: 6),
                                  Text(
                                    _statusText(c),
                                    style: const TextStyle(
                                      fontSize: 15,
                                      fontWeight: FontWeight.w800,
                                    ),
                                  ),
                                ],
                              ),
                              const SizedBox(height: 6),
                              _NodeButton(c),
                            ],
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 10),
                    V3ModeSwitch(c, height: 34, radius: 12, fontSize: 12.5),
                    if (V3TakeoverModes.available(c)) ...[
                      const SizedBox(height: 8),
                      V3TakeoverModes(c, dense: true),
                    ],
                    const SizedBox(height: 10),
                    _SpeedStrip(c),
                  ],
                ),
              ),
              if (!mini && !c.hasRunnableProfile) ...[
                const SizedBox(height: 12),
                Text(
                  tr('先在“配置”页导入订阅或文件'),
                  textAlign: TextAlign.center,
                  style: TextStyle(color: m.muted, fontSize: 12),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

String _statusText(V3Controller c) {
  if (c.working) return tr('正在处理…');
  final status = c.sessionSnapshot?.status ?? 'Idle';
  return v3StatusLabel(status);
}

class _NodeButton extends StatelessWidget {
  const _NodeButton(this.c);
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
        onTap: c.primaryGroup == null
            ? null
            : () => showV3NodePicker(context, c),
        child: Padding(
          padding: const EdgeInsets.fromLTRB(12, 7, 8, 7),
          child: Row(
            children: [
              Expanded(
                child: Text(
                  leaf ?? (c.running ? '-' : tr('连接后显示')),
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
                  testing: c.testing.contains(leaf),
                  onTap: c.allows('session.delay')
                      ? () => c.testDelay(leaf)
                      : null,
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

class _SpeedStrip extends StatelessWidget {
  const _SpeedStrip(this.c);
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
            fmtRate(c.trafficSnapshot?.upBytes ?? 0),
          ),
          rate(
            Icons.arrow_downward_rounded,
            Mimo.violet,
            fmtRate(c.trafficSnapshot?.downBytes ?? 0),
          ),
          rate(
            Icons.swap_vert_rounded,
            m.good,
            '${c.connectionsSnapshot?.connections.length ?? 0}',
          ),
        ],
      ),
    );
  }
}

// ---------------------------------------------------------------- pro, phone

class _Phone extends StatelessWidget {
  const _Phone({
    required this.c,
    required this.prefs,
    required this.banners,
    this.onOpenConnections,
  });
  final V3Controller c;
  final V3UiPrefs prefs;
  final List<Widget> banners;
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
          ...banners,
          if (_HealthAlert.wanted(c)) ...[
            _HealthAlert(c),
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
          _Titled(tr('会话详情'), V3SessionDetails(c)),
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
                      _statusText(c),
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
                          fmtRate(c.trafficSnapshot?.upBytes ?? 0),
                          tr('上传'),
                          on,
                        ),
                        const SizedBox(width: 22),
                        _Rate(
                          Icons.arrow_downward_rounded,
                          fmtRate(c.trafficSnapshot?.downBytes ?? 0),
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
              c.trafficHistory,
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

// ---------------------------------------------------------------- pro, desktop

class _Desktop extends StatelessWidget {
  const _Desktop({
    required this.c,
    required this.prefs,
    required this.banners,
    this.onOpenConnections,
  });
  final V3Controller c;
  final V3UiPrefs prefs;
  final List<Widget> banners;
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
          ...banners,
          if (_HealthAlert.wanted(c)) ...[
            _HealthAlert(c),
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
                    child: _Titled(tr('出站模式'), V3ModeSwitch(c)),
                  ),
                  if (V3TakeoverModes.available(c))
                    SizedBox(
                      width: w,
                      child: _Titled(
                        tr('接管方式'),
                        Panel(child: V3TakeoverModes(c)),
                      ),
                    ),
                  SizedBox(width: w, child: _Titled(tr('出口'), V3ExitTile(c))),
                ],
              );
            },
          ),
          const SizedBox(height: 24),
          _Titled(tr('会话详情'), V3SessionDetails(c)),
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

class _Titled extends StatelessWidget {
  const _Titled(this.title, this.child);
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
    final port =
        c.sessionSnapshot?.active?.mixedPort ?? c.managedSettings['mixedPort'];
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
                _statusText(c),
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
          if (port != null) ...[
            const SizedBox(height: 4),
            Text(
              tr('本地端口 {0}', [port]),
              style: TextStyle(color: m.muted, fontSize: 12),
            ),
          ],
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
                fmtRate(c.trafficSnapshot?.upBytes ?? 0),
                Mimo.cyan,
              ),
              const SizedBox(width: 40),
              big(
                tr('下载'),
                fmtRate(c.trafficSnapshot?.downBytes ?? 0),
                Mimo.violet,
              ),
            ],
          ),
          const SizedBox(height: 16),
          RateChart(c.trafficHistory, height: 150),
        ],
      ),
    );
  }
}

/// Degraded, recovering, a fault, or a system proxy changed behind MimoX's
/// back: said at the top, with a re-check and, for the proxy, the repair.
class _HealthAlert extends StatelessWidget {
  const _HealthAlert(this.c);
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
                      ? tr('另一个程序修改了系统代理，MimoX 没有覆盖它。')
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
              child: Text(tr('恢复原代理')),
            ),
        ],
      ),
    );
  }
}

// ---------------------------------------------------------------- pro stats

/// The advanced half of the dashboard, in the spirit of Surge / Loon:
/// running time, connections, traffic and peaks, the mode, the core, every
/// group's choice and the connections moving the most data.
class V3ProStats extends StatelessWidget {
  const V3ProStats({
    super.key,
    required this.c,
    this.columns = 2,
    this.onOpenConnections,
  });
  final V3Controller c;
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
        key: const Key('v3-pro-stats'),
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
    final hist = c.trafficHistory;
    final peakUp = hist.isEmpty ? 0 : hist.map((t) => t.up).reduce(math.max);
    final peakDown = hist.isEmpty
        ? 0
        : hist.map((t) => t.down).reduce(math.max);
    final conns = c.connectionsSnapshot?.connections ?? const [];
    final tcp = conns.where((x) => x.network.toLowerCase() == 'tcp').length;
    final up = c.connectionsSnapshot?.uploadTotalBytes ?? 0;
    final down = c.connectionsSnapshot?.downloadTotalBytes ?? 0;
    final modeLabel = switch (c.runMode) {
      'global' => tr('全局'),
      'direct' => tr('直连'),
      _ => tr('规则'),
    };
    final xray = c.sessionSnapshot?.active?.xrayActive ?? false;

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
        c.sessionSnapshot?.systemProxy.observed == 'on' ? tr('系统代理已开启') : null,
      ),
      _Stat(
        Icons.developer_board_rounded,
        tr('内核'),
        'mihomo',
        xray ? tr('Xray 插件运行中') : tr('Xray 插件未使用'),
      ),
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
      key: const Key('v3-pro-stats'),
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
                                testing: c.testing.contains(leaf),
                                onTap: c.allows('session.delay')
                                    ? () => c.testDelay(leaf)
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
