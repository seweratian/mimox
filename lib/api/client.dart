// Thin client for the local mimoxd /v1 protocol.
//
// This file only speaks the protocol: it never compiles, stores or decides.
// Every 64-bit value (IDs, catalogEpoch, generation) stays a
// decimal String end to end, exactly as the daemon sends it.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:crypto/crypto.dart' show sha256;

part 'rule_wire.dart';
part 'settings_wire.dart';
part 'tool_wire.dart';
part 'cloud_wire.dart';
part 'catalog_wire.dart';
part 'session_wire.dart';

/// A rejected request: the daemon's `{code, message}` envelope, or a
/// transport failure ([code] `Transport`).
class ApiException implements Exception {
  ApiException(this.status, this.code, this.message, {this.reason = ''});

  /// HTTP status; 0 when the request never got an answer.
  final int status;
  final String code;
  final String message;

  /// What made it fail (session.ReasonOf); empty when the daemon names none.
  final String reason;

  bool get staleGeneration => code == 'StaleGeneration';
  bool get sessionInactive => code == 'SessionInactive';
  bool get runtimeChanged => code == 'RuntimeChanged';
  bool get notExportable => code == 'NotExportable';

  @override
  String toString() =>
      reason.isEmpty ? '$code: $message' : '$code ($reason): $message';
}

/// What a test run of a script override did.
typedef ScriptRun = ({List<String> output, String? error});

final _decimal = RegExp(r'^(0|[1-9][0-9]{0,18})$');

/// Reads a 64-bit protocol value; it must be a nonnegative decimal string.
String _counter(Object? raw, String field) {
  if (raw is String && _decimal.hasMatch(raw)) return raw;
  throw FormatException('$field must be a decimal string', raw);
}

String? _optCounter(Object? raw, String field) =>
    raw == null ? null : _counter(raw, field);

/// An optional count, byte size or time sent as a 64-bit decimal string.
/// Display numbers only: IDs stay strings.
int? _optInt(Object? raw, String field) {
  if (raw == null) return null;
  if (raw is String && RegExp(r'^-?(0|[1-9][0-9]{0,18})$').hasMatch(raw)) {
    final v = int.tryParse(raw);
    if (v != null) return v;
  }
  throw FormatException('$field must be a decimal string', raw);
}

Map<String, dynamic> _object(Object? raw, String what) {
  if (raw is Map<String, dynamic>) return raw;
  throw FormatException('$what must be a JSON object', raw);
}

List<dynamic> _list(Object? raw) => raw is List ? raw : const [];

String _string(Object? raw) => raw is String ? raw : '';

/// Where the daemon listens, as published in `<dataDir>/daemon.json`.
class DaemonEndpoint {
  DaemonEndpoint._(
    this.network,
    this.address,
    this.token, [
    this.certSha256 = '',
  ]);

  /// A router's remote control listener: HTTPS to [address] (`host:port`)
  /// with a role [token], trusting only the certificate whose DER SHA-256 is
  /// [certSha256] (64 lowercase hex digits).
  factory DaemonEndpoint.remote({
    required String address,
    required String token,
    required String certSha256,
  }) {
    if (!validRemoteAddress(address)) {
      throw const FormatException('remote address must be host:port');
    }
    if (token.isEmpty || token.contains(RegExp(r'[\s\x00-\x1f\x7f]'))) {
      throw const FormatException('remote token is missing or invalid');
    }
    if (!RegExp(r'^[0-9a-f]{64}$').hasMatch(certSha256)) {
      throw const FormatException(
        'certificate fingerprint must be 64 hex digits',
      );
    }
    return DaemonEndpoint._('https', address, token, certSha256);
  }

  /// `host:port`, with an IPv6 host in brackets.
  static bool validRemoteAddress(String address) {
    final m = RegExp(r'^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9.-]+):([0-9]{1,5})$')
        .firstMatch(address);
    if (m == null) return false;
    final port = int.parse(m.group(2)!);
    return port > 0 && port < 65536;
  }

  /// `tcp` (loopback, with a bearer token), `unix` (socket path, no token)
  /// or `https` (a remote router, see [DaemonEndpoint.remote]).
  final String network;
  final String address;
  final String token;

  /// The pinned certificate of an `https` endpoint; empty otherwise.
  final String certSha256;

  bool get remote => network == 'https';

  static const fileName = 'daemon.json';

  /// The same checks as the Go client: only a loopback TCP address with a
  /// 32-byte hex token, or an absolute Unix socket path without one.
  factory DaemonEndpoint.parse(String text) {
    final e = _object(jsonDecode(text), 'daemon discovery');
    final network = _string(e['network']);
    final address = _string(e['address']);
    final token = _string(e['token']);
    switch (network) {
      case 'tcp':
        final split = address.lastIndexOf(':');
        final host = split > 0
            ? address.substring(0, split).replaceAll(RegExp(r'^\[|\]$'), '')
            : '';
        final ip = InternetAddress.tryParse(host);
        if (ip == null ||
            !ip.isLoopback ||
            !RegExp(r'^[0-9a-f]{64}$').hasMatch(token)) {
          throw const FormatException('invalid loopback address or token');
        }
      case 'unix':
        if (!address.startsWith('/') || token.isNotEmpty) {
          throw const FormatException('invalid Unix socket discovery');
        }
      default:
        throw const FormatException('invalid daemon discovery network');
    }
    return DaemonEndpoint._(network, address, token);
  }

  /// Reads the discovery file, or null when no daemon has published one.
  static Future<DaemonEndpoint?> read(String dataDir) async {
    final file = File('$dataDir${Platform.pathSeparator}$fileName');
    if (!await file.exists()) return null;
    final text = await file.readAsString();
    if (text.length > 4096) throw const FormatException('discovery too large');
    return DaemonEndpoint.parse(text);
  }
}

/// Everything the controller needs from the daemon. [DaemonClient] is the real
/// implementation; widget tests supply an in-memory one.
abstract interface class DaemonApi implements RuleApi, ToolApi, CloudApi {
  /// The catalog the IDs sent come from. After a restore replaced it the
  /// daemon refuses requests (`StaleEpoch`) instead of applying them to
  /// whatever has the ID now.
  set catalogEpoch(String? value);

  Future<DaemonHello> hello();
  Future<List<Profile>> profiles();
  Future<ProfileDetail> profileDetail(String profileId);
  Future<Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  });
  Future<RefreshResult> refreshProfile(String profileId);
  Future<void> updateProfile(String profileId, Map<String, Object?> fields);
  Future<void> deleteProfile(String profileId);
  Future<CompilePreview> preview(String profileId);

  /// What migrating a profile's relay groups would do.
  Future<RelayMigration> previewRelayMigration(String profileId);

  /// Saves the migrated source as a new profile once the engine's own check
  /// passes; [profileId] itself is never changed.
  Future<Profile> saveRelayMigration(String profileId, {String? name});
  Future<SessionSnapshot> inspect();

  /// Submits a command against the latest generation and waits for its
  /// durable terminal receipt.
  Future<CommandReceipt> submit(String command, [CommandPayload payload]);
  Future<LiveGroups> proxies();
  Future<int> delay(String name, {String url, int timeoutMs});

  /// Tests a node of a profile that is not running.
  Future<int> offlineDelay(String profileId, String name);

  /// Asks the daemon to test a node that failed through mihomo with Xray.
  /// Its delay when the node now belongs to Xray, else null.
  Future<int?> tryXray(String profileId, String nodeId);

  /// Saves the choice of [group] in a profile that is not running.
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  );

  /// Saves the choices that make [nodeId] the exit of a profile that is not
  /// running, through as many groups as it takes.
  Future<void> rememberExit(String profileId, String nodeId);

  /// The rules and the resolver of the running engine.
  Future<List<RuntimeRule>> runtimeRules();
  Future<List<RuleProvider>> ruleProviders();

  /// Has the running core fetch one rule set now.
  Future<void> updateRuleProvider(String name);
  Future<DnsAnswer> dnsQuery(String name, String type);
  Future<ConnectionsSnapshot> connections();
  Future<void> closeConnection(String id);
  Future<void> closeAllConnections();
  Future<TrafficSnapshot> traffic();

  /// The bytes the running mihomo process holds; answers after about two
  /// seconds.
  Future<int> memory();
  Future<TrafficDays> trafficDays();
  Future<ManagedSettings> settings();
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch);

  /// Saves the run mode and applies it to a running session in place.
  Future<ModeResult> setMode(String mode);
  Future<Uint8List> exportBackup({String passphrase});

  /// Restores an archive; returns the new catalog epoch.
  Future<String> importBackup(List<int> data, {String passphrase});

  Future<String> upsertOverride({
    String? id,
    String? profileId,
    required String name,
    required String kind,
    String? content,
    bool enabled = true,
    int priority = 0,
  });

  /// Compiles a profile with a script as it is being edited, without saving
  /// it: what it wrote to the console, and why the profile was refused.
  /// Without [content] the stored text of override [id] runs.
  Future<ScriptRun> testOverride({
    required String profileId,
    String? id,
    required String name,
    String? content,
    int priority = 0,
  });
  Future<void> deleteOverride(String id);
  Future<void> setBorrow({
    required String profileId,
    String? sourceProfileId,
    required String group,
    String? mode,
    List<String>? nodeIds,
    bool? userSet,
    bool remove = false,
  });

  /// The node library's ID, creating the library on first use.
  Future<String> ensureLibrary();

  /// Stores share links as own nodes; [pick] also adds them to the library.
  Future<OwnImport> importOwnNodes(String content, ImportTarget target);

  /// Copies node [name] of the running [provider] into the library.
  Future<({String libraryId, String nodeId})> copyProviderNode(
    String provider,
    String name,
  );

  /// What [importOwnNodes] would do with [content]; stores nothing.
  Future<ImportPreview> previewOwnNodes(String content);
  Future<void> addLibraryPick(String nodeId);
  Future<void> removeLibraryPick(String nodeId);

  /// [nodeIds] lists every member once, in the new order.
  Future<void> reorderLibraryPicks(List<String> nodeIds);

  /// [userPatch] replaces the node's patch; its `value` null clears it.
  /// [needsReview] can only clear the flag.
  Future<void> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    bool? favorite,
    bool? hidden,
    ({Map<String, Object?>? value})? userPatch,
    String? engine,
    bool? needsReview,
  });

  Future<NodeDetail> nodeDetail(String nodeId);

  /// Stores a node filled in by hand; [pick] also adds it to the library.
  Future<void> createLibraryNode(
    Map<String, Object?> mihomoSpec, {
    String? engine,
    required bool pick,
  });

  Future<void> archiveNode(String nodeId);

  /// Deletes an own or stale node (`409 NotOwnNode` for others, `409 ProfileInUse`
  /// while a session holds it).
  Future<void> deleteNode(String nodeId);

  /// Deletes the nodes [profileId]'s source no longer has, all but those a
  /// session may hold; how many of each.
  Future<({int deleted, int inUse})> cleanUpNodes(String profileId);
  Future<NodeExport> exportNode(String nodeId);

  /// The whole subscription address of a profile.
  Future<String> profileSource(String profileId);

  /// The text of a local YAML profile, and the revision an edit of it names.
  Future<({String text, String revision, int unreachableRules})> profileYaml(
    String profileId,
  );

  /// Replaces the text read at [revision]; `409 SourceChanged` when it is no
  /// longer the profile's. How many of its rules come after MATCH.
  Future<int> saveProfileYaml(String profileId, String revision, String text);
  void close();
}

/// HTTP client for one discovered daemon.
class DaemonClient implements DaemonApi {
  DaemonClient(
    this.endpoint, {
    Duration pollInterval = const Duration(milliseconds: 100),
  }) : _poll = pollInterval,
       _clientId = 'mimox-desktop-${_randomHex(8)}',
       // A remote endpoint trusts no CA: every certificate goes through
       // badCertificateCallback, which accepts only the pinned one.
       _http = endpoint.remote
           ? HttpClient(context: SecurityContext(withTrustedRoots: false))
           : HttpClient() {
    if (endpoint.remote) {
      final pin = endpoint.certSha256;
      _http.badCertificateCallback = (cert, _, _) =>
          sha256.convert(cert.der).toString() == pin;
    }
    _http
      ..findProxy = ((_) => 'DIRECT')
      ..connectionTimeout = const Duration(seconds: 5)
      ..idleTimeout = const Duration(seconds: 15);
    if (endpoint.network == 'unix') {
      _http.connectionFactory = (_, _, _) => Socket.startConnect(
        InternetAddress(endpoint.address, type: InternetAddressType.unix),
        0,
      );
    }
  }

  /// Connects to the daemon published in [dataDir], or null if none is.
  static Future<DaemonClient?> discover(String dataDir) async {
    final endpoint = await DaemonEndpoint.read(dataDir);
    return endpoint == null ? null : DaemonClient(endpoint);
  }

  /// Changes when the local daemon is started again: it picks a new port
  /// and token.
  DaemonEndpoint endpoint;
  final Duration _poll;
  final String _clientId;
  final HttpClient _http;

  @override
  String? catalogEpoch;

  @override
  Future<LogPage> logs(String after) async => LogPage.fromJson(
    _object(
      await _json('GET', '/v1/session/logs', query: {'after': after}),
      'logs',
    ),
  );
  @override
  Future<String> rawConfig(String id, {bool redact = true}) async {
    final j = _object(
      await _json(
        'GET',
        '/v1/compile/raw',
        query: {'profileId': _ruleId(id), 'redact': '$redact'},
      ),
      'raw',
    );
    if (j['redacted'] != redact ||
        j['profileId'] != id ||
        j['yaml'] is! String) {
      throw const FormatException('Invalid preview');
    }
    return j['yaml'] as String;
  }

  @override
  Future<Uint8List> diagnostics() async {
    final (status, bytes) = await _send(
      'POST',
      '/v1/diagnostics/export',
      body: const {},
    );
    if (status != 200) throw _failure(status, jsonDecode(utf8.decode(bytes)));
    if (bytes.length < 4 ||
        bytes[0] != 80 ||
        bytes[1] != 75 ||
        bytes[2] != 3 ||
        bytes[3] != 4) {
      throw const FormatException('Invalid diagnostic archive');
    }
    return Uint8List.fromList(bytes);
  }

  @override
  Future<ToolVersions> versions() async => ToolVersions.fromJson(
    _object(await _json('GET', '/v1/system/versions'), 'versions'),
  );
  @override
  Future<GeoStatus> geoStatus() async => GeoStatus.fromJson(
    _object(await _json('GET', '/v1/geodata/status'), 'geo'),
  );
  @override
  Future<GeoStatus> updateGeo({String? name}) async => GeoStatus.fromJson(
    _object(
      await _json('POST', '/v1/geodata/update', body: {'name': ?name}),
      'geo',
    ),
  );
  @override
  Future<List<RuntimeRule>> runtimeRules() async => [
    for (final r in _list(
      _object(await _json('GET', '/v1/session/rules'), 'rules')['rules'],
    ))
      RuntimeRule.fromJson(_object(r, 'rule')),
  ];
  @override
  Future<List<RuleProvider>> ruleProviders() async => [
    for (final p in _list(
      _object(
        await _json('GET', '/v1/session/rule-providers'),
        'rule providers',
      )['providers'],
    ))
      RuleProvider.fromJson(_object(p, 'rule provider')),
  ];
  @override
  Future<void> updateRuleProvider(String name) async {
    await _json(
      'POST',
      '/v1/session/rule-providers/update',
      body: {'name': name},
    );
  }

  @override
  Future<DnsAnswer> dnsQuery(String name, String type) async =>
      DnsAnswer.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/session/dns/query',
            body: {'name': name, 'type': type},
          ),
          'dns',
        ),
      );
  @override
  Future<DnsSettings> dnsSettings() async => DnsSettings.fromJson(
    _object(await _json('GET', '/v1/settings/dns'), 'dns'),
  );
  @override
  Future<String> dnsStatus({String? nodeId}) async => _string(
    _object(
      await _json(
        'GET',
        '/v1/dns_guard/status',
        query: nodeId == null
            ? null
            : {'nodeId': _ruleId(nodeId), 'probe': 'true'},
      ),
      'guard',
    )['status'],
  );
  @override
  Future<Map<String, NodeLocation>> nodeLocations() async {
    final j = _object(await _json('GET', '/v1/nodes/location'), 'locations');
    final map = j['locations'];
    if (map is! Map<String, dynamic>) return const {};
    return {
      for (final e in map.entries)
        if (e.value is Map<String, dynamic>)
          e.key: NodeLocation.fromJson(e.value as Map<String, dynamic>),
    };
  }

  @override
  Future<NodeLocation> locateNode(
    String id, {
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async {
    final j = _object(
      await _json(
        'POST',
        '/v1/nodes/location',
        body: {
          'nodeId': _ruleId(id),
          if (exitProbe) 'mode': 'exit',
          if (profileId != null && profileId.isNotEmpty)
            'profileId': _ruleId(profileId),
          if (proxyName != null && proxyName.isNotEmpty) 'proxyName': proxyName,
          if (refresh) 'refresh': true,
        },
      ),
      'location',
    );
    if (j['nodeId'] != id) throw const FormatException('Invalid location');
    return NodeLocation.fromJson(j);
  }

  @override
  Future<void> setNodePlace(String id, NodePlace? place) => _json(
    'POST',
    '/v1/nodes/place',
    body: {'nodeId': id, 'place': place?.toJson()},
  );

  static const delayUrl = 'https://www.gstatic.com/generate_204';
  static const _maxResponse = 300 << 20;
  static const _commandLimit = Duration(minutes: 3);

  static String _randomHex(int bytes) {
    final r = Random.secure();
    return List.generate(
      bytes,
      (_) => r.nextInt(256).toRadixString(16).padLeft(2, '0'),
    ).join();
  }

  Uri _uri(String path, [Map<String, String>? query]) {
    final host = endpoint.network == 'unix' ? 'mimox.local' : endpoint.address;
    final scheme = endpoint.remote ? 'https' : 'http';
    return Uri.parse('$scheme://$host$path').replace(queryParameters: query);
  }

  Future<HttpClientResponse> _open(
    String method,
    String path, {
    Object? body,
    Map<String, String>? query,
  }) async {
    // The catalog the caller's IDs come from, not one read while connecting.
    final epoch = catalogEpoch;
    final request = await _http.openUrl(method, _uri(path, query));
    request.followRedirects = false;
    if (endpoint.token.isNotEmpty) {
      request.headers.set(
        HttpHeaders.authorizationHeader,
        'Bearer ${endpoint.token}',
      );
    }
    if (epoch != null) request.headers.set('X-Mimox-Catalog-Epoch', epoch);
    if (body != null) {
      request.headers.contentType = ContentType.json;
      request.add(utf8.encode(jsonEncode(body)));
    }
    return request.close();
  }

  Future<(int, List<int>)> _send(
    String method,
    String path, {
    Object? body,
    Map<String, String>? query,
  }) async {
    try {
      final response = await _open(method, path, body: body, query: query);
      final bytes = BytesBuilder(copy: false);
      await for (final chunk in response) {
        bytes.add(chunk);
        if (bytes.length > _maxResponse) {
          throw ApiException(0, 'TooLarge', 'response exceeds size limit');
        }
      }
      return (response.statusCode, bytes.takeBytes());
    } on SocketException catch (e) {
      throw ApiException(0, 'Transport', e.message);
    } on HttpException catch (e) {
      throw ApiException(0, 'Transport', e.message);
    } on TlsException catch (e) {
      // Includes a certificate that is not the pinned one.
      throw ApiException(0, 'Transport', 'TLS: ${e.message}');
    }
  }

  Future<Object?> _json(
    String method,
    String path, {
    Object? body,
    Map<String, String>? query,
  }) async {
    final (status, bytes) = await _send(method, path, body: body, query: query);
    Object? decoded;
    try {
      decoded = bytes.isEmpty ? null : jsonDecode(utf8.decode(bytes));
    } on FormatException {
      throw ApiException(status, 'InvalidResponse', 'daemon sent invalid JSON');
    }
    if (status >= 200 && status < 300) return decoded;
    throw _failure(status, decoded);
  }

  static ApiException _failure(int status, Object? body) {
    if (body is Map && body['code'] is String) {
      return ApiException(
        status,
        body['code'] as String,
        _string(body['message']),
        reason: _string(body['reason']),
      );
    }
    return ApiException(status, 'HTTP$status', 'request failed');
  }

  @override
  Future<DaemonHello> hello() async =>
      DaemonHello.fromJson(_object(await _json('GET', '/v1/hello'), 'hello'));

  @override
  Future<List<Profile>> profiles() async => [
    for (final p in _list(await _json('GET', '/v1/profiles')))
      Profile.fromJson(_object(p, 'profile')),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson(
        _object(
          await _json(
            'GET',
            '/v1/profiles/detail',
            query: {'profileId': _counter(profileId, 'profileId')},
          ),
          'profile detail',
        ),
      );

  @override
  Future<Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async => Profile.fromJson(
    _object(
      await _json(
        'POST',
        '/v1/profiles/import',
        body: {
          'name': ?name,
          'url': ?url,
          'userAgent': ?userAgent,
          if (content != null) 'content': base64Encode(content),
        },
      ),
      'profile',
    ),
  );

  Map<String, String> _profile(String id) => {
    'profileId': _counter(id, 'profileId'),
  };

  @override
  Future<RefreshResult> refreshProfile(String profileId) async =>
      RefreshResult.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/profiles/refresh',
            body: _profile(profileId),
          ),
          'refresh',
        ),
      );

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    await _json(
      'POST',
      '/v1/profiles/update',
      body: {...fields, ..._profile(profileId)},
    );
  }

  @override
  Future<void> deleteProfile(String profileId) async {
    await _json('POST', '/v1/profiles/delete', body: _profile(profileId));
  }

  @override
  Future<RelayMigration> previewRelayMigration(String profileId) async =>
      RelayMigration.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/profiles/migrate-relay/preview',
            body: _profile(profileId),
          ),
          'relay migration',
        ),
      );

  @override
  Future<Profile> saveRelayMigration(String profileId, {String? name}) async =>
      Profile.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/profiles/migrate-relay/save',
            body: {..._profile(profileId), 'name': ?name},
          ),
          'profile',
        ),
      );

  @override
  Future<CompilePreview> preview(String profileId) async =>
      CompilePreview.fromJson(
        _object(
          await _json('POST', '/v1/compile/preview', body: _profile(profileId)),
          'preview',
        ),
      );

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson(
    _object(await _json('GET', '/v1/session/inspect'), 'snapshot'),
  );

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    final snapshot = await inspect();
    final requestId = _randomHex(12);
    final epoch = snapshot.catalogEpoch;
    var receipt = CommandReceipt.fromJson(
      _object(
        await _json(
          'POST',
          '/v1/session/submit',
          body: {
            'clientId': _clientId,
            'requestId': requestId,
            'catalogEpoch': epoch,
            'expectedGeneration': snapshot.generation,
            'command': command,
            'payload': payload.toJson(),
          },
        ),
        'receipt',
      ),
    );
    final deadline = DateTime.now().add(_commandLimit);
    while (receipt.accepted) {
      if (DateTime.now().isAfter(deadline)) {
        throw ApiException(0, 'RequestTimeout', 'command did not finish');
      }
      await Future<void>.delayed(_poll);
      receipt = CommandReceipt.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/session/result',
            body: {
              'clientId': _clientId,
              'requestId': requestId,
              'catalogEpoch': epoch,
            },
          ),
          'receipt',
        ),
      );
    }
    return receipt;
  }

  @override
  Future<LiveGroups> proxies() async => LiveGroups.fromJson(
    _object(await _json('GET', '/v1/session/proxies'), 'proxies'),
  );

  @override
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  ) async {
    await _json(
      'POST',
      '/v1/selections/set',
      body: {..._profile(profileId), 'group': group, 'member': member},
    );
  }

  @override
  Future<void> rememberExit(String profileId, String nodeId) => _json(
    'POST',
    '/v1/selections/exit',
    body: {..._profile(profileId), 'nodeId': nodeId},
  );

  @override
  Future<int?> tryXray(String profileId, String nodeId) async {
    final data = _object(
      await _json(
        'POST',
        '/v1/nodes/try-xray',
        body: {..._profile(profileId), 'nodeId': nodeId},
      ),
      'try-xray',
    );
    return data['switched'] == true ? (data['delayMs'] as num).toInt() : null;
  }

  @override
  Future<int> offlineDelay(String profileId, String name) async {
    final data = _object(
      await _json(
        'POST',
        '/v1/session/delay',
        body: {..._profile(profileId), 'name': name},
      ),
      'delay',
    );
    return (data['delayMs'] as num).toInt();
  }

  @override
  Future<int> delay(
    String name, {
    String url = delayUrl,
    int timeoutMs = 5000,
  }) async {
    final body = _object(
      await _json(
        'POST',
        '/v1/session/delay',
        body: {'name': name, 'url': url, 'timeoutMs': timeoutMs},
      ),
      'delay',
    );
    return (body['delayMs'] as num).toInt();
  }

  @override
  Future<ConnectionsSnapshot> connections() async =>
      ConnectionsSnapshot.fromJson(
        _object(await _json('GET', '/v1/session/connections'), 'connections'),
      );

  @override
  Future<void> closeConnection(String id) async {
    await _json('DELETE', '/v1/session/connections/${Uri.encodeComponent(id)}');
  }

  @override
  Future<void> closeAllConnections() async {
    await _json('DELETE', '/v1/session/connections');
  }

  @override
  Future<TrafficSnapshot> traffic() async => TrafficSnapshot.fromJson(
    _object(await _json('GET', '/v1/session/traffic'), 'traffic'),
  );

  @override
  Future<int> memory() async {
    final j = _object(await _json('GET', '/v1/session/memory'), 'memory');
    return int.parse(_counter(j['inUse'], 'inUse'));
  }

  @override
  Future<TrafficDays> trafficDays() async => TrafficDays.fromJson(
    _object(await _json('GET', '/v1/traffic/days'), 'traffic days'),
  );

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings(_object(await _json('GET', '/v1/settings'), 'settings'));

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async =>
      ManagedSettings(
        _object(await _json('PUT', '/v1/settings', body: patch), 'settings'),
      );

  @override
  Future<ModeResult> setMode(String mode) async => ModeResult.fromJson(
    _object(
      await _json('POST', '/v1/session/mode', body: {'mode': mode}),
      'mode',
    ),
  );

  @override
  Future<List<String>> davFiles(DavAccount account, {bool test = false}) async {
    final result = _object(
      await _json(
        'POST',
        test ? '/v1/webdav/test' : '/v1/webdav/list',
        body: account.json,
      ),
      'WebDAV',
    );
    if (result['ok'] != true) throw const FormatException();
    return List<String>.from(result['names'] as List);
  }

  @override
  Future<void> davTransfer(
    DavAccount account,
    String name,
    String passphrase, {
    required bool restore,
  }) async {
    final result = _object(
      await _json(
        'POST',
        restore ? '/v1/webdav/restore' : '/v1/webdav/upload',
        body: {...account.json, 'name': name, 'passphrase': passphrase},
      ),
      'WebDAV',
    );
    if (restore) {
      _counter(result['catalogEpoch'], 'catalogEpoch');
    } else if (result['ok'] != true) {
      throw const FormatException();
    }
  }

  String? get _updatePlatform => Platform.isAndroid
      ? 'android'
      : Platform.isWindows
      ? 'windows'
      : null;

  @override
  Future<AppRelease> checkUpdate() async {
    if (endpoint.remote) throw StateError('local daemon required');
    final platform = _updatePlatform;
    return AppRelease.fromJson(
      _object(
        await _json(
          'POST',
          '/v1/update/check',
          body: {'currentVersion': appVersion, 'platform': ?platform},
        ),
        'update',
      ),
    );
  }

  @override
  Future<void> downloadUpdate(
    String tag,
    UpdateAsset asset,
    File file,
    void Function(double) progress,
  ) async {
    if (endpoint.remote || !asset.valid) throw const FormatException();
    final platform = _updatePlatform;
    final response = await _open(
      'POST',
      '/v1/update/download',
      body: {
        'currentVersion': appVersion,
        'platform': ?platform,
        'tag': tag,
        'name': asset.name,
        'sha256': asset.digest,
      },
    );
    if (response.statusCode != 200) {
      final data = BytesBuilder();
      await for (final chunk in response) {
        if (data.length + chunk.length > 65536) throw const FormatException();
        data.add(chunk);
      }
      throw _failure(
        response.statusCode,
        jsonDecode(utf8.decode(data.takeBytes())),
      );
    }
    await writeUpdate(response, file, asset, progress);
  }

  @override
  Future<Uint8List> exportBackup({String passphrase = ''}) async {
    final (status, bytes) = await _send(
      'POST',
      '/v1/backup/export',
      body: {if (passphrase.isNotEmpty) 'passphrase': passphrase},
    );
    if (status == 200) return Uint8List.fromList(bytes);
    Object? body;
    try {
      body = jsonDecode(utf8.decode(bytes));
    } on FormatException {
      body = null;
    }
    throw _failure(status, body);
  }

  @override
  Future<String> importBackup(List<int> data, {String passphrase = ''}) async {
    final body = _object(
      await _json(
        'POST',
        '/v1/backup/import',
        body: {
          'data': base64Encode(data),
          if (passphrase.isNotEmpty) 'passphrase': passphrase,
        },
      ),
      'restore',
    );
    return _counter(body['catalogEpoch'], 'catalogEpoch');
  }

  @override
  Future<ScriptRun> testOverride({
    required String profileId,
    String? id,
    required String name,
    String? content,
    int priority = 0,
  }) async {
    final r = _object(
      await _json(
        'POST',
        '/v1/overrides/test',
        body: {
          ..._profile(profileId),
          if (id != null) 'id': _counter(id, 'id'),
          'name': name,
          'content': ?content,
          'priority': '$priority',
        },
      ),
      'script run',
    );
    return (
      output: [for (final line in _list(r['output'])) _string(line)],
      error: r['error'] as String?,
    );
  }

  @override
  Future<String> upsertOverride({
    String? id,
    String? profileId,
    required String name,
    required String kind,
    String? content,
    bool enabled = true,
    int priority = 0,
  }) async {
    final body = _object(
      await _json(
        'POST',
        '/v1/overrides/upsert',
        body: {
          if (id != null) 'id': _counter(id, 'id'),
          if (profileId != null) 'profileId': _counter(profileId, 'profileId'),
          'name': name,
          'kind': kind,
          'content': ?content,
          'enabled': enabled,
          'priority': '$priority',
        },
      ),
      'override',
    );
    return _counter(body['id'], 'id');
  }

  @override
  Future<void> deleteOverride(String id) async {
    await _json(
      'POST',
      '/v1/overrides/delete',
      body: {'id': _counter(id, 'id')},
    );
  }

  @override
  Future<void> setBorrow({
    required String profileId,
    String? sourceProfileId,
    required String group,
    String? mode,
    List<String>? nodeIds,
    bool? userSet,
    bool remove = false,
  }) async {
    await _json(
      'POST',
      '/v1/borrow/set',
      body: {
        'profileId': _counter(profileId, 'profileId'),
        if (sourceProfileId != null)
          'sourceProfileId': _counter(sourceProfileId, 'sourceProfileId'),
        'group': group,
        'mode': ?mode,
        if (nodeIds != null)
          'nodeIds': [for (final id in nodeIds) _counter(id, 'nodeId')],
        'userSet': ?userSet,
        if (remove) 'remove': true,
      },
    );
  }

  @override
  Future<void> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    bool? favorite,
    bool? hidden,
    ({Map<String, Object?>? value})? userPatch,
    String? engine,
    bool? needsReview,
  }) async {
    await _json(
      'POST',
      '/v1/nodes/update',
      body: {
        'nodeId': _counter(nodeId, 'nodeId'),
        if (clearRemark) 'remark': null else 'remark': ?remark,
        'favorite': ?favorite,
        'hidden': ?hidden,
        if (userPatch != null) 'userPatch': userPatch.value,
        'engine': ?engine,
        'needsReview': ?needsReview,
      },
    );
  }

  Map<String, Object?> _node(String nodeId) => {
    'nodeId': _counter(nodeId, 'nodeId'),
  };

  @override
  Future<List<CatalogRule>> rules(RuleSet set, {String? profileId}) async {
    final data = _object(
      await _json(
        'GET',
        '/v1/${set.path}',
        query: set == RuleSet.process
            ? null
            : profileId == null
            ? {'scope': 'global'}
            : {'scope': 'profile', 'profileId': _ruleId(profileId)},
      ),
      'rules',
    );
    return [
      for (final j in _list(data['rules']))
        CatalogRule.read(set, _object(j, 'rule')),
    ];
  }

  @override
  Future<CatalogRule> saveRule(
    RuleSet set,
    CatalogRule rule, {
    bool? active,
  }) async => CatalogRule.read(
    set,
    _object(
      await _json(
        'POST',
        '/v1/${set.path}/upsert',
        body: rule.body(set, active: active),
      ),
      'rule',
    ),
  );
  @override
  Future<void> deleteRule(RuleSet set, String id) async {
    await _json('POST', '/v1/${set.path}/delete', body: {'id': _ruleId(id)});
  }

  @override
  Future<void> orderRules(
    RuleSet set,
    List<String> ids, {
    String? profileId,
    String? position,
  }) async {
    await _json(
      'PUT',
      '/v1/${set.path}/order',
      body: {
        'ids': ids.map(_ruleId).toList(),
        if (set == RuleSet.user) ...{
          'profileId': profileId == null ? null : _ruleId(profileId),
          'position': position,
        },
      },
    );
  }

  @override
  Future<List<ImportAddition>> additions(String profileId) async {
    final data = _object(
      await _json(
        'GET',
        '/v1/additions',
        query: {'profileId': _ruleId(profileId)},
      ),
      'additions',
    );
    return [
      for (final j in _list(data['additions']))
        ImportAddition.fromJson(_object(j, 'addition')),
    ];
  }

  @override
  Future<ImportAddition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  ) async => ImportAddition.fromJson(
    _object(
      await _json(
        'POST',
        '/v1/additions/add',
        body: {
          'profileId': _ruleId(profileId),
          'groupName': group,
          'member': {kind: kind == 'node' ? _ruleId(value) : value},
          'position': position,
        },
      ),
      'addition',
    ),
  );
  @override
  Future<void> removeMember(String id) async {
    await _json('POST', '/v1/additions/delete', body: {'id': _ruleId(id)});
  }

  @override
  Future<List<LocalProgram>> scanApps(String kind, {bool icons = false}) async {
    if (endpoint.remote) throw ApiException(403, 'Forbidden', 'Local only');
    final data = _object(
      await _json(
        'GET',
        '/v1/apps/scan',
        query: {'kind': kind, 'icons': '$icons'},
      ),
      'apps',
    );
    if (data['supported'] != true) {
      throw ApiException(400, 'Unsupported', 'Windows only');
    }
    return [
      for (final j in _list(data['apps']))
        LocalProgram.fromJson(_object(j, 'app')),
    ];
  }

  @override
  Future<NodeDetail> nodeDetail(String nodeId) async => NodeDetail.fromJson(
    _object(
      await _json('POST', '/v1/nodes/detail', body: _node(nodeId)),
      'node',
    ),
  );

  @override
  Future<void> createLibraryNode(
    Map<String, Object?> mihomoSpec, {
    String? engine,
    required bool pick,
  }) async {
    await _json(
      'POST',
      '/v1/library/node',
      body: {'mihomoSpec': mihomoSpec, 'engine': ?engine, 'pick': pick},
    );
  }

  @override
  Future<void> archiveNode(String nodeId) async {
    await _json('POST', '/v1/nodes/archive', body: _node(nodeId));
  }

  @override
  Future<void> deleteNode(String nodeId) async {
    await _json('POST', '/v1/nodes/delete', body: _node(nodeId));
  }

  @override
  Future<({int deleted, int inUse})> cleanUpNodes(String profileId) async {
    final r = _object(
      await _json('POST', '/v1/nodes/cleanup', body: _profile(profileId)),
      'node cleanup',
    );
    return (deleted: r['deleted'] as int, inUse: r['inUse'] as int);
  }

  @override
  Future<String> profileSource(String profileId) async => _string(
    _object(
      await _json('POST', '/v1/profiles/source', body: _profile(profileId)),
      'source',
    )['url'],
  );

  @override
  Future<({String text, String revision, int unreachableRules})> profileYaml(
    String profileId,
  ) async {
    final r = _object(
      await _json('POST', '/v1/profiles/yaml', body: _profile(profileId)),
      'source',
    );
    return (
      text: utf8.decode(base64Decode(_string(r['content']))),
      revision: _string(r['revision']),
      unreachableRules: (r['unreachableRules'] as num).toInt(),
    );
  }

  @override
  Future<int> saveProfileYaml(
    String profileId,
    String revision,
    String text,
  ) async {
    final r = _object(
      await _json(
        'POST',
        '/v1/profiles/yaml/save',
        body: {
          ..._profile(profileId),
          'revision': revision,
          'content': base64Encode(utf8.encode(text)),
        },
      ),
      'saved source',
    );
    return (r['unreachableRules'] as num).toInt();
  }

  @override
  Future<NodeExport> exportNode(String nodeId) async => NodeExport.fromJson(
    _object(
      await _json('POST', '/v1/nodes/export', body: _node(nodeId)),
      'export',
    ),
  );

  @override
  Future<String> ensureLibrary() async => _counter(
    _object(await _json('POST', '/v1/library/ensure'), 'library')['libraryId'],
    'libraryId',
  );

  @override
  Future<({String libraryId, String nodeId})> copyProviderNode(
    String provider,
    String name,
  ) async {
    final copy = _object(
      await _json(
        'POST',
        '/v1/library/provider-node',
        body: {'provider': provider, 'name': name},
      ),
      'copied node',
    );
    return (
      libraryId: _counter(copy['libraryId'], 'libraryId'),
      nodeId: _counter(copy['nodeId'], 'nodeId'),
    );
  }

  @override
  Future<OwnImport> importOwnNodes(String content, ImportTarget target) async =>
      OwnImport.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/library/import',
            body: {
              'content': content,
              'pick': target.pick,
              // A daemon without groups refuses the fields.
              if (target.groups.isNotEmpty) ...{
                'profileId': target.profileId,
                'groups': target.groups,
              },
            },
          ),
          'own node import',
        ),
      );

  @override
  Future<ImportPreview> previewOwnNodes(String content) async =>
      ImportPreview.fromJson(
        _object(
          await _json(
            'POST',
            '/v1/library/preview',
            body: {'content': content},
          ),
          'import preview',
        ),
      );

  @override
  Future<void> addLibraryPick(String nodeId) async {
    await _json(
      'POST',
      '/v1/library/picks',
      body: {'nodeId': _counter(nodeId, 'nodeId')},
    );
  }

  @override
  Future<void> removeLibraryPick(String nodeId) async {
    await _json('DELETE', '/v1/library/picks/${_counter(nodeId, 'nodeId')}');
  }

  @override
  Future<void> reorderLibraryPicks(List<String> nodeIds) async {
    await _json(
      'PUT',
      '/v1/library/picks/order',
      body: {
        'nodeIds': [for (final id in nodeIds) _counter(id, 'nodeId')],
      },
    );
  }

  /// Asks a daemon that owns its process to release everything and exit,
  /// as SIGTERM would (`daemon.shutdown`); Windows has no SIGTERM for a
  /// console-less child.
  Future<void> shutdownDaemon() async {
    await _json('POST', '/v1/daemon/shutdown');
  }

  @override
  void close() => _http.close(force: true);
}
