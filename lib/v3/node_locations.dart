import 'dart:async';

import '../ui/earth/geo_region.dart';
import 'v3_client.dart';
import 'v3_controller.dart';

/// Where the nodes of the policy shown are: the user's word, a real exit
/// probe, the node's name, or GeoIP of its address, in that order.
class NodeLocations {
  NodeLocations(this._c);

  final V3Controller _c;

  /// By node ID: two profiles can use one name for different nodes.
  final _found = <String, V3NodeLocation>{};
  final _probing = <String>{};

  /// Nodes looked up on their own since the last [clear].
  final _geoTried = <String>{}, _exitTried = <String>{};
  bool _looking = false, _lookAgain = false;

  /// Counts [clear]s: a lookup begun before one must not land after it.
  int _epoch = 0;

  /// The running batch exit probe; one at a time.
  ExitBatch? batch;

  bool get _canProbeExit =>
      !_c.disposed &&
      _c.supports('node.location') &&
      _c.supports('compile.preview');

  String? _idOf(String name) => _c.policy?.nodeIds[name];

  V3NodeLocation? of(String name) => _found[_idOf(name)];

  /// Whether an exit probe of [name] is running.
  bool isProbing(String name) => _probing.contains(_idOf(name));

  /// Where the user put [name] on the map; null leaves it to MimoX.
  V3NodePlace? placeOf(String name) => _c.settings.nodePlaces[_idOf(name)];

  Future<void> setPlace(String name, V3NodePlace? place) => _c.run(() async {
    final id = _idOf(name);
    if (id == null) return;
    await _c.api.setNodePlace(id, place);
    await _c.loadSettings();
  });

  Region? regionOfNode(String name) {
    final location = of(name);
    final byAddress = regionByCode[location?.country];
    return regionByCode[placeOf(name)?.country] ??
        (location?.isExit ?? false ? byAddress : null) ??
        regionOf(name) ??
        byAddress;
  }

  void clear() {
    _epoch++;
    _found.clear();
    _geoTried.clear();
    _exitTried.clear();
  }

  /// Finds out where the nodes are whose name names no region: first what
  /// the daemon knows, then GeoIP without any network access, and once
  /// connected a bounded number of real exit probes, so that relays show
  /// where they come out.
  Future<void> locate() async {
    if (_c.disposed || !_c.supports('node.location')) return;
    if (_looking) {
      // The running pass may be for another profile: look again after it.
      _lookAgain = true;
      return;
    }
    _looking = true;
    try {
      await _locate();
    } finally {
      _looking = false;
      if (_lookAgain) {
        _lookAgain = false;
        unawaited(locate());
      }
    }
  }

  Future<void> _locate() async {
    final plan = await _c.ensurePolicy();
    if (_c.disposed || plan == null || plan.nodeIds.isEmpty) return;
    final epoch = _epoch;
    bool current() =>
        !_c.disposed && epoch == _epoch && _c.shownProfileId == plan.profileId;

    await _readKnown(plan, current);
    if (!current()) return;

    final unknown = [
      for (final name in plan.nodeIds.keys)
        if (regionOf(name) == null && placeOf(name) == null) name,
    ];

    bool needsGeo(String id) {
      final known = _found[id];
      return known == null || (!known.isExit && known.stale);
    }

    await _inPairs(
      [
        for (final name in unknown)
          if (plan.nodeIds[name] case final id?
              when needsGeo(id) && !_geoTried.contains(id))
            id,
      ],
      during: current,
      (id) async {
        _geoTried.add(id);
        final location = await _c.api.locateNode(id);
        if (current() && location.country.isNotEmpty && needsGeo(id)) {
          _found[id] = location;
          _c.changed();
        }
      },
    );
    if (!current() || !_c.serving) return;

    await _inPairs(
      [
        for (final name in unknown)
          if (plan.nodeIds[name] case final id?
              when !(_found[id]?.isExit ?? false) || _found[id]!.stale)
            if (_exitTried.add(id)) (id, name),
      ].take(12),
      during: () => current() && _c.serving,
      (node) async {
        final (id, name) = node;
        final location = await _c.api.locateNode(
          id,
          exitProbe: true,
          profileId: plan.profileId,
          proxyName: name,
        );
        if (current() && location.country.isNotEmpty) {
          _found[id] = location;
          _c.changed();
        }
      },
    );
  }

  /// Takes over what the daemon found out before.
  Future<void> _readKnown(V3Preview plan, bool Function() current) async {
    final before = Map.of(_found);
    final Map<String, V3NodeLocation> known;
    try {
      known = await _c.api.nodeLocations();
    } catch (_) {
      return; // The nodes are looked up one by one instead.
    }
    if (!current()) return;
    for (final id in plan.nodeIds.values) {
      final location = known[id];
      if (location != null && location.country.isNotEmpty) {
        _found[id] = location;
      } else if (before[id] != null && identical(before[id], _found[id])) {
        // The daemon dropped it: the node is another server by now.
        _found.remove(id);
        _geoTried.remove(id);
        _exitTried.remove(id);
      }
    }
    _c.changed();
  }

  /// Probes the real exit country and IP of [name].
  Future<V3NodeLocation?> probeExit(String name, {bool refresh = true}) async {
    if (!_canProbeExit) return null;
    final plan = await _c.ensurePolicy();
    final id = plan?.nodeIds[name];
    if (_c.disposed || plan == null || id == null || !_probing.add(id)) {
      return null;
    }
    _c.changed();
    try {
      final location = await _c.api.locateNode(
        id,
        exitProbe: true,
        profileId: plan.profileId,
        proxyName: name,
        refresh: refresh,
      );
      if (location.country.isNotEmpty) _found[id] = location;
      return location;
    } finally {
      _probing.remove(id);
      _c.changed();
    }
  }

  /// [probeExitsOf] for nodes [names] of the profile shown.
  Future<ExitBatch?> probeExits(
    Iterable<String> names, {
    bool refresh = true,
  }) async {
    if (batch != null) return null;
    final plan = await _c.ensurePolicy();
    if (plan == null) return null;
    return probeExitsOf(plan.profileId, [
      for (final n in names.toSet()) ?plan.nodeIds[n],
    ], refresh: refresh);
  }

  /// Probes the real exit of nodes [ids] through profile [profileId]. Their
  /// locations update as the results arrive. Null when another batch runs or
  /// probing is unavailable.
  Future<ExitBatch?> probeExitsOf(
    String profileId,
    List<String> ids, {
    bool refresh = false,
  }) async {
    if (batch != null || !_canProbeExit) return null;
    final running = batch = ExitBatch(ids.length);
    _c.changed();
    try {
      await _inPairs(ids, during: () => !_c.disposed && !running.stopped, (
        id,
      ) async {
        if (_probing.add(id)) _c.changed();
        try {
          final location = await _c.api.locateNode(
            id,
            exitProbe: true,
            profileId: profileId,
            refresh: refresh,
          );
          if (location.country.isNotEmpty) {
            running.found++;
            _found[id] = location;
          }
        } finally {
          _probing.remove(id);
          running.done++;
          _c.changed();
        }
      });
      return running;
    } finally {
      batch = null;
      _c.changed();
    }
  }

  /// Starts no further probe of the batch; the ones running finish.
  void stopBatch() {
    final running = batch;
    if (running == null || running.stopped) return;
    running.stopped = true;
    _c.changed();
  }
}

/// Runs [work] on [items] two at a time while [during] holds. A node that
/// cannot be looked up keeps what it had.
Future<void> _inPairs<T>(
  Iterable<T> items,
  Future<void> Function(T item) work, {
  required bool Function() during,
}) async {
  final left = items.iterator;
  Future<void> worker() async {
    while (during() && left.moveNext()) {
      try {
        await work(left.current);
      } catch (_) {
        // The next pass or the user's own probe tries again.
      }
    }
  }

  await Future.wait([worker(), worker()]);
}

/// A batch exit probe: how many nodes, how many finished and found a
/// country, and whether it was stopped.
class ExitBatch {
  ExitBatch(this.total);

  final int total;
  int done = 0;
  int found = 0;
  bool stopped = false;
}
