part of 'client.dart';

class Profile {
  const Profile({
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
  Profile.fromJson(Map<String, dynamic> j)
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

class CatalogNode {
  final String ipFamily;
  CatalogNode.fromJson(Map<String, dynamic> j)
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
class NodeDetail {
  NodeDetail.fromJson(Map<String, dynamic> j)
    : node = CatalogNode.fromJson(j),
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

  final CatalogNode node;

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
class NodeExport {
  NodeExport.fromJson(Map<String, dynamic> j)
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
class CreatedNode {
  CreatedNode.fromJson(Map<String, dynamic> j)
    : libraryId = _counter(j['libraryId'], 'libraryId'),
      nodeId = _counter(j['nodeId'], 'nodeId'),
      engine = _string(j['engine']);

  final String libraryId, nodeId, engine;
}

class ProfileOverride {
  const ProfileOverride({
    required this.id,
    this.profileId,
    required this.name,
    required this.scope,
    required this.kind,
    required this.enabled,
    this.priority = 0,
    this.hasContent = false,
  });

  ProfileOverride.fromJson(Map<String, dynamic> j)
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

class BorrowEntry {
  const BorrowEntry({
    required this.sourceProfileId,
    required this.group,
    required this.mode,
    this.nodeIds = const [],
    this.userSet = false,
  });

  BorrowEntry.fromJson(Map<String, dynamic> j)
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
class ProfileDetail {
  ProfileDetail.fromJson(Map<String, dynamic> j)
    : profile = Profile.fromJson(_object(j['profile'], 'profile')),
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
        for (final n in _list(j['nodes']))
          CatalogNode.fromJson(_object(n, 'node')),
      ],
      ownNodes = [
        for (final n in _list(j['ownNodes']))
          CatalogNode.fromJson(_object(n, 'node')),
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
          ProfileOverride.fromJson(_object(o, 'override')),
      ],
      additions = [
        for (final a in _list(j['additions']))
          ImportAddition.fromJson(_object(a, 'addition')),
      ],
      borrow = [
        for (final b in _list(j['borrow']))
          BorrowEntry.fromJson(_object(b, 'borrow')),
      ];

  final Profile profile;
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
  final List<CatalogNode> nodes;

  /// For the library: its own nodes (自建节点), in or out of it.
  final List<CatalogNode> ownNodes;
  final List<String> groups;
  final List<String> selectorGroups;
  final List<ProfileOverride> overrides;
  final List<BorrowEntry> borrow;
  final List<ImportAddition> additions;
}

/// What `/v1/library/import` stored: the nodes in input order, and the
/// lines it could not read (line number and reason, never the link).
class OwnImport {
  OwnImport.fromJson(Map<String, dynamic> j)
    : libraryId = _counter(j['libraryId'], 'libraryId'),
      nodeIds = [for (final id in _list(j['nodeIds'])) _counter(id, 'nodeId')],
      warnings = _list(j['warnings']).whereType<String>().toList();

  const OwnImport._(this.libraryId, this.nodeIds, this.warnings);

  final String libraryId;
  final List<String> nodeIds;
  final List<String> warnings;

  /// This import and a later one as one.
  OwnImport and(OwnImport next) => OwnImport._(
    libraryId,
    [...nodeIds, ...next.nodeIds],
    [...warnings, ...next.warnings],
  );
}

/// Where imported nodes go besides the user's own nodes: with [pick] the
/// library's members, and each of [groups] of [profileId].
class ImportTarget {
  const ImportTarget({
    this.pick = false,
    this.profileId,
    this.groups = const [],
  });
  final bool pick;
  final String? profileId;
  final List<String> groups;
}

/// What an import of some text would do: the [nodes] it holds, and why each
/// other item cannot be imported.
class ImportPreview {
  ImportPreview.fromJson(Map<String, dynamic> j)
    : nodes = [
        for (final n in _list(j['nodes']))
          ImportPreviewNode.fromJson(_object(n, 'node')),
      ],
      failed = _list(j['failed']).whereType<String>().toList();

  /// The daemon refused the text as a whole.
  ImportPreview.refused(String reason) : nodes = const [], failed = [reason];

  final List<ImportPreviewNode> nodes;
  final List<String> failed;
}

class ImportPreviewNode {
  ImportPreviewNode.fromJson(Map<String, dynamic> j)
    : name = _string(j['name']),
      type = _string(j['type']),
      duplicateOf = j['duplicateOf'] is String
          ? j['duplicateOf'] as String
          : null,
      needsReview = j['needsReview'] == true;

  final String name, type;

  /// The node kept instead of this one; null when it is new.
  final String? duplicateOf;

  /// It lacks what it needs to run until the user edits it.
  final bool needsReview;
}

class RefreshResult {
  RefreshResult.fromJson(Map<String, dynamic> j)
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

/// A relay group of a profile's source turned into a dialer-proxy chain:
/// [exit], the last of [hops] dialed through the ones before, becomes the
/// group's only member.
typedef MigratedRelay = ({String group, List<String> hops, String exit});

/// A relay group with no exact dialer-proxy equivalent, and why.
typedef RefusedRelay = ({String group, String reason, String member});

/// What migrating a profile's relay groups would do; nothing is written.
class RelayMigration {
  const RelayMigration({required this.migrated, required this.refused});

  RelayMigration.fromJson(Map<String, dynamic> j)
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

  final List<MigratedRelay> migrated;
  final List<RefusedRelay> refused;

  /// Whether a save would succeed as far as the source goes: every relay
  /// group migrates.
  bool get savable => migrated.isNotEmpty && refused.isEmpty;
}
