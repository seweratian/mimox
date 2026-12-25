// MimoX's own shell (restored from 1.0.x) around one V3Controller. Desktop:
// a sidebar with the brand, the navigation and a live status card. Phones:
// large-title pages over a floating tab bar (Loon / Stash feel); on their
// side, or in a mid-sized window, a slim rail.

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show snack;
import '../ui/desktop_frame.dart' show captionOverDark;
import '../ui/desktop_visibility.dart';
import '../ui/widgets.dart';
import 'v3_connections_page.dart';
import 'v3_controller.dart';
import 'home_parts.dart';
import 'v3_home_page.dart';
import 'v3_profiles_page.dart';
import 'v3_proxies_page.dart';
import 'v3_remote_ui.dart';
import 'v3_settings_page.dart';
import 'v3_ui_prefs.dart';
import 'v3_widgets.dart';
import 'home_navigation.dart';

/// A phone on its side, or a mid-sized window: too short or too wide for a
/// bottom tab bar. The shell uses a slim rail instead.
bool isLandscapePhone(BuildContext context) {
  final sz = MediaQuery.sizeOf(context);
  return !isWideLayout(context) && (sz.width > sz.height || sz.width >= 560);
}

/// The workbench pages around one [V3Controller].
class V3Workbench extends StatefulWidget {
  const V3Workbench({
    super.key,
    required this.controller,
    this.showCloseToTray = false,
    this.onCloseToTrayChanged,
    this.remoteTargets,
    this.prefs,
  });

  /// This device's controller, or a router's ([V3Controller.remote]).
  final V3Controller controller;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  /// Saved routers. The target switcher appears only while there is one.
  final V3RemoteTargets? remoteTargets;

  /// Theme, palette and home view; in memory when not given.
  final V3UiPrefs? prefs;

  @override
  State<V3Workbench> createState() => _V3WorkbenchState();
}

class _V3WorkbenchState extends State<V3Workbench> {
  var _page = HomeTab.home;

  /// +1 when the new tab is below / right of the old one, -1 otherwise:
  /// pages slide in from the side the user moved towards.
  int _dir = 1;

  late final V3UiPrefs _ownPrefs = V3UiPrefs();
  V3UiPrefs get _prefs => widget.prefs ?? _ownPrefs;

  @override
  void initState() {
    super.initState();
    _syncTelemetry();
    _listenNotices();
    _followCatalog();
  }

  late int _catalog;
  void _followCatalog() {
    _catalog = widget.controller.catalogReplacements;
    widget.controller.addListener(_closeReplaced);
  }

  /// Closes what is open over a catalog another client replaced: it would
  /// act on IDs that may name something else now.
  void _closeReplaced() {
    if (_catalog == widget.controller.catalogReplacements) return;
    _catalog = widget.controller.catalogReplacements;
    Navigator.of(context).popUntil((route) => route.isFirst);
  }

  StreamSubscription<String>? _notices;
  void _listenNotices() {
    unawaited(_notices?.cancel());
    _notices = widget.controller.notices.listen((text) {
      if (mounted) snack(context, text);
    });
  }

  @override
  void didUpdateWidget(covariant V3Workbench oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!identical(oldWidget.controller, widget.controller)) {
      oldWidget.controller.telemetry.watch(traffic: false, connections: false);
      oldWidget.controller.removeListener(_closeReplaced);
      _syncTelemetry();
      _listenNotices();
      _followCatalog();
    }
  }

  @override
  void dispose() {
    widget.controller.telemetry.watch(traffic: false, connections: false);
    widget.controller.removeListener(_closeReplaced);
    unawaited(_notices?.cancel());
    _ownPrefs.dispose();
    super.dispose();
  }

  void _syncTelemetry() {
    widget.controller.telemetry.watch(
      traffic: _page == HomeTab.home || _page == HomeTab.connections,
      connections: _page == HomeTab.home || _page == HomeTab.connections,
    );
  }

  void _selectPage(HomeTab tab) {
    if (_page == tab) return;
    setState(() {
      _dir = tab.index > _page.index ? 1 : -1;
      _page = tab;
    });
    _syncTelemetry();
  }

  /// The pages the interface mode shows, as 1.0.x: the globe with proxies,
  /// profiles and settings; 标准 the simple home and the same three; 高级
  /// the dashboard and every page, connections included.
  List<HomeDestination> _dests(V3HomeView mode) => [
    mode == V3HomeView.earth
        ? HomeDestination(
            tr('地球'),
            Icons.public_outlined,
            Icons.public,
            const Key('v3-nav-overview'),
            header: false,
            tab: HomeTab.home,
          )
        : HomeDestination(
            tr('总览'),
            Icons.space_dashboard_outlined,
            Icons.space_dashboard,
            const Key('v3-nav-overview'),
            header: false,
            tab: HomeTab.home,
          ),
    HomeDestination(
      tr('代理'),
      Icons.hub_outlined,
      Icons.hub,
      const Key('v3-nav-proxies'),
      tab: HomeTab.proxies,
    ),
    HomeDestination(
      tr('配置'),
      Icons.layers_outlined,
      Icons.layers,
      const Key('v3-nav-profiles'),
      tab: HomeTab.profiles,
    ),
    if (mode == V3HomeView.pro)
      HomeDestination(
        tr('连接'),
        Icons.swap_vert_outlined,
        Icons.swap_vert,
        const Key('v3-nav-connections'),
        tab: HomeTab.connections,
      ),
    HomeDestination(
      tr('设置'),
      Icons.settings_outlined,
      Icons.settings,
      const Key('v3-nav-settings'),
      tab: HomeTab.settings,
    ),
  ];

  Widget _pageBody(HomeTab tab, V3Controller c) => switch (tab) {
    HomeTab.home => V3HomePage(
      c: c,
      prefs: _prefs,
      onOpenConnections: () => _selectPage(HomeTab.connections),
    ),
    HomeTab.proxies => V3ProxiesPage(
      c,
      prefs: _prefs,
      onOpenProfiles: () => _selectPage(HomeTab.profiles),
    ),
    HomeTab.profiles => V3ProfilesPage(c),
    HomeTab.connections => V3ConnectionsPage(c),
    HomeTab.settings => V3SettingsPage(
      c,
      showCloseToTray: widget.showCloseToTray,
      onCloseToTrayChanged: widget.onCloseToTrayChanged,
      remoteTargets: widget.remoteTargets,
      prefs: _prefs,
    ),
  };

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: Listenable.merge([widget.controller, _prefs]),
    builder: (context, _) => _build(context),
  );

  Widget _build(BuildContext context) {
    final c = widget.controller;
    final earth = _prefs.homeView == V3HomeView.earth;
    final wide = isWideLayout(context);
    final rail = isLandscapePhone(context);
    final dests = _dests(_prefs.homeView);
    // A page the new mode hides (connections) falls back to the home.
    final page = dests.indexWhere((d) => d.tab == _page);
    final index = page < 0 ? 0 : page;
    final targets = widget.remoteTargets;
    final hasTargets = targets != null && targets.devices.isNotEmpty;
    final remoteDevice = c.remote ? targets?.current : null;

    // The globe runs edge to edge under the status bar, with dark chrome.
    final immersive = dests[index].tab == HomeTab.home && earth;
    final overDark = immersive && (ModalRoute.of(context)?.isCurrent ?? true);
    if (captionOverDark.value != overDark) {
      WidgetsBinding.instance.addPostFrameCallback(
        (_) => captionOverDark.value = overDark,
      );
    }

    // Each page carries its own safe area, so a page that is fading out
    // keeps its layout instead of jumping.
    Widget pageFor(int i) {
      final d = dests[i];
      Widget p = _pageBody(d.tab, c);
      if (d.header) {
        p = Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            PageHeader(
              d.label,
              padding: EdgeInsets.fromLTRB(
                wide ? 28 : 20,
                wide ? 22 : 12,
                16,
                4,
              ),
            ),
            Expanded(child: p),
          ],
        );
      }
      final imm = d.tab == HomeTab.home && earth;
      return wide || rail
          ? SafeArea(left: false, top: !imm, child: p)
          : SafeArea(top: !imm, bottom: false, child: p);
    }

    final body = Column(
      children: [
        if (hasTargets && !wide)
          SafeArea(
            bottom: false,
            child: Align(
              alignment: Alignment.centerLeft,
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 16),
                child: V3TargetSwitcher(targets),
              ),
            ),
          ),
        if (remoteDevice != null)
          V3RemoteBanner(
            device: remoteDevice,
            role: c.hello?.role,
            onBack: () => targets!.onSelect(null),
          ),
        if (c.displayError != null)
          SafeArea(bottom: false, child: V3ErrorBanner(c)),
        Expanded(
          child: Stack(
            children: [
              Positioned.fill(
                child: _TabStack(
                  current: index,
                  dir: _dir,
                  // Beside a vertical navigation the pages move up and down
                  // with it; under a bottom tab bar, sideways.
                  vertical: wide || rail,
                  // A new controller (another router), catalog, layout or
                  // set of pages starts the kept pages afresh.
                  generation:
                      '${identityHashCode(c)}/${c.catalogReplacements}/$wide/${dests.length}',
                  count: dests.length,
                  build: pageFor,
                ),
              ),
              if (c.busy)
                const Positioned(
                  top: 0,
                  left: 0,
                  right: 0,
                  child: LinearProgressIndicator(minHeight: 2),
                ),
            ],
          ),
        ),
      ],
    );

    // Earth's space colours come from the app's theme (V3UiPrefs.space).
    return Scaffold(
      body: Row(
        children: [
          // Sidebar, rail or nothing: the slot's width glides between them
          // while one fades into the other.
          NavSlot(
            mode: wide ? 2 : (rail ? 1 : 0),
            sidebar: () => HomeSidebar(
              c: c,
              dests: dests,
              index: index,
              onSelect: (i) => _selectPage(dests[i].tab),
              switcher: hasTargets
                  ? V3TargetSwitcher(targets, expanded: true)
                  : null,
            ),
            rail: () => HomeRail(
              c: c,
              dests: dests,
              index: index,
              onSelect: (i) => _selectPage(dests[i].tab),
            ),
          ),
          Expanded(child: body),
        ],
      ),
      bottomNavigationBar: AnimatedSwitcher(
        duration: const Duration(milliseconds: 380),
        switchInCurve: Curves.easeOutCubic,
        switchOutCurve: Curves.easeInCubic,
        transitionBuilder: (child, a) => SizeTransition(
          sizeFactor: a,
          alignment: Alignment.topCenter,
          child: FadeTransition(opacity: a, child: child),
        ),
        child: wide || rail
            ? const SizedBox(key: ValueKey('no-tabs'), width: double.infinity)
            : HomeTabBar(
                key: const ValueKey('tabs'),
                dests: dests,
                index: index,
                onSelect: (i) => _selectPage(dests[i].tab),
              ),
      ),
    );
  }
}

// ---------------------------------------------------------------- tab switching

/// The tab pages. A page stays alive once visited (scroll position, the
/// loaded globe); hidden ones are offstage with tickers paused. Switching
/// is a fade-through: the old page drifts away and fades out quickly, then
/// the new one glides in from the side you moved to.
class _TabStack extends StatefulWidget {
  const _TabStack({
    required this.current,
    required this.dir,
    required this.vertical,
    required this.generation,
    required this.count,
    required this.build,
  });
  final int current;
  final int dir;
  final bool vertical;

  /// Changes when the set of pages changes: the kept pages are dropped then.
  final String generation;
  final int count;
  final Widget Function(int index) build;

  @override
  State<_TabStack> createState() => _TabStackState();
}

class _TabStackState extends State<_TabStack>
    with SingleTickerProviderStateMixin {
  late final _ctl = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 300),
    value: 1,
  );
  late final _visited = <int>{widget.current};
  int? _prev;

  @override
  void didUpdateWidget(_TabStack old) {
    super.didUpdateWidget(old);
    if (old.generation != widget.generation) {
      _visited
        ..clear()
        ..add(widget.current);
      _prev = null;
      _ctl.value = 1;
    } else if (old.current != widget.current) {
      _visited.add(widget.current);
      _prev = old.current;
      _ctl.forward(from: 0);
    }
  }

  @override
  void dispose() {
    _ctl.dispose();
    super.dispose();
  }

  static const _shift = 28.0;
  static const _shiftY = 36.0;

  @override
  Widget build(BuildContext context) {
    final pages = {
      for (var i = 0; i < widget.count; i++)
        if (_visited.contains(i)) i: widget.build(i),
    };
    final shiftBy = widget.vertical ? _shiftY : _shift;
    return AnimatedBuilder(
      animation: _ctl,
      builder: (context, _) {
        final t = _ctl.value;
        final animating = _ctl.isAnimating && _prev != null;
        // Old page: gone in the first third, drifting away. New page: only
        // then, over the rest, decelerating into place.
        final outT = Curves.easeInCubic.transform((t / 0.33).clamp(0.0, 1.0));
        final inT = Curves.easeOutCubic.transform(
          ((t - 0.33) / 0.67).clamp(0.0, 1.0),
        );
        return Stack(
          fit: StackFit.expand,
          children: [
            for (final e in pages.entries)
              KeyedSubtree(
                key: ValueKey(e.key),
                child: _layer(
                  e.value,
                  current: e.key == widget.current,
                  leaving: animating && e.key == _prev,
                  opacity: e.key == widget.current
                      ? (animating ? inT : 1)
                      : 1 - outT,
                  shift: e.key == widget.current
                      ? (animating ? (1 - inT) * shiftBy * widget.dir : 0)
                      : -outT * shiftBy * 0.6 * widget.dir,
                  scale: e.key == widget.current && animating
                      ? 0.97 + 0.03 * inT
                      : 1,
                ),
              ),
          ],
        );
      },
    );
  }

  Widget _layer(
    Widget page, {
    required bool current,
    required bool leaving,
    required double opacity,
    required double shift,
    double scale = 1,
  }) {
    final shown = current || leaving;
    final v = widget.vertical;
    return Offstage(
      offstage: !shown,
      child: TickerMode(
        enabled: shown,
        child: IgnorePointer(
          ignoring: !current,
          child: Opacity(
            opacity: shown ? opacity.clamp(0.0, 1.0) : 0,
            child: Transform(
              alignment: Alignment.center,
              transform: Matrix4.translationValues(
                v ? 0 : shift,
                v ? shift : 0,
                0,
              )..scaleByDouble(scale, scale, 1, 1),
              // An offstage page otherwise holds its previous display list
              // (including GPU images) even after the Dart handles are gone.
              child: RepaintBoundary(
                child: ValueListenableBuilder<bool>(
                  valueListenable: desktopWindowHidden,
                  builder: (_, hidden, child) =>
                      Offstage(offstage: hidden || !shown, child: child),
                  child: page,
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}
