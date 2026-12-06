import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/app/providers.dart';

import 'support/m1_fakes.dart';

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  Future<(M1Fixture, ProviderContainer)> openProviders() async {
    final fixture = await openM1();
    final container = ProviderContainer.test(
      overrides: [appStateProvider.overrideWith((ref) => fixture.state)],
    );
    return (fixture, container);
  }

  test(
    'keeps the original settings subscription after a profile switch',
    () async {
      final (fixture, container) = await openProviders();
      await fixture.state.setActive(fixture.ids['A']!);
      final subscription = container.listen(settingsProvider, (_, _) {});
      final settings = subscription.read();

      await fixture.state.setActive(fixture.ids['B']!);
      expect(fixture.state.active?.id, fixture.ids['B']);
      expect(subscription.read(), same(settings));
      expect(settings, same(fixture.state.settings));
    },
  );

  test('notifies existing subscribers when a setting changes', () async {
    final (fixture, container) = await openProviders();
    final seen = <Object?>[];
    final subscription = container.listen(settingsProvider, (_, settings) {
      seen.add(settings.advancedAt('dns.enhanced-mode'));
    });

    await fixture.state.setActive(fixture.ids['B']!);
    await container.pump();
    await subscription.read().setAdvanced('dns.enhanced-mode', 'fake-ip');

    expect(seen, ['fake-ip']);
  });

  test(
    'disposes settings with AppState even without a settings subscription',
    () async {
      final (fixture, container) = await openProviders();
      final settings = container.read(appStateProvider).settings;
      expect(settings, same(fixture.state.settings));
      final write = settings.setAdvanced('dns.enhanced-mode', 'fake-ip');

      container.dispose();

      await write;
      expect(() => settings.addListener(() {}), throwsFlutterError);
    },
  );
}
