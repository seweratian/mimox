import 'dart:async';

import 'package:flutter/foundation.dart' show visibleForTesting;

import '../api/client.dart';
import '../ui/desktop_visibility.dart';
import 'controller.dart';

/// Live traffic and connections of the running deployment, polled only while
/// something on screen watches them.
class SessionTelemetry {
  SessionTelemetry(this._c, this._every);

  final AppController _c;
  final Duration _every;

  ConnectionsSnapshot? connections;
  TrafficSnapshot? traffic;

  /// The last minute of [traffic], oldest first, for rate charts. Only what
  /// this client sampled; cleared with the deployment.
  List<({int up, int down})> history = const [];

  bool _watchTraffic = false, _watchConnections = false;
  int _connectionHolders = 0;
  Timer? _timer;
  bool _ticking = false;

  /// The latest read of each kind: an older answer is dropped.
  int _connectionsRead = 0, _trafficRead = 0;

  @visibleForTesting
  bool get polling => _timer != null;

  bool get _wantTraffic => _watchTraffic && _c.supports('session.traffic');
  bool get _wantConnections =>
      (_watchConnections || _connectionHolders > 0) &&
      _c.supports('session.connections');
  bool get _visible => !_c.paused && !desktopWindowHidden.value && _c.serving;

  /// Starts or stops watching; null leaves that kind as it is.
  void watch({bool? traffic, bool? connections}) {
    final turnedOn =
        (traffic == true && !_watchTraffic) ||
        (connections == true && !_watchConnections);
    _watchTraffic = traffic ?? _watchTraffic;
    _watchConnections = connections ?? _watchConnections;
    sync();
    if (turnedOn) unawaited(tick());
  }

  /// Polls connections until [releaseConnections], whatever the page in
  /// front says through [watch].
  void holdConnections() {
    _connectionHolders++;
    sync();
    unawaited(tick());
  }

  void releaseConnections() {
    _connectionHolders--;
    sync();
  }

  /// Runs the timer exactly while there is something to poll for.
  void sync() {
    if (_visible && (_wantTraffic || _wantConnections)) {
      _timer ??= Timer.periodic(_every, (_) => unawaited(tick()));
    } else {
      _timer?.cancel();
      _timer = null;
    }
  }

  Future<void> tick() async {
    if (!_visible || _ticking || _c.busy) return;
    _ticking = true;
    try {
      if (_wantTraffic) await refreshTraffic();
      if (_visible && _wantConnections) await refreshConnections(silent: true);
    } finally {
      _ticking = false;
    }
  }

  /// Drops the samples of a deployment that is gone.
  void clear() {
    connections = null;
    _setTraffic(null);
  }

  /// Drops what only a visible window needs, answers on their way included.
  void hide() {
    _connectionsRead++;
    _trafficRead++;
    connections = null;
  }

  Future<void> refreshConnections({bool silent = false}) async {
    if (!_c.serving) return;
    final read = ++_connectionsRead;
    final current = _sameDeployment();
    try {
      final sample = await _c.api.connections();
      if (read != _connectionsRead || !current()) return;
      connections = sample;
      if (!silent) _c.lastError = null;
    } on ApiException catch (e) {
      if (read != _connectionsRead || !current()) return;
      if (e.sessionInactive || e.runtimeChanged) {
        connections = null;
      } else if (!silent) {
        _c.report(e);
      }
    }
    _c.changed();
  }

  Future<void> refreshTraffic() async {
    if (!_c.serving) return;
    final read = ++_trafficRead;
    final current = _sameDeployment();
    try {
      final sample = await _c.api.traffic();
      if (read != _trafficRead || !current()) return;
      _setTraffic(sample);
    } on ApiException catch (e) {
      if (read != _trafficRead || !current()) return;
      if (e.sessionInactive || e.runtimeChanged) _setTraffic(null);
    }
    _c.changed();
  }

  /// Tells later whether the deployment serving now still is.
  bool Function() _sameDeployment() {
    final deployment = _c.sessionSnapshot?.active?.id;
    return () =>
        !_c.disposed &&
        _c.serving &&
        _c.sessionSnapshot?.active?.id == deployment;
  }

  void _setTraffic(TrafficSnapshot? sample) {
    traffic = sample;
    history = sample == null
        ? const []
        : [
            ...history.skip(history.length >= 60 ? 1 : 0),
            (up: sample.upBytes, down: sample.downBytes),
          ];
  }

  Future<void> closeConnection(String id) =>
      _close(() => _c.api.closeConnection(id));

  Future<void> closeAllConnections() => _close(_c.api.closeAllConnections);

  Future<void> _close(Future<void> Function() close) => _c.run(() async {
    await close();
    if (_c.serving) connections = await _c.api.connections();
  });

  void dispose() => _timer?.cancel();
}
