// Android glue between the app's lifecycle and the native host: light mode
// and the background turn ambient motion off, the background pauses
// polling and, when chosen, lets the UI process sleep while `:core` keeps
// serving; the profile a session runs is what the tiles and the card
// connect next.

import 'dart:async';
import 'dart:ui' show AppLifecycleState;

import 'package:flutter/foundation.dart' show visibleForTesting;

import '../session/controller.dart';
import '../session/ui_prefs.dart';
import '../ui/widgets.dart' show ambientMotionEnabled;
import 'android_platform.dart';

class AndroidUiHost {
  AndroidUiHost(this.platform, UiPrefs prefs) : _prefs = prefs {
    prefs.addListener(_sync);
    _powerSave = platform.powerSaveChanges.listen(
      (enabled) {
        if (!_disposed) _prefs.systemPowerSave = enabled;
      },
      onError: (Object _) {
        if (!_disposed) _prefs.systemPowerSave = false;
      },
    );
    _sync();
  }

  final AndroidPlatform platform;
  UiPrefs _prefs;
  AppController? _controller;
  bool _background = false;
  late final StreamSubscription<bool> _powerSave;
  Timer? _sleep;
  (String, String)? _remembered;
  bool _disposed = false;

  bool get background => _background;

  /// The sleep is scheduled.
  @visibleForTesting
  bool get sleepPending => _sleep != null;

  set prefs(UiPrefs value) {
    if (identical(value, _prefs)) return;
    _prefs.removeListener(_sync);
    value.systemPowerSave = _prefs.systemPowerSave;
    _prefs = value..addListener(_sync);
    _sync();
  }

  /// This device's controller; never a router's, which runs no VPN here.
  set controller(AppController? value) {
    if (identical(value, _controller)) return;
    _controller?.removeListener(_onSession);
    _controller = value?..addListener(_onSession);
    _controller?.setPaused(_background);
    _onSession();
  }

  void onLifecycle(AppLifecycleState state) {
    // inactive is the notification shade or a dialog over the app: still in front.
    final background =
        state == AppLifecycleState.hidden || state == AppLifecycleState.paused;
    if (background == _background || _disposed) return;
    _background = background;
    _controller?.setPaused(background);
    _sync();
  }

  void _sync() {
    if (_disposed) return;
    ambientMotionEnabled.value = !_prefs.lightMode && !_background;
    _schedule();
  }

  void _onSession() {
    final c = _controller;
    final snapshot = c?.sessionSnapshot;
    final id =
        snapshot?.active?.profileId ??
        (c != null &&
                c.selectedProfileId != null &&
                c.profiles.any(
                  (p) => p.id == c.selectedProfileId && c.isRunnable(p),
                )
            ? c.selectedProfileId
            : null);
    if (id != null &&
        snapshot != null &&
        (id, snapshot.catalogEpoch) != _remembered) {
      _remembered = (id, snapshot.catalogEpoch);
      unawaited(
        platform.rememberProfile(id, snapshot.catalogEpoch).catchError((
          Object _,
        ) {
          // Only the tiles' choice; the next session tries again.
          _remembered = null;
        }),
      );
    }
    _schedule();
  }

  bool get _wantSleep =>
      _background && _prefs.backgroundSleep && (_controller?.serving ?? false);

  void _schedule() {
    if (!_wantSleep) {
      _sleep?.cancel();
      _sleep = null;
      return;
    }
    _sleep ??= Timer(Duration(seconds: _prefs.backgroundSleepSeconds), () {
      _sleep = null;
      if (_disposed || !_wantSleep) return;
      if (_controller?.busy ?? false) {
        _schedule(); // a command is running: wait another round
        return;
      }
      unawaited(platform.exitUiKeepCore().catchError((Object _) => false));
    });
  }

  void dispose() {
    _disposed = true;
    unawaited(_powerSave.cancel());
    _sleep?.cancel();
    _sleep = null;
    _prefs.removeListener(_sync);
    _controller?.removeListener(_onSession);
    ambientMotionEnabled.value = true;
  }
}
