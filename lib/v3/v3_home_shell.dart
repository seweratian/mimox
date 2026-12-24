// MimoX's own shell (restored from 1.0.x) around one V3Controller. Desktop:
// a sidebar with the brand, the navigation and a live status card. Phones:
// large-title pages over a floating tab bar (Loon / Stash feel); on their
// side, or in a mid-sized window, a slim rail.

import 'dart:async';
import 'dart:ui' show ImageFilter;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtRate, snack;
import '../ui/desktop_frame.dart' show captionOverDark;
import '../ui/theme.dart';
import '../ui/desktop_visibility.dart';
import '../ui/widgets.dart';
import 'v3_connections_page.dart';
import 'v3_controller.dart';
import 'v3_home_model.dart';
import 'v3_home_page.dart';
import 'v3_profiles_page.dart';
import 'v3_proxies_page.dart';
import 'v3_remote_ui.dart';
import 'v3_settings_page.dart';
import 'v3_ui_prefs.dart';
import 'v3_widgets.dart';

/// A phone on its side, or a mid-sized window: too short or too wide for a
/// bottom tab bar. The shell uses a slim rail instead.
bool isLandscapePhone(BuildContext context) {
  final sz = MediaQuery.sizeOf(context);
  return !isWideLayout(context) && (sz.width > sz.height || sz.width >= 560);
}

/// The workbench pages; the interface mode shows some of them.
enum _Tab { home, proxies, profiles, connections, settings }

class _Dest {
  const _Dest(
    this.label,
    this.icon,
    this.selected,
    this.key, {
    required this.tab,
    this.header = true,
  });
  final String label;
  final IconData icon, selected;
  final Key key;
  final _Tab tab;

  /// False for pages that bring their own header.
  final bool header;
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
  var _page = _Tab.home;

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
      traffic: _page == _Tab.home || _page == _Tab.connections,
      connections: _page == _Tab.home || _page == _Tab.connections,
    );
  }

  void _selectPage(_Tab tab) {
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
  List<_Dest> _dests(V3HomeView mode) => [
    mode == V3HomeView.earth
        ? _Dest(
            tr('地球'),
            Icons.public_outlined,
            Icons.public,
            const Key('v3-nav-overview'),
            header: false,
            tab: _Tab.home,
          )
        : _Dest(
            tr('总览'),
            Icons.space_dashboard_outlined,
            Icons.space_dashboard,
            const Key('v3-nav-overview'),
            header: false,
            tab: _Tab.home,
          ),
    _Dest(
      tr('代理'),
      Icons.hub_outlined,
      Icons.hub,
      const Key('v3-nav-proxies'),
      tab: _Tab.proxies,
    ),
    _Dest(
      tr('配置'),
      Icons.layers_outlined,
      Icons.layers,
      const Key('v3-nav-profiles'),
      tab: _Tab.profiles,
    ),
    if (mode == V3HomeView.pro)
      _Dest(
        tr('连接'),
        Icons.swap_vert_outlined,
        Icons.swap_vert,
        const Key('v3-nav-connections'),
        tab: _Tab.connections,
      ),
    _Dest(
      tr('设置'),
      Icons.settings_outlined,
      Icons.settings,
      const Key('v3-nav-settings'),
      tab: _Tab.settings,
    ),
  ];

  Widget _pageBody(_Tab tab, V3Controller c) => switch (tab) {
    _Tab.home => V3HomePage(
      c: c,
      prefs: _prefs,
      onOpenConnections: () => _selectPage(_Tab.connections),
    ),
    _Tab.proxies => V3ProxiesPage(
      c,
      prefs: _prefs,
      onOpenProfiles: () => _selectPage(_Tab.profiles),
    ),
    _Tab.profiles => V3ProfilesPage(c),
    _Tab.connections => V3ConnectionsPage(c),
    _Tab.settings => V3SettingsPage(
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
    final immersive = dests[index].tab == _Tab.home && earth;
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
      final imm = d.tab == _Tab.home && earth;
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
          _NavSlot(
            mode: wide ? 2 : (rail ? 1 : 0),
            sidebar: () => _Sidebar(
              c: c,
              dests: dests,
              index: index,
              onSelect: (i) => _selectPage(dests[i].tab),
              switcher: hasTargets
                  ? V3TargetSwitcher(targets, expanded: true)
                  : null,
            ),
            rail: () => _Rail(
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
            : _TabBar(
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

// ---------------------------------------------------------------- desktop

/// The navigation beside the pages: 0 none (tab bar below), 1 rail, 2
/// sidebar. Its width animates between them; the old navigation fades out
/// at its own width (clipped) while the new one fades in.
class _NavSlot extends StatefulWidget {
  const _NavSlot({
    required this.mode,
    required this.sidebar,
    required this.rail,
  });
  final int mode;
  final Widget Function() sidebar, rail;

  @override
  State<_NavSlot> createState() => _NavSlotState();
}

class _NavSlotState extends State<_NavSlot> {
  static const _d = Duration(milliseconds: 420);
  static const _widths = [0.0, 72.0, 236.0];
  late var _shown = {widget.mode};
  Timer? _prune;

  @override
  void didUpdateWidget(_NavSlot old) {
    super.didUpdateWidget(old);
    if (old.mode != widget.mode) {
      _shown.add(widget.mode);
      _prune?.cancel();
      _prune = Timer(_d, () {
        if (mounted) setState(() => _shown = {widget.mode});
      });
    }
  }

  @override
  void dispose() {
    _prune?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    Widget layer(int mode, Widget Function() build) {
      final on = widget.mode == mode;
      return Positioned(
        left: 0,
        top: 0,
        bottom: 0,
        width: _widths[mode],
        child: IgnorePointer(
          ignoring: !on,
          child: AnimatedOpacity(
            duration: on ? _d : _d * 0.6,
            curve: on
                ? const Interval(0.3, 1, curve: Curves.easeOut)
                : Curves.easeIn,
            opacity: on ? 1 : 0,
            child: build(),
          ),
        ),
      );
    }

    return AnimatedContainer(
      duration: _d,
      curve: Curves.easeInOutCubic,
      width: _widths[widget.mode],
      child: ClipRect(
        child: Stack(
          clipBehavior: Clip.none,
          children: [
            if (_shown.contains(2)) layer(2, widget.sidebar),
            if (_shown.contains(1)) layer(1, widget.rail),
          ],
        ),
      ),
    );
  }
}

class _Sidebar extends StatelessWidget {
  const _Sidebar({
    required this.c,
    required this.dests,
    required this.index,
    required this.onSelect,
    this.switcher,
  });
  final V3Controller c;
  final List<_Dest> dests;
  final int index;
  final ValueChanged<int> onSelect;

  /// 本机 / routers, only while a router is saved.
  final Widget? switcher;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: m.panel,
        border: Border(right: BorderSide(color: m.border)),
      ),
      child: SafeArea(
        right: false,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: EdgeInsets.fromLTRB(
                20,
                22,
                16,
                switcher == null ? 22 : 10,
              ),
              child: Row(
                children: [
                  const LogoMark(size: 34),
                  const SizedBox(width: 12),
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      const GradientText(
                        'MimoX',
                        style: TextStyle(
                          fontSize: 20,
                          fontWeight: FontWeight.w800,
                          letterSpacing: -0.4,
                        ),
                      ),
                      Text(
                        tr('mihomo 内核'),
                        style: TextStyle(fontSize: 11, color: m.muted),
                      ),
                    ],
                  ),
                ],
              ),
            ),
            if (switcher != null)
              Container(
                margin: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 6,
                ),
                decoration: BoxDecoration(
                  color: m.panelHigh,
                  borderRadius: BorderRadius.circular(kRadiusSmall),
                  border: Border.all(color: m.border),
                ),
                child: switcher,
              ),
            Expanded(
              child: SingleChildScrollView(
                padding: const EdgeInsets.symmetric(horizontal: 12),
                child: Stack(
                  children: [
                    // One highlight that glides to the selected entry.
                    AnimatedPositioned(
                      duration: const Duration(milliseconds: 380),
                      curve: Curves.easeInOutCubic,
                      top: index * _NavItem.step + 2,
                      left: 0,
                      right: 0,
                      height: _NavItem.height,
                      child: IgnorePointer(
                        child: Container(
                          decoration: BoxDecoration(
                            gradient: m.accentSoft,
                            borderRadius: BorderRadius.circular(kRadiusSmall),
                          ),
                          alignment: Alignment.centerLeft,
                          padding: const EdgeInsets.only(left: 12),
                          child: Container(
                            width: 3,
                            height: 18,
                            decoration: BoxDecoration(
                              gradient: m.accent,
                              borderRadius: BorderRadius.circular(2),
                            ),
                          ),
                        ),
                      ),
                    ),
                    Column(
                      children: [
                        for (var i = 0; i < dests.length; i++)
                          _NavItem(
                            d: dests[i],
                            selected: i == index,
                            onTap: () => onSelect(i),
                          ),
                      ],
                    ),
                  ],
                ),
              ),
            ),
            Padding(padding: const EdgeInsets.all(12), child: _StatusCard(c)),
          ],
        ),
      ),
    );
  }
}

class _NavItem extends StatefulWidget {
  const _NavItem({
    required this.d,
    required this.selected,
    required this.onTap,
  });
  final _Dest d;
  final bool selected;
  final VoidCallback onTap;

  static const height = 44.0;
  static const step = height + 4;

  @override
  State<_NavItem> createState() => _NavItemState();
}

class _NavItemState extends State<_NavItem> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final sel = widget.selected;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 2),
      child: MouseRegion(
        onEnter: (_) => setState(() => _hover = true),
        onExit: (_) => setState(() => _hover = false),
        child: GestureDetector(
          key: widget.d.key,
          onTap: widget.onTap,
          child: AnimatedContainer(
            curve: Curves.easeOutCubic,
            duration: const Duration(milliseconds: 160),
            height: _NavItem.height,
            padding: const EdgeInsets.symmetric(horizontal: 12),
            // The selected look is the sliding highlight behind; only hover
            // here.
            decoration: BoxDecoration(
              color: !sel && _hover ? m.panelHigh : Colors.transparent,
              borderRadius: BorderRadius.circular(kRadiusSmall),
            ),
            child: Row(
              children: [
                const SizedBox(width: 13),
                Icon(
                  sel ? widget.d.selected : widget.d.icon,
                  size: 20,
                  color: sel ? cs.primary : m.muted,
                ),
                const SizedBox(width: 12),
                AnimatedDefaultTextStyle(
                  duration: const Duration(milliseconds: 200),
                  style: DefaultTextStyle.of(context).style.copyWith(
                    fontSize: 14,
                    fontWeight: sel ? FontWeight.w700 : FontWeight.w500,
                    color: sel ? cs.onSurface : m.muted,
                  ),
                  child: Text(widget.d.label),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A small round connect / disconnect button (sidebar card and rail).
class _MiniPower extends StatelessWidget {
  const _MiniPower(this.c, {this.size = 34});
  final V3Controller c;
  final double size;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    final busy = c.working;
    final onTap = c.togglePower;
    return Tooltip(
      message: on ? tr('断开') : tr('连接'),
      child: GestureDetector(
        key: const Key('v3-mini-power'),
        onTap: onTap,
        child: MouseRegion(
          cursor: onTap == null
              ? SystemMouseCursors.basic
              : SystemMouseCursors.click,
          child: AnimatedContainer(
            duration: const Duration(milliseconds: 260),
            curve: Curves.easeOutCubic,
            width: size,
            height: size,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              gradient: on ? m.accent : null,
              color: on ? null : m.panelHigh,
              border: Border.all(color: on ? Colors.transparent : m.border),
              boxShadow: on
                  ? [
                      BoxShadow(
                        color: m.glow.withValues(alpha: 0.45),
                        blurRadius: 12,
                      ),
                    ]
                  : null,
            ),
            child: busy
                ? Padding(
                    padding: EdgeInsets.all(size * 0.28),
                    child: CircularProgressIndicator(
                      strokeWidth: 2,
                      color: on ? Colors.white : m.muted,
                    ),
                  )
                : Icon(
                    Icons.power_settings_new_rounded,
                    size: size * 0.5,
                    color: on ? Colors.white : m.muted,
                  ),
          ),
        ),
      ),
    );
  }
}

/// The sidebar's live card: state and a connect button, the exit in use,
/// what is taken over, the speeds and their last minute.
class _StatusCard extends StatelessWidget {
  const _StatusCard(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    const num = TextStyle(
      fontSize: 12,
      fontFeatures: [FontFeature.tabularFigures()],
    );
    final subtitle =
        c.exitNode ??
        (c.activeProfileName.isEmpty
            ? (c.remote ? tr('远程路由器') : tr('本机'))
            : c.activeProfileName);
    return Container(
      key: const Key('v3-status-card'),
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      decoration: BoxDecoration(
        gradient: on ? m.accentSoft : null,
        color: on ? null : m.panelHigh,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(color: m.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              StatusDot(on: on),
              const SizedBox(width: 8),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      on ? tr('已连接') : tr('未连接'),
                      style: const TextStyle(fontWeight: FontWeight.w700),
                    ),
                    Text(
                      subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11.5, color: m.muted),
                    ),
                  ],
                ),
              ),
              _MiniPower(c),
            ],
          ),
          const SizedBox(height: 10),
          RateChart(c.telemetry.history, height: 34, showGrid: false),
          const SizedBox(height: 6),
          Row(
            children: [
              Icon(Icons.arrow_upward_rounded, size: 14, color: Mimo.cyan),
              const SizedBox(width: 4),
              Expanded(
                child: Text(
                  fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                  style: num,
                ),
              ),
              Icon(Icons.arrow_downward_rounded, size: 14, color: Mimo.violet),
              const SizedBox(width: 4),
              Expanded(
                child: Text(
                  fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                  style: num,
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

// ---------------------------------------------------------------- phone

/// Floating, blurred tab bar; the selected tab grows a gradient capsule
/// with its label.
class _TabBar extends StatelessWidget {
  const _TabBar({
    super.key,
    required this.dests,
    required this.index,
    required this.onSelect,
  });
  final List<_Dest> dests;
  final int index;
  final ValueChanged<int> onSelect;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    // A tiny window: icons only, a thinner bar.
    final sz = MediaQuery.sizeOf(context);
    final tiny = sz.width < 300 || sz.height < 480;
    return SafeArea(
      top: false,
      child: Padding(
        padding: tiny
            ? const EdgeInsets.fromLTRB(8, 2, 8, 6)
            : const EdgeInsets.fromLTRB(14, 4, 14, 10),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(tiny ? 20 : 26),
          child: BackdropFilter(
            filter: ImageFilter.blur(sigmaX: 18, sigmaY: 18),
            child: AnimatedContainer(
              key: const Key('v3-tab-bar'),
              duration: const Duration(milliseconds: 260),
              curve: Curves.easeOutCubic,
              height: tiny ? 48 : 64,
              padding: const EdgeInsets.symmetric(horizontal: 6),
              decoration: BoxDecoration(
                color: m.panel.withValues(alpha: 0.86),
                borderRadius: BorderRadius.circular(tiny ? 20 : 26),
                border: Border.all(color: m.border),
              ),
              // The selected tab takes two shares of the width; the widths
              // animate, so the capsule glides to the new tab.
              child: LayoutBuilder(
                builder: (context, box) {
                  final unit = box.maxWidth / (dests.length + (tiny ? 0 : 1));
                  return Row(
                    // Another mode's set of tabs starts afresh: old widths
                    // gliding beside a new tab would overflow the bar.
                    key: ValueKey(dests.length),
                    children: [
                      for (var i = 0; i < dests.length; i++)
                        AnimatedContainer(
                          duration: const Duration(milliseconds: 320),
                          curve: Curves.easeOutCubic,
                          width: i == index && !tiny ? unit * 2 : unit,
                          child: _TabItem(
                            d: dests[i],
                            selected: i == index,
                            compact: tiny,
                            onTap: () => onSelect(i),
                          ),
                        ),
                    ],
                  );
                },
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Landscape phone and narrow windows: the tab bar stood on its side, icons
/// only, so the pages keep their full height. The connect button stays at
/// the bottom, reachable on every page.
class _Rail extends StatelessWidget {
  const _Rail({
    required this.c,
    required this.dests,
    required this.index,
    required this.onSelect,
  });
  final V3Controller c;
  final List<_Dest> dests;
  final int index;
  final ValueChanged<int> onSelect;

  static const _item = 46.0;
  static const _step = _item + 8;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return SafeArea(
      right: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(8, 10, 4, 10),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(24),
          child: BackdropFilter(
            filter: ImageFilter.blur(sigmaX: 18, sigmaY: 18),
            child: Container(
              width: 60,
              padding: const EdgeInsets.symmetric(vertical: 8),
              decoration: BoxDecoration(
                color: m.panel.withValues(alpha: 0.86),
                borderRadius: BorderRadius.circular(24),
                border: Border.all(color: m.border),
              ),
              child: Column(
                children: [
                  Expanded(
                    child: Center(
                      child: SingleChildScrollView(
                        child: SizedBox(
                          height: dests.length * _step,
                          width: _item,
                          child: Stack(
                            children: [
                              AnimatedPositioned(
                                duration: const Duration(milliseconds: 380),
                                curve: Curves.easeInOutCubic,
                                top: index * _step + 4,
                                left: 0,
                                width: _item,
                                height: _item,
                                child: IgnorePointer(
                                  child: Container(
                                    decoration: BoxDecoration(
                                      gradient: m.accent,
                                      borderRadius: BorderRadius.circular(16),
                                    ),
                                  ),
                                ),
                              ),
                              Column(
                                children: [
                                  for (var i = 0; i < dests.length; i++)
                                    Padding(
                                      padding: const EdgeInsets.symmetric(
                                        vertical: 4,
                                      ),
                                      child: Tooltip(
                                        message: dests[i].label,
                                        child: GestureDetector(
                                          key: dests[i].key,
                                          behavior: HitTestBehavior.opaque,
                                          onTap: () => onSelect(i),
                                          child: SizedBox(
                                            width: _item,
                                            height: _item,
                                            child:
                                                TweenAnimationBuilder<double>(
                                                  tween: Tween(
                                                    end: i == index ? 1 : 0,
                                                  ),
                                                  duration: const Duration(
                                                    milliseconds: 300,
                                                  ),
                                                  curve: Curves.easeOutCubic,
                                                  builder: (context, t, _) =>
                                                      Icon(
                                                        i == index
                                                            ? dests[i].selected
                                                            : dests[i].icon,
                                                        size: 22,
                                                        color: Color.lerp(
                                                          m.muted,
                                                          Colors.white,
                                                          t,
                                                        ),
                                                      ),
                                                ),
                                          ),
                                        ),
                                      ),
                                    ),
                                ],
                              ),
                            ],
                          ),
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 6),
                  _MiniPower(c, size: 42),
                  const SizedBox(height: 4),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _TabItem extends StatelessWidget {
  const _TabItem({
    required this.d,
    required this.selected,
    required this.onTap,
    this.compact = false,
  });
  final _Dest d;
  final bool selected;

  /// Icon only (tiny windows).
  final bool compact;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return GestureDetector(
      key: d.key,
      behavior: HitTestBehavior.opaque,
      onTap: onTap,
      child: Center(
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 220),
          curve: Curves.easeOutCubic,
          height: compact ? 36 : 44,
          padding: EdgeInsets.symmetric(
            horizontal: selected ? (compact ? 9 : 14) : 0,
          ),
          decoration: BoxDecoration(
            gradient: selected ? m.accent : null,
            borderRadius: BorderRadius.circular(18),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              AnimatedSwitcher(
                switchInCurve: Curves.easeOutCubic,
                switchOutCurve: Curves.easeInCubic,
                duration: const Duration(milliseconds: 220),
                transitionBuilder: (child, a) => ScaleTransition(
                  scale: Tween(begin: 0.7, end: 1.0).animate(a),
                  child: FadeTransition(opacity: a, child: child),
                ),
                child: Icon(
                  selected ? d.selected : d.icon,
                  key: ValueKey(selected),
                  size: 22,
                  color: selected ? Colors.white : m.muted,
                ),
              ),
              // The label unfolds from the icon.
              Flexible(
                child: ClipRect(
                  child: AnimatedAlign(
                    duration: const Duration(milliseconds: 320),
                    curve: Curves.easeOutCubic,
                    alignment: Alignment.centerLeft,
                    widthFactor: selected && !compact ? 1 : 0,
                    child: AnimatedOpacity(
                      curve: Curves.easeOutCubic,
                      duration: const Duration(milliseconds: 220),
                      opacity: selected && !compact ? 1 : 0,
                      child: Padding(
                        padding: const EdgeInsets.only(left: 6),
                        child: Text(
                          d.label,
                          maxLines: 1,
                          overflow: TextOverflow.fade,
                          softWrap: false,
                          style: const TextStyle(
                            color: Colors.white,
                            fontWeight: FontWeight.w700,
                            fontSize: 13,
                          ),
                        ),
                      ),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
