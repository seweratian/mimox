import 'dart:async';
import 'dart:collection';
import 'dart:math' show min;

import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_home_model.dart';

typedef _Job = ({String name, String? target, Completer<void> done});

/// Delay tests of the nodes shown, and the trial on Xray of the ones mihomo
/// cannot reach.
class NodeProbes {
  NodeProbes(this._c);

  final V3Controller _c;

  /// Last delay per proxy name in ms; null means the test failed.
  final Map<String, int?> delays = {};
  final Set<String> testing = {};

  final _queue = Queue<_Job>();
  int _running = 0;

  /// Nodes that failed since the last trial on Xray.
  final _failed = <String>{};
  bool _tryingXray = false;

  /// Tests run on the live engine, or on the policy shown while nothing is.
  bool get available => _c.allows('session.delay') && (_c.serving || _offline);
  bool get _offline =>
      !_c.live && _c.policy != null && _c.supports('session.offlineDelay');

  int get _limit => _c.settings.delayConcurrency.clamp(1, 64);

  /// What a result belongs to: the deployment, or the policy while idle.
  String? get _target {
    final policy = _c.policy;
    return _c.sessionSnapshot?.active?.id ??
        (policy == null ? null : 'idle:${policy.profileId}:${policy.planId}');
  }

  bool _current(String? target) => !_c.disposed && target == _target;

  Future<void> test(String name) {
    if (_c.disposed || !_c.allows('session.delay') || !testing.add(name)) {
      return Future.value();
    }
    final done = Completer<void>();
    _queue.add((name: name, target: _target, done: done));
    _c.changed();
    _pump();
    return done.future;
  }

  Future<void> testAll(Iterable<String> names) =>
      Future.wait(names.toSet().map(test));

  Future<void> testGroup(V3ProxyGroup group) {
    final policy = _c.policy;
    if (_c.live || policy == null) return testAll(group.options);
    // Without an engine only nodes can be tested, not groups.
    final groups = {for (final g in _c.proxyGroups) g.name: g};
    final names = <String>{};
    final seen = <String>{};
    void visit(String name) {
      if (!seen.add(name)) return;
      if (policy.nodeIds.containsKey(name)) names.add(name);
      groups[name]?.options.forEach(visit);
    }

    visit(group.name);
    return testAll(names);
  }

  /// Tests the node in use right after a connect, so that one mihomo cannot
  /// reach is noticed, and tried on Xray, without the user testing it.
  void checkExit() {
    if (!_c.serving || !_c.supports('node.tryXray')) return;
    final name = _c.exitNode;
    if (name != null && (_c.policy?.nodeIds.containsKey(name) ?? false)) {
      unawaited(test(name));
    }
  }

  /// Drops the results and the tests not started yet.
  void clear() {
    delays.clear();
    testing.clear();
    _failed.clear();
    while (_queue.isNotEmpty) {
      _queue.removeFirst().done.complete();
    }
  }

  void _pump() {
    while (_queue.isNotEmpty && _running < _limit) {
      final job = _queue.removeFirst();
      if (!_current(job.target)) {
        job.done.complete();
        continue;
      }
      _running++;
      unawaited(
        _probe(job.name, job.target).whenComplete(() {
          if (job.target == _target) testing.remove(job.name);
          _running--;
          job.done.complete();
          _pump();
          _c.changed();
          if (_running == 0) unawaited(_tryFailedOnXray());
        }),
      );
    }
  }

  Future<void> _probe(String name, String? target) async {
    final settings = _c.settings;
    for (var i = 0; i < 3 && _current(target); i++) {
      try {
        final ms = _offline
            ? await _c.api.offlineDelay(_c.policy!.profileId, name)
            : await _c.api.delay(
                name,
                url: settings.delayTestUrl,
                timeoutMs: settings.delayTimeoutMs,
              );
        if (_current(target)) delays[name] = ms;
        return;
      } on V3ApiException catch (e) {
        if (e.code == 'ProbeBusy' && i < 2) {
          await Future<void>.delayed(Duration(milliseconds: 150 * (i + 1)));
          continue;
        }
        if (!_current(target)) return;
        delays[name] = null;
        _failed.add(name);
        if (!e.code.startsWith('Probe') && e.code != 'RuntimeQueryFailed') {
          _c.report(e);
        }
        return;
      } on FormatException {
        if (_current(target)) delays[name] = null;
        return;
      }
    }
  }

  /// Has the daemon try the nodes that just failed on Xray. Where the node
  /// in use moved, the session restarts on it: nothing works through it
  /// anyway. Any other waits for the next connect.
  Future<void> _tryFailedOnXray() async {
    final plan = _c.policy;
    if (_tryingXray || _failed.isEmpty || plan == null) return;
    final target = _target;
    final left = Queue.of([
      for (final name in _failed)
        if (plan.nodeIds[name] case final id?) (name, id),
    ]);
    _failed.clear();
    if (!_c.supports('node.tryXray') || left.isEmpty) return;
    final moved = <String, int>{};
    Future<void> worker() async {
      while (left.isNotEmpty && _current(target)) {
        final (name, id) = left.removeFirst();
        try {
          final ms = await _c.api.tryXray(plan.profileId, id);
          if (ms != null) moved[name] = ms;
        } on V3ApiException {
          // Not tried: the next failed test asks again.
        }
      }
    }

    _tryingXray = true;
    try {
      await Future.wait([for (var i = 0; i < min(4, _limit); i++) worker()]);
    } finally {
      _tryingXray = false;
    }
    if (moved.isEmpty || _c.disposed) return;
    if (_c.live) {
      final exit = _c.exitNode;
      final restart = target == _target && !_c.busy && moved.containsKey(exit);
      if (restart) {
        await _c.run(() async {
          await _c.activate(plan.profileId);
          await _c.loadPolicy();
        });
        unawaited(test(exit!));
      }
      for (final name in moved.keys) {
        _c.announce(
          restart && name == exit
              ? tr('「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行', [name])
              : tr('「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行', [name]),
        );
      }
      return;
    }
    for (final name in moved.keys) {
      _c.announce(tr('「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行', [name]));
    }
    if (target != _target) return;
    // The plan is new only in who runs these nodes: the other results hold.
    final results = {...delays, ...moved};
    await _c.loadPolicy();
    if (_c.policy?.profileId == plan.profileId) delays.addAll(results);
    _c.changed();
  }
}
