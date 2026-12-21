import 'dart:async';
import 'dart:math' as math;
import 'dart:typed_data';
import 'dart:ui' as ui show FragmentProgram, FragmentShader, Image;

import 'dart:ui' show PointMode;

import 'package:flutter/foundation.dart'
    show TargetPlatform, ValueListenable, defaultTargetPlatform;
import 'package:flutter/scheduler.dart';
import 'package:material_ui/material_ui.dart';

import '../desktop_visibility.dart';
import '../theme.dart';
import '../widgets.dart'
    show ambientMotion, ambientMotionEnabled, motionAllowed;
import 'detail.dart';
import 'resources.dart';
import 'texture.dart';
import 'world_land.dart';

/// A landmark on the globe: one region with nodes in it, or one node while
/// the globe is zoomed into its country.
class GlobePin {
  const GlobePin({
    required this.id,
    required this.lat,
    required this.lon,
    required this.label,
    this.place = '',
    this.color,
    this.selected = false,
  });
  final String id;
  final double lat, lon;
  final String label;

  /// The city a node is in, written beside its dot. Nodes of one city share
  /// the dot, whatever spot each was located at.
  final String place;

  /// Delay colour (the region's best node, or the node); null = untested.
  final Color? color;
  final bool selected;
}

/// A country to zoom into: its centre and the span (degrees of arc across)
/// that should fill the globe's frame.
typedef GlobeZoom = ({double lat, double lon, double span});

/// Orthographic dot-matrix globe: drag to spin, idles with a slow rotation,
/// tap a landmark to open it. [focus] turns the globe to a point; [zoom]
/// turns and enlarges it until a country fills the frame, and shows [nodes]
/// there instead of the landmarks.
class Globe extends StatefulWidget {
  const Globe({
    super.key,
    required this.pins,
    this.home,
    this.focus,
    this.zoom,
    this.nodes = const [],
    this.zoomInsetBottom = 0,
    this.onPinTap,
    this.showArc = true,
    this.overlayOpacity,
  });
  final List<GlobePin> pins;

  /// The zoomed country's nodes, labelled by name; tap one through
  /// [GlobeState.nodeAt].
  final List<GlobePin> nodes;

  final GlobeZoom? zoom;

  /// How much of the globe's box, from the bottom, a sheet covers: the
  /// zoomed country is framed in the space above it.
  final double zoomInsetBottom;

  /// Fades the landmarks, labels, home and arc (not the globe itself), e.g.
  /// while the globe moves to a new layout.
  final ValueListenable<double>? overlayOpacity;
  final ({double lat, double lon})? home;
  final ({double lat, double lon})? focus;
  final ValueChanged<String>? onPinTap;
  final bool showArc;

  @override
  State<Globe> createState() => GlobeState();
}

class _Surface {
  _Surface(this.program, this.images);
  final ui.FragmentProgram program;
  final List<ui.Image> images;

  void dispose() {
    for (final image in images) {
      image.dispose();
    }
  }
}

/// Mutable samplers belong to one globe. Old painters can survive while
/// offstage, so invalidate their shader before releasing its textures.
class _Gpu {
  _Gpu(_Surface surface)
    : shader = surface.program.fragmentShader(),
      day = surface.images[0] {
    // These samplers and texel sizes stay fixed for this surface's lifetime.
    try {
      shader
        ..setFloat(9, 1 / day.width)
        ..setFloat(10, 1 / day.height)
        ..setImageSampler(0, day, filterQuality: FilterQuality.medium)
        ..setImageSampler(
          1,
          surface.images[1],
          filterQuality: FilterQuality.medium,
        )
        ..setImageSampler(
          2,
          surface.images[2],
          filterQuality: FilterQuality.medium,
        )
        ..setImageSampler(3, day, filterQuality: FilterQuality.low);
    } catch (_) {
      shader.dispose();
      rethrow;
    }
  }
  final ui.FragmentShader shader;
  final ui.Image day;
  bool disposed = false;
  EarthDetail? _detail;
  EarthDetail? get detail => _detail;
  set detail(EarthDetail? value) {
    shader.setImageSampler(
      3,
      value?.image ?? day,
      filterQuality: FilterQuality.low,
    );
    _detail = value;
  }

  void dispose() {
    disposed = true;
    shader.dispose();
    _detail = null;
  }
}

const _shader = 'shaders/earth.frag';
final _surfaces = EarthPool<String, _Surface>((path, cancelled) async {
  final program = await ui.FragmentProgram.fromAsset(path);
  if (cancelled()) return null;
  // NASA Blue Marble / Black Marble (public domain), clouds by Solar
  // System Scope (CC BY 4.0); see assets/earth/README.md.
  final imgs = await Future.wait([
    decodeEarthTexture('assets/earth/day.jpg'),
    decodeEarthTexture('assets/earth/night.jpg'),
    decodeEarthTexture('assets/earth/clouds.jpg'),
  ], cleanUp: (image) => image.dispose());
  return _Surface(program, imgs);
}, (surface) => surface.dispose());
final _details = EarthPool<DetailWindow, EarthDetail>(
  loadDetail,
  (d) => d.image.dispose(),
);

/// Unit vector towards the sun (world space) at [t]: subsolar latitude from
/// the solar declination, longitude from the UTC time of day.
({double x, double y, double z}) sunVector(DateTime t) {
  final u = t.toUtc();
  final doy = u.difference(DateTime.utc(u.year)).inHours / 24.0;
  final decl =
      -23.44 * math.cos(2 * math.pi / 365 * (doy + 10)) * math.pi / 180;
  final hours = u.hour + u.minute / 60 + u.second / 3600;
  final lon = -(hours - 12) * 15 * math.pi / 180;
  return (
    x: math.cos(decl) * math.sin(lon),
    y: math.sin(decl),
    z: math.cos(decl) * math.cos(lon),
  );
}

class _View extends ChangeNotifier {
  double lon = 110, lat = 18, t = 0;

  /// 0 = the whole globe, 1 = zoomed into a country of [span] degrees.
  double zoom = 0, span = 180;
  void tick() => notifyListeners();
}

/// A turn (and zoom) from where the globe is to a target, eased over 0.9 s.
class _Move {
  _Move(this.v, this.lon, this.lat, this.zoom)
    : lon0 = v.lon,
      lat0 = v.lat,
      zoom0 = v.zoom;
  final _View v;
  final double lon0, lat0, zoom0, lon, lat, zoom;
  double p = 0;

  /// Advances by [dt] seconds; false once it has arrived.
  bool step(double dt) {
    p = math.min(1.0, p + dt / 0.9);
    final e = Curves.easeInOutCubic.transform(p);
    v
      ..lon = lon0 + (lon - lon0) * e
      ..lat = lat0 + (lat - lat0) * e
      ..zoom = zoom0 + (zoom - zoom0) * e;
    return p < 1;
  }
}

class GlobeState extends State<Globe>
    with SingleTickerProviderStateMixin, WidgetsBindingObserver {
  final _v = _View();
  late final Ticker _ticker;
  Duration _last = Duration.zero;
  bool _dragging = false;
  double _idleFor = 10; // seconds since the last interaction
  double _spinLon = 0; // inertia after a fling, degrees per second
  _Move? _move;

  /// Node labels and dots as last painted, in the globe's coordinates.
  final _hits = <(String, Rect)>[];

  /// The node whose label or dot is at [global], while zoomed in.
  String? nodeAt(Offset global) {
    final box = context.findRenderObject() as RenderBox?;
    if (box == null || _v.zoom < 0.5) return null;
    final local = box.globalToLocal(global);
    for (final (id, rect) in _hits.reversed) {
      if (rect.contains(local)) return id;
    }
    return null;
  }

  /// Node labels as last painted, in global coordinates.
  @visibleForTesting
  Map<String, Rect> get nodeLabels {
    final box = context.findRenderObject()! as RenderBox;
    final o = box.localToGlobal(Offset.zero);
    return {for (final (id, rect) in _hits) id: rect.shift(o)};
  }

  @override
  void initState() {
    super.initState();
    final z = widget.zoom;
    final f = widget.focus ?? widget.home;
    if (z != null) {
      _v
        ..lon = z.lon
        ..lat = z.lat.clamp(-70.0, 70.0)
        ..zoom = 1
        ..span = z.span;
    } else if (f != null) {
      _v.lon = f.lon;
      _v.lat = f.lat.clamp(-50.0, 50.0) * 0.6;
    }
    _ticker = createTicker(_onTick);
    ambientMotionEnabled.addListener(_syncTicker);
    _syncTicker();
    WidgetsBinding.instance.addObserver(this);
    desktopWindowHidden.addListener(_syncVisibility);
    _lifecycle = WidgetsBinding.instance.lifecycleState;
  }

  AppLifecycleState? _lifecycle;
  bool _enabled = false;
  bool _active = false;
  Timer? _expiry;
  EarthLease<_Surface>? _surface;
  bool _waitingForSurface = false;
  _Gpu? _gpu;
  EarthLease<EarthDetail>? _pending, _displayed;
  DetailWindow? _wanted;

  @visibleForTesting
  bool get hasSurfaceLease => _surface != null;

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _enabled = TickerMode.valuesOf(context).enabled;
    _syncVisibility();
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    _lifecycle = state;
    _syncVisibility();
  }

  @override
  void didHaveMemoryPressure() {
    if (!_active) _release();
  }

  void _syncVisibility() {
    final hidden =
        desktopWindowHidden.value ||
        _lifecycle == AppLifecycleState.hidden ||
        _lifecycle == AppLifecycleState.paused ||
        _lifecycle == AppLifecycleState.detached;
    _active = _enabled && !hidden;
    _syncTicker();
    if (hidden) {
      _release();
    } else if (!_active) {
      if (_surface != null) {
        _expiry ??= Timer(const Duration(seconds: 5), _release);
      }
    } else {
      _expiry?.cancel();
      _expiry = null;
      if (_surface == null) {
        final lease = _surface = _surfaces.acquire(_shader);
        _waitingForSurface = defaultTargetPlatform == TargetPlatform.linux;
        unawaited(_attach(lease));
      }
    }
  }

  Future<void> _attach(EarthLease<_Surface> lease) async {
    final surface = await lease.ready;
    if (!mounted || _surface != lease) return;
    if (_waitingForSurface) setState(() => _waitingForSurface = false);
    if (surface == null) return;
    try {
      final gpu = _Gpu(surface);
      setState(() => _gpu = gpu);
    } catch (error) {
      debugPrint('earth shader unavailable: $error');
      _release();
    }
  }

  void _release() {
    _expiry?.cancel();
    _expiry = null;
    _gpu?.dispose();
    _gpu = null;
    _dropDetail();
    _surface?.release();
    _surface = null;
    _waitingForSurface = false;
  }

  /// Where a drag left the zoomed globe.
  ({double lat, double lon})? _dragged;

  /// Loads the sharp picture for a globe zoomed in at [at], if the screen
  /// shows more than the whole-earth texture holds.
  void _sharpen(({double lat, double lon}) at, Size size, double pixelRatio) {
    final r = _geometry(size, 1, widget.zoom!.span, widget.zoomInsetBottom).r;
    final want = detailWindow(
      lat: at.lat,
      lon: at.lon,
      radius: r * pixelRatio,
      reach: size.center(Offset.zero).distance * pixelRatio,
    );
    if (want == _wanted) return;
    _pending?.release();
    _pending = null;
    _wanted = want;
    if (want == null) {
      _dropDetail();
      return;
    }
    if (want == _gpu?.detail?.window) return;
    final lease = _pending = _details.acquire(want);
    unawaited(_showDetail(lease));
  }

  Future<void> _showDetail(EarthLease<EarthDetail> lease) async {
    final detail = await lease.ready;
    if (!mounted || _pending != lease) return;
    _pending = null;
    if (detail == null) {
      lease.release();
      return;
    }
    setState(() {
      _gpu!.detail = detail;
      _displayed?.release();
      _displayed = lease;
    });
  }

  void _dropDetail() {
    _wanted = null;
    _pending?.release();
    _pending = null;
    final gpu = _gpu;
    if (gpu != null && gpu.detail != null) {
      gpu.detail = null;
    }
    _displayed?.release();
    _displayed = null;
  }

  /// The globe moves on its own (drift) only with ambient motion; a drag,
  /// a fling or a focus change animates in light mode too, then it stops.
  void _syncTicker() {
    final moving = _dragging || _move != null || _spinLon.abs() > 0.5;
    final want = _active && motionAllowed && (ambientMotion || moving);
    if (want && !_ticker.isActive) {
      _last = Duration.zero;
      _ticker.start();
    } else if (!want && _ticker.isActive) {
      _ticker.stop();
    }
  }

  @override
  void didUpdateWidget(covariant Globe oldWidget) {
    super.didUpdateWidget(oldWidget);
    final f = widget.focus, z = widget.zoom;
    final refocus =
        f != null &&
        (oldWidget.focus?.lat != f.lat || oldWidget.focus?.lon != f.lon);
    if (z == oldWidget.zoom && !refocus) return;
    // Zoomed: the country's centre. Otherwise the new focus, or stay where
    // the zoom left the globe.
    var (lon, lat) = z != null
        ? (z.lon, z.lat.clamp(-70.0, 70.0))
        : refocus
        ? (f.lon, (f.lat * 0.75).clamp(-55.0, 55.0))
        : (_v.lon, _v.lat);
    // Take the short way round.
    while (lon - _v.lon > 180) {
      lon -= 360;
    }
    while (lon - _v.lon < -180) {
      lon += 360;
    }
    // Zooming out keeps the span the zoom had until the globe is whole.
    if (z != null) _v.span = z.span;
    _dragged = null;
    _move = _Move(_v, lon, lat, z == null ? 0 : 1);
    if (!motionAllowed) {
      // No animation (tests): arrive at once.
      _move!.step(1);
      _move = null;
      if (z == null) _dropDetail();
    }
    _idleFor = 0;
    _spinLon = 0;
    _syncTicker();
  }

  void _onTick(Duration now) {
    final dt = ((now - _last).inMicroseconds / 1e6).clamp(0.0, 0.1);
    _last = now;
    _v.t += dt;
    if (_move != null) {
      if (!_move!.step(dt)) {
        _move = null;
        if (widget.zoom == null) _dropDetail();
      }
    } else if (!_dragging && _v.zoom == 0) {
      _idleFor += dt;
      if (_spinLon.abs() > 0.5) {
        _v.lon -= _spinLon * dt;
        _spinLon *= math.pow(0.08, dt).toDouble();
      } else if (_idleFor > 6 && ambientMotion) {
        _v.lon += 3.5 * dt; // idle drift, west to east
      }
    }
    _v.tick();
    if (!ambientMotion) _syncTicker();
  }

  @override
  void dispose() {
    ambientMotionEnabled.removeListener(_syncTicker);
    _ticker.dispose();
    _v.dispose();
    WidgetsBinding.instance.removeObserver(this);
    desktopWindowHidden.removeListener(_syncVisibility);
    _release();
    super.dispose();
  }

  void _tap(Offset pos, Size size) {
    if (_v.zoom > 0) return; // zoomed: the page takes taps (nodeAt)
    final r = _radius(size);
    final c = size.center(Offset.zero);
    GlobePin? best;
    var bestD = 30.0;
    for (final p in widget.pins) {
      final q = _project(p.lat, p.lon, _v.lon, _v.lat);
      if (q.z < 0.05) continue;
      final d = (Offset(c.dx + r * q.x, c.dy - r * q.y) - pos).distance;
      if (d < bestD) {
        bestD = d;
        best = p;
      }
    }
    if (best != null) widget.onPinTap?.call(best.id);
  }

  @override
  Widget build(BuildContext context) {
    // Avoid compiling and rasterizing the temporary dot globe on Linux
    // software GL. A failed load still paints the fallback.
    if (_waitingForSurface) return const SizedBox.expand();
    final m = Mimo.of(context);
    return LayoutBuilder(
      builder: (context, c) {
        final size = Size(c.maxWidth, c.maxHeight);
        if (widget.zoom case final z? when _active && _gpu != null) {
          _sharpen(
            _dragged ?? (lat: z.lat.clamp(-70.0, 70.0), lon: z.lon),
            size,
            MediaQuery.devicePixelRatioOf(context),
          );
        }
        return GestureDetector(
          behavior: HitTestBehavior.opaque,
          onTapUp: (d) => _tap(d.localPosition, size),
          onPanStart: (_) {
            _dragging = true;
            // A drag cuts a turn short, never a zoom in or out halfway.
            _v.zoom = widget.zoom == null ? 0 : 1;
            _move = null;
            _spinLon = 0;
            _syncTicker();
          },
          onPanUpdate: (d) {
            final k = 180 / (math.pi * _radius(size));
            _v.lon -= d.delta.dx * k;
            _v.lat = (_v.lat + d.delta.dy * k).clamp(-70.0, 70.0);
          },
          onPanEnd: (d) {
            _dragging = false;
            _idleFor = 0;
            _spinLon =
                d.velocity.pixelsPerSecond.dx * 180 / (math.pi * _radius(size));
            _syncTicker();
            if (widget.zoom != null) {
              setState(() => _dragged = (lat: _v.lat, lon: _v.lon));
            }
          },
          child: CustomPaint(
            size: size,
            painter: _GlobePainter(
              _v,
              widget.pins,
              widget.nodes,
              widget.zoomInsetBottom,
              _hits,
              widget.home,
              widget.showArc,
              m,
              _gpu,
              _gpu?.detail,
              widget.overlayOpacity,
            ),
          ),
        );
      },
    );
  }
}

double _radius(Size s) => math.min(s.width, s.height) / 2 * 0.80;

/// Centre and radius of the globe in a box of [size]: the whole globe at
/// [zoom] 0; at 1 a country [span] degrees across fills the frame in the
/// space above [inset] (capped, small countries stay a little smaller).
({Offset c, double r}) _geometry(
  Size size,
  double zoom,
  double span,
  double inset,
) {
  final c0 = size.center(Offset.zero);
  final r0 = _radius(size);
  if (zoom <= 0) return (c: c0, r: r0);
  final h = math.max(size.height - inset, size.height * 0.35);
  final fit = math.min(size.width, h) / 2 * 0.86;
  final full = (fit / (r0 * math.sin(span / 2 * math.pi / 180))).clamp(
    1.0,
    6.0,
  );
  return (
    c: Offset.lerp(c0, Offset(c0.dx, math.min(c0.dy, h / 2)), zoom)!,
    r: r0 * math.pow(full, zoom),
  );
}

({double x, double y, double z}) _project(
  double lat,
  double lon,
  double lon0,
  double lat0,
) {
  final la = lat * math.pi / 180, lo = lon * math.pi / 180;
  return _rotate(
    math.cos(la) * math.sin(lo),
    math.sin(la),
    math.cos(la) * math.cos(lo),
    lon0,
    lat0,
  );
}

({double x, double y, double z}) _rotate(
  double x,
  double y,
  double z,
  double lon0,
  double lat0,
) {
  final l = lon0 * math.pi / 180, p = lat0 * math.pi / 180;
  final cl = math.cos(l), sl = math.sin(l), cp = math.cos(p), sp = math.sin(p);
  final x1 = x * cl - z * sl;
  final z1 = z * cl + x * sl;
  return (x: x1, y: y * cp - z1 * sp, z: y * sp + z1 * cp);
}

class _GlobePainter extends CustomPainter {
  _GlobePainter(
    this.v,
    this.pins,
    this.nodes,
    this.inset,
    this.hits,
    this.home,
    this.showArc,
    this.m,
    this.gpu,
    this.detail,
    this.overlay,
  ) : super(repaint: overlay == null ? v : Listenable.merge([v, overlay]));
  final ValueListenable<double>? overlay;
  final _Gpu? gpu;
  final EarthDetail? detail;
  final _View v;
  final List<GlobePin> pins, nodes;
  final double inset;

  /// Filled while painting: where each node's label and dot went.
  final List<(String, Rect)> hits;
  final ({double lat, double lon})? home;
  final bool showArc;
  final Mimo m;

  static const _ocean1 = Color(0xFF1E2A5E);
  static const _ocean2 = Color(0xFF0A0F2C);

  @override
  void paint(Canvas canvas, Size size) {
    final (:c, :r) = _geometry(size, v.zoom, v.span, inset);
    final lon0 = v.lon, lat0 = v.lat;
    // Zoomed in, the globe is larger than its box.
    if (v.zoom > 0) canvas.clipRect(Offset.zero & size);

    final g = gpu;
    if (g != null && !g.disposed) {
      final sun = sunVector(DateTime.now());
      final d = g.detail;
      g.shader
        ..setFloat(0, c.dx)
        ..setFloat(1, c.dy)
        ..setFloat(2, r)
        ..setFloat(3, lon0 * math.pi / 180)
        ..setFloat(4, lat0 * math.pi / 180)
        ..setFloat(5, sun.x)
        ..setFloat(6, sun.y)
        ..setFloat(7, sun.z)
        ..setFloat(8, v.t)
        ..setFloat(11, v.zoom)
        ..setFloat(12, d == null ? 0 : 1)
        ..setFloat(13, d?.left ?? 0)
        ..setFloat(14, d?.top ?? 0)
        ..setFloat(15, d?.width ?? 1)
        ..setFloat(16, d?.height ?? 1);
      canvas.drawRect(
        Rect.fromCircle(center: c, radius: r * 1.12),
        Paint()..shader = g.shader,
      );
    } else {
      _dotGlobe(canvas, c, r, lon0, lat0);
    }
    _overlays(canvas, c, r, lon0, lat0);
  }

  /// Fallback without the shader: dot-matrix land on a gradient sphere.
  void _dotGlobe(Canvas canvas, Offset c, double r, double lon0, double lat0) {
    // Atmosphere halo.
    canvas.drawCircle(
      c,
      r * 1.22,
      Paint()
        ..shader = RadialGradient(
          colors: [
            Mimo.indigo.withValues(alpha: 0.35),
            Mimo.violet.withValues(alpha: 0.10),
            Colors.transparent,
          ],
          stops: const [0.78, 0.88, 1],
        ).createShader(Rect.fromCircle(center: c, radius: r * 1.22)),
    );

    // Ocean.
    canvas.drawCircle(
      c,
      r,
      Paint()
        ..shader = RadialGradient(
          center: const Alignment(-0.35, -0.4),
          radius: 1.1,
          colors: const [_ocean1, _ocean2],
        ).createShader(Rect.fromCircle(center: c, radius: r)),
    );

    // Graticule.
    final grid = Paint()
      ..color = Colors.white.withValues(alpha: 0.05)
      ..style = PaintingStyle.stroke
      ..strokeWidth = 0.8;
    for (var lon = -180.0; lon < 180; lon += 30) {
      _polyline(
        canvas,
        [for (var lat = -90.0; lat <= 90; lat += 5) (lat, lon)],
        c,
        r,
        lon0,
        lat0,
        grid,
      );
    }
    for (var lat = -60.0; lat <= 60; lat += 30) {
      _polyline(
        canvas,
        [for (var lon = -180.0; lon <= 180; lon += 5) (lat, lon)],
        c,
        r,
        lon0,
        lat0,
        grid,
      );
    }

    // Land, in four brightness bands so the limb fades.
    final pts = landPoints();
    final bands = List.generate(4, (_) => <double>[]);
    final l = lon0 * math.pi / 180, p = lat0 * math.pi / 180;
    final cl = math.cos(l),
        sl = math.sin(l),
        cp = math.cos(p),
        sp = math.sin(p);
    for (var i = 0; i < pts.length; i += 3) {
      final x = pts[i], y = pts[i + 1], z = pts[i + 2];
      final x1 = x * cl - z * sl;
      final z1 = z * cl + x * sl;
      final z2 = y * sp + z1 * cp;
      if (z2 <= 0.02) continue;
      final y2 = y * cp - z1 * sp;
      bands[math.min(3, (z2 * 4).floor())]
        ..add(c.dx + r * x1)
        ..add(c.dy - r * y2);
    }
    final dot = r / 95;
    for (var b = 0; b < 4; b++) {
      if (bands[b].isEmpty) continue;
      final paint = Paint()
        ..color = Color.lerp(
          Mimo.indigo,
          Mimo.cyan,
          b / 3,
        )!.withValues(alpha: 0.25 + 0.22 * b)
        ..strokeWidth = dot * (0.75 + 0.12 * b)
        ..strokeCap = StrokeCap.round;
      canvas.drawRawPoints(
        PointMode.points,
        Float32List.fromList(bands[b]),
        paint,
      );
    }

    // Rim light.
    canvas.drawCircle(
      c,
      r,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.2
        ..shader = SweepGradient(
          colors: [
            Mimo.cyan.withValues(alpha: 0.6),
            Mimo.violet.withValues(alpha: 0.15),
            Mimo.cyan.withValues(alpha: 0.6),
          ],
        ).createShader(Rect.fromCircle(center: c, radius: r)),
    );
  }

  void _overlays(Canvas canvas, Offset c, double r, double lon0, double lat0) {
    hits.clear();
    _faded(canvas, overlay?.value ?? 1, () {
      _overlaysOpaque(canvas, c, r, lon0, lat0);
      _faded(canvas, v.zoom, () => _nodes(canvas, c, r, lon0, lat0));
    });
  }

  /// Paints [draw] at opacity [a].
  void _faded(Canvas canvas, double a, VoidCallback draw) {
    if (a <= 0) return;
    if (a >= 1) return draw();
    canvas.saveLayer(null, Paint()..color = Color.fromRGBO(0, 0, 0, a));
    draw();
    canvas.restore();
  }

  void _overlaysOpaque(
    Canvas canvas,
    Offset c,
    double r,
    double lon0,
    double lat0,
  ) {
    // Home and the arc to the selected landmark.
    final h = home;
    final sel = pins.where((p) => p.selected).firstOrNull;
    if (h != null) {
      final q = _project(h.lat, h.lon, lon0, lat0);
      if (q.z > 0) {
        final o = Offset(c.dx + r * q.x, c.dy - r * q.y);
        canvas.drawCircle(o, 4, Paint()..color = Colors.white);
        canvas.drawCircle(
          o,
          4 + 6 * ((v.t * 0.8) % 1),
          Paint()
            ..style = PaintingStyle.stroke
            ..strokeWidth = 1.2
            ..color = Colors.white.withValues(alpha: 1 - (v.t * 0.8) % 1),
        );
      }
      if (showArc && sel != null) {
        _arc(canvas, c, r, h.lat, h.lon, sel.lat, sel.lon, lon0, lat0);
      }
    }

    // Landmarks give way to the nodes while zoomed in.
    _faded(canvas, 1 - v.zoom, () => _landmarks(canvas, c, r, lon0, lat0));
  }

  void _landmarks(Canvas canvas, Offset c, double r, double lon0, double lat0) {
    final visible = <(GlobePin, Offset, double)>[];
    for (final pin in pins) {
      final q = _project(pin.lat, pin.lon, lon0, lat0);
      if (q.z < 0.05) continue;
      visible.add((pin, Offset(c.dx + r * q.x, c.dy - r * q.y), q.z));
    }
    // Dots back to front, then labels: the selected one first, then by
    // closeness to the viewer; a label that would overlap one already placed
    // tries the other sides and is left out if none is free.
    visible.sort((a, b) => a.$3.compareTo(b.$3));
    for (final (pin, o, z) in visible) {
      _dot(canvas, pin, o, z);
    }
    final order = [...visible]
      ..sort(
        (a, b) => a.$1.selected != b.$1.selected
            ? (a.$1.selected ? -1 : 1)
            : b.$3.compareTo(a.$3),
      );
    final placed = <Rect>[
      for (final (_, o, _) in visible) Rect.fromCircle(center: o, radius: 5),
    ];
    for (final (pin, o, z) in order) {
      _label(canvas, pin, o, z, placed);
    }
  }

  /// The zoomed country's nodes: a dot where each place is and a label per
  /// node. Several nodes at one place fan out around it on leader lines,
  /// moving outwards ring by ring until a label finds free space.
  void _nodes(Canvas canvas, Offset c, double r, double lon0, double lat0) {
    final at = <Object, List<GlobePin>>{};
    for (final n in nodes) {
      at
          .putIfAbsent(n.place.isEmpty ? (n.lat, n.lon) : n.place, () => [])
          .add(n);
    }
    final spots = <(Offset, List<GlobePin>)>[];
    for (final group in at.values) {
      final q = _project(group.first.lat, group.first.lon, lon0, lat0);
      if (q.z < 0.05) continue;
      spots.add((Offset(c.dx + r * q.x, c.dy - r * q.y), group));
    }
    final placed = [
      for (final (o, _) in spots) Rect.fromCircle(center: o, radius: 6),
    ];
    final line = Paint()
      ..strokeWidth = 1
      ..color = Colors.white.withValues(alpha: 0.45);
    // Lone nodes first: they want the space right beside their dot.
    spots.sort((a, b) => a.$2.length.compareTo(b.$2.length));
    for (final (o, group) in spots) {
      if (group.first.place.isEmpty) continue;
      _cityName(canvas, o, group.first.place, placed);
    }
    for (final (o, group) in spots) {
      final n = group.length;
      final base = n == 1 ? 8.0 : math.max(30.0, n * 7.5);
      for (var i = 0; i < n; i++) {
        final pin = group[i];
        final tp = TextPainter(
          text: TextSpan(
            text: pin.label,
            style: TextStyle(
              color: Colors.white,
              fontSize: 12,
              fontWeight: pin.selected ? FontWeight.w800 : FontWeight.w600,
            ),
          ),
          maxLines: 1,
          ellipsis: '…',
          textDirection: TextDirection.ltr,
        )..layout(maxWidth: 120);
        final size = Size(tp.width + 24, tp.height + 8);
        final a = n == 1 ? 0.0 : -math.pi / 2 + 2 * math.pi * i / n;
        // Rings outwards; past the first also a little to either side.
        (Rect, Offset)? spot;
        (Rect, Offset)? first;
        search:
        for (var ring = 0; ring < 4; ring++) {
          for (final da in ring == 0 ? const [0.0] : [0.0, 0.35, -0.35]) {
            final cand = _labelAt(o, a + da, base + ring * 30, size);
            first ??= cand;
            if (placed.any((p) => p.overlaps(cand.$1.inflate(2)))) continue;
            spot = cand;
            break search;
          }
        }
        if (spot == null && !pin.selected) {
          tp.dispose();
          continue;
        }
        final (box, end) = spot ?? first!;
        placed.add(box);
        if (n > 1) canvas.drawLine(o, end, line);
        _nodeLabel(canvas, pin, box, tp);
        tp.dispose();
        hits.add((pin.id, box.inflate(3)));
      }
      canvas.drawCircle(
        o,
        6,
        Paint()..color = Mimo.cyan.withValues(alpha: 0.3),
      );
      canvas.drawCircle(o, 3.5, Paint()..color = Colors.white);
      if (n == 1) {
        hits.add((group.single.id, Rect.fromCircle(center: o, radius: 14)));
      }
    }
  }

  /// Writes the [name] of a city with nodes on the land beside its dot at
  /// [o], on the first free side.
  void _cityName(Canvas canvas, Offset o, String name, List<Rect> placed) {
    final tp = TextPainter(
      text: TextSpan(
        text: name,
        style: const TextStyle(
          color: Colors.white,
          fontSize: 14,
          fontWeight: FontWeight.w800,
          shadows: [Shadow(blurRadius: 3), Shadow(blurRadius: 6)],
        ),
      ),
      maxLines: 1,
      ellipsis: '…',
      textDirection: TextDirection.ltr,
    )..layout(maxWidth: 140);
    final w = tp.width, h = tp.height;
    final sides = [
      Rect.fromLTWH(o.dx - w / 2, o.dy + 9, w, h),
      Rect.fromLTWH(o.dx - w / 2, o.dy - 9 - h, w, h),
      Rect.fromLTWH(o.dx + 9, o.dy - h / 2, w, h),
      Rect.fromLTWH(o.dx - 9 - w, o.dy - h / 2, w, h),
    ];
    final box = sides.firstWhere(
      (s) => !placed.any((p) => p.overlaps(s)),
      orElse: () => sides.first,
    );
    placed.add(box);
    tp.paint(canvas, box.topLeft);
    tp.dispose();
  }

  /// A label box of [size] beside the point [radius] away from [o] towards
  /// [angle], touching it with the side facing [o]; and that point.
  (Rect, Offset) _labelAt(Offset o, double angle, double radius, Size size) {
    final cos = math.cos(angle), sin = math.sin(angle);
    final p = o + Offset(cos, sin) * radius;
    return (
      Rect.fromLTWH(
        p.dx - size.width * (1 - cos) / 2,
        p.dy - size.height * (1 - sin) / 2,
        size.width,
        size.height,
      ),
      p,
    );
  }

  /// Node labels stay bright and solid (they are tappable): the delay
  /// colour as a dot, the exit node in the accent colour.
  void _nodeLabel(Canvas canvas, GlobePin pin, Rect box, TextPainter tp) {
    final rr = RRect.fromRectAndRadius(box, Radius.circular(box.height / 2));
    canvas.drawRRect(
      rr,
      Paint()
        ..color = pin.selected
            ? Mimo.violet.withValues(alpha: 0.95)
            : const Color(0xFF141B4A).withValues(alpha: 0.94),
    );
    canvas.drawRRect(
      rr,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1
        ..color = (pin.selected ? Colors.white : Mimo.cyan).withValues(
          alpha: 0.7,
        ),
    );
    canvas.drawCircle(
      Offset(box.left + 10, box.center.dy),
      3.5,
      Paint()..color = pin.color ?? const Color(0xFFB8C0E0),
    );
    tp.paint(canvas, Offset(box.left + 17, box.top + 4));
  }

  void _polyline(
    Canvas canvas,
    List<(double, double)> pts,
    Offset c,
    double r,
    double lon0,
    double lat0,
    Paint paint,
  ) {
    final path = Path();
    var pen = false;
    for (final (lat, lon) in pts) {
      final q = _project(lat, lon, lon0, lat0);
      if (q.z < 0) {
        pen = false;
        continue;
      }
      final o = Offset(c.dx + r * q.x, c.dy - r * q.y);
      pen ? path.lineTo(o.dx, o.dy) : path.moveTo(o.dx, o.dy);
      pen = true;
    }
    canvas.drawPath(path, paint);
  }

  /// Great-circle arc lifted off the surface, with a light running along it.
  void _arc(
    Canvas canvas,
    Offset c,
    double r,
    double lat1,
    double lon1,
    double lat2,
    double lon2,
    double lon0,
    double lat0,
  ) {
    ({double x, double y, double z}) vec(double lat, double lon) {
      final la = lat * math.pi / 180, lo = lon * math.pi / 180;
      return (
        x: math.cos(la) * math.sin(lo),
        y: math.sin(la),
        z: math.cos(la) * math.cos(lo),
      );
    }

    final a = vec(lat1, lon1), b = vec(lat2, lon2);
    final dot = (a.x * b.x + a.y * b.y + a.z * b.z).clamp(-1.0, 1.0);
    final omega = math.acos(dot);
    if (omega < 0.01) return;
    // Unit tangent at a towards b. Antipodes admit infinitely many great
    // circles: pick a stable perpendicular instead of dividing by sin(pi).
    var x = b.x - dot * a.x, y = b.y - dot * a.y, z = b.z - dot * a.z;
    if (x * x + y * y + z * z < 1e-24) {
      (x, y, z) = a.x.abs() > a.z.abs() ? (-a.y, a.x, 0.0) : (0.0, -a.z, a.y);
    }
    final length = math.sqrt(x * x + y * y + z * z);
    final lift = 0.08 + 0.22 * omega / math.pi;
    const n = 64;
    final pts = <Offset?>[];
    for (var i = 0; i <= n; i++) {
      final t = i / n;
      final s1 = math.cos(t * omega), s2 = math.sin(t * omega) / length;
      final h = 1 + lift * math.sin(math.pi * t);
      final q = _rotate(
        (a.x * s1 + x * s2) * h,
        (a.y * s1 + y * s2) * h,
        (a.z * s1 + z * s2) * h,
        lon0,
        lat0,
      );
      // Hidden behind the globe?
      final behind = q.z < 0 && (q.x * q.x + q.y * q.y) < 1;
      pts.add(behind ? null : Offset(c.dx + r * q.x, c.dy - r * q.y));
    }
    final path = Path();
    var pen = false;
    for (final o in pts) {
      if (o == null) {
        pen = false;
        continue;
      }
      pen ? path.lineTo(o.dx, o.dy) : path.moveTo(o.dx, o.dy);
      pen = true;
    }
    canvas.drawPath(
      path,
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1.6
        ..strokeCap = StrokeCap.round
        ..color = Mimo.cyan.withValues(alpha: 0.55),
    );
    final k = ((v.t * 0.45) % 1 * n).floor();
    for (var j = 0; j < 6; j++) {
      final o = pts[(k - j).clamp(0, n)];
      if (o == null) continue;
      canvas.drawCircle(
        o,
        3.2 - j * 0.45,
        Paint()..color = Colors.white.withValues(alpha: 0.9 - j * 0.14),
      );
    }
  }

  void _dot(Canvas canvas, GlobePin pin, Offset o, double z) {
    final color = pin.color ?? const Color(0xFFB8C0E0);
    final alpha = (0.45 + z).clamp(0.0, 1.0);
    if (pin.selected) {
      for (var k = 0; k < 2; k++) {
        final ph = (v.t * 0.7 + k * 0.5) % 1;
        canvas.drawCircle(
          o,
          8 + 22 * ph,
          Paint()
            ..style = PaintingStyle.stroke
            ..strokeWidth = 1.5
            ..color = Mimo.cyan.withValues(alpha: (1 - ph) * 0.8),
        );
      }
    }
    canvas.drawCircle(
      o,
      pin.selected ? 9 : 7,
      Paint()..color = color.withValues(alpha: 0.25 * alpha),
    );
    canvas.drawCircle(
      o,
      pin.selected ? 5 : 3.6,
      Paint()
        ..color = (pin.selected ? Colors.white : color).withValues(
          alpha: alpha,
        ),
    );
  }

  void _label(
    Canvas canvas,
    GlobePin pin,
    Offset o,
    double z,
    List<Rect> placed,
  ) {
    final alpha = (0.45 + z).clamp(0.0, 1.0);
    final tp = TextPainter(
      text: TextSpan(
        text: pin.label,
        style: TextStyle(
          color: Colors.white.withValues(alpha: alpha),
          fontSize: pin.selected ? 12.5 : 11,
          fontWeight: pin.selected ? FontWeight.w700 : FontWeight.w600,
        ),
      ),
      textDirection: TextDirection.ltr,
    )..layout();
    final w = tp.width + 12, h = tp.height + 6;
    final candidates = [
      Rect.fromLTWH(o.dx + 10, o.dy - h / 2, w, h),
      Rect.fromLTWH(o.dx - 10 - w, o.dy - h / 2, w, h),
      Rect.fromLTWH(o.dx - w / 2, o.dy - 10 - h, w, h),
      Rect.fromLTWH(o.dx - w / 2, o.dy + 10, w, h),
    ];
    final mine = Rect.fromCircle(center: o, radius: 5);
    Rect? box;
    for (final cand in candidates) {
      if (placed.any((r) => r != mine && r.overlaps(cand.inflate(2)))) continue;
      box = cand;
      break;
    }
    if (box == null) {
      if (!pin.selected) {
        tp.dispose();
        return;
      }
      box = candidates.first;
    }
    placed.add(box);
    canvas.drawRRect(
      RRect.fromRectAndRadius(box, const Radius.circular(8)),
      Paint()
        ..color = (pin.selected ? Mimo.violet : const Color(0xFF0B1030))
            .withValues(alpha: (pin.selected ? 0.92 : 0.7) * alpha),
    );
    canvas.drawRRect(
      RRect.fromRectAndRadius(box, const Radius.circular(8)),
      Paint()
        ..style = PaintingStyle.stroke
        ..strokeWidth = 0.8
        ..color = Colors.white.withValues(alpha: 0.18 * alpha),
    );
    tp.paint(canvas, Offset(box.left + 6, box.top + 3));
    tp.dispose();
  }

  @override
  bool shouldRepaint(covariant _GlobePainter old) =>
      old.pins != pins ||
      old.nodes != nodes ||
      old.detail != detail ||
      old.inset != inset ||
      old.home != home ||
      old.m != m ||
      old.gpu != gpu;
}

/// Faint stars behind the globe.
class StarField extends StatelessWidget {
  const StarField({super.key});
  @override
  Widget build(BuildContext context) =>
      CustomPaint(painter: _Stars(), size: Size.infinite);
}

class _Stars extends CustomPainter {
  @override
  void paint(Canvas canvas, Size size) {
    final rnd = math.Random(7);
    for (var i = 0; i < 140; i++) {
      final o = Offset(
        rnd.nextDouble() * size.width,
        rnd.nextDouble() * size.height,
      );
      canvas.drawCircle(
        o,
        rnd.nextDouble() * 1.1 + 0.2,
        Paint()
          ..color = Colors.white.withValues(
            alpha: rnd.nextDouble() * 0.5 + 0.1,
          ),
      );
    }
  }

  @override
  bool shouldRepaint(covariant CustomPainter oldDelegate) => false;
}
