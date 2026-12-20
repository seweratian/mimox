import 'dart:math' as math;
import 'dart:ui' as ui;

import 'package:flutter/services.dart' show rootBundle;

/// The part of the earth a zoomed globe shows, cut from the sharp surface
/// tiles (`assets/earth/detail`, see the README there): [left], [top],
/// [width] and [height] in pixels of a world map whose tiles are [tile]
/// pixels wide.
typedef DetailWindow = ({int left, int top, int width, int height, int tile});

/// Tiles across and down the world map, 15 degrees each.
const _across = 24, _down = 12;

/// Pixels per degree of the whole-earth texture, which is enough below it.
const _basePpd = 4096 / 360;

/// What to load for a globe of [radius] physical pixels that looks at
/// [lat], [lon] and whose box reaches [reach] pixels from its centre. Null
/// when the whole-earth texture is sharp enough.
DetailWindow? detailWindow({
  required double lat,
  required double lon,
  required double radius,
  required double reach,
}) {
  final ppd = radius * math.pi / 180;
  if (ppd < _basePpd * 1.1) return null;
  // The visible cap, in steps of 5 degrees so that small changes of the
  // layout keep the window.
  final seen = math.asin(math.min(1.0, reach / radius)) * 180 / math.pi;
  final cap = math.min(90.0, (seen / 5).ceil() * 5.0);
  final la = lat.roundToDouble(), lo = lon.roundToDouble();
  // Full size, half or a quarter: what the screen needs.
  var tile = 250;
  while (tile < 1000 && tile / 15 < ppd * 0.9) {
    tile *= 2;
  }
  // One texture of at most 4096 pixels: a view wider than that (near a pole,
  // or a large window) keeps the sharp part in its middle.
  final most = 4096 * 15 / tile / 2;
  final up = math.min(cap, most);
  final north = math.min(90.0, la + up), south = math.max(-90.0, la - up);
  // How far east and west the cap reaches.
  final k = math.sin(cap * math.pi / 180) / math.cos(la * math.pi / 180);
  final side = math.min(most, k >= 1 ? 180.0 : math.asin(k) * 180 / math.pi);
  int px(double degrees) => (degrees * tile / 15).round();
  return (
    left: px(lo - side + 180),
    top: px(90 - north),
    width: px(2 * side),
    height: px(north - south),
    tile: tile,
  );
}

/// A loaded [DetailWindow] and where it lies on the world map, in texture
/// coordinates of the whole map.
class EarthDetail {
  EarthDetail(this.window, this.image);
  final DetailWindow window;
  final ui.Image image;

  double get left => window.left / (_across * window.tile);
  double get top => window.top / (_down * window.tile);
  double get width => window.width / (_across * window.tile);
  double get height => window.height / (_down * window.tile);
}

/// The picture holds drawn tiles until rasterization. Limit simultaneous
/// asset buffers and codecs, and stop starting batches for superseded views.
Future<EarthDetail?> loadDetail(
  DetailWindow w,
  bool Function() cancelled,
) async {
  final recorder = ui.PictureRecorder();
  final canvas = ui.Canvas(recorder)
    ..drawColor(const ui.Color(0xFF0B0A32), ui.BlendMode.src);
  final paint = ui.Paint();
  Future<void> draw(int x, int y) async {
    final image = await _tile(x % _across, y, w.tile);
    if (image == null) return;
    try {
      if (!cancelled()) {
        canvas.drawImage(
          image,
          ui.Offset(
            (x * w.tile - w.left).toDouble(),
            (y * w.tile - w.top).toDouble(),
          ),
          paint,
        );
      }
    } finally {
      image.dispose();
    }
  }

  ui.Picture? picture;
  try {
    final batch = <Future<void>>[];
    for (var y = w.top ~/ w.tile; y * w.tile < w.top + w.height; y++) {
      for (
        var x = (w.left / w.tile).floor();
        x * w.tile < w.left + w.width;
        x++
      ) {
        batch.add(draw(x, y));
        if (batch.length == 4) {
          await Future.wait(batch);
          if (cancelled()) return null;
          batch.clear();
        }
      }
    }
    await Future.wait(batch);
    if (cancelled()) return null;
    picture = recorder.endRecording();
    return EarthDetail(w, await picture.toImage(w.width, w.height));
  } finally {
    (picture ?? recorder.endRecording()).dispose();
  }
}

/// Tiles without any land (row * 24 + column); they have no file.
const oceanTiles = <int>{
  0,
  1,
  2,
  20,
  58,
  72,
  73,
  74,
  94,
  98,
  99,
  104,
  105,
  118,
  122,
  123,
  129,
  147,
  148,
  154,
  161,
  185,
  186,
  193,
  194,
  195,
  196,
  197,
  201,
  202,
  204,
  207,
  208,
  210,
  216,
  217,
  218,
  219,
  220,
  221,
  227,
  229,
  234,
  235,
  236,
  237,
  240,
  241,
};

/// One tile [size] pixels wide; null for open ocean.
Future<ui.Image?> _tile(int x, int y, int size) async {
  if (oceanTiles.contains(y * _across + x)) return null;
  final data = await rootBundle.load('assets/earth/detail/${x}_$y.webp');
  final codec = await ui.instantiateImageCodec(
    data.buffer.asUint8List(data.offsetInBytes, data.lengthInBytes),
    targetWidth: size,
    targetHeight: size,
  );
  try {
    return (await codec.getNextFrame()).image;
  } finally {
    codec.dispose();
  }
}
