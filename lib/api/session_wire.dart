part of 'client.dart';

class DaemonHello {
  DaemonHello.fromJson(Map<String, dynamic> j)
    : version = _string(j['version']),
      operations = _list(j['operations']).whereType<String>().toList(),
      maxArchiveBytes = (j['maxArchiveBytes'] as num?)?.toInt() ?? 0,
      maxSourceBytes = (j['maxSourceBytes'] as num?)?.toInt() ?? 0,
      capabilities = SessionCapabilities.fromJson(j['capabilities']),
      remote = j['remote'] == true,
      role = j['role'] is String ? j['role'] as String : null;

  final String version;
  final List<String> operations;
  final int maxSourceBytes, maxArchiveBytes;
  final SessionCapabilities capabilities;

  /// Served by a router's remote listener, as [role].
  final bool remote;

  /// `readonly`, `operator` or `admin` on a remote listener; null locally.
  final String? role;
}

class PrivilegedCapabilities {
  const PrivilegedCapabilities({
    this.serviceAvailable = false,
    this.serviceVersion = '',
    this.tunSupported = false,
    this.proxifierSupported = false,
    this.ndisAvailable = false,
    this.reason = '',
  });

  PrivilegedCapabilities.fromJson(Map<String, dynamic> j)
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

class SessionCapabilities {
  const SessionCapabilities({this.captureSupported = false, this.privileged});
  SessionCapabilities.fromJson(Object? raw)
    : captureSupported = raw is Map && raw['systemProxySupported'] == true,
      privileged = raw is Map && raw['privileged'] is Map<String, dynamic>
          ? PrivilegedCapabilities.fromJson(
              raw['privileged'] as Map<String, dynamic>,
            )
          : null;

  final bool captureSupported;
  final PrivilegedCapabilities? privileged;
}

class CompilePreview {
  final List<ProxyGroup> policyGroups;
  final String primary;
  final String primaryGroup;
  final String primaryGroupStatus;
  final Map<String, String> nodeIds;
  CompilePreview.fromJson(Map<String, dynamic> j)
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
          ProxyGroup.fromJson(_object(group, 'group')),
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
      warnings = [
        for (final w in _list(j['warnings'] ?? const []))
          '${_object(w, 'warning')['layer']}：${w['message']}',
      ],
      chainDns = [
        for (final e in _list(j['chainDns']))
          ChainDnsEntry.fromJson(_object(e, 'chainDns entry')),
      ];

  final String profileId;
  final String catalogEpoch;
  final String planId;
  final int nodeCount;
  final List<String> groups;
  final int ruleCount;
  final bool xrayRequired;

  /// What the compiler left out or could not follow, by its source.
  final List<String> warnings;

  /// What the compiler did with each chain DNS setting, by domain.
  final List<ChainDnsEntry> chainDns;
}

/// One entry of the preview's `chainDns` (compiler.ChainDNSEntry): a
/// landing domain, or a node whose setting yields none ([domain] empty).
class ChainDnsEntry {
  ChainDnsEntry.fromJson(Map<String, dynamic> j)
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

class SessionFault {
  SessionFault.fromJson(Map<String, dynamic> j)
    : code = _string(j['code']),
      stage = _string(j['stage']),
      message = _string(j['message']),
      reason = _string(j['reason']);

  final String code;
  final String stage;
  final String message;
  final String reason;

  static SessionFault? maybe(Object? raw) =>
      raw is Map<String, dynamic> ? SessionFault.fromJson(raw) : null;
}

/// Resource states: off | starting | on | stopping | unavailable | unknown.
/// Owners: none | mimox | external | mixed | unknown.
class ResourceState {
  const ResourceState({
    this.requested = false,
    this.observed = 'off',
    this.owner = 'none',
    this.target = '',
    this.reason,
  });

  ResourceState.fromJson(Object? raw)
    : requested = raw is Map && raw['requested'] == true,
      observed = raw is Map ? _string(raw['observed']) : 'unknown',
      owner = raw is Map ? _string(raw['owner']) : 'unknown',
      target = raw is Map ? _string(raw['target']) : '',
      reason = raw is Map && raw['reason'] is Map<String, dynamic>
          ? SessionFault.fromJson(raw['reason'] as Map<String, dynamic>)
          : null;

  final bool requested;
  final String observed;
  final String owner;
  final String target;
  final SessionFault? reason;

  /// Another program's values are mixed with MimoX's, or ownership is
  /// unproven: only an explicit repair settles it.
  bool get needsRepair => owner == 'mixed' || owner == 'unknown';
}

class Deployment {
  Deployment.fromJson(Map<String, dynamic> j)
    : id = _string(j['deploymentId']),
      planId = _string(j['planId']),
      profileId = _counter(j['profileId'], 'profileId'),
      mixedPort = (j['mixedPort'] as num?)?.toInt() ?? 0,
      xrayActive = j['xrayActive'] == true,
      selections = {
        for (final e
            in (j['selections'] as Map<String, dynamic>? ?? const {}).entries)
          if (e.value is String) e.key: e.value as String,
      },
      selectionWarnings = [
        for (final w in _list(j['selectionWarnings']))
          if (w is Map<String, dynamic>) SelectionWarning.fromJson(w),
      ];

  final String id;
  final String planId;
  final String profileId;
  final int mixedPort;
  final bool xrayActive;
  final Map<String, String> selections;

  /// Saved choices the running engine could not apply, and why.
  final List<SelectionWarning> selectionWarnings;
}

class SelectionWarning {
  SelectionWarning.fromJson(Map<String, dynamic> j)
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
class RuntimeRule {
  RuntimeRule.fromJson(Map<String, dynamic> j)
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
class DnsAnswer {
  DnsAnswer.fromJson(Map<String, dynamic> j)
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

class CommandReceipt {
  CommandReceipt.fromJson(Map<String, dynamic> j)
    : clientId = _string(j['clientId']),
      requestId = _string(j['requestId']),
      command = _string(j['command']),
      status = _string(j['status']),
      generation = _counter(j['generation'], 'generation'),
      catalogEpoch = _counter(j['catalogEpoch'], 'catalogEpoch'),
      failure = SessionFault.maybe(j['failure']),
      recoveryFailure = SessionFault.maybe(j['recoveryFailure']),
      active = j['active'] is Map<String, dynamic>
          ? Deployment.fromJson(j['active'] as Map<String, dynamic>)
          : null,
      capture = ResourceState.fromJson(
        (j['resources'] as Map?)?['systemProxy'],
      ),
      privileged =
          (j['resources'] as Map?)?['privileged'] is Map<String, dynamic>
          ? ResourceState.fromJson((j['resources'] as Map)['privileged'])
          : null,
      changed = _list(j['changed']).whereType<String>().toList();

  final String clientId;
  final String requestId;
  final String command;

  /// Accepted, Succeeded or Failed.
  final String status;
  final String generation;
  final String catalogEpoch;
  final SessionFault? failure;
  final SessionFault? recoveryFailure;
  final Deployment? active;
  final ResourceState capture;
  final ResourceState? privileged;

  /// The groups a select changed on the engine, innermost first; on a
  /// failed path select, the ones that stay changed.
  final List<String> changed;

  bool get accepted => status == 'Accepted';
  bool get succeeded => status == 'Succeeded';
}

class SessionSnapshot {
  SessionSnapshot.fromJson(Map<String, dynamic> j)
    : instanceId = _string(j['instanceId']),
      eventSeq = _counter(j['eventSeq'], 'eventSeq'),
      generation = _counter(j['generation'], 'generation'),
      catalogEpoch = _counter(j['catalogEpoch'], 'catalogEpoch'),
      status = _string(j['status']),
      active = j['active'] is Map<String, dynamic>
          ? Deployment.fromJson(j['active'] as Map<String, dynamic>)
          : null,
      operation = j['operation'] is Map<String, dynamic>
          ? CommandReceipt.fromJson(j['operation'] as Map<String, dynamic>)
          : null,
      fault = SessionFault.maybe(j['fault']),
      pendingApply = j['pendingApply'] == true,
      capabilities = SessionCapabilities.fromJson(j['capabilities']),
      core = ResourceState.fromJson((j['resources'] as Map?)?['core']),
      capture = ResourceState.fromJson(
        (j['resources'] as Map?)?['systemProxy'],
      ),
      privileged =
          (j['resources'] as Map?)?['privileged'] is Map<String, dynamic>
          ? ResourceState.fromJson((j['resources'] as Map)['privileged'])
          : null;

  final String instanceId;
  final String eventSeq;
  final String generation;
  final String catalogEpoch;

  /// Idle, Active, Degraded or Recovering.
  final String status;
  final Deployment? active;
  final CommandReceipt? operation;
  final SessionFault? fault;

  /// A subscription refresh is waiting to be applied to the live deployment.
  final bool pendingApply;
  final SessionCapabilities capabilities;
  final ResourceState core;
  final ResourceState capture;
  final ResourceState? privileged;

  /// The local proxy is serving, even if the system proxy is degraded.
  bool get serving =>
      active != null &&
      operation == null &&
      (status == 'Active' || status == 'Degraded' && core.observed == 'on');
}

/// The outbounds mihomo has of its own, as catalog.BuiltinProxy lists them.
const builtinProxies = {
  'DIRECT',
  'REJECT',
  'REJECT-DROP',
  'PASS',
  'PASS-RULE',
  'COMPATIBLE',
};

/// The groups of the running deployment.
class LiveGroups {
  const LiveGroups(this.groups, {this.primary});
  LiveGroups.fromJson(Map<String, dynamic> j)
    : groups = [
        for (final g in _list(j['groups']))
          ProxyGroup.fromJson(_object(g, 'group')),
      ],
      primary = j['primary'] as String?;

  final List<ProxyGroup> groups;

  /// The group the home page controls, empty when there is none; null from a
  /// 3.0.x daemon, which does not say.
  final String? primary;
}

class ProxyGroup {
  ProxyGroup.fromJson(Map<String, dynamic> j)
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
}

class EngineConnection {
  const EngineConnection({
    required this.id,
    this.network = '',
    this.type = '',
    this.host = '',
    this.destinationIP = '',
    this.destinationPort = '',
    this.sourceIP = '',
    this.sourcePort = '',
    this.processPath = '',
    this.chains = const [],
    this.rule = '',
    this.rulePayload = '',
    this.upload = '0',
    this.download = '0',
    this.start = '',
  });

  EngineConnection.fromJson(Map<String, dynamic> j)
    : id = _string(j['id']),
      network = _string(j['network']),
      type = _string(j['type']),
      host = _string(j['host']),
      destinationIP = _string(j['destinationIP']),
      destinationPort = _string(j['destinationPort']),
      sourceIP = _string(j['sourceIP']),
      sourcePort = _string(j['sourcePort']),
      processPath = _string(j['processPath']),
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

class ConnectionsSnapshot {
  const ConnectionsSnapshot({
    this.deploymentId = '',
    this.uploadTotal = '0',
    this.downloadTotal = '0',
    this.connections = const [],
  });

  ConnectionsSnapshot.fromJson(Map<String, dynamic> j)
    : deploymentId = _string(j['deploymentId']),
      uploadTotal = _counter(j['uploadTotal'] ?? '0', 'uploadTotal'),
      downloadTotal = _counter(j['downloadTotal'] ?? '0', 'downloadTotal'),
      connections = [
        for (final c in _list(j['connections']))
          EngineConnection.fromJson(_object(c, 'connection')),
      ];

  final String deploymentId;
  final String uploadTotal;
  final String downloadTotal;
  final List<EngineConnection> connections;

  int get uploadTotalBytes => int.tryParse(uploadTotal) ?? 0;
  int get downloadTotalBytes => int.tryParse(downloadTotal) ?? 0;
}

/// The saved run mode and whether the running session switched to it.
class ModeResult {
  const ModeResult({required this.mode, this.appliedLive = false});

  ModeResult.fromJson(Map<String, dynamic> j)
    : mode = _string(j['mode']),
      appliedLive = j['appliedLive'] == true;

  final String mode;
  final bool appliedLive;
}

class TrafficSnapshot {
  const TrafficSnapshot({
    this.deploymentId = '',
    this.up = '0',
    this.down = '0',
  });

  TrafficSnapshot.fromJson(Map<String, dynamic> j)
    : deploymentId = _string(j['deploymentId']),
      up = _counter(j['up'] ?? '0', 'up'),
      down = _counter(j['down'] ?? '0', 'down');

  final String deploymentId;
  final String up;
  final String down;

  int get upBytes => int.tryParse(up) ?? 0;
  int get downBytes => int.tryParse(down) ?? 0;
}

/// Session command payload. [profileId] is a decimal string.
class CommandPayload {
  const CommandPayload({
    this.profileId,
    this.group,
    this.member,
    this.capture,
    this.action,
    this.privileged,
    this.path,
  });

  final String? profileId;
  final String? group;
  final String? member;
  final bool? capture;

  /// `restoreOriginal` or `keepCurrent` for repairSystemProxy.
  final String? action;

  /// The privileged takeover: off, tun, tun_only or proxify. The daemon adds
  /// the TUN settings and process rules it has saved.
  final String? privileged;

  /// select only: [member] may sit in a nested group of [group]; the daemon
  /// switches every group on the shortest path down to it.
  final bool? path;

  Map<String, dynamic> toJson() => {
    'profileId': ?profileId,
    'group': ?group,
    'member': ?member,
    'systemProxy': ?capture,
    'action': ?action,
    if (privileged != null) 'privileged': {'mode': privileged},
    'path': ?path,
  };
}
