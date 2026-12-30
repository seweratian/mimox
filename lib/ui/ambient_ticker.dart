import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/scheduler.dart';

/// Calls [onTick] with the seconds since the last call, at most 0.1.
///
/// Smooth motion (a drag, a turn, progress) gets every frame. Endless
/// ambient motion on a desktop gets [ambientFrame] instead: screens there
/// refresh up to 240 times a second, and drawing slow decoration at that
/// rate took 10 to 25% of a CPU core. Phones keep every frame.
class AmbientTicker {
  AmbientTicker(TickerProvider vsync, this.onTick) {
    _ticker = vsync.createTicker((now) {
      final dt = now - _last;
      _last = now;
      _tick(dt);
    });
  }

  static const ambientFrame = Duration(milliseconds: 33);

  final void Function(double dt) onTick;
  late final Ticker _ticker;
  Duration _last = Duration.zero;
  Timer? _timer;

  bool get smooth => _ticker.isActive;
  bool get slow => _timer != null;

  static bool get _desktop => switch (defaultTargetPlatform) {
    TargetPlatform.windows ||
    TargetPlatform.linux ||
    TargetPlatform.macOS => true,
    _ => false,
  };

  /// Runs while either kind of motion is wanted; [smooth] wins.
  void run({required bool smooth, required bool ambient}) {
    final slow = ambient && !smooth && _desktop;
    final every = smooth || ambient && !slow;
    if (!slow) {
      _timer?.cancel();
      _timer = null;
    }
    if (every && !_ticker.isActive) {
      _last = Duration.zero;
      _ticker.start();
    } else if (!every && _ticker.isActive) {
      _ticker.stop();
    }
    if (slow) {
      _timer ??= Timer.periodic(ambientFrame, (_) => _tick(ambientFrame));
    }
  }

  void _tick(Duration dt) =>
      onTick((dt.inMicroseconds / 1e6).clamp(0.0, 0.1).toDouble());

  void dispose() {
    _timer?.cancel();
    _ticker.dispose();
  }
}
