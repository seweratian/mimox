import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/earth/texture.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart';

void main() {
  testWidgets('small brand marks share a decode and adapt to display density', (
    tester,
  ) async {
    Future<void> show(double ratio) => tester.pumpWidget(
      MediaQuery(
        data: MediaQueryData(devicePixelRatio: ratio),
        child: const Directionality(
          textDirection: TextDirection.ltr,
          child: Row(children: [LogoMark(size: 32), LogoMark(size: 34)]),
        ),
      ),
    );
    List<String> names() => tester
        .widgetList<Image>(find.byType(Image))
        .map((i) => (i.image as AssetImage).assetName)
        .toList();

    await show(1.5);
    expect(names(), List.filled(2, 'assets/icon/icon_256.png'));
    await show(4);
    expect(names(), ['assets/icon/icon_256.png', 'assets/icon/icon_1024.png']);
    await show(2);
    expect(names(), List.filled(2, 'assets/icon/icon_256.png'));
  });

  testWidgets('power button keeps the latest action and disabled state', (
    tester,
  ) async {
    var count = 0;
    Future<void> show(bool on, VoidCallback? tap) async {
      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.dark),
          home: Center(
            child: PowerOrb(on: on, busy: tap == null, onTap: tap),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byType(PowerOrb));
      await tester.pumpAndSettle();
    }

    await show(false, () => count++);
    expect(count, 1);
    await show(true, null);
    expect(count, 1);
    await show(true, () => count += 10);
    expect(count, 11);
  });

  testWidgets('texture outlives source buffer and codec at requested size', (
    tester,
  ) async {
    await tester.runAsync(() async {
      final image = await decodeEarthTexture('assets/earth/clouds.jpg');
      final tile = await decodeEarthTexture(
        'assets/earth/clouds.jpg',
        size: 64,
      );
      try {
        expect((image.width, image.height), (2048, 1024));
        expect((tile.width, tile.height), (64, 64));
        expect((await tile.toByteData())?.lengthInBytes, 64 * 64 * 4);
      } finally {
        image.dispose();
        tile.dispose();
      }
    });
    expect(tester.takeException(), isNull);
  });
}
