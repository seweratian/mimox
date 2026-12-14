part of 'v3_client.dart';

String _ruleId(Object? v) {
  final id = _counter(v, 'id');
  if (id == '0' || int.tryParse(id) == null) {
    throw const FormatException('Invalid rule reference');
  }
  return id;
}

enum RuleSet {
  process('proxifier-rules', 'proxifierRule'),
  user('rules', 'rule');

  const RuleSet(this.path, this.operation);
  final String path, operation;
}

class V3Rule {
  const V3Rule({
    this.id,
    this.profileId,
    this.raw = '',
    this.position = 'append',
    this.enabled = true,
    this.name = '',
    this.pattern = '',
    this.matchKind = 'exe_name',
    this.action = 'follow_rules',
    this.children = false,
    this.protocols = 'tcp,udp',
    this.targetGroup,
  });
  final String? id, profileId, targetGroup;
  final String raw, position, name, pattern, matchKind, action, protocols;
  final bool enabled, children;
  V3PrivilegedRule toCaptureRule() {
    if (action == 'force_group' || protocols != 'tcp,udp') {
      throw V3ApiException(
        400,
        'UnsupportedProcessRule',
        'Unsupported process rule',
      );
    }
    return V3PrivilegedRule(
      kind: switch (matchKind) {
        'exe_name' => 'name',
        'exe_path' => 'path',
        'name_glob' => 'name-wildcard',
        'path_glob' => 'path-wildcard',
        _ => throw V3ApiException(
          400,
          'UnsupportedProcessRule',
          'Unknown match type',
        ),
      },
      pattern: pattern,
      children: children,
      action: action == 'follow_rules' ? 'core' : action,
    );
  }

  factory V3Rule.read(RuleSet set, Map<String, dynamic> j) {
    final profile = j[set == RuleSet.user ? 'profileId' : 'targetProfileId'];
    return V3Rule(
      id: _ruleId(j['id']),
      profileId: profile == null ? null : _ruleId(profile),
      enabled: j['enabled'] == true,
      position: _string(j['position']),
      raw: _string(j['raw']),
      name: _string(j['name']),
      pattern: _string(j['pattern']),
      matchKind: _string(j['matchKind']),
      action: _string(j['action']),
      children: j['children'] == true,
      protocols: _string(j['protocols']),
      targetGroup: j['targetGroup'] as String?,
    );
  }
  Map<String, Object?> body(RuleSet set, {bool? active}) => {
    if (id != null) 'id': _ruleId(id),
    'enabled': active ?? enabled,
    if (set == RuleSet.user) ...{
      'profileId': profileId == null ? null : _ruleId(profileId),
      'position': position,
      'raw': raw,
    } else ...{
      'name': name,
      'pattern': pattern,
      'matchKind': matchKind,
      'protocols': protocols,
      'children': children,
      'action': action,
      if (action == 'force_group') ...{
        'targetProfileId': _ruleId(profileId),
        'targetGroup': targetGroup,
      },
    },
  };
}

class V3Addition {
  V3Addition.fromJson(Map<String, dynamic> j)
    : id = _ruleId(j['id']),
      profileId = _ruleId(j['profileId']),
      group = _string(j['groupName']),
      position = _string(j['position']),
      orphaned = j['orphaned'] == true {
    final ref = _object(j['member'], 'member').entries.single;
    kind = ref.key;
    value = kind == 'node' ? _ruleId(ref.value) : _string(ref.value);
  }
  final String id, profileId, group, position;
  final bool orphaned;
  late final String kind, value;
}

class V3Program {
  V3Program.fromJson(Map<String, dynamic> j)
    : name = _string(j['name']),
      dir = _string(j['dir']),
      exe = _string(j['exe']),
      source = _string(j['source']),
      publisher = _string(j['publisher']),
      game = j['game'] == true,
      icon = _icon(_string(j['icon']));
  final String name, dir, exe, source, publisher;
  final bool game;
  final Uint8List? icon;
  static Uint8List? _icon(String s) {
    if (s.isEmpty || s.length > 45000) return null;
    try {
      return base64Decode(s);
    } on FormatException {
      return null;
    }
  }
}

abstract interface class RuleApi {
  Future<List<V3Rule>> rules(RuleSet set, {String? profileId});
  Future<V3Rule> saveRule(RuleSet set, V3Rule rule, {bool? active});
  Future<void> deleteRule(RuleSet set, String id);
  Future<void> orderRules(
    RuleSet set,
    List<String> ids, {
    String? profileId,
    String? position,
  });
  Future<List<V3Addition>> additions(String profileId);
  Future<V3Addition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  );
  Future<void> removeMember(String id);
  Future<List<V3Program>> scanApps(String kind, {bool icons = false});
}
