import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/ambient_ticker.dart';
import 'package:mimox/ui/earth/globe.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart';

void main() {
  /// How many ticks a second of frames at 160 Hz gives, and the time told.
  Future<(int, double)> second(
    WidgetTester tester, {
    required bool smooth,
    required bool ambient,
  }) async {
    var n = 0, told = 0.0;
    final t = AmbientTicker(tester, (dt) {
      n++;
      told += dt;
    });
    t.run(smooth: smooth, ambient: ambient);
    for (var i = 0; i < 160; i++) {
      await tester.pump(const Duration(microseconds: 6250));
    }
    t.run(smooth: false, ambient: false);
    final stopped = n;
    await tester.pump(const Duration(seconds: 1));
    expect(n, stopped, reason: 'ticks after it stopped');
    t.dispose();
    return (n, told);
  }

  testWidgets(
    'a desktop draws ambient motion at 30 Hz and smooth motion at every frame',
    (tester) async {
      final (slow, slowTime) = await second(
        tester,
        smooth: false,
        ambient: true,
      );
      expect(slow, 30);
      expect(slowTime, closeTo(1, 0.05));
      for (final ambient in [true, false]) {
        final (n, time) = await second(tester, smooth: true, ambient: ambient);
        expect(n, greaterThan(150));
        expect(time, closeTo(1, 0.05));
      }
      expect(await second(tester, smooth: false, ambient: false), (0, 0.0));
    },
    variant: const TargetPlatformVariant({
      TargetPlatform.windows,
      TargetPlatform.linux,
      TargetPlatform.macOS,
    }),
  );

  testWidgets('a phone draws ambient motion at every frame', (tester) async {
    final (n, _) = await second(tester, smooth: false, ambient: true);
    expect(n, greaterThan(150));
  }, variant: TargetPlatformVariant.only(TargetPlatform.android));

  for (final (name, child) in [
    ('the power button', PowerOrb(on: true, busy: false, onTap: () {})),
    ('the globe', const Globe(pins: [], home: (lat: 31, lon: 121))),
  ]) {
    testWidgets('$name draws 30 frames a second, and none when switched off', (
      tester,
    ) async {
      motionAllowed = true;
      addTearDown(() {
        motionAllowed = false;
        ambientMotionEnabled.value = true;
      });
      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.dark, space: true),
          home: SizedBox.square(dimension: 300, child: child),
        ),
      );
      Future<int> frames() async {
        var n = 0;
        for (var i = 0; i < 160; i++) {
          // One screen refresh: timers run, then the frame asked for, if any.
          await tester.binding.delayed(const Duration(microseconds: 6250));
          if (!tester.binding.hasScheduledFrame) continue;
          n++;
          await tester.pump();
        }
        return n;
      }

      await frames(); // the first page's own transitions
      expect(await frames(), inInclusiveRange(28, 32));
      ambientMotionEnabled.value = false;
      await frames();
      expect(await frames(), 0);
      ambientMotionEnabled.value = true;
      expect(await frames(), inInclusiveRange(28, 33));
      await tester.pumpWidget(const SizedBox.shrink());
    }, variant: TargetPlatformVariant.only(TargetPlatform.windows));
  }

  testWidgets('it changes between the two without stopping', (tester) async {
    var n = 0;
    final t = AmbientTicker(tester, (_) => n++);
    addTearDown(t.dispose);
    Future<int> second({required bool smooth, required bool ambient}) async {
      t.run(smooth: smooth, ambient: ambient);
      n = 0;
      for (var i = 0; i < 160; i++) {
        await tester.pump(const Duration(microseconds: 6250));
      }
      return n;
    }

    final slow = inInclusiveRange(29, 31), every = inInclusiveRange(155, 161);
    expect(await second(smooth: false, ambient: true), slow);
    expect(await second(smooth: true, ambient: true), every);
    expect(await second(smooth: false, ambient: true), slow);
    expect(await second(smooth: false, ambient: false), 0);
  }, variant: TargetPlatformVariant.only(TargetPlatform.windows));
}
