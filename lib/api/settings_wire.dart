part of 'client.dart';

/// The settings the daemon keeps, as `/v1/settings` answers them. A field
/// left out has the daemon's default; a change is sent as a patch.
class ManagedSettings {
  ManagedSettings([this._json = const {}])
    : mode = _setting(_json, 'mode', 'rule'),
      mixedPort = _setting(_json, 'mixedPort', 7890),
      ipv6 = _setting(_json, 'ipv6', true),
      sniffer = _setting(_json, 'sniffer', true),
      allowLan = _setting(_json, 'allowLan', false),
      lanUser = _setting(_json, 'lanUser', null),
      lanAddress = _setting(_json, 'lanAddress', ''),
      lanAddresses = _setting<List>(_json, 'lanAddresses', const []).cast(),
      lanAutoAddress = _setting(_json, 'lanAutoAddress', ''),
      hasLanPassword = _setting(_json, 'hasLanPassword', false),
      tunStack = _setting(_json, 'tunStack', 'gvisor'),
      tunMtu = _setting(_json, 'tunMtu', 1500),
      processSkipLan = _setting(_json, 'processSkipLan', null),
      dns = _setting(_json, 'dns', null),
      dnsForce = _setting(_json, 'dnsForce', false),
      advanced = _setting(_json, 'advanced', const {}),
      delayTestUrl = _setting(_json, 'delayTestUrl', DaemonClient.delayUrl),
      delayTimeoutMs = _setting(_json, 'delayTimeoutMs', 5000),
      delayConcurrency = _setting(_json, 'delayConcurrency', 8),
      lastProfileId = _setting(_json, 'lastProfileId', null),
      ownNodeRules = _setting(_json, 'ownNodeRules', null),
      nodePlaces = {
        for (final MapEntry(:key, :value) in _setting<Map<String, dynamic>>(
          _json,
          'nodePlaces',
          const {},
        ).entries)
          key: NodePlace.fromJson(_object(value, 'node place')),
      };

  final Map<String, dynamic> _json;

  /// These settings once the daemon has taken [patch].
  ManagedSettings patched(Map<String, Object?> patch) =>
      ManagedSettings({..._json, ...patch});

  /// These settings with the addresses the daemon's machine has in [now].
  ManagedSettings readdressed(ManagedSettings now) => patched({
    'lanAddresses': now.lanAddresses,
    'lanAutoAddress': now.lanAutoAddress,
  });

  /// `rule`, `global` or `direct`.
  final String mode;

  /// 0 lets the system choose the port.
  final int mixedPort;
  final bool ipv6, sniffer;

  final bool allowLan;
  final String? lanUser;
  final bool hasLanPassword;

  /// The address chosen for sharing; empty for the automatic one.
  final String lanAddress;

  /// The private addresses of the daemon's machine.
  final List<String> lanAddresses;

  /// The one sharing takes by itself; empty when there is none.
  final String lanAutoAddress;

  /// Where sharing listens after a connect; empty when it cannot.
  String get lanNext {
    if (lanAddress.isEmpty) return lanAutoAddress;
    // An empty list proves nothing about the chosen address.
    return lanAddresses.isEmpty || lanAddresses.contains(lanAddress)
        ? lanAddress
        : '';
  }

  final String tunStack;
  final int tunMtu;

  /// Whether the process proxy leaves the local network out. Null when the
  /// daemon has no such setting.
  final bool? processSkipLan;

  /// The user's own dns section; null for the daemon's default.
  final Map<String, dynamic>? dns;
  final bool dnsForce;

  /// The user's values for keys of the mihomo config, nested as there.
  final Map<String, dynamic> advanced;

  final String delayTestUrl;
  final int delayTimeoutMs, delayConcurrency;

  /// What the power button starts with nothing else chosen.
  final String? lastProfileId;

  /// The rules an own node run alone uses: a built-in template, or `library`
  /// for the library's. Null when the daemon has no such setting.
  final String? ownNodeRules;

  /// Where the user put nodes on the map, by node ID.
  final Map<String, NodePlace> nodePlaces;

  /// The value of [advanced] at a dotted [path]; null when unset.
  Object? advancedAt(String path) {
    Object? at = advanced;
    for (final key in path.split('.')) {
      if (at is! Map) return null;
      at = at[key];
    }
    return at;
  }
}

T _setting<T>(Map<String, dynamic> json, String key, T absent) =>
    switch (json[key]) {
      null => absent,
      final T value => value,
      _ => throw FormatException('settings: $key'),
    };
