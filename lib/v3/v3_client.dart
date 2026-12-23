// Thin client for the local mimoxd /v1 protocol (V3-D1b).
//
// This file only speaks the protocol: it never compiles, stores or decides.
// Every 64-bit value (IDs, catalogEpoch, generation, eventSeq) stays a
// decimal String end to end, exactly as the daemon sends it.

import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';

import 'package:crypto/crypto.dart' show sha256;

part 'v3_rule_wire.dart';
part 'v3_tool_wire.dart';
part 'v3_cloud_wire.dart';

/// A rejected request: the daemon's `{code, message}` envelope, or a
/// transport failure ([code] `Transport`).
class V3ApiException implements Exception {
  V3ApiException(this.status, this.code, this.message, {this.sessionStatus});

  /// HTTP status; 0 when the request never got an answer.
  final int status;
  final String code;
  final String message;

  /// `SessionInactive` also reports the session status that refused it.
  final String? sessionStatus;

  bool get unauthorized => code == 'Unauthorized';
  bool get staleGeneration => code == 'StaleGeneration';
  bool get sessionInactive => code == 'SessionInactive';
  bool get runtimeChanged => code == 'RuntimeChanged';
  bool get profileInUse => code == 'ProfileInUse';
  bool get notExportable => code == 'NotExportable';

  @override
  String toString() => '$code: $message';
}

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
class V3Endpoint {
  V3Endpoint._(this.network, this.address, this.token, [this.certSha256 = '']);

  /// A router's remote control listener: HTTPS to [address] (`host:port`)
  /// with a role [token], trusting only the certificate whose DER SHA-256 is
  /// [certSha256] (64 lowercase hex digits).
  factory V3Endpoint.remote({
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
    return V3Endpoint._('https', address, token, certSha256);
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
  /// or `https` (a remote router, see [V3Endpoint.remote]).
  final String network;
  final String address;
  final String token;

  /// The pinned certificate of an `https` endpoint; empty otherwise.
  final String certSha256;

  bool get remote => network == 'https';

  static const fileName = 'daemon.json';

  /// The same checks as the Go client: only a loopback TCP address with a
  /// 32-byte hex token, or an absolute Unix socket path without one.
  factory V3Endpoint.parse(String text) {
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
    return V3Endpoint._(network, address, token);
  }

  /// Reads the discovery file, or null when no daemon has published one.
  static Future<V3Endpoint?> read(String dataDir) async {
    final file = File('$dataDir${Platform.pathSeparator}$fileName');
    if (!await file.exists()) return null;
    final text = await file.readAsString();
    if (text.length > 4096) throw const FormatException('discovery too large');
    return V3Endpoint.parse(text);
  }
}

class V3Hello {
  V3Hello.fromJson(Map<String, dynamic> j)
    : version = _string(j['version']),
      operations = _list(j['operations']).whereType<String>().toList(),
      maxArchiveBytes = (j['maxArchiveBytes'] as num?)?.toInt() ?? 0,
      maxSourceBytes = (j['maxSourceBytes'] as num?)?.toInt() ?? 0,
      capabilities = V3Capabilities.fromJson(j['capabilities']),
      remote = j['remote'] == true,
      role = j['role'] is String ? j['role'] as String : null;

  final String version;
  final List<String> operations;
  final int maxSourceBytes, maxArchiveBytes;
  final V3Capabilities capabilities;

  /// Served by a router's remote listener, as [role].
  final bool remote;

  /// `readonly`, `operator` or `admin` on a remote listener; null locally.
  final String? role;
}

class V3PrivilegedCapabilities {
  const V3PrivilegedCapabilities({
    this.serviceAvailable = false,
    this.serviceVersion = '',
    this.tunSupported = false,
    this.proxifierSupported = false,
    this.ndisAvailable = false,
    this.reason = '',
  });

  V3PrivilegedCapabilities.fromJson(Map<String, dynamic> j)
    : serviceAvailable = j['serviceAvailable'] == true,
      serviceVersion = _string(j['serviceVersion']),
      tunSupported = j['tunSupported'] == true,
      proxifierSupported = j['proxifierSupported'] == true,
      ndisAvailable = j['ndisAvailable'] == true,
      reason = _string(j['reason']);

  final bool serviceAvailable;
  final String serviceVersion;
  final bool tunSupported;
  final bool proxifierSupported;
  final bool ndisAvailable;
  bool get canTun => serviceAvailable && tunSupported;
  bool get canProxify =>
      serviceAvailable && proxifierSupported && ndisAvailable;
  final String reason;
}

class V3Capabilities {
  const V3Capabilities({this.systemProxySupported = false, this.privileged});
  V3Capabilities.fromJson(Object? raw)
    : systemProxySupported = raw is Map && raw['systemProxySupported'] == true,
      privileged = raw is Map && raw['privileged'] is Map<String, dynamic>
          ? V3PrivilegedCapabilities.fromJson(
              raw['privileged'] as Map<String, dynamic>,
            )
          : null;

  final bool systemProxySupported;
  final V3PrivilegedCapabilities? privileged;
}

class V3Profile {
  const V3Profile({
    required this.id,
    required this.name,
    required this.kind,
    this.nodeCount,
    this.infoUpload,
    this.infoDownload,
    this.infoTotal,
    this.infoExpire,
    this.lastUpdatedAt,
    this.lastError = '',
    this.primaryGroup,
    this.soloNode,
  });
  V3Profile.fromJson(Map<String, dynamic> j)
    : id = _counter(j['id'], 'id'),
      name = _string(j['name']),
      kind = _string(j['kind']),
      nodeCount = _optInt(j['nodeCount'], 'nodeCount'),
      infoUpload = _optInt(j['infoUpload'], 'infoUpload'),
      infoDownload = _optInt(j['infoDownload'], 'infoDownload'),
      infoTotal = _optInt(j['infoTotal'], 'infoTotal'),
      infoExpire = _optInt(j['infoExpire'], 'infoExpire'),
      lastUpdatedAt = _optInt(j['lastUpdatedAt'], 'lastUpdatedAt'),
      lastError = _string(j['lastError']),
      primaryGroup =
          j['primaryGroup'] is String &&
              (j['primaryGroup'] as String).isNotEmpty
          ? j['primaryGroup'] as String
          : null,
      soloNode = _optCounter(j['soloNode'], 'soloNode');

  final String id;
  final String name;

  /// `subscription`, `local_yaml` or `library` (the node library).
  final String kind;

  /// Nodes it runs: its own, or for the library its members. Null from a
  /// daemon that does not list it.
  final int? nodeCount;

  /// The provider's usage in bytes and expiry in Unix seconds (0 = never),
  /// from the subscription's `Subscription-Userinfo`.
  final int? infoUpload, infoDownload, infoTotal, infoExpire;

  /// Unix milliseconds of the last successful update.
  final int? lastUpdatedAt;

  /// The last refresh failure's code; empty when the last one worked.
  final String lastError;

  /// User-bound primary selector group name for the home page, or null if unset.
  final String? primaryGroup;

  /// The library's single own node it runs alone, if any.
  final String? soloNode;

  bool get isLibrary => kind == 'library';
}

class V3Node {
  final String ipFamily;
  V3Node.fromJson(Map<String, dynamic> j)
    : ipFamily = const ['v4', 'v6'].contains(j['ipFamily'])
          ? _string(j['ipFamily'])
          : '',
      id = _counter(j['id'], 'node id'),
      ownerProfileId = _optCounter(j['ownerProfileId'], 'ownerProfileId'),
      source = _string(j['source']),
      inLibrary = j['inLibrary'] == true,
      name = _string(j['name']),
      type = _string(j['type']),
      engine = _string(j['engine']),
      remark = j['remark'] is String ? j['remark'] as String : null,
      favorite = j['favorite'] == true,
      stale = j['stale'] == true,
      hidden = j['hidden'] == true,
      needsReview = j['needsReview'] == true;

  final String id;
  final String? ownerProfileId;

  /// `subscription`, or `user` for an own node (自建节点).
  final String source;

  /// One of the node library's members.
  final bool inLibrary;
  final String name;
  final String type;
  final String engine;
  final String? remark;
  final bool favorite;
  final bool stale;
  final bool hidden;

  /// Waits for the user to confirm it (待确认): an update changed a node
  /// the user had edited, or an import still lacks credentials.
  final bool needsReview;

  /// The name the user sees: the remark, or the upstream name.
  String get label => remark != null && remark!.isNotEmpty ? remark! : name;
}

/// `/v1/nodes/detail`: one stored node with its secrets, for the editor.
class V3NodeDetail {
  V3NodeDetail.fromJson(Map<String, dynamic> j)
    : node = V3Node.fromJson(j),
      mihomoSpec = j['mihomoSpec'] is Map<String, dynamic>
          ? j['mihomoSpec'] as Map<String, dynamic>
          : null,
      xrayOutbound = j['xrayOutbound'] is Map<String, dynamic>
          ? j['xrayOutbound'] as Map<String, dynamic>
          : null,
      userPatch = j['userPatch'] is Map<String, dynamic>
          ? j['userPatch'] as Map<String, dynamic>
          : null,
      usableEngines = _list(j['usableEngines']).whereType<String>().toList();

  final V3Node node;

  /// The upstream spec; null for an Xray-only node.
  final Map<String, dynamic>? mihomoSpec;
  final Map<String, dynamic>? xrayOutbound;

  /// The user's RFC 7386 patch over [mihomoSpec].
  final Map<String, dynamic>? userPatch;

  /// `mihomo` and/or `xray`: the engines that can run it as it is.
  final List<String> usableEngines;
}

/// `/v1/nodes/export`: a share link when the format has one, the full
/// mihomo YAML, and the fields the link cannot carry.
class V3NodeExport {
  V3NodeExport.fromJson(Map<String, dynamic> j)
    : link = j['link'] is String && (j['link'] as String).isNotEmpty
          ? j['link'] as String
          : null,
      yaml = _string(j['yaml']),
      lostFields = _list(j['lostFields']).whereType<String>().toList();

  final String? link;
  final String yaml;
  final List<String> lostFields;
}

/// `/v1/library/node`: the node the user filled in, as stored.
class V3CreatedNode {
  V3CreatedNode.fromJson(Map<String, dynamic> j)
    : libraryId = _counter(j['libraryId'], 'libraryId'),
      nodeId = _counter(j['nodeId'], 'nodeId'),
      engine = _string(j['engine']);

  final String libraryId, nodeId, engine;
}

class V3Override {
  const V3Override({
    required this.id,
    this.profileId,
    required this.name,
    required this.scope,
    required this.kind,
    required this.enabled,
    this.priority = 0,
    this.hasContent = false,
  });

  V3Override.fromJson(Map<String, dynamic> j)
    : id = _counter(j['id'], 'override id'),
      profileId = _optCounter(j['profileId'], 'profileId'),
      name = _string(j['name']),
      scope = _string(j['scope']),
      kind = _string(j['kind']),
      enabled = j['enabled'] == true,
      priority = j['priority'] is int
          ? j['priority'] as int
          : int.tryParse('${j['priority'] ?? 0}') ?? 0,
      hasContent = j['hasContent'] == true;

  final String id;
  final String? profileId;
  final String name;
  final String scope;
  final String kind;
  final bool enabled;
  final int priority;
  final bool hasContent;
}

class V3BorrowEntry {
  const V3BorrowEntry({
    required this.sourceProfileId,
    required this.group,
    required this.mode,
    this.nodeIds = const [],
    this.userSet = false,
  });

  V3BorrowEntry.fromJson(Map<String, dynamic> j)
    : sourceProfileId = _counter(j['sourceProfileId'], 'sourceProfileId'),
      group = _string(j['group']),
      mode = _string(j['mode']),
      nodeIds = [for (final id in _list(j['nodeIds'])) _counter(id, 'nodeId')],
      userSet = j['userSet'] == true;

  final String sourceProfileId;
  final String group;
  final String mode;
  final List<String> nodeIds;
  final bool userSet;
}

/// The parts of `/v1/profiles/detail` the workbench shows.
class V3ProfileDetail {
  V3ProfileDetail.fromJson(Map<String, dynamic> j)
    : profile = V3Profile.fromJson(_object(j['profile'], 'profile')),
      urlOrigin = _string(_object(j['profile'], 'profile')['urlOrigin']),
      hasUserAgent = _object(j['profile'], 'profile')['hasUserAgent'] == true,
      ruleSource = _object(j['profile'], 'profile')['ruleSource'] is String
          ? _object(j['profile'], 'profile')['ruleSource'] as String
          : null,
      primaryGroup =
          _object(j['profile'], 'profile')['primaryGroup'] is String &&
              (_object(j['profile'], 'profile')['primaryGroup'] as String)
                  .isNotEmpty
          ? _object(j['profile'], 'profile')['primaryGroup'] as String
          : null,
      autoUpdate = _object(j['profile'], 'profile')['autoUpdate'] == true,
      useProxyUpdate =
          _object(j['profile'], 'profile')['useProxyUpdate'] == true,
      updateIntervalMin = _optInt(
        _object(j['profile'], 'profile')['updateIntervalMin'],
        'updateIntervalMin',
      ),
      lastUpdatedAt = _optCounter(
        _object(j['profile'], 'profile')['lastUpdatedAt'],
        'lastUpdatedAt',
      ),
      lastError = _string(_object(j['profile'], 'profile')['lastError']),
      nodes = [
        for (final n in _list(j['nodes'])) V3Node.fromJson(_object(n, 'node')),
      ],
      ownNodes = [
        for (final n in _list(j['ownNodes']))
          V3Node.fromJson(_object(n, 'node')),
      ],
      groups = [
        for (final g in _list(j['groups']))
          _string(_object(g, 'group')['name']),
      ],
      selectorGroups = [
        for (final g in _list(j['groups']))
          if (const {
            'select',
            'selector',
          }.contains(_string(_object(g, 'group')['type']).toLowerCase()))
            _string(_object(g, 'group')['name']),
      ],
      overrides = [
        for (final o in _list(j['overrides']))
          V3Override.fromJson(_object(o, 'override')),
      ],
      additions = [
        for (final a in _list(j['additions']))
          V3Addition.fromJson(_object(a, 'addition')),
      ],
      borrow = [
        for (final b in _list(j['borrow']))
          V3BorrowEntry.fromJson(_object(b, 'borrow')),
      ];

  final V3Profile profile;
  final String urlOrigin;
  final bool hasUserAgent;
  final String? ruleSource;
  final String? primaryGroup;
  final bool autoUpdate;
  final bool useProxyUpdate;
  final int? updateIntervalMin;

  /// Unix milliseconds as a decimal string.
  final String? lastUpdatedAt;
  final String lastError;

  /// The profile's nodes; for the library, its members in order.
  final List<V3Node> nodes;

  /// For the library: its own nodes (自建节点), in or out of it.
  final List<V3Node> ownNodes;
  final List<String> groups;
  final List<String> selectorGroups;
  final List<V3Override> overrides;
  final List<V3BorrowEntry> borrow;
  final List<V3Addition> additions;
}

/// What `/v1/library/import` stored: the nodes in input order, and the
/// lines it could not read (line number and reason, never the link).
class V3OwnImport {
  V3OwnImport.fromJson(Map<String, dynamic> j)
    : libraryId = _counter(j['libraryId'], 'libraryId'),
      nodeIds = [for (final id in _list(j['nodeIds'])) _counter(id, 'nodeId')],
      warnings = _list(j['warnings']).whereType<String>().toList();

  final String libraryId;
  final List<String> nodeIds;
  final List<String> warnings;
}

class V3Preview {
  final List<V3ProxyGroup> policyGroups;
  final String primary;
  final String primaryGroup;
  final String primaryGroupStatus;
  final Map<String, String> nodeIds;
  V3Preview.fromJson(Map<String, dynamic> j)
    : profileId = _counter(j['profileId'], 'profileId'),
      catalogEpoch = _counter(j['catalogEpoch'], 'catalogEpoch'),
      planId = _string(j['planId']),
      primary = _string(j['primary']),
      primaryGroup = _string(j['primaryGroup']).isNotEmpty
          ? _string(j['primaryGroup'])
          : _string(j['primary']),
      primaryGroupStatus = _string(j['primaryGroupStatus']).isNotEmpty
          ? _string(j['primaryGroupStatus'])
          : (_string(j['primary']).isNotEmpty ? 'bound' : 'unset'),
      policyGroups = [
        for (final group in _list(j['policyGroups']))
          V3ProxyGroup.fromJson(_object(group, 'group')),
      ],
      nodeIds = {
        for (final n in _list(j['nodes']))
          if (n is Map && n['id'] != null)
            _string(n['name']): _counter(n['id'], 'node id'),
      },
      nodeCount = _list(j['nodes']).length,
      groups = _list(j['groups']).whereType<String>().toList(),
      ruleCount = (j['ruleCount'] as num?)?.toInt() ?? 0,
      xrayRequired = j['xrayRequired'] == true,
      chainDns = [
        for (final e in _list(j['chainDns']))
          V3ChainDnsEntry.fromJson(_object(e, 'chainDns entry')),
      ];

  final String profileId;
  final String catalogEpoch;
  final String planId;
  final int nodeCount;
  final List<String> groups;
  final int ruleCount;
  final bool xrayRequired;

  /// What the compiler did with each chain DNS setting, by domain.
  final List<V3ChainDnsEntry> chainDns;
}

/// One entry of the preview's `chainDns` (compiler.ChainDNSEntry): a
/// landing domain, or a node whose setting yields none ([domain] empty).
class V3ChainDnsEntry {
  V3ChainDnsEntry.fromJson(Map<String, dynamic> j)
    : domain = _string(j['domain']),
      front = _string(j['front']),
      nameservers = _strings(j['nameservers']),
      nodes = _strings(j['nodes']),
      affected = _strings(j['affected']),
      providers = _strings(j['providers']),
      notes = _strings(j['notes']),
      status = _string(j['status']),
      reason = _string(j['reason']);

  final String domain, front, status, reason;

  /// The DoH upstreams as written into the policy.
  final List<String> nameservers;

  /// The nodes whose setting asked for it.
  final List<String> nodes;

  /// Other nodes whose server it also resolves.
  final List<String> affected;

  /// Proxy providers whose nodes it may also reach, not listable.
  final List<String> providers;

  /// What it leaves uncovered.
  final List<String> notes;

  static List<String> _strings(Object? raw) =>
      _list(raw).whereType<String>().toList();
}

class V3RefreshResult {
  V3RefreshResult.fromJson(Map<String, dynamic> j)
    : matched = (j['matched'] as num?)?.toInt() ?? 0,
      inserted = (j['inserted'] as num?)?.toInt() ?? 0,
      stale = (j['stale'] as num?)?.toInt() ?? 0,
      deleted = (j['deleted'] as num?)?.toInt() ?? 0,
      warnings = (j['warningCount'] as num?)?.toInt() ?? 0,
      reviewNodeIds = [
        for (final id in _list(j['reviewNodeIds'])) _counter(id, 'nodeId'),
      ];

  final int matched, inserted, stale, deleted, warnings;

  /// Nodes the refresh left for the user to confirm (待确认).
  final List<String> reviewNodeIds;
}

class V3Fault {
  V3Fault.fromJson(Map<String, dynamic> j)
    : code = _string(j['code']),
      stage = _string(j['stage']),
      message = _string(j['message']);

  final String code;
  final String stage;
  final String message;

  static V3Fault? maybe(Object? raw) =>
      raw is Map<String, dynamic> ? V3Fault.fromJson(raw) : null;
}

/// Resource states: off | starting | on | stopping | unavailable | unknown.
/// Owners: none | mimox | external | mixed | unknown.
class V3Resource {
  const V3Resource({
    this.requested = false,
    this.observed = 'off',
    this.owner = 'none',
    this.target = '',
    this.reason,
  });

  V3Resource.fromJson(Object? raw)
    : requested = raw is Map && raw['requested'] == true,
      observed = raw is Map ? _string(raw['observed']) : 'unknown',
      owner = raw is Map ? _string(raw['owner']) : 'unknown',
      target = raw is Map ? _string(raw['target']) : '',
      reason = raw is Map && raw['reason'] is Map<String, dynamic>
          ? V3Fault.fromJson(raw['reason'] as Map<String, dynamic>)
          : null;

  final bool requested;
  final String observed;
  final String owner;
  final String target;
  final V3Fault? reason;

  /// Another program's values are mixed with MimoX's, or ownership is
  /// unproven: only an explicit repair settles it.
  bool get needsRepair => owner == 'mixed' || owner == 'unknown';
}

class V3Deployment {
  V3Deployment.fromJson(Map<String, dynamic> j)
    : id = _string(j['deploymentId']),
      planId = _string(j['planId']),
      profileId = _counter(j['profileId'], 'profileId'),
      mixedPort = (j['mixedPort'] as num?)?.toInt() ?? 0,
      lanAddress = _string(j['lanAddress'] ?? ''),
      xrayActive = j['xrayActive'] == true,
      selections = {
        for (final e
            in (j['selections'] as Map<String, dynamic>? ?? const {}).entries)
          if (e.value is String) e.key: e.value as String,
      },
      selectionWarnings = [
        for (final w in _list(j['selectionWarnings']))
          if (w is Map<String, dynamic>) V3SelectionWarning.fromJson(w),
      ];

  final String id;
  final String planId;
  final String profileId;
  final int mixedPort;

  /// Where other devices connect; empty without LAN sharing.
  final String lanAddress;
  final bool xrayActive;
  final Map<String, String> selections;

  /// Saved choices the running engine could not apply, and why.
  final List<V3SelectionWarning> selectionWarnings;
}

class V3SelectionWarning {
  V3SelectionWarning.fromJson(Map<String, dynamic> j)
    : group = _string(j['group']),
      member = _string(j['member']),
      code = _string(j['code']),
      reason = _string(j['reason']),
      pendingProviders = _list(j['pendingProviders'])
          .whereType<String>()
          .toList();

  final String group;
  final String member;

  /// SelectionStale, ProviderFailed or PreferredNodeUnapplied.
  final String code;
  final String reason;

  /// `kind:name` keys of the providers the choice waits for.
  final List<String> pendingProviders;

  /// A manual provider update may still apply this choice.
  bool get waitsForProvider => code == 'ProviderFailed';

  /// The saved choice no longer fits the profile, so every connection
  /// reports it again.
  bool get outdated => const {
    'group_missing',
    'node_deleted',
    'member_missing',
    'provider_changed',
  }.contains(reason);
}

/// One rule the running engine matches with, in order.
class V3RuntimeRule {
  V3RuntimeRule.fromJson(Map<String, dynamic> j)
    : type = _string(j['type']),
      payload = _string(j['payload']),
      proxy = _string(j['proxy']),
      disabled = j['disabled'] == true;

  final String type;
  final String payload;
  final String proxy;
  final bool disabled;
}

/// The engine resolver's answer; [dnsDisabled] when the running profile
/// has no DNS section.
class V3DnsAnswer {
  V3DnsAnswer.fromJson(Map<String, dynamic> j)
    : dnsDisabled = j['dnsDisabled'] == true,
      name = _string(j['name']),
      rcode = (j['rcode'] as num?)?.toInt() ?? 0,
      records = [
        for (final r in _list(j['answer']))
          if (r is Map<String, dynamic>) _string(r['data']),
      ];

  final bool dnsDisabled;
  final String name;
  final int rcode;
  final List<String> records;
}

class V3Receipt {
  V3Receipt.fromJson(Map<String, dynamic> j)
    : clientId = _string(j['clientId']),
      requestId = _string(j['requestId']),
      command = _string(j['command']),
      status = _string(j['status']),
      generation = _counter(j['generation'], 'generation'),
      catalogEpoch = _counter(j['catalogEpoch'], 'catalogEpoch'),
      failure = V3Fault.maybe(j['failure']),
      recoveryFailure = V3Fault.maybe(j['recoveryFailure']),
      active = j['active'] is Map<String, dynamic>
          ? V3Deployment.fromJson(j['active'] as Map<String, dynamic>)
          : null,
      systemProxy = V3Resource.fromJson(
        (j['resources'] as Map?)?['systemProxy'],
      ),
      privileged =
          (j['resources'] as Map?)?['privileged'] is Map<String, dynamic>
          ? V3Resource.fromJson((j['resources'] as Map)['privileged'])
          : null,
      changed = _list(j['changed']).whereType<String>().toList();

  final String clientId;
  final String requestId;
  final String command;

  /// Accepted, Succeeded or Failed.
  final String status;
  final String generation;
  final String catalogEpoch;
  final V3Fault? failure;
  final V3Fault? recoveryFailure;
  final V3Deployment? active;
  final V3Resource systemProxy;
  final V3Resource? privileged;

  /// The groups a select changed on the engine, innermost first; on a
  /// failed path select, the ones that stay changed.
  final List<String> changed;

  bool get accepted => status == 'Accepted';
  bool get succeeded => status == 'Succeeded';
}

class V3Snapshot {
  V3Snapshot.fromJson(Map<String, dynamic> j)
    : instanceId = _string(j['instanceId']),
      eventSeq = _counter(j['eventSeq'], 'eventSeq'),
      generation = _counter(j['generation'], 'generation'),
      catalogEpoch = _counter(j['catalogEpoch'], 'catalogEpoch'),
      status = _string(j['status']),
      active = j['active'] is Map<String, dynamic>
          ? V3Deployment.fromJson(j['active'] as Map<String, dynamic>)
          : null,
      operation = j['operation'] is Map<String, dynamic>
          ? V3Receipt.fromJson(j['operation'] as Map<String, dynamic>)
          : null,
      fault = V3Fault.maybe(j['fault']),
      pendingApply = j['pendingApply'] == true,
      capabilities = V3Capabilities.fromJson(j['capabilities']),
      core = V3Resource.fromJson((j['resources'] as Map?)?['core']),
      systemProxy = V3Resource.fromJson(
        (j['resources'] as Map?)?['systemProxy'],
      ),
      privileged =
          (j['resources'] as Map?)?['privileged'] is Map<String, dynamic>
          ? V3Resource.fromJson((j['resources'] as Map)['privileged'])
          : null;

  final String instanceId;
  final String eventSeq;
  final String generation;
  final String catalogEpoch;

  /// Idle, Active, Degraded or Recovering.
  final String status;
  final V3Deployment? active;
  final V3Receipt? operation;
  final V3Fault? fault;

  /// A subscription refresh is waiting to be applied to the live deployment.
  final bool pendingApply;
  final V3Capabilities capabilities;
  final V3Resource core;
  final V3Resource systemProxy;
  final V3Resource? privileged;

  /// The local proxy is serving, even if the system proxy is degraded.
  bool get serving =>
      active != null &&
      operation == null &&
      (status == 'Active' || status == 'Degraded' && core.observed == 'on');
}

class V3ProxyGroup {
  V3ProxyGroup.fromJson(Map<String, dynamic> j)
    : name = _string(j['name']),
      type = _string(j['type']),
      current = _string(j['current']),
      currentSource = _string(j['currentSource']),
      options = _list(j['options']).whereType<String>().toList(),
      fixed = _string(j['fixed']);

  final String name;
  final String type;
  final String current;

  /// Offline only: where [current] comes from (saved, fixed, native_default,
  /// provider_pending, auto_unknown or none). Empty for a live group.
  final String currentSource;
  final List<String> options;
  final String fixed;

  /// Only selector groups take a manual choice and can be bound as primaryGroup.
  bool get selectable => type.toLowerCase() == 'selector';

  /// Automatic groups (URLTest / Fallback) support native Mihomo Pin & Unpin.
  bool get isAutoGroup {
    final t = type.toLowerCase();
    return t == 'urltest' || t == 'url-test' || t == 'fallback';
  }

  /// LoadBalance has no single current exit and is strictly read-only.
  bool get isLoadBalance {
    final t = type.toLowerCase();
    return t == 'loadbalance' || t == 'load-balance';
  }

  /// True when Mihomo accepts native PUT /proxies/{name} for this group.
  bool get supportsManualSelect => selectable || isAutoGroup;
}

class V3Connection {
  const V3Connection({
    required this.id,
    this.network = '',
    this.type = '',
    this.host = '',
    this.destinationIP = '',
    this.destinationPort = '',
    this.sourceIP = '',
    this.sourcePort = '',
    this.processPath = '',
    this.lan = false,
    this.chains = const [],
    this.rule = '',
    this.rulePayload = '',
    this.upload = '0',
    this.download = '0',
    this.start = '',
  });

  V3Connection.fromJson(Map<String, dynamic> j)
    : id = _string(j['id']),
      network = _string(j['network']),
      type = _string(j['type']),
      host = _string(j['host']),
      destinationIP = _string(j['destinationIP']),
      destinationPort = _string(j['destinationPort']),
      sourceIP = _string(j['sourceIP']),
      sourcePort = _string(j['sourcePort']),
      processPath = _string(j['processPath']),
      lan = j['lan'] == true,
      chains = _list(j['chains']).whereType<String>().toList(),
      rule = _string(j['rule']),
      rulePayload = _string(j['rulePayload']),
      upload = _counter(j['upload'] ?? '0', 'upload'),
      download = _counter(j['download'] ?? '0', 'download'),
      start = _string(j['start']);

  final String id;
  final String network;
  final String type;
  final String host;
  final String destinationIP;
  final String destinationPort;
  final String sourceIP;
  final String sourcePort;
  final String processPath;

  /// Another device's, through LAN sharing.
  final bool lan;
  final List<String> chains;
  final String rule;
  final String rulePayload;
  final String upload;
  final String download;
  final String start;

  int get uploadBytes => int.tryParse(upload) ?? 0;
  int get downloadBytes => int.tryParse(download) ?? 0;

  String get targetLabel {
    final base = host.isNotEmpty ? host : destinationIP;
    return destinationPort.isEmpty ? base : '$base:$destinationPort';
  }
}

class V3ConnectionsSnapshot {
  const V3ConnectionsSnapshot({
    this.deploymentId = '',
    this.uploadTotal = '0',
    this.downloadTotal = '0',
    this.connections = const [],
  });

  V3ConnectionsSnapshot.fromJson(Map<String, dynamic> j)
    : deploymentId = _string(j['deploymentId']),
      uploadTotal = _counter(j['uploadTotal'] ?? '0', 'uploadTotal'),
      downloadTotal = _counter(j['downloadTotal'] ?? '0', 'downloadTotal'),
      connections = [
        for (final c in _list(j['connections']))
          V3Connection.fromJson(_object(c, 'connection')),
      ];

  final String deploymentId;
  final String uploadTotal;
  final String downloadTotal;
  final List<V3Connection> connections;

  int get uploadTotalBytes => int.tryParse(uploadTotal) ?? 0;
  int get downloadTotalBytes => int.tryParse(downloadTotal) ?? 0;
}

/// The saved run mode and whether the running session switched to it.
class V3ModeResult {
  const V3ModeResult({required this.mode, this.appliedLive = false});

  V3ModeResult.fromJson(Map<String, dynamic> j)
    : mode = _string(j['mode']),
      appliedLive = j['appliedLive'] == true;

  final String mode;
  final bool appliedLive;
}

class V3TrafficSnapshot {
  const V3TrafficSnapshot({
    this.deploymentId = '',
    this.up = '0',
    this.down = '0',
  });

  V3TrafficSnapshot.fromJson(Map<String, dynamic> j)
    : deploymentId = _string(j['deploymentId']),
      up = _counter(j['up'] ?? '0', 'up'),
      down = _counter(j['down'] ?? '0', 'down');

  final String deploymentId;
  final String up;
  final String down;

  int get upBytes => int.tryParse(up) ?? 0;
  int get downBytes => int.tryParse(down) ?? 0;
}

class V3PrivilegedRule {
  const V3PrivilegedRule({
    required this.kind,
    required this.pattern,
    required this.action,
    this.children = false,
  });

  final String kind;
  final String pattern;
  final String action;
  final bool children;

  Map<String, dynamic> toJson() => {
    'kind': kind,
    'pattern': pattern,
    'action': action,
    if (children) 'children': true,
  };
}

class V3PrivilegedIntent {
  const V3PrivilegedIntent({
    required this.mode,
    this.stack,
    this.mtu,
    this.ipv6,
    this.rules,
  });

  final String mode;
  final String? stack;
  final int? mtu;
  final bool? ipv6;
  final List<V3PrivilegedRule>? rules;

  Map<String, dynamic> toJson() => {
    'mode': mode,
    'stack': ?stack,
    'mtu': ?mtu,
    'ipv6': ?ipv6,
    if (rules != null && rules!.isNotEmpty)
      'rules': [for (final r in rules!) r.toJson()],
  };
}

/// Session command payload. [profileId] is a decimal string.
class V3Payload {
  const V3Payload({
    this.profileId,
    this.group,
    this.member,
    this.systemProxy,
    this.action,
    this.privileged,
    this.path,
  });

  final String? profileId;
  final String? group;
  final String? member;
  final bool? systemProxy;

  /// `restoreOriginal` or `keepCurrent` for repairSystemProxy.
  final String? action;
  final V3PrivilegedIntent? privileged;

  /// select only: [member] may sit in a nested group of [group]; the daemon
  /// switches every group on the shortest path down to it.
  final bool? path;

  Map<String, dynamic> toJson() => {
    'profileId': ?profileId,
    'group': ?group,
    'member': ?member,
    'systemProxy': ?systemProxy,
    'action': ?action,
    if (privileged != null) 'privileged': privileged!.toJson(),
    'path': ?path,
  };
}

/// Everything the controller needs from the daemon. [V3Client] is the real
/// implementation; widget tests supply an in-memory one.
abstract interface class V3Api implements RuleApi, ToolApi, CloudApi {
  Future<V3Hello> hello();
  Future<List<V3Profile>> profiles();
  Future<V3ProfileDetail> profileDetail(String profileId);
  Future<V3Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  });
  Future<V3RefreshResult> refreshProfile(String profileId);
  Future<void> updateProfile(String profileId, Map<String, Object?> fields);
  Future<void> deleteProfile(String profileId);
  Future<V3Preview> preview(String profileId);
  Future<V3Snapshot> inspect();

  /// Submits a command against the latest generation and waits for its
  /// durable terminal receipt.
  Future<V3Receipt> submit(String command, [V3Payload payload]);
  Future<List<V3Snapshot>> watch(String instanceId, String after);
  Future<List<V3ProxyGroup>> proxies();
  Future<int> delay(String name, {String url, int timeoutMs});
  Future<V3ConnectionsSnapshot> connections();
  Future<void> closeConnection(String id);
  Future<void> closeAllConnections();
  Future<V3TrafficSnapshot> traffic();
  Future<Map<String, dynamic>> settings();
  Future<Map<String, dynamic>> updateSettings(Map<String, Object?> patch);

  /// Saves the run mode and applies it to a running session in place.
  Future<V3ModeResult> setMode(String mode);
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
  Future<V3OwnImport> importOwnNodes(String content, {required bool pick});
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

  Future<V3NodeDetail> nodeDetail(String nodeId);

  /// Stores a node filled in by hand; [pick] also adds it to the library.
  Future<V3CreatedNode> createLibraryNode(
    Map<String, Object?> mihomoSpec, {
    String? engine,
    required bool pick,
  });

  Future<void> archiveNode(String nodeId);

  /// Deletes an own or stale node (`409 NotOwnNode` for others, `409 ProfileInUse`
  /// while a session holds it).
  Future<void> deleteNode(String nodeId);
  Future<V3NodeExport> exportNode(String nodeId);

  /// The whole subscription address of a profile.
  Future<String> profileSource(String profileId);
  void close();
}

/// Local support for profile choices and standalone probes.
/// Read-only views into the running engine, offered by daemons that
/// advertise session.rules and session.dnsQuery.
/// A relay group of a profile's source turned into a dialer-proxy chain:
/// [exit], the last of [hops] dialed through the ones before, becomes the
/// group's only member.
typedef V3MigratedRelay = ({String group, List<String> hops, String exit});

/// A relay group with no exact dialer-proxy equivalent, and why.
typedef V3RefusedRelay = ({String group, String reason, String member});

/// What migrating a profile's relay groups would do; nothing is written.
class V3RelayMigration {
  const V3RelayMigration({required this.migrated, required this.refused});

  V3RelayMigration.fromJson(Map<String, dynamic> j)
    : migrated = [
        for (final m in _list(j['migrated']))
          (
            group: _string(_object(m, 'relay')['group']),
            hops: _list(m['hops']).whereType<String>().toList(),
            exit: _string(m['exit']),
          ),
      ],
      refused = [
        for (final r in _list(j['refused']))
          (
            group: _string(_object(r, 'relay')['group']),
            reason: _string(r['reason']),
            member: _string(r['member']),
          ),
      ];

  final List<V3MigratedRelay> migrated;
  final List<V3RefusedRelay> refused;

  /// Whether a save would succeed as far as the source goes: every relay
  /// group migrates.
  bool get savable => migrated.isNotEmpty && refused.isEmpty;
}

/// Relay migration: preview, then save as a new profile once the engine's
/// own check passes. The original profile is never changed.
abstract interface class V3RelayMigrationApi {
  Future<V3RelayMigration> previewRelayMigration(String profileId);
  Future<V3Profile> saveRelayMigration(String profileId, {String? name});
}

abstract interface class V3DiagnosticsApi {
  Future<List<V3RuntimeRule>> runtimeRules();
  Future<V3DnsAnswer> dnsQuery(String name, String type);
}

abstract interface class V3PolicyApi {
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  );

  /// Saves the choices that make [nodeId] the exit of a profile that is not
  /// running, through as many groups as it takes.
  Future<void> rememberExit(String profileId, String nodeId);

  /// Asks the daemon to test a node that failed through mihomo with Xray.
  /// Its delay when the node now belongs to Xray, else null.
  Future<int?> tryXray(String profileId, String nodeId);
  Future<int> offlineDelay(String profileId, String name);
}

/// A client that tells the daemon which catalog its IDs come from. After a
/// restore replaced that catalog the daemon refuses its requests
/// (`StaleEpoch`) instead of applying them to whatever has the ID now.
abstract interface class V3CatalogEpochApi {
  set catalogEpoch(String? value);
}

/// HTTP client for one discovered daemon.
class V3Client
    implements
        V3Api,
        V3PolicyApi,
        V3DiagnosticsApi,
        V3RelayMigrationApi,
        V3CatalogEpochApi {
  V3Client(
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
      final socket = InternetAddress(
        endpoint.address,
        type: InternetAddressType.unix,
      );
      _http.connectionFactory = (_, _, _) => Socket.startConnect(socket, 0);
    }
  }

  /// Connects to the daemon published in [dataDir], or null if none is.
  static Future<V3Client?> discover(String dataDir) async {
    final endpoint = await V3Endpoint.read(dataDir);
    return endpoint == null ? null : V3Client(endpoint);
  }

  final V3Endpoint endpoint;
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
  Future<List<V3RuntimeRule>> runtimeRules() async => [
    for (final r in _list(
      _object(await _json('GET', '/v1/session/rules'), 'rules')['rules'],
    ))
      V3RuntimeRule.fromJson(_object(r, 'rule')),
  ];
  @override
  Future<V3DnsAnswer> dnsQuery(String name, String type) async =>
      V3DnsAnswer.fromJson(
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
  Future<String> country(String id, {bool allowDoh = false}) async {
    final loc = await locateNode(id, allowDoh: allowDoh);
    return loc.country;
  }

  @override
  Future<Map<String, V3NodeLocation>> nodeLocations() async {
    final j = _object(await _json('GET', '/v1/nodes/location'), 'locations');
    final map = j['locations'];
    if (map is! Map<String, dynamic>) return const {};
    return {
      for (final e in map.entries)
        if (e.value is Map<String, dynamic>)
          e.key: V3NodeLocation.fromJson(e.value as Map<String, dynamic>),
    };
  }

  @override
  Future<V3NodeLocation> locateNode(
    String id, {
    bool allowDoh = false,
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
          'allowDoh': allowDoh,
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
    return V3NodeLocation.fromJson(j);
  }

  @override
  Future<void> setNodePlace(String id, V3NodePlace? place) => _json(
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
    final request = await _http.openUrl(method, _uri(path, query));
    request.followRedirects = false;
    if (endpoint.token.isNotEmpty) {
      request.headers.set(
        HttpHeaders.authorizationHeader,
        'Bearer ${endpoint.token}',
      );
    }
    final epoch = catalogEpoch;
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
          throw V3ApiException(0, 'TooLarge', 'response exceeds size limit');
        }
      }
      return (response.statusCode, bytes.takeBytes());
    } on SocketException catch (e) {
      throw V3ApiException(0, 'Transport', e.message);
    } on HttpException catch (e) {
      throw V3ApiException(0, 'Transport', e.message);
    } on TlsException catch (e) {
      // Includes a certificate that is not the pinned one.
      throw V3ApiException(0, 'Transport', 'TLS: ${e.message}');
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
      throw V3ApiException(
        status,
        'InvalidResponse',
        'daemon sent invalid JSON',
      );
    }
    if (status >= 200 && status < 300) return decoded;
    throw _failure(status, decoded);
  }

  static V3ApiException _failure(int status, Object? body) {
    if (body is Map && body['code'] is String) {
      return V3ApiException(
        status,
        body['code'] as String,
        _string(body['message']),
        sessionStatus: body['status'] as String?,
      );
    }
    return V3ApiException(status, 'HTTP$status', 'request failed');
  }

  @override
  Future<V3Hello> hello() async =>
      V3Hello.fromJson(_object(await _json('GET', '/v1/hello'), 'hello'));

  @override
  Future<List<V3Profile>> profiles() async => [
    for (final p in _list(await _json('GET', '/v1/profiles')))
      V3Profile.fromJson(_object(p, 'profile')),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson(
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
  Future<V3Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async => V3Profile.fromJson(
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
  Future<V3RefreshResult> refreshProfile(String profileId) async =>
      V3RefreshResult.fromJson(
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
  Future<V3RelayMigration> previewRelayMigration(String profileId) async =>
      V3RelayMigration.fromJson(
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
  Future<V3Profile> saveRelayMigration(
    String profileId, {
    String? name,
  }) async => V3Profile.fromJson(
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
  Future<V3Preview> preview(String profileId) async => V3Preview.fromJson(
    _object(
      await _json('POST', '/v1/compile/preview', body: _profile(profileId)),
      'preview',
    ),
  );

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson(
    _object(await _json('GET', '/v1/session/inspect'), 'snapshot'),
  );

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    final snapshot = await inspect();
    final requestId = _randomHex(12);
    final epoch = snapshot.catalogEpoch;
    var receipt = V3Receipt.fromJson(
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
        throw V3ApiException(0, 'RequestTimeout', 'command did not finish');
      }
      await Future<void>.delayed(_poll);
      receipt = V3Receipt.fromJson(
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
  Future<List<V3Snapshot>> watch(String instanceId, String after) async => [
    for (final e in _list(
      await _json(
        'GET',
        '/v1/session/watch',
        query: {'instanceId': instanceId, 'after': _counter(after, 'after')},
      ),
    ))
      V3Snapshot.fromJson(_object(e, 'event')),
  ];

  @override
  Future<List<V3ProxyGroup>> proxies() async {
    final body = _object(await _json('GET', '/v1/session/proxies'), 'proxies');
    return [
      for (final g in _list(body['groups']))
        V3ProxyGroup.fromJson(_object(g, 'group')),
    ];
  }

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
  Future<V3ConnectionsSnapshot> connections() async =>
      V3ConnectionsSnapshot.fromJson(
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
  Future<V3TrafficSnapshot> traffic() async => V3TrafficSnapshot.fromJson(
    _object(await _json('GET', '/v1/session/traffic'), 'traffic'),
  );

  @override
  Future<Map<String, dynamic>> settings() async =>
      _object(await _json('GET', '/v1/settings'), 'settings');

  @override
  Future<Map<String, dynamic>> updateSettings(
    Map<String, Object?> patch,
  ) async =>
      _object(await _json('PUT', '/v1/settings', body: patch), 'settings');

  @override
  Future<V3ModeResult> setMode(String mode) async => V3ModeResult.fromJson(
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
  Future<List<V3Rule>> rules(RuleSet set, {String? profileId}) async {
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
        V3Rule.read(set, _object(j, 'rule')),
    ];
  }

  @override
  Future<V3Rule> saveRule(RuleSet set, V3Rule rule, {bool? active}) async =>
      V3Rule.read(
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
  Future<List<V3Addition>> additions(String profileId) async {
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
        V3Addition.fromJson(_object(j, 'addition')),
    ];
  }

  @override
  Future<V3Addition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  ) async => V3Addition.fromJson(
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
  Future<List<V3Program>> scanApps(String kind, {bool icons = false}) async {
    if (endpoint.remote) throw V3ApiException(403, 'Forbidden', 'Local only');
    final data = _object(
      await _json(
        'GET',
        '/v1/apps/scan',
        query: {'kind': kind, 'icons': '$icons'},
      ),
      'apps',
    );
    if (data['supported'] != true) {
      throw V3ApiException(400, 'Unsupported', 'Windows only');
    }
    return [
      for (final j in _list(data['apps']))
        V3Program.fromJson(_object(j, 'app')),
    ];
  }

  @override
  Future<V3NodeDetail> nodeDetail(String nodeId) async => V3NodeDetail.fromJson(
    _object(
      await _json('POST', '/v1/nodes/detail', body: _node(nodeId)),
      'node',
    ),
  );

  @override
  Future<V3CreatedNode> createLibraryNode(
    Map<String, Object?> mihomoSpec, {
    String? engine,
    required bool pick,
  }) async => V3CreatedNode.fromJson(
    _object(
      await _json(
        'POST',
        '/v1/library/node',
        body: {'mihomoSpec': mihomoSpec, 'engine': ?engine, 'pick': pick},
      ),
      'created node',
    ),
  );

  @override
  Future<void> archiveNode(String nodeId) async {
    await _json('POST', '/v1/nodes/archive', body: _node(nodeId));
  }

  @override
  Future<void> deleteNode(String nodeId) async {
    await _json('POST', '/v1/nodes/delete', body: _node(nodeId));
  }

  @override
  Future<String> profileSource(String profileId) async => _string(
    _object(
      await _json('POST', '/v1/profiles/source', body: _profile(profileId)),
      'source',
    )['url'],
  );

  @override
  Future<V3NodeExport> exportNode(String nodeId) async => V3NodeExport.fromJson(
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
  Future<V3OwnImport> importOwnNodes(
    String content, {
    required bool pick,
  }) async => V3OwnImport.fromJson(
    _object(
      await _json(
        'POST',
        '/v1/library/import',
        body: {'content': content, 'pick': pick},
      ),
      'own node import',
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
