import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/desktop_visibility.dart';
import 'package:mimox/ui/earth/globe.dart';
import 'package:mimox/ui/earth/resources.dart';
import 'package:mimox/ui/theme.dart';

void main() {
  test(
    'share a pending texture and discard a stale same-key completion',
    () async {
      final loads = <Completer<int>>[];
      final cancelled = <bool Function()>[];
      final disposed = <int>[];
      final pool = EarthPool<String, int>((key, check) {
        cancelled.add(check);
        loads.add(Completer<int>());
        return loads.last.future;
      }, disposed.add);
      final first = pool.acquire('world');
      final other = pool.acquire('world');
      expect(loads, hasLength(1));
      first.release();
      expect(cancelled.first(), isFalse);
      other.release();
      expect(cancelled.first(), isTrue);
      final current = pool.acquire('world');
      loads.last.complete(2);
      expect(await current.ready, 2);
      loads.first.complete(1);
      expect(await first.ready, isNull);
      expect(disposed, [1]);
      final mirror = pool.acquire('world');
      current.release();
      expect(await mirror.ready, 2);
      expect(disposed, [1]);
      mirror.release();
      expect(disposed, [1, 2]);
    },
  );

  Widget app(bool visible) => MaterialApp(
    theme: buildMimoTheme(Brightness.dark, space: true),
    home: TickerMode(
      enabled: visible,
      child: const Globe(
        pins: [],
        zoom: (lat: 36, lon: 136.5, span: 20),
        nodes: [GlobePin(id: 'a', lat: 36, lon: 136.5, label: 'A')],
      ),
    ),
  );

  testWidgets('repeated tab, tray and restore cycles retain the zoomed state', (
    tester,
  ) async {
    addTearDown(() => desktopWindowHidden.value = false);
    await tester.pumpWidget(app(true));
    final state = tester.state<GlobeState>(find.byType(Globe));
    final initial = state.nodeLabels;
    expect(initial, contains('a'));
    for (var i = 0; i < 50; i++) {
      await tester.pumpWidget(app(false));
      await tester.pump(Duration(seconds: i.isEven ? 1 : 6));
      expect(state.hasSurfaceLease, i.isEven);
      await tester.pumpWidget(app(true));
      expect(state.hasSurfaceLease, isTrue);
      desktopWindowHidden.value = true;
      expect(state.hasSurfaceLease, isFalse);
      await tester.pump();
      desktopWindowHidden.value = false;
      await tester.pump();
      expect(state.hasSurfaceLease, isTrue);
      expect(state.nodeLabels, initial);
      expect(tester.takeException(), isNull);
    }
    await tester.pumpWidget(const SizedBox.shrink());
    expect(state.hasSurfaceLease, isFalse);
  });

  testWidgets('tab grace, cancellation and pressure', (tester) async {
    await tester.pumpWidget(app(false));
    final globe = tester.state<GlobeState>(find.byType(Globe));
    expect(globe.hasSurfaceLease, isFalse);
    await tester.pumpWidget(app(true));
    expect(globe.hasSurfaceLease, isTrue);
    tester.binding.handleMemoryPressure();
    expect(globe.hasSurfaceLease, isTrue);
    await tester.pumpWidget(app(false));
    await tester.pump(const Duration(seconds: 4));
    expect(globe.hasSurfaceLease, isTrue);
    await tester.pumpWidget(app(true));
    await tester.pump(const Duration(seconds: 2));
    expect(globe.hasSurfaceLease, isTrue);
    await tester.pumpWidget(app(false));
    await tester.pump(const Duration(seconds: 5));
    expect(globe.hasSurfaceLease, isFalse);
    await tester.pumpWidget(app(true));
    await tester.pumpWidget(app(false));
    tester.binding.handleMemoryPressure();
    expect(globe.hasSurfaceLease, isFalse);
    await tester.pumpWidget(const SizedBox());
  });

  testWidgets(
    'focus loss retains, desktop and lifecycle hide release before paint',
    (tester) async {
      addTearDown(() => desktopWindowHidden.value = false);
      await tester.pumpWidget(app(true));
      final globe = tester.state<GlobeState>(find.byType(Globe));
      final labels = globe.nodeLabels;
      expect(labels, contains('a'));
      final lifecycle = tester.binding.handleAppLifecycleStateChanged;
      lifecycle(AppLifecycleState.inactive);
      expect(globe.hasSurfaceLease, isTrue);
      desktopWindowHidden.value = true;
      expect(globe.hasSurfaceLease, isFalse);
      lifecycle(AppLifecycleState.hidden);
      desktopWindowHidden.value = false;
      expect(globe.hasSurfaceLease, isFalse);
      lifecycle(AppLifecycleState.inactive);
      lifecycle(AppLifecycleState.resumed);
      expect(globe.hasSurfaceLease, isTrue);
      await tester.pumpWidget(app(true));
      expect(globe.nodeLabels, labels);
      lifecycle(AppLifecycleState.inactive);
      lifecycle(AppLifecycleState.hidden);
      expect(globe.hasSurfaceLease, isFalse);
      lifecycle(AppLifecycleState.inactive);
      lifecycle(AppLifecycleState.resumed);
      await tester.pumpWidget(const SizedBox());
      expect(globe.hasSurfaceLease, isFalse);
    },
  );
}
