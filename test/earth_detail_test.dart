import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/earth/detail.dart';
import 'package:mimox/ui/earth/globe.dart';
import 'package:mimox/ui/theme.dart';

void main() {
  test('a tile is either a file or listed as ocean', () {
    for (var y = 0; y < 12; y++) {
      for (var x = 0; x < 24; x++) {
        expect(
          File('assets/earth/detail/${x}_$y.webp').existsSync(),
          isNot(oceanTiles.contains(y * 24 + x)),
          reason: '${x}_$y',
        );
      }
    }
  });

  test('the window covers what the screen shows, within one texture', () {
    // The whole globe needs no more than the whole-earth texture.
    expect(detailWindow(lat: 36, lon: 136, radius: 500, reach: 700), isNull);
    for (final (lat, lon, radius) in [
      (36.0, 136.0, 1650.0),
      (22.0, 114.0, 3240.0),
      (-41.0, 174.0, 2000.0), // across the date line
      (54.0, -2.5, 1800.0),
      (70.0, 20.0, 2500.0), // sees the pole
    ]) {
      final w = detailWindow(lat: lat, lon: lon, radius: radius, reach: 1000)!;
      expect(w.width, lessThanOrEqualTo(4096));
      expect(w.height, lessThanOrEqualTo(4096));
      expect(w.top, greaterThanOrEqualTo(0));
      expect(w.top + w.height, lessThanOrEqualTo(12 * w.tile));
      // Centred on the point looked at, to the degree.
      expect((w.left + w.width / 2) / w.tile * 15 - 180, closeTo(lon, 0.6));
    }
  });

  testWidgets('nodes of one city share its dot though located apart', (
    tester,
  ) async {
    tester.view
      ..physicalSize = const Size(900, 900)
      ..devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    const apart = [(35.69, 139.69), (35.62, 139.75), (35.68, 139.65)];
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.dark, space: true),
        home: Globe(
          pins: const [],
          zoom: (lat: 36, lon: 136.5, span: 20),
          cities: const [(lat: 34.69, lon: 135.5, name: '大阪')],
          nodes: [
            for (final (i, (lat, lon)) in apart.indexed)
              GlobePin(
                id: '$i',
                lat: lat,
                lon: lon,
                label: '日本 0$i',
                place: '东京',
              ),
          ],
        ),
      ),
    );
    await tester.pump();
    // One label per node; lone dots would add a second, tappable spot each.
    final labels = tester.state<GlobeState>(find.byType(Globe)).nodeLabels;
    expect(labels.keys, unorderedEquals(['0', '1', '2']));
    final rects = labels.values.toList();
    expect(rects.every((r) => r.width > 30), isTrue);
    expect(rects[0].overlaps(rects[1]), isFalse);
    expect(rects[1].overlaps(rects[2]), isFalse);
  });
}
