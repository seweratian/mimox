part of 'client.dart';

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

class CatalogRule {
  const CatalogRule({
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
    this.targetProfileId,
    this.targetGroup,
  });
  final String? id, profileId;
  final String raw, position, name, pattern, matchKind, action;
  final bool enabled, children;

  /// The policy group of the action force_group, and the profile it is of:
  /// null once that profile is deleted.
  final String? targetProfileId, targetGroup;

  factory CatalogRule.read(RuleSet set, Map<String, dynamic> j) {
    final profile = j['profileId'], target = j['targetProfileId'];
    return CatalogRule(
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
      targetProfileId: target == null ? null : _ruleId(target),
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
      'children': children,
      'action': action,
      'targetProfileId': targetProfileId,
      'targetGroup': targetGroup,
    },
  };
}

class ImportAddition {
  ImportAddition.fromJson(Map<String, dynamic> j)
    : id = _ruleId(j['id']),
      group = _string(j['groupName']),
      position = _string(j['position']),
      orphaned = j['orphaned'] == true {
    final ref = _object(j['member'], 'member').entries.single;
    kind = ref.key;
    value = kind == 'node' ? _ruleId(ref.value) : _string(ref.value);
  }
  final String id, group, position;
  final bool orphaned;
  late final String kind, value;
}

class LocalProgram {
  LocalProgram.fromJson(Map<String, dynamic> j)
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
  Future<List<CatalogRule>> rules(RuleSet set, {String? profileId});
  Future<CatalogRule> saveRule(RuleSet set, CatalogRule rule, {bool? active});
  Future<void> deleteRule(RuleSet set, String id);
  Future<void> orderRules(
    RuleSet set,
    List<String> ids, {
    String? profileId,
    String? position,
  });
  Future<List<ImportAddition>> additions(String profileId);
  Future<ImportAddition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  );
  Future<void> removeMember(String id);
  Future<List<LocalProgram>> scanApps(String kind, {bool icons = false});
}
