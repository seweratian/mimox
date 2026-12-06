import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/legacy.dart';

import 'app_state.dart';
import 'settings.dart';

/// Opened in main() and injected with `overrideWith` (SPEC §8: Riverpod).
final appStateProvider = ChangeNotifierProvider<AppState>((ref) => throw UnimplementedError('override in main'));

/// Observes the settings owned by AppState.
final settingsProvider = Provider<AppSettings>((ref) {
  final settings = ref.watch(appStateProvider.select((state) => state.settings));
  final listener = ref.notifyListeners;
  settings.addListener(listener);
  ref.onDispose(() => settings.removeListener(listener));
  return settings;
});
