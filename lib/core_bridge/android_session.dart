// M4-AND-01: the `:core` service's session facts as the UI sees them after
// it attaches again (runtime contract §1, §4 "Android VPN, JNI and UI
// attachment"). Read only: nothing here starts, stops or reloads anything,
// and nothing consumes it yet; later M4-AND cards decide by it.

/// The VPN consent as the service saw it: granted while a core it started
/// runs on the TUN it established, revoked since its last start, otherwise
/// unknown (the service does not ask the system: that would take the VPN
/// from another app).
enum VpnAuthorization { granted, revoked, unknown }

/// Observed state of one Android runtime resource (M4-AND-02 stop read-back):
/// VPN interface, foreground service, or native core. Absent/malformed values
/// map to [unknown], never a default.
enum AndroidResourceState { stopped, running, unknown }

/// How a frame came through the UI's binding to the service (MainActivity).
enum AndroidLink {
  /// A push of the service.
  bound,

  /// The `:core` process died: the binding was lost.
  disconnected,

  /// Nothing pushed yet, or a MainActivity that does not say.
  unbound,
}

/// One frame of the binding, as facts. A field the frame does not carry is
/// unknown, never a default: a bound frame without them is a service that
/// does not send them, a disconnected one has none to send.
class AndroidSessionFacts {
  const AndroidSessionFacts({
    this.link = AndroidLink.unbound,
    this.instance,
    this.generation,
    this.authorization = VpnAuthorization.unknown,
    this.coreRun,
    this.vpnInterface = AndroidResourceState.unknown,
    this.foregroundService = AndroidResourceState.unknown,
    this.coreResource = AndroidResourceState.unknown,
  });

  final AndroidLink link;

  /// The service object that pushed (new each time the service is created).
  final String? instance;

  /// Bumped by every start and stop in that service object.
  final int? generation;

  final VpnAuthorization authorization;

  /// The generation whose core runs; -1 when none; null when unknown.
  final int? coreRun;

  /// M4-AND-02 stop/revoke read-back for the three runtime resources.
  final AndroidResourceState vpnInterface;
  final AndroidResourceState foregroundService;
  final AndroidResourceState coreResource;

  static const unknown = AndroidSessionFacts();

  static AndroidResourceState _resourceState(Object? v) => switch (v) {
        'stopped' => AndroidResourceState.stopped,
        'running' => AndroidResourceState.running,
        _ => AndroidResourceState.unknown,
      };

  /// The facts of the frame [m] (see MainActivity.kt).
  factory AndroidSessionFacts.fromPush(Map<String, Object?> m) {
    final instance = m['instance'];
    final generation = m['generation'];
    final coreRun = m['coreRun'];
    return AndroidSessionFacts(
      link: switch (m['link']) {
        'bound' => AndroidLink.bound,
        'disconnected' => AndroidLink.disconnected,
        _ => AndroidLink.unbound,
      },
      instance: instance is String && instance.isNotEmpty ? instance : null,
      generation: generation is int && generation >= 0 ? generation : null,
      authorization: switch (m['auth']) {
        'granted' => VpnAuthorization.granted,
        'revoked' => VpnAuthorization.revoked,
        _ => VpnAuthorization.unknown,
      },
      coreRun: coreRun is int && coreRun >= -1 ? coreRun : null,
      vpnInterface: _resourceState(m['vpnState']),
      foregroundService: _resourceState(m['fgState']),
      coreResource: _resourceState(m['coreState']),
    );
  }

  /// Whether the core is known to run, and for this generation.
  bool? get coreRunsNow => generation == null || coreRun == null ? null : coreRun == generation;

  /// True only when all three runtime resources are explicitly read back as stopped.
  bool get allResourcesStopped =>
      vpnInterface == AndroidResourceState.stopped &&
      foregroundService == AndroidResourceState.stopped &&
      coreResource == AndroidResourceState.stopped;
}

/// The latest facts. A push of a service object that was replaced or whose
/// process died, or an older generation of the current one, does not
/// overwrite them; a frame without facts makes them unknown without
/// forgetting which object pushed last.
class AndroidSessionView {
  AndroidSessionFacts _facts = AndroidSessionFacts.unknown;
  String? _instance;
  int? _generation;
  final _gone = <String>{};

  AndroidSessionFacts get facts => _facts;

  /// Takes [f] when it is not stale; false when it was dropped.
  bool accept(AndroidSessionFacts f) {
    if (f.link == AndroidLink.disconnected) {
      if (_instance case final dead?) _gone.add(dead);
      _instance = null;
      _generation = null;
      _facts = f;
      return true;
    }
    final id = f.instance;
    if (id == null) {
      _facts = f;
      return true;
    }
    if (_gone.contains(id)) return false;
    if (_instance == id) {
      final last = _generation;
      if (last != null && (f.generation == null || f.generation! < last)) return false;
    } else if (_instance case final replaced?) {
      _gone.add(replaced);
    }
    // A new object counts its own generations: what the replaced one
    // reached says nothing about it.
    _instance = id;
    _generation = f.generation;
    _facts = f;
    return true;
  }
}
