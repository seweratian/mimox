// Earth home (restored from 1.0.x): the globe, the exit group's nodes as
// landmarks by region, the connect orb and the rule mode over space. Opening
// a region zooms the globe into it, with its nodes labelled where they are.

import 'dart:math' as math;
import 'dart:ui' show ImageFilter;

import 'package:flutter/services.dart' show SystemUiOverlayStyle;
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtBytes, fmtRate, fmtTime, snack;
import '../ui/earth/flip.dart';
import '../ui/earth/geo_place.dart';
import '../ui/earth/geo_region.dart';
import '../ui/earth/globe.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'v3_client.dart' show V3NodeLocation;
import 'v3_controller.dart';
import 'v3_exit_batch.dart';
import 'v3_node_place.dart';
import 'v3_home_model.dart';
import 'v3_home_widgets.dart';

/// Nodes grouped by the region their name points at.
class RegionNodes {
  RegionNodes(this.region, this.nodes);
  final Region? region;
  final List<String> nodes;
  String get id => region?.code ?? '?';
  String get name =>
      region == null ? tr('未识别地区') : (L10n.english ? region!.en : region!.zh);
}

Region? _nodeRegion(V3Controller? c, String n) =>
    c?.locations.regionOfNode(n) ?? regionOf(n);

/// The city node [n] of [region] is in, and what that rests on: set by the
/// user, else where a database puts its exit IP, else named by the node, else
/// the Cloudflare colo its exit probe reached (Cloudflare picks it, so the
/// exit is only likely near). Null is the country's centre.
({double lat, double lon, String city, String basis})? nodeCity(
  V3Controller c,
  String n,
  Region region,
) {
  final set = c.locations.placeOf(n);
  if (set != null && set.country == region.code) {
    return set.city.isEmpty
        ? null
        : (
            lat: set.lat,
            lon: set.lon,
            city: cityLabel(set.city, region.code, english: L10n.english),
            basis: tr('手动设置'),
          );
  }
  final loc = switch (c.locations.of(n)) {
    final l? when l.isExit && l.country == region.code => l,
    _ => null,
  };
  if (loc != null && loc.city.isNotEmpty) {
    return (
      lat: loc.lat,
      lon: loc.lon,
      city: cityLabel(loc.city, region.code, english: L10n.english),
      basis: tr('城市按出口 IP 定位'),
    );
  }
  final named = placeOf(n, region.code);
  if (named != null) {
    return (
      lat: named.lat,
      lon: named.lon,
      city: named.label(english: L10n.english),
      basis: tr('城市按名称推断'),
    );
  }
  final colo = placeOfColo(loc?.colo ?? '');
  if (colo == null || colo.country != region.code) return null;
  return (
    lat: colo.lat,
    lon: colo.lon,
    city: colo.label(english: L10n.english),
    basis: tr('城市按 Cloudflare 机房估算'),
  );
}

/// Where node [n] of [region] sits on the globe: its [nodeCity], else the
/// country's centre.
({double lat, double lon}) nodeSpot(V3Controller c, String n, Region region) {
  final p = nodeCity(c, n, region);
  if (p != null) return (lat: p.lat, lon: p.lon);
  final f = countryFrames[region.code];
  return f == null
      ? (lat: region.lat, lon: region.lon)
      : (lat: f.lat, lon: f.lon);
}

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

/// A node name for a label on its own country: without the flag and a
/// leading country name or code ("美国 洛杉矶 01" → "洛杉矶 01").
String shortNodeName(String n, Region region) {
  final s = stripLeadingFlag(n);
  for (final w in [region.zh, region.en, region.code]) {
    if (!s.startsWith(w)) continue;
    final rest = s
        .substring(w.length)
        .replaceFirst(RegExp(r'^[\s\-_|·:]+'), '');
    if (rest.isNotEmpty) return rest;
  }
  return s;
}

List<RegionNodes> groupByRegion(List<String> nodes, [V3Controller? c]) {
  final by = <String, RegionNodes>{};
  for (final n in nodes) {
    final r = _nodeRegion(c, n);
    by.putIfAbsent(r?.code ?? '?', () => RegionNodes(r, [])).nodes.add(n);
  }
  return by.values.toList()..sort((a, b) {
    if (a.region == null) return 1;
    if (b.region == null) return -1;
    return b.nodes.length.compareTo(a.nodes.length);
  });
}

class V3EarthPage extends StatefulWidget {
  const V3EarthPage({super.key, required this.c, required this.onBack});
  final V3Controller c;

  /// Back to the panel home.
  final VoidCallback onBack;

  @override
  State<V3EarthPage> createState() => _V3EarthPageState();
}

enum _Density { full, compact, mini }

class _V3EarthPageState extends State<V3EarthPage>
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
  late double _fullPanelH = V3TakeoverModes.available(c) ? 400 : 280;
  late double _compactPanelH = V3TakeoverModes.available(c) ? 230 : 190;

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

  V3Controller get c => widget.c;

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
    final selRegion = leaf == null ? null : _nodeRegion(c, leaf);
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
    final top = _TopBar(c: c, region: selRegion, onBack: widget.onBack);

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
                key: const Key('v3-earth'),
                children: [
                  Positioned.fill(child: bg),
                  _MiniHome(
                    s: c,
                    leaf: leaf,
                    region: selRegion,
                    onNode: c.canOpenHomePicker
                        ? () => showV3NodePicker(context, c)
                        : null,
                  ),
                  Positioned(
                    top: pad.top,
                    right: 0,
                    child: IconButton(
                      key: const Key('v3-earth-back'),
                      onPressed: widget.onBack,
                      icon: const Icon(Icons.dashboard_outlined),
                    ),
                  ),
                ],
              );
            }
            if (wide) {
              return Row(
                key: const Key('v3-earth'),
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
                    child: _SidePanel(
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
              key: const Key('v3-earth'),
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
                        child: _StatsStrip(c),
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
                    _BottomPanel(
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
                    key: const Key('v3-earth-sheet-barrier'),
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
                          _RegionSheet(c: c, regionId: id, onPick: _pickNode),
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

class _TopBar extends StatelessWidget {
  const _TopBar({required this.c, required this.region, required this.onBack});
  final V3Controller c;
  final Region? region;
  final VoidCallback onBack;

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  StatusDot(on: c.running),
                  const SizedBox(width: 8),
                  Flexible(
                    child: Text(
                      c.running ? tr('已连接') : tr('未连接'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 24,
                        fontWeight: FontWeight.w800,
                        letterSpacing: -0.4,
                      ),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 2),
              Text(
                // Fixed line height: different glyphs must not move the
                // globe below by a pixel or two.
                strutStyle: const StrutStyle(
                  fontSize: 13,
                  height: 1.4,
                  forceStrutHeight: true,
                ),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                c.working
                    ? tr('正在应用配置…')
                    : c.running && region != null
                    ? tr('正在经由 {0}', [L10n.english ? region!.en : region!.zh])
                    : tr('拖动地球，点地标选择节点'),
                style: TextStyle(
                  color: Colors.white.withValues(alpha: 0.6),
                  fontSize: 13,
                ),
              ),
            ],
          ),
        ),
        if (c.supports('node.location') &&
            c.supports('compile.preview') &&
            c.homeLeaves.isNotEmpty)
          Builder(
            builder: (context) => IconButton(
              key: const Key('v3-earth-locate'),
              tooltip: tr('真实落地地区检测'),
              icon: const Icon(Icons.travel_explore, color: Colors.white70),
              onPressed: () => _showExitProbeSheet(context, c),
            ),
          ),
        IconButton(
          key: const Key('v3-earth-back'),
          tooltip: tr('返回面板'),
          onPressed: onBack,
          icon: const Icon(Icons.dashboard_outlined, color: Colors.white70),
        ),
        const SizedBox(width: 4),
        Flexible(child: V3ProfileChip(c, onDark: true)),
      ],
    );
  }
}

/// Stacked layout: frosted panel with the current node, the connect orb,
/// the mode, the takeover and the region chips.
class _BottomPanel extends StatelessWidget {
  final bool dense;
  const _BottomPanel({
    super.key,
    required this.dense,
    required this.c,
    required this.regions,
    required this.leaf,
    required this.best,
    required this.onRegion,
  });
  final V3Controller c;
  final List<RegionNodes> regions;
  final String? leaf;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    const radius = BorderRadius.vertical(top: Radius.circular(28));
    return ClipRRect(
      borderRadius: radius,
      child: BackdropFilter(
        filter: ImageFilter.blur(sigmaX: 20, sigmaY: 20),
        child: Container(
          padding: dense
              ? EdgeInsets.fromLTRB(
                  14,
                  12,
                  14,
                  10 + MediaQuery.paddingOf(context).bottom,
                )
              : EdgeInsets.fromLTRB(
                  18,
                  16,
                  18,
                  14 + MediaQuery.paddingOf(context).bottom,
                ),
          decoration: BoxDecoration(
            color: const Color(0xFF0C0E15).withValues(alpha: 0.78),
            borderRadius: radius,
            border: Border(
              top: BorderSide(color: Colors.white.withValues(alpha: 0.10)),
            ),
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Expanded(
                    child: dense
                        ? Material(
                            color: Colors.white.withValues(alpha: 0.06),
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                              side: BorderSide(
                                color: Colors.white.withValues(alpha: 0.12),
                              ),
                            ),
                            child: InkWell(
                              key: const Key('v3-earth-current-node'),
                              borderRadius: BorderRadius.circular(12),
                              onTap: c.canOpenHomePicker
                                  ? () => showV3NodePicker(context, c)
                                  : null,
                              child: Padding(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 8,
                                  vertical: 4,
                                ),
                                child: Row(
                                  children: [
                                    Expanded(
                                      child: Text(
                                        leaf ?? c.homePlaceholder,
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: const TextStyle(
                                          fontWeight: FontWeight.bold,
                                        ),
                                      ),
                                    ),
                                    if (c.canOpenHomePicker) ...[
                                      const SizedBox(width: 6),
                                      Icon(
                                        Icons.unfold_more_rounded,
                                        size: 16,
                                        color: Colors.white.withValues(
                                          alpha: 0.72,
                                        ),
                                      ),
                                    ],
                                  ],
                                ),
                              ),
                            ),
                          )
                        : _CurrentNode(c: c, leaf: leaf),
                  ),
                  const SizedBox(width: 12),
                  _Orb(c: c, size: dense ? 58 : 84),
                ],
              ),
              const SizedBox(height: 12),
              V3ModeSwitch(
                c,
                height: dense ? 34 : 40,
                radius: 14,
                fontSize: 13,
                onDark: true,
              ),
              if (V3TakeoverModes.available(c)) ...[
                const SizedBox(height: 10),
                V3TakeoverModes(c, dense: dense),
              ],
              const SizedBox(height: 12),
              _RegionChips(
                c: c,
                regions: regions,
                best: best,
                onRegion: onRegion,
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class _Orb extends StatelessWidget {
  const _Orb({required this.c, required this.size});
  final V3Controller c;
  final double size;

  @override
  Widget build(BuildContext context) => PowerOrb(
    key: const Key('v3-power'),
    on: c.running,
    busy: c.working,
    onTap: c.togglePower,
    size: size,
  );
}

class _CurrentNode extends StatelessWidget {
  const _CurrentNode({required this.c, required this.leaf});
  final V3Controller c;
  final String? leaf;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final r = leaf == null ? null : _nodeRegion(c, leaf!);
    final count = c.homeMembers.length;
    final canPick = c.canOpenHomePicker;
    final heading = c.runMode == 'global' ? tr('全局出口（GLOBAL）') : tr('当前节点');
    final primaryTag =
        c.runMode == 'global' || c.isDirect || c.primaryGroup == null
        ? null
        : c.primaryGroupStatus == 'auto'
        ? '${c.primaryGroup!.name} · ${tr('自动')}'
        : c.primaryGroup!.name;
    final content = Row(
      children: [
        _CodeBadge(r?.code ?? '··'),
        const SizedBox(width: 12),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Text(heading, style: TextStyle(color: m.muted, fontSize: 12)),
                  if (primaryTag != null) ...[
                    const SizedBox(width: 4),
                    Flexible(
                      child: Text(
                        '· $primaryTag',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(color: m.muted, fontSize: 12),
                      ),
                    ),
                  ],
                ],
              ),
              Text(
                leaf ?? c.homePlaceholder,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  color: Colors.white,
                  fontSize: 16,
                  fontWeight: FontWeight.w700,
                ),
              ),
              const SizedBox(height: 4),
              // The delay line keeps its height while disconnected, so the
              // panel (and the globe above it) never changes size.
              SizedBox(
                height: 26,
                child: leaf == null
                    ? null
                    : Align(
                        alignment: Alignment.centerLeft,
                        child: DelayPill(
                          c.delayOf(leaf!),
                          testing: c.probes.testing.contains(leaf),
                          onTap: c.probes.available
                              ? () => c.probes.test(leaf!)
                              : null,
                        ),
                      ),
              ),
            ],
          ),
        ),
        if (canPick) ...[
          const SizedBox(width: 8),
          Container(
            key: const Key('v3-earth-expand-nodes'),
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
            decoration: BoxDecoration(
              color: Colors.white.withValues(alpha: 0.08),
              borderRadius: BorderRadius.circular(10),
              border: Border.all(color: Colors.white.withValues(alpha: 0.14)),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  count > 0 ? tr('{0} 节点', [count]) : tr('绑定主组'),
                  style: TextStyle(
                    color: Colors.white.withValues(alpha: 0.82),
                    fontSize: 11.5,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(width: 2),
                Icon(
                  Icons.unfold_more_rounded,
                  size: 15,
                  color: Colors.white.withValues(alpha: 0.78),
                ),
              ],
            ),
          ),
        ],
      ],
    );
    return Material(
      color: canPick
          ? Colors.white.withValues(alpha: 0.04)
          : Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: canPick
            ? BorderSide(color: Colors.white.withValues(alpha: 0.09))
            : BorderSide.none,
      ),
      child: InkWell(
        key: const Key('v3-earth-current-node'),
        borderRadius: BorderRadius.circular(16),
        onTap: canPick ? () => showV3NodePicker(context, c) : null,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          child: content,
        ),
      ),
    );
  }
}

/// Two-letter region code in a gradient tile (flag emoji do not render on
/// Windows, so codes are used everywhere).
class _CodeBadge extends StatelessWidget {
  const _CodeBadge(this.code, {this.size = 44});
  final String code;
  final double size;

  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    alignment: Alignment.center,
    decoration: BoxDecoration(
      gradient: Mimo.of(context).accent,
      borderRadius: BorderRadius.circular(size * 0.3),
    ),
    child: Text(
      code,
      style: TextStyle(
        color: Colors.white,
        fontWeight: FontWeight.w800,
        fontSize: size * 0.32,
        letterSpacing: 0.5,
      ),
    ),
  );
}

class _RegionChips extends StatelessWidget {
  const _RegionChips({
    required this.c,
    required this.regions,
    required this.best,
    required this.onRegion,
  });
  final V3Controller c;
  final List<RegionNodes> regions;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    // Same height with and without chips, so connecting does not resize the
    // panel and shrink the globe.
    return SizedBox(
      height: 40,
      child: regions.isEmpty
          ? Align(
              alignment: Alignment.centerLeft,
              child: Text(
                c.running ? tr('默认出口组里没有节点') : tr('连接后，节点会按地区出现在地球上'),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(color: m.muted, fontSize: 13),
              ),
            )
          : ListView.separated(
              scrollDirection: Axis.horizontal,
              itemCount: regions.length,
              separatorBuilder: (_, _) => const SizedBox(width: 8),
              itemBuilder: (context, i) {
                final r = regions[i];
                final b = best(r.nodes);
                return Material(
                  color: Colors.white.withValues(alpha: 0.07),
                  shape: StadiumBorder(
                    side: BorderSide(
                      color: Colors.white.withValues(alpha: 0.12),
                    ),
                  ),
                  child: InkWell(
                    customBorder: const StadiumBorder(),
                    onTap: () => onRegion(r),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(horizontal: 12),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Container(
                            width: 7,
                            height: 7,
                            decoration: BoxDecoration(
                              color: b == null ? m.muted : m.delay(b),
                              shape: BoxShape.circle,
                            ),
                          ),
                          const SizedBox(width: 7),
                          Text(
                            r.name,
                            style: const TextStyle(
                              color: Colors.white,
                              fontWeight: FontWeight.w600,
                              fontSize: 13,
                            ),
                          ),
                          const SizedBox(width: 6),
                          Text(
                            '${r.nodes.length}',
                            style: TextStyle(color: m.muted, fontSize: 12),
                          ),
                        ],
                      ),
                    ),
                  ),
                );
              },
            ),
    );
  }
}

/// Side by side: the connection card and the region list on the right.
class _SidePanel extends StatelessWidget {
  const _SidePanel({
    required this.c,
    required this.regions,
    required this.leaf,
    required this.best,
    required this.onRegion,
    this.compact = false,
  });

  /// A short screen (phone on its side): smaller orb and spacing.
  final bool compact;
  final V3Controller c;
  final List<RegionNodes> regions;
  final String? leaf;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final pad = MediaQuery.paddingOf(context);
    final mode = V3ModeSwitch(
      c,
      height: 40,
      radius: 14,
      fontSize: 13,
      onDark: true,
    );
    final takeover = V3TakeoverModes.available(c)
        ? [const SizedBox(height: 10), V3TakeoverModes(c)]
        : const <Widget>[];
    return Container(
      decoration: BoxDecoration(
        color: const Color(0xFF07080D),
        border: Border(left: BorderSide(color: m.border)),
      ),
      child: ListView(
        padding: EdgeInsets.fromLTRB(
          compact ? 12 : 20,
          (compact ? 12 : 20) + pad.top,
          compact ? 12 : 20,
          (compact ? 12 : 20) + pad.bottom,
        ),
        children: [
          Panel(
            padding: EdgeInsets.all(compact ? 14 : 20),
            child: compact
                ? Column(
                    children: [
                      Row(
                        children: [
                          Expanded(
                            child: _CurrentNode(c: c, leaf: leaf),
                          ),
                          const SizedBox(width: 8),
                          _Orb(c: c, size: 72),
                        ],
                      ),
                      const SizedBox(height: 10),
                      mode,
                      ...takeover,
                    ],
                  )
                : Column(
                    children: [
                      _Orb(c: c, size: 120),
                      const SizedBox(height: 16),
                      _CurrentNode(c: c, leaf: leaf),
                      const SizedBox(height: 16),
                      mode,
                      ...takeover,
                    ],
                  ),
          ),
          const SizedBox(height: 20),
          Row(
            children: [
              Text(
                tr('地区'),
                style: TextStyle(
                  color: m.muted,
                  fontWeight: FontWeight.w700,
                  fontSize: 12,
                  letterSpacing: 0.4,
                ),
              ),
              const Spacer(),
              if (regions.isNotEmpty && c.probes.available)
                TextButton.icon(
                  onPressed: () =>
                      c.testMany([for (final r in regions) ...r.nodes]),
                  icon: const Icon(Icons.bolt_rounded, size: 16),
                  label: Text(tr('全部测速')),
                ),
            ],
          ),
          const SizedBox(height: 4),
          if (regions.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 12),
              child: Text(
                c.running ? tr('默认出口组里没有节点') : tr('连接后，节点会按地区出现在地球上'),
                style: TextStyle(color: m.muted),
              ),
            ),
          for (final r in regions)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Panel(
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 12,
                ),
                onTap: () => onRegion(r),
                gradient: leaf != null && r.nodes.contains(leaf)
                    ? m.accentSoft
                    : null,
                child: Row(
                  children: [
                    _CodeBadge(r.region?.code ?? '?', size: 34),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            r.name,
                            style: const TextStyle(fontWeight: FontWeight.w700),
                          ),
                          Text(
                            tr('{0} 个节点', [r.nodes.length]),
                            style: TextStyle(color: m.muted, fontSize: 12),
                          ),
                        ],
                      ),
                    ),
                    DelayPill(
                      best(r.nodes),
                      key: Key('v3-earth-region-probe-${r.id}'),
                      testing: r.nodes.any(c.probes.testing.contains),
                      onTap: c.probes.available
                          ? () => c.testMany(r.nodes)
                          : null,
                    ),
                  ],
                ),
              ),
            ),
          // Traffic last: the switch, the mode and the nodes come first.
          const SizedBox(height: 12),
          _StatsCard(c),
        ],
      ),
    );
  }
}

/// Nodes of one region; tap to use it as the exit.
class _RegionSheet extends StatelessWidget {
  const _RegionSheet({
    required this.c,
    required this.regionId,
    required this.onPick,
  });
  final V3Controller c;
  final String regionId;
  final ValueChanged<String> onPick;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final m = Mimo.of(context);
      final regions = groupByRegion(c.homeLeaves, c);
      final r = regions.where((x) => x.id == regionId).firstOrNull;
      if (r == null) return const SizedBox(height: 120);
      final leaf = c.chosenNode;

      return ConstrainedBox(
        // Leave most of the globe visible so its turn to the region shows.
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.42,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 12, 8),
              child: Row(
                children: [
                  _CodeBadge(r.region?.code ?? '?', size: 40),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          r.name,
                          style: Theme.of(context).textTheme.titleLarge,
                        ),
                        Text(
                          tr('{0} 个节点', [r.nodes.length]),
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                      ],
                    ),
                  ),
                  if (c.probes.available)
                    TextButton.icon(
                      onPressed: () => c.testMany(r.nodes),
                      icon: const Icon(Icons.bolt_rounded, size: 18),
                      label: Text(tr('测速')),
                    ),
                ],
              ),
            ),
            Flexible(
              child: ListView.builder(
                shrinkWrap: true,
                padding: const EdgeInsets.fromLTRB(12, 0, 12, 20),
                itemCount: r.nodes.length,
                itemBuilder: (context, i) {
                  final n = r.nodes[i];
                  final sel = n == leaf;
                  return Padding(
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Panel(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 14,
                        vertical: 12,
                      ),
                      gradient: sel ? m.accentSoft : null,
                      onTap: c.canSelectLeaf(n) ? () => onPick(n) : null,
                      child: Row(
                        children: [
                          Icon(
                            sel
                                ? Icons.radio_button_checked_rounded
                                : Icons.radio_button_off_rounded,
                            size: 20,
                            color: sel
                                ? Theme.of(context).colorScheme.primary
                                : m.muted,
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Text(
                              n,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontWeight: sel
                                    ? FontWeight.w700
                                    : FontWeight.w500,
                              ),
                            ),
                          ),
                          DelayPill(
                            c.delayOf(n),
                            testing: c.probes.testing.contains(n),
                            onTap: c.probes.available
                                ? () => c.probes.test(n)
                                : null,
                          ),
                        ],
                      ),
                    ),
                  );
                },
              ),
            ),
          ],
        ),
      );
    },
  );
}

/// Stacked layout: four glass chips under the status line.
class _StatsStrip extends StatelessWidget {
  const _StatsStrip(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final conns = c.telemetry.connections;
    Widget chip(IconData icon, Color color, String v, String label) => Expanded(
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 8),
        decoration: BoxDecoration(
          color: Colors.white.withValues(alpha: 0.06),
          borderRadius: BorderRadius.circular(14),
          border: Border.all(color: Colors.white.withValues(alpha: 0.09)),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(icon, size: 12, color: color),
                const SizedBox(width: 3),
                Flexible(
                  child: Text(
                    label,
                    maxLines: 1,
                    overflow: TextOverflow.fade,
                    softWrap: false,
                    style: TextStyle(
                      fontSize: 10.5,
                      color: Colors.white.withValues(alpha: 0.55),
                    ),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 2),
            Text(
              v,
              maxLines: 1,
              overflow: TextOverflow.fade,
              softWrap: false,
              style: const TextStyle(
                color: Colors.white,
                fontSize: 13,
                fontWeight: FontWeight.w700,
                fontFeatures: [FontFeature.tabularFigures()],
              ),
            ),
          ],
        ),
      ),
    );
    return Row(
      children: [
        chip(
          Icons.arrow_upward_rounded,
          Mimo.cyan,
          fmtRate(c.telemetry.traffic?.upBytes ?? 0),
          tr('上传'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.arrow_downward_rounded,
          Mimo.violet,
          fmtRate(c.telemetry.traffic?.downBytes ?? 0),
          tr('下载'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.data_usage_rounded,
          Mimo.indigo,
          fmtBytes(
            (conns?.uploadTotalBytes ?? 0) + (conns?.downloadTotalBytes ?? 0),
          ),
          tr('本次流量'),
        ),
        const SizedBox(width: 8),
        chip(
          Icons.swap_vert_rounded,
          Mimo.of(context).good,
          '${conns?.connections.length ?? 0}',
          tr('连接'),
        ),
      ],
    );
  }
}

/// Side by side: rate chart and session totals.
class _StatsCard extends StatelessWidget {
  const _StatsCard(this.c);
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final conns = c.telemetry.connections;
    Widget metric(String label, String v, Color color) => Expanded(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              Container(
                width: 7,
                height: 7,
                decoration: BoxDecoration(
                  color: color,
                  borderRadius: BorderRadius.circular(2),
                ),
              ),
              const SizedBox(width: 5),
              Flexible(
                child: Text(
                  label,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(color: m.muted, fontSize: 11.5),
                ),
              ),
            ],
          ),
          const SizedBox(height: 2),
          Text(
            v,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(
              fontSize: 15,
              fontWeight: FontWeight.w700,
              fontFeatures: [FontFeature.tabularFigures()],
            ),
          ),
        ],
      ),
    );
    return Panel(
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              metric(
                tr('上传'),
                fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                Mimo.cyan,
              ),
              metric(
                tr('下载'),
                fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                Mimo.violet,
              ),
            ],
          ),
          const SizedBox(height: 10),
          RateChart(c.telemetry.history, height: 64, showGrid: false),
          const SizedBox(height: 10),
          Row(
            children: [
              metric(
                tr('本次上传'),
                fmtBytes(conns?.uploadTotalBytes ?? 0),
                Mimo.cyan,
              ),
              metric(
                tr('本次下载'),
                fmtBytes(conns?.downloadTotalBytes ?? 0),
                Mimo.violet,
              ),
              metric(tr('连接'), '${conns?.connections.length ?? 0}', m.good),
            ],
          ),
        ],
      ),
    );
  }
}

class _MiniHome extends StatelessWidget {
  const _MiniHome({
    required this.s,
    required this.leaf,
    required this.region,
    required this.onNode,
  });
  final V3Controller s;
  final String? leaf;
  final Region? region;
  final VoidCallback? onNode;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final pad = MediaQuery.paddingOf(context);
    return LayoutBuilder(
      builder: (context, c) {
        final orb = math
            .min(c.maxWidth * 0.5, c.maxHeight * 0.32)
            .clamp(56.0, 120.0);
        Widget rate(IconData i, Color col, int v) => Flexible(
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(i, size: 13, color: col),
              const SizedBox(width: 3),
              Flexible(
                child: Text(
                  fmtRate(v),
                  maxLines: 1,
                  overflow: TextOverflow.fade,
                  softWrap: false,
                  style: const TextStyle(
                    color: Colors.white,
                    fontSize: 12,
                    fontWeight: FontWeight.w700,
                    fontFeatures: [FontFeature.tabularFigures()],
                  ),
                ),
              ),
            ],
          ),
        );
        return Center(
          child: SingleChildScrollView(
            padding: EdgeInsets.fromLTRB(12, pad.top + 12, 12, 12),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 320),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      StatusDot(on: s.running),
                      const SizedBox(width: 6),
                      Text(
                        s.running ? tr('已连接') : tr('未连接'),
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 16,
                          fontWeight: FontWeight.w800,
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  Center(
                    child: _Orb(c: s, size: orb),
                  ),
                  const SizedBox(height: 12),
                  // The node: tap to pick another in its region.
                  Material(
                    color: Colors.white.withValues(alpha: 0.07),
                    shape: StadiumBorder(
                      side: BorderSide(
                        color: Colors.white.withValues(alpha: 0.12),
                      ),
                    ),
                    child: InkWell(
                      customBorder: const StadiumBorder(),
                      onTap: onNode,
                      child: Padding(
                        padding: const EdgeInsets.fromLTRB(5, 5, 10, 5),
                        child: Row(
                          children: [
                            _CodeBadge(region?.code ?? '··'),
                            const SizedBox(width: 8),
                            Expanded(
                              child: Text(
                                leaf ?? s.homePlaceholder,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: const TextStyle(
                                  color: Colors.white,
                                  fontSize: 13,
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                            ),
                            if (onNode != null)
                              Icon(
                                Icons.unfold_more_rounded,
                                size: 16,
                                color: m.muted,
                              ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 8),
                  // Speed, one strip.
                  Container(
                    height: 30,
                    padding: const EdgeInsets.symmetric(horizontal: 12),
                    decoration: BoxDecoration(
                      color: Colors.white.withValues(alpha: 0.07),
                      borderRadius: BorderRadius.circular(999),
                      border: Border.all(
                        color: Colors.white.withValues(alpha: 0.12),
                      ),
                    ),
                    child: Row(
                      mainAxisAlignment: MainAxisAlignment.spaceEvenly,
                      children: [
                        rate(
                          Icons.arrow_upward_rounded,
                          Mimo.cyan,
                          s.telemetry.traffic?.upBytes ?? 0,
                        ),
                        const SizedBox(width: 8),
                        rate(
                          Icons.arrow_downward_rounded,
                          Mimo.violet,
                          s.telemetry.traffic?.downBytes ?? 0,
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}

void _showExitProbeSheet(BuildContext context, V3Controller c) {
  showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    backgroundColor: Colors.transparent,
    barrierColor: Colors.black.withValues(alpha: 0.25),
    constraints: const BoxConstraints(maxWidth: 560),
    builder: (_) => _ExitProbeSheet(c: c),
  );
}

/// Secondary node sheet opened by the Earth page's locate icon: lists
/// unrecognized nodes strictly first, then all remaining nodes. Tapping a node
/// sends a real exit-location probe through that node to verify its true
/// egress country & IP.
class _ExitProbeSheet extends StatefulWidget {
  const _ExitProbeSheet({required this.c});
  final V3Controller c;

  @override
  State<_ExitProbeSheet> createState() => _ExitProbeSheetState();
}

class _ExitProbeSheetState extends State<_ExitProbeSheet> {
  final Map<String, String> _rowError = {};

  Future<void> _probeOne(String name) async {
    if (widget.c.locations.isProbing(name)) return;
    setState(() => _rowError.remove(name));
    V3NodeLocation? loc;
    try {
      loc = await widget.c.locations.probeExit(name, refresh: true);
    } catch (_) {
      if (!mounted) return;
      setState(() => _rowError[name] = tr('落地探测失败，请检查节点连通性'));
      return;
    }
    if (!mounted) return;
    if (loc != null && loc.country.isNotEmpty) {
      final region = regionByCode[loc.country];
      final label = region == null
          ? loc.country
          : (L10n.english ? region.en : region.zh);
      final detail = loc.exitIp.isNotEmpty ? '$label (${loc.exitIp})' : label;
      if (ScaffoldMessenger.maybeOf(context) != null) {
        snack(context, tr('已识别落地：{0} → {1}', [name, detail]));
      }
    } else {
      setState(() => _rowError[name] = tr('未能识别落地地区'));
    }
  }

  /// Asks what to probe, then probes it; the header shows the progress.
  Future<void> _probeBatch() async {
    final c = widget.c;
    if (c.locations.batch != null) return;
    var scope = ExitProbeScope.unrecognized;
    var refresh = false;
    List<String> targets() => exitProbeTargets(
      c.homeLeaves,
      scope,
      refresh: refresh,
      regionOf: (n) => _nodeRegion(c, n),
      locationOf: c.locations.of,
      isPlaced: (n) => c.locations.placeOf(n) != null,
    );
    final go = await showDialog<bool>(
      context: context,
      builder: (d) => StatefulBuilder(
        builder: (d, set) {
          final n = targets().length;
          return AlertDialog(
            title: Text(tr('批量检测落地')),
            content: SizedBox(
              width: 380,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  ExitProbeScopePicker(
                    value: scope,
                    onChanged: (v) => set(() => scope = v),
                  ),
                  SwitchListTile(
                    key: const Key('v3-exit-probe-refresh'),
                    dense: true,
                    value: refresh,
                    onChanged: (v) => set(() => refresh = v),
                    title: Text(tr('重新检测已有结果')),
                  ),
                  const SizedBox(height: 8),
                  Text(
                    key: const Key('v3-exit-probe-estimate'),
                    exitProbeEstimate(n),
                    style: Theme.of(d).textTheme.bodySmall,
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(d, false),
                child: Text(tr('取消')),
              ),
              FilledButton(
                key: const Key('v3-exit-probe-start'),
                onPressed: n == 0 ? null : () => Navigator.pop(d, true),
                child: Text(tr('开始')),
              ),
            ],
          );
        },
      ),
    );
    if (go != true || !mounted) return;
    final names = targets();
    setState(() => names.forEach(_rowError.remove));
    final done = await c.locations.probeExits(
      names,
      // A missing colo is never in a cached result.
      refresh: refresh || scope == ExitProbeScope.missingCity,
    );
    if (done != null && mounted) {
      snack(context, exitBatchSummary(done));
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final m = Mimo.of(context);
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) {
        final leaves = c.homeLeaves;
        final unrecognized = <String>[];
        final recognized = <String>[];
        for (final n in leaves) {
          if (_nodeRegion(c, n) == null) {
            unrecognized.add(n);
          } else {
            recognized.add(n);
          }
        }
        return DraggableScrollableSheet(
          initialChildSize: 0.62,
          minChildSize: 0.35,
          maxChildSize: 0.88,
          expand: false,
          builder: (_, sc) => Container(
            decoration: BoxDecoration(
              color: const Color(0xFF101322),
              borderRadius: const BorderRadius.vertical(
                top: Radius.circular(24),
              ),
              border: Border.all(color: Colors.white.withValues(alpha: 0.1)),
            ),
            child: Column(
              children: [
                const SizedBox(height: 10),
                Container(
                  width: 36,
                  height: 4,
                  decoration: BoxDecoration(
                    color: Colors.white.withValues(alpha: 0.2),
                    borderRadius: BorderRadius.circular(2),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 14, 16, 10),
                  child: Row(
                    children: [
                      Icon(Icons.travel_explore, color: Mimo.cyan, size: 22),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              tr('真实落地地区检测'),
                              style: const TextStyle(
                                color: Colors.white,
                                fontSize: 16,
                                fontWeight: FontWeight.w700,
                              ),
                            ),
                            const SizedBox(height: 2),
                            Text(
                              tr('点击节点经由该节点探测真实出口国家与 IP'),
                              style: TextStyle(
                                color: Colors.white.withValues(alpha: 0.6),
                                fontSize: 12,
                              ),
                            ),
                          ],
                        ),
                      ),
                      if (c.locations.batch case final batch?) ...[
                        const SizedBox.square(
                          dimension: 14,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        ),
                        const SizedBox(width: 8),
                        Text(
                          '${batch.done}/${batch.total}',
                          key: const Key('v3-exit-probe-progress'),
                          style: const TextStyle(color: Colors.white),
                        ),
                        TextButton(
                          key: const Key('v3-exit-probe-cancel'),
                          // Probes already running finish; no new one starts.
                          onPressed: batch.stopped
                              ? null
                              : c.locations.stopBatch,
                          child: Text(tr('停止')),
                        ),
                      ] else if (leaves.isNotEmpty)
                        TextButton.icon(
                          key: const Key('v3-exit-probe-batch'),
                          onPressed: _probeBatch,
                          icon: const Icon(Icons.radar_rounded, size: 16),
                          label: Text(tr('批量检测')),
                        ),
                    ],
                  ),
                ),
                Divider(height: 1, color: Colors.white.withValues(alpha: 0.08)),
                Expanded(
                  child: ListView(
                    controller: sc,
                    padding: const EdgeInsets.fromLTRB(16, 10, 16, 20),
                    children: [
                      if (unrecognized.isNotEmpty) ...[
                        _sectionLabel(
                          tr('未识别地区 ({0})', [unrecognized.length]),
                          m.fair,
                        ),
                        for (final n in unrecognized) _tile(n, m),
                        const SizedBox(height: 10),
                      ],
                      if (recognized.isNotEmpty) ...[
                        _sectionLabel(
                          tr('已识别节点 ({0})', [recognized.length]),
                          Colors.white70,
                        ),
                        for (final n in recognized) _tile(n, m),
                      ],
                    ],
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }

  Widget _sectionLabel(String text, Color color) => Padding(
    padding: const EdgeInsets.fromLTRB(4, 4, 4, 8),
    child: Text(
      text,
      style: TextStyle(
        color: color,
        fontSize: 12,
        fontWeight: FontWeight.w700,
        letterSpacing: 0.3,
      ),
    ),
  );

  Widget _tile(String name, Mimo m) {
    final c = widget.c;
    final region = _nodeRegion(c, name);
    final loc = c.locations.of(name);
    final busy = c.locations.isProbing(name);
    final err = _rowError[name];
    final flag = region == null ? '' : flagOf(region.code);
    final regionText = region == null
        ? tr('未识别地区')
        : (L10n.english ? region.en : region.zh);
    final place = region == null ? null : nodeCity(c, name, region);
    final subtitleParts = <String>[
      if (flag.isNotEmpty) '$flag $regionText' else regionText,
      if (loc != null && loc.isExit) ...[
        loc.exitIp.isNotEmpty ? tr('已验证落地 · {0}', [loc.exitIp]) : tr('已验证落地'),
        if (loc.checkedAt != null) fmtTime(loc.checkedAt),
        if (loc.stale) tr('建议重新检测'),
      ] else if (loc != null)
        tr('本地 GeoIP'),
      if (place != null) ...[
        place.city,
        place.basis,
        // The data centre the probe reached: near the exit, whatever city a
        // database files its IP under.
        if (loc != null &&
            loc.isExit &&
            loc.city.isNotEmpty &&
            loc.colo.isNotEmpty)
          tr('Cloudflare 机房 {0}', [loc.colo]),
      ] else if (c.locations.placeOf(name) != null)
        tr('手动设置'),
    ];
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        key: Key('v3-exit-probe-node-$name'),
        color: region == null
            ? m.fair.withValues(alpha: 0.08)
            : Colors.white.withValues(alpha: 0.05),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(14),
          side: BorderSide(
            color: region == null
                ? m.fair.withValues(alpha: 0.32)
                : Colors.white.withValues(alpha: 0.09),
          ),
        ),
        child: InkWell(
          borderRadius: BorderRadius.circular(14),
          onTap: busy ? null : () => _probeOne(name),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            child: Row(
              children: [
                _CodeBadge(region?.code ?? '??'),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        name,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 13.5,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      const SizedBox(height: 2),
                      Text(
                        err ?? subtitleParts.join(' · '),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          color: err != null
                              ? m.bad
                              : (loc?.isExit == true
                                    ? Mimo.cyan
                                    : Colors.white.withValues(alpha: 0.6)),
                          fontSize: 11.5,
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 8),
                if (c.supports('node.place'))
                  IconButton(
                    key: Key('v3-node-place-$name'),
                    tooltip: tr('修改位置'),
                    visualDensity: VisualDensity.compact,
                    color: Colors.white70,
                    iconSize: 18,
                    onPressed: () => showNodePlaceDialog(context, c, name),
                    icon: const Icon(Icons.edit_location_alt_outlined),
                  ),
                if (busy)
                  const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                else
                  Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 10,
                      vertical: 5,
                    ),
                    decoration: BoxDecoration(
                      color: Mimo.violet.withValues(alpha: 0.2),
                      borderRadius: BorderRadius.circular(999),
                      border: Border.all(
                        color: Mimo.violet.withValues(alpha: 0.45),
                      ),
                    ),
                    child: Text(
                      tr('检测'),
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 11.5,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
