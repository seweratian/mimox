// The home page in MimoX's own look (restored from 1.0.x): one compact
// card, the dashboard, or the globe. Every number is read from the
// AppController; every action is one of its commands.

import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../earth/earth_page.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/ui_prefs.dart';
import '../ui/theme.dart';
import 'compact_window.dart';
import 'home_compact.dart';
import 'home_desktop.dart';
import 'home_parts.dart';
import 'home_phone.dart';

class HomePage extends StatelessWidget {
  const HomePage({
    super.key,
    required this.c,
    required this.prefs,
    this.onOpenConnections,
  });

  final AppController c;
  final UiPrefs prefs;

  final VoidCallback? onOpenConnections;

  @override
  Widget build(BuildContext context) {
    final view = prefs.homeView;
    final Widget page = switch (view) {
      HomeView.earth => EarthPage(
        c: c,
        onBack: () => prefs.homeView = prefs.panelView,
      ),
      HomeView.simple => CompactHome(c: c, prefs: prefs),
      HomeView.pro =>
        isWideLayout(context)
            ? DesktopHome(
                c: c,
                prefs: prefs,
                onOpenConnections: onOpenConnections,
              )
            : PhoneHome(
                c: c,
                prefs: prefs,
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
        key: ValueKey(view == HomeView.earth ? 'earth' : 'panel/${view.name}'),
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
class HomeViewMenu extends StatelessWidget {
  const HomeViewMenu(this.prefs, {super.key, this.onDark = false});
  final UiPrefs prefs;
  final bool onDark;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return PopupMenuButton<HomeView>(
      key: const Key('home-view'),
      tooltip: tr('首页视图'),
      initialValue: prefs.homeView,
      onSelected: (v) => prefs.homeView = v,
      icon: Icon(
        Icons.dashboard_customize_outlined,
        color: onDark ? Colors.white70 : m.muted,
      ),
      itemBuilder: (context) => [
        for (final (v, icon, label) in [
          (HomeView.simple, Icons.crop_square_rounded, tr('简洁')),
          (HomeView.pro, Icons.space_dashboard_outlined, tr('专业仪表盘')),
          (HomeView.earth, Icons.public_rounded, tr('3D 地球')),
        ])
          PopupMenuItem(
            key: Key('view-${v.name}'),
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
Widget miniHome(AppController c, UiPrefs prefs) => Material(
  child: ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final pad = MediaQuery.paddingOf(context);
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final h = miniKey.currentContext?.size?.height;
        if (h != null) {
          compactWindowSize.value = Size(
            compactCardWidth + 24,
            (pad.vertical + h + 24).ceilToDouble(),
          );
        }
      });
      return SafeArea(
        child: CompactHome(c: c, prefs: prefs, mini: true),
      );
    },
  ),
);
