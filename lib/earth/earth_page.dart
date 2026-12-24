// Earth home (restored from 1.0.x): the globe, the exit group's nodes as
// landmarks by region, the connect orb and the rule mode over space. Opening
// a region zooms the globe into it, with its nodes labelled where they are.

import 'dart:math' as math;

import 'package:flutter/services.dart' show SystemUiOverlayStyle;
import 'package:material_ui/material_ui.dart';

import '../home/takeover_modes.dart';
import '../l10n/l10n.dart';
import '../nodes/node_picker.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/earth/flip.dart';
import '../ui/earth/geo_place.dart';
import '../ui/earth/geo_region.dart';
import '../ui/earth/globe.dart';
import '../ui/theme.dart';
import 'earth_panels.dart';
import 'earth_regions.dart';
import 'earth_stats.dart';
import 'mini_earth.dart';

/// The country frame widened until every spot fits, with some margin.
GlobeZoom zoomFor(Region region, Iterable<({double lat, double lon})> spots) {
  final f =
      countryFrames[region.code] ??
      (lat: region.lat, lon: region.lon, span: defaultSpan);
  double rad(double d) => d * math.pi / 180;
  var span = f.span;
  for (final p in spots) {
    // Great-circle distance from the frame's centre, in degrees.
    final cos =
        math.sin(rad(f.lat)) * math.sin(rad(p.lat)) +
        math.cos(rad(f.lat)) *
            math.cos(rad(p.lat)) *
            math.cos(rad(p.lon - f.lon));
    final d = math.acos(cos.clamp(-1.0, 1.0)) * 180 / math.pi;
    span = math.max(span, math.min(d * 2.5, 120.0));
  }
  return (lat: f.lat, lon: f.lon, span: span);
}

class EarthPage extends StatefulWidget {
  const EarthPage({super.key, required this.c, required this.onBack});
  final AppController c;

  /// Back to the panel home.
  final VoidCallback onBack;

  @override
  State<EarthPage> createState() => _EarthPageState();
}

enum _Density { full, compact, mini }

class _EarthPageState extends State<EarthPage>
    with SingleTickerProviderStateMixin {
  ({double lat, double lon})? _focus;
  String? _lastLeaf;
  final _globeKey = GlobalKey();
  final _globeState = GlobalKey<GlobeState>();

  /// The region whose node list is up (it stays set while the list slides
  /// away); [_zoomed] is false from the moment it starts closing.
  String? _sheetRegion;
  bool _zoomed = false;
  late final _sheet = BottomSheet.createAnimationController(this);
  final _sheetKey = GlobalKey();
  final _portal = OverlayPortalController();

  /// How much of the globe's box the node list covers.
  double _inset = 0;
  final _pageKey = GlobalKey();
  final _panelKey = GlobalKey();
  double _panelH = 0;

  /// How much the home shows (stacked): [_Density.full], a [_Density.compact]
  /// panel once the full one would squeeze the globe, and [_Density.mini] -
  /// only the switch, the node and the speed - when even that does not fit.
  _Density _density = _Density.full;

  /// Panel heights last measured in each density (the decisions need the
  /// height of the one not shown).
  /// First guesses until measured: the desktop panel has the takeover row.
  late double _fullPanelH = TakeoverModes.available(c) ? 400 : 280;
  late double _compactPanelH = TakeoverModes.available(c) ? 230 : 190;

  void _measurePanel() {
    final h = _panelKey.currentContext?.size?.height;
    if (h == null || h <= 0) return;
    if (_density == _Density.full) _fullPanelH = h;
    if (_density == _Density.compact) _compactPanelH = h;
    if ((h - _panelH).abs() > 4) setState(() => _panelH = h);
  }

  /// With slack both ways, so a window resized slowly does not flap.
  _Density _pickDensity(Size page, Size screen) {
    if (page.isEmpty) return _density;
    final landscape = screen.width > screen.height;
    // Mini: a sliver of a window. A landscape phone keeps the side panel.
    final tinyIn = page.width < 250 || (!landscape && page.height < 400);
    final tinyOut = page.width > 280 && (landscape || page.height > 440);
    // What the globe gets above each panel (stats strip folded).
    final want = math.min(page.width - 48, 260.0) * 0.75;
    final fullRoom = page.height - 72 - _fullPanelH;
    final compactRoom = page.height - 72 - _compactPanelH;
    final miniFromCompact = !landscape && compactRoom < 110;
    final compactBack = landscape || compactRoom > 150;
    switch (_density) {
      case _Density.mini:
        if (!tinyOut || !compactBack) return _Density.mini;
        return fullRoom > want + 40 ? _Density.full : _Density.compact;
      case _Density.compact:
        if (tinyIn || miniFromCompact) return _Density.mini;
        return fullRoom > want + 40 ? _Density.full : _Density.compact;
      case _Density.full:
        if (tinyIn || miniFromCompact) return _Density.mini;
        return fullRoom < want ? _Density.compact : _Density.full;
    }
  }

  AppController get c => widget.c;

  ({double lat, double lon}) get _home {
    final loc = WidgetsBinding.instance.platformDispatcher.locale;
    final cc = loc.countryCode ?? (loc.languageCode == 'zh' ? 'CN' : null);
    return homeGuess(cc, DateTime.now().timeZoneOffset);
  }

  int? _best(List<String> nodes) {
    int? best;
    for (final n in nodes) {
      final d = c.delayOf(n);
      if (d == null || d < 0) continue;
      if (best == null || d < best) best = d;
    }
    return best;
  }

  @override
  void dispose() {
    _sheet.dispose();
    super.dispose();
  }

  void _openRegion(RegionNodes r) {
    setState(() {
      if (r.region != null) _focus = (lat: r.region!.lat, lon: r.region!.lon);
      _sheetRegion = r.id;
      _zoomed = true;
    });
    _portal.show();
    _sheet.forward();
  }

  void _closeRegion() {
    if (!_zoomed) return;
    setState(() => _zoomed = false);
    final id = _sheetRegion;
    _sheet.reverse().then((_) {
      if (mounted && !_zoomed && _sheetRegion == id) {
        setState(() => _sheetRegion = null);
        _portal.hide();
      }
    });
  }

  /// Same as tapping the node in the list: use it, and close the list.
  Future<void> _pickNode(String n) async {
    if (!c.canSelectLeaf(n)) return;
    if (await c.selectLeaf(n) && mounted) _closeRegion();
  }

  /// A tap outside the list: a node label picks that node, anything else
  /// closes the list.
  void _outsideTap(TapUpDetails d) {
    final n = _globeState.currentState?.nodeAt(d.globalPosition);
    n == null ? _closeRegion() : _pickNode(n);
  }

  /// Frames the zoomed country above the list: measured once both are laid
  /// out (the list's slide is a paint transform, so its height is final; it
  /// sits at the bottom of the window).
  void _measureInset() {
    final globe = _globeState.currentContext?.findRenderObject() as RenderBox?;
    final sheet = _sheetKey.currentContext?.findRenderObject() as RenderBox?;
    if (globe == null || sheet == null) return;
    final globeBottom = globe.localToGlobal(Offset(0, globe.size.height)).dy;
    final sheetTop = MediaQuery.sizeOf(context).height - sheet.size.height;
    final inset = math.max(0.0, globeBottom - sheetTop);
    if ((inset - _inset).abs() > 4) setState(() => _inset = inset);
  }

  @override
  Widget build(BuildContext context) => _withSheet(
    LayoutBuilder(builder: (context, k) => _build(context, k.biggest)),
  );
  Widget _build(BuildContext context, Size page) {
    final leaves = c.homeLeaves;
    final regions = groupByRegion(leaves, c);
    final leaf = c.exitNode;
    final selRegion = leaf == null ? null : nodeRegion(c, leaf);
    // Turn to the current exit whenever it changes.
    if (leaf != _lastLeaf) {
      _lastLeaf = leaf;
      if (selRegion != null) _focus = (lat: selRegion.lat, lon: selRegion.lon);
    }
    final m = Mimo.of(context);
    final open = _zoomed
        ? regions.where((r) => r.id == _sheetRegion).firstOrNull
        : null;
    final openRegion = open?.region;
    final spots = {
      if (openRegion != null)
        for (final n in open!.nodes) n: nodeSpot(c, n, openRegion),
    };
    final cityOf = {
      for (final n in spots.keys)
        n: nodeCity(c, n, openRegion!)?.city ?? tr('城市未知'),
    };
    final pins = [
      for (final r in regions)
        if (r.region != null)
          GlobePin(
            id: r.id,
            lat: r.region!.lat,
            lon: r.region!.lon,
            label: '${r.name} ${r.nodes.length}',
            color: _best(r.nodes) == null ? null : m.delay(_best(r.nodes)),
            selected: selRegion?.code == r.id,
          ),
    ];
    final size = MediaQuery.sizeOf(context);
    final short = size.height < 560;
    _density = _pickDensity(page, size);
    final wide =
        _density != _Density.mini &&
        (size.width >= 900 || size.width > size.height);
    if (wide) _density = _Density.full;
    if (!wide && _density != _Density.mini) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _measurePanel();
      });
    }
    final panelWidth = size.width >= 1000
        ? 360.0
        : (size.width * 0.42).clamp(280.0, 360.0);
    // Same globe in both layouts (GlobalKey): turning the phone keeps it and
    // glides it to its new place.
    final globe = FlipOnLayout(
      key: _globeKey,
      layout: wide,
      anchor: _pageKey,
      builder: (context, overlay) => Globe(
        key: _globeState,
        pins: pins,
        home: _home,
        focus: _focus,
        showArc: c.running,
        overlayOpacity: overlay,
        zoom: openRegion == null ? null : zoomFor(openRegion, spots.values),
        zoomInsetBottom: _inset,
        nodes: [
          for (final MapEntry(key: n, value: p) in spots.entries)
            GlobePin(
              id: n,
              lat: p.lat,
              lon: p.lon,
              label: shortNodeName(n, openRegion!),
              place: cityOf[n]!,
              color: _best([n]) == null ? null : m.delay(_best([n])),
              selected: n == leaf,
            ),
        ],
        onPinTap: (id) => _openRegion(regions.firstWhere((r) => r.id == id)),
      ),
    );
    if (_zoomed) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _measureInset();
      });
    }
    final top = EarthTopBar(c: c, region: selRegion, onBack: widget.onBack);

    return AnnotatedRegion<SystemUiOverlayStyle>(
      key: _pageKey,
      // Light status bar icons over space.
      value: SystemUiOverlayStyle.light.copyWith(
        statusBarColor: Colors.transparent,
      ),
      child: Theme(
        // Space is always dark, whatever the app theme.
        data: buildMimoTheme(Brightness.dark, space: true),
        child: Builder(
          builder: (context) {
            final bg = Container(
              decoration: const BoxDecoration(
                gradient: RadialGradient(
                  center: Alignment(0, -0.1),
                  radius: 1.1,
                  colors: [Color(0xFF0B0E18), Color(0xFF000000)],
                ),
              ),
              child: const StarField(),
            );
            final pad = MediaQuery.paddingOf(context);
            if (_density == _Density.mini) {
              return Stack(
                key: const Key('earth-page'),
                children: [
                  Positioned.fill(child: bg),
                  MiniEarth(
                    s: c,
                    leaf: leaf,
                    region: selRegion,
                    onNode: c.canOpenHomePicker
                        ? () => showNodePicker(context, c)
                        : null,
                  ),
                  Positioned(
                    top: pad.top,
                    right: 0,
                    child: IconButton(
                      key: const Key('earth-back'),
                      onPressed: widget.onBack,
                      icon: const Icon(Icons.dashboard_outlined),
                    ),
                  ),
                ],
              );
            }
            if (wide) {
              return Row(
                key: const Key('earth-page'),
                children: [
                  Expanded(
                    child: Stack(
                      children: [
                        Positioned.fill(child: bg),
                        Positioned.fill(child: globe),
                        Positioned(
                          left: short ? 16 : 28,
                          top: (short ? 10 : 22) + pad.top,
                          right: short ? 16 : 28,
                          child: top,
                        ),
                      ],
                    ),
                  ),
                  SizedBox(
                    width: panelWidth,
                    child: EarthSidePanel(
                      c: c,
                      regions: regions,
                      leaf: leaf,
                      best: _best,
                      onRegion: _openRegion,
                      compact: short,
                    ),
                  ),
                ],
              );
            }
            return Stack(
              key: const Key('earth-page'),
              children: [
                Positioned.fill(child: bg),
                Column(
                  children: [
                    Padding(
                      padding: EdgeInsets.fromLTRB(20, pad.top + 12, 16, 0),
                      child: top,
                    ),
                    if (_density == _Density.full && page.height >= 700)
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 12, 16, 0),
                        child: StatsStrip(c),
                      ),
                    Expanded(
                      child: LayoutBuilder(
                        builder: (context, k) {
                          final h = k.maxHeight;
                          final min = math.min(k.maxWidth - 48, 220.0);
                          // At least 55 % of the globe stays above the panel.
                          final d = h >= min ? h : math.min(min, h / 0.55);
                          return OverflowBox(
                            alignment: Alignment.topCenter,
                            minHeight: d,
                            maxHeight: d,
                            child: globe,
                          );
                        },
                      ),
                    ),
                    EarthBottomPanel(
                      key: _panelKey,
                      dense: _density == _Density.compact,
                      c: c,
                      regions: regions,
                      leaf: leaf,
                      best: _best,
                      onRegion: _openRegion,
                    ),
                  ],
                ),
              ],
            );
          },
        ),
      ),
    );
  }

  /// The page, with the node list of [_sheetRegion] over the whole window
  /// (the root overlay, as a modal sheet would be). While the list is up, a
  /// tap outside it goes to [_outsideTap], nothing under it gets the tap, and
  /// Back closes it.
  Widget _withSheet(Widget body) {
    final id = _sheetRegion;
    return PopScope(
      canPop: !_zoomed,
      onPopInvokedWithResult: (didPop, _) {
        if (!didPop) _closeRegion();
      },
      child: OverlayPortal(
        controller: _portal,
        overlayLocation: OverlayChildLocation.rootOverlay,
        overlayChildBuilder: (_) => Theme(
          // The space theme, like the page under it.
          data: buildMimoTheme(Brightness.dark, space: true),
          child: Stack(
            children: [
              if (_zoomed)
                Positioned.fill(
                  child: GestureDetector(
                    key: const Key('earth-sheet-barrier'),
                    behavior: HitTestBehavior.opaque,
                    onTapUp: _outsideTap,
                  ),
                ),
              if (id != null)
                Align(
                  alignment: Alignment.bottomCenter,
                  child: AnimatedBuilder(
                    animation: _sheet,
                    builder: (context, child) => FractionalTranslation(
                      translation: Offset(0, 1 - _sheet.value),
                      child: child,
                    ),
                    child: BottomSheet(
                      key: _sheetKey,
                      animationController: _sheet,
                      onClosing: _closeRegion,
                      constraints: const BoxConstraints(maxWidth: 560),
                      builder: (_) =>
                          RegionSheet(c: c, regionId: id, onPick: _pickNode),
                    ),
                  ),
                ),
            ],
          ),
        ),
        child: body,
      ),
    );
  }
}
