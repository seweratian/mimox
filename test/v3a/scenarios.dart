part of 'golden_test.dart';

const _scenarios = {
  'subscription': _subscription,
  'borrow': _borrow,
  'overrides': _overrides,
  'engines': _engines,
  'library': _library,
};

Future<int> _profile(
  AppDb db,
  String name, {
  String kind = 'subscription',
  String? ruleSource,
  Map<String, Object?> extra = const {},
  int? soloNode,
}) => db
    .into(db.profiles)
    .insert(
      ProfilesCompanion.insert(
        kind: kind,
        name: name,
        ruleSource: Value(ruleSource),
        soloNode: Value(soloNode),
        baseExtraJson: Value(jsonEncode(extra)),
      ),
    );

Future<int> _node(
  AppDb db,
  int profile,
  String name, {
  int? id,
  int order = 0,
  String? remark,
  String engine = 'auto',
  bool stale = false,
  bool xrayOnly = false,
  Map<String, Object?>? patch,
  String source = 'subscription',
}) => db
    .into(db.nodes)
    .insert(
      NodesCompanion.insert(
        id: id == null ? const Value.absent() : Value(id),
        ownerProfile: profile,
        source: source,
        type: xrayOnly ? 'vless' : 'http',
        upstreamName: name,
        fpFull: 'synthetic:$profile:$name',
        fpCore: 'synthetic:$profile:$name',
        engine: Value(engine),
        sortOrder: Value(order),
        remark: Value(remark),
        stale: Value(stale),
        mihomoSpec: Value(
          xrayOnly
              ? null
              : jsonEncode({
                  'name': name,
                  'type': 'http',
                  'server': 'node.invalid',
                  'port': 8080,
                }),
        ),
        xrayOutbound: Value(xrayOnly ? jsonEncode(_xray) : null),
        userPatch: Value(patch == null ? null : jsonEncode(patch)),
      ),
    );

const _xray = {
  'protocol': 'vless',
  'settings': {
    'vnext': [
      {
        'address': 'xray.invalid',
        'port': 443,
        'users': [
          {'id': '00000000-0000-0000-0000-000000000001', 'encryption': 'none'},
        ],
      },
    ],
  },
  'streamSettings': {'network': 'xhttp', 'security': 'none'},
};

Future<int> _group(
  AppDb db,
  int profile,
  String name,
  List<MemberRef> members, {
  int order = 0,
  Map<String, Object?> spec = const {'type': 'select'},
}) => db
    .into(db.groups)
    .insert(
      GroupsCompanion.insert(
        profileId: profile,
        source: 'subscription',
        name: name,
        specJson: jsonEncode(spec),
        membersJson: MemberRef.listToJson(members),
        sortOrder: Value(order),
      ),
    );

Future<void> _rules(
  AppDb db,
  int? profile,
  List<String> rules, {
  String source = 'subscription',
  String position = 'base',
}) async {
  for (final (i, rule) in rules.indexed) {
    await db
        .into(db.rules)
        .insert(
          RulesCompanion.insert(
            profileId: Value(profile),
            source: source,
            position: position,
            sortOrder: i,
            raw: rule,
          ),
        );
  }
}

Future<int> _provider(AppDb db, int profile, String kind, String name) => db
    .into(db.providers)
    .insert(
      ProvidersCompanion.insert(
        profileId: Value(profile),
        name: name,
        kind: kind,
        source: 'subscription',
        specJson: jsonEncode({
          'type': 'file',
          if (kind == 'rule') 'behavior': 'classical',
          'path': './synthetic/$name.yaml',
        }),
      ),
    );

Future<List<_Case>> _subscription(AppDb db) async {
  final profile = await _profile(
    db,
    'Subscription',
    extra: {
      'x-upstream': {
        'future-option': [
          'a<&',
          {'x-mimox-slot': 'literal', '雪': true},
        ],
      },
      'DNS-placeholder': false,
      'mixed-port': 12345,
    },
  );
  final later = await _node(db, profile, 'duplicate', order: 2);
  final first = await _node(
    db,
    profile,
    'original',
    // Above JavaScript's safe integer range, but exact in SQLite and Dart.
    id: 9007199254740993,
    remark: ' duplicate ',
    order: 1,
    patch: {'udp': false, 'x-inline': 'retained'},
  );
  await _group(db, profile, 'Fallback', [const BuiltinRef('DIRECT')], order: 1);
  await _group(db, profile, 'Main', [
    NodeRef(first),
    const GroupRef('Fallback'),
  ]);
  await _provider(db, profile, 'rule', 'local');
  await _provider(db, profile, 'proxy', 'native');
  await _rules(db, profile, ['RULE-SET,local,Main', 'MATCH,Main']);
  await _rules(
    db,
    null,
    ['DOMAIN,first.invalid,DIRECT'],
    source: 'user',
    position: 'prepend',
  );
  await _rules(
    db,
    profile,
    ['DOMAIN,last.invalid,REJECT'],
    source: 'user',
    position: 'append',
  );

  await db
      .into(db.groupAdditions)
      .insert(
        GroupAdditionsCompanion.insert(
          profileId: profile,
          groupName: 'Main',
          member: jsonEncode(NodeRef(later).toJson()),
          position: const Value('head'),
        ),
      );
  final repo = ProfileRepo(db, Directory.current);
  await repo.saveSelection(profile, 'Main', NodeRef(later), fixed: true);
  await repo.saveSelection(profile, 'Fallback', const BuiltinRef('DIRECT'));
  await repo.saveSelection(profile, 'NoSuchGroup', NodeRef(first), fixed: true);
  return [
    _case('ordered subscription', profile, managed: const ManagedSettings()),
  ];
}

Future<List<_Case>> _borrow(AppDb db) async {
  final lender = await _profile(
    db,
    'Lender',
    extra: {
      'sub-rules': {
        'sample': ['DOMAIN,sub.invalid,DIRECT'],
      },
      'x-not-borrowed': true,
    },
  );
  final borrower = await _profile(db, 'Borrower', ruleSource: 'borrow:$lender');
  final airport = await _node(db, lender, 'Airport');
  final live = await _node(db, borrower, 'Live', order: 2);
  final stale = await _node(db, borrower, 'Stale', stale: true);
  await _group(db, lender, 'Main', [
    const GroupRef('Builtin'),
    NodeRef(airport),
    const BuiltinRef('DIRECT'),
  ]);
  await _group(db, lender, 'Builtin', [
    const BuiltinRef('DIRECT'),
    const BuiltinRef('REJECT'),
  ], order: 1);
  await _group(
    db,
    lender,
    'Follow',
    [const BuiltinRef('DIRECT'), NodeRef(airport), const GroupRef('Builtin')],
    order: 2,
    spec: {
      'type': 'url-test',
      'url': 'https://check.invalid/',
      'interval': 100,
      'use': ['airport-provider'],
    },
  );
  await _group(
    db,
    lender,
    'Picked',
    [NodeRef(airport), const BuiltinRef('REJECT')],
    order: 3,
    spec: {
      'type': 'fallback',
      'url': 'https://check.invalid/',
      'interval': 100,
    },
  );
  await _provider(db, lender, 'rule', 'borrowed');
  await _rules(db, lender, [
    'DOMAIN,redirect.invalid,Airport',
    'RULE-SET,borrowed,Follow',
    'MATCH,Main',
  ]);
  final modes = {
    'Main': 'all_nodes',
    'Builtin': 'as_is',
    'Follow': 'follow_main',
    'Picked': 'pick',
  };
  for (final mode in modes.entries) {
    await db
        .into(db.borrowGroupMap)
        .insert(
          BorrowGroupMapCompanion.insert(
            profileId: borrower,
            sourceProfileId: lender,
            groupName: mode.key,
            mode: mode.value,
            userSet: const Value(true),
            memberIdsJson: Value(
              mode.key == 'Picked' ? jsonEncode([stale, live, 404]) : null,
            ),
          ),
        );
  }
  final process = ProcessRulesRepo(db);
  await process.add(
    name: 'Removed group',
    matchKind: 'exe_name',
    pattern: 'synthetic.exe',
    action: 'force_group',
    targetProfileId: borrower,
    targetGroup: 'Gone',
  );
  await process.add(
    name: 'Same name in a different profile',
    matchKind: 'exe_name',
    pattern: 'other.exe',
    action: 'force_group',
    targetProfileId: lender,
    targetGroup: 'Main',
  );
  return [_case('four borrow modes', borrower)];
}

const _script = '''
function main(config) {
  config.rules.unshift('DOMAIN,script.invalid,DIRECT');
  config['x-script-saw'] = config['x-order'];
  config['X-Mimox-Xray'] = {forged: true};
  return config;
}
''';

Future<int> _override(
  AppDb db,
  int? profile,
  int id,
  String kind,
  String content, {
  int priority = 0,
  bool enabled = true,
}) => db
    .into(db.overrides)
    .insert(
      OverridesCompanion.insert(
        id: Value(id),
        name: 'Synthetic $id',
        scope: profile == null ? 'global' : 'profile',
        profileId: Value(profile),
        kind: kind,
        content: content,
        priority: Value(priority),
        enabled: Value(enabled),
      ),
    );

Future<List<_Case>> _overrides(AppDb db) async {
  final profile = await _profile(db, 'Overrides');
  final invalid = await _profile(db, 'Invalid override');
  for (final id in [profile, invalid]) {
    final native = await _node(db, id, 'Native');
    await _group(db, id, 'Main', [NodeRef(native)]);
    await _rules(db, id, ['MATCH,Main']);
  }
  await _override(db, profile, 1, 'script', _script, priority: -100);
  await _override(db, profile, 20, 'yaml_merge', '''
x-order+: [second]
append-rules: [ 'DOMAIN,merged.invalid,Main' ]
Mixed-Port: 40000
external-controller: "127.0.0.1:40001"
x-mimox-select: { Main: REJECT }
''');
  await _override(db, profile, 10, 'yaml_merge', '''
x-order: [first]
dns:
  nameserver: [ 'https://resolver.invalid/dns-query' ]
''');
  await _override(db, null, 99, 'visual', '''
appendRules: [ 'DOMAIN,visual.invalid,Main' ]
tun: { enable: true, stack: system, mtu: 1400 }
''', priority: 4);
  await _override(
    db,
    profile,
    31,
    'yaml_merge',
    'rules: [ "MATCH,Missing" ]',
    enabled: false,
  );
  await _override(db, invalid, 101, 'yaml_merge', '''
proxy-groups:
  - { name: Main, type: select, proxies: [Missing] }
''');
  return [
    _case(
      'stable override and script replay',
      profile,
      managed: const ManagedSettings(
        mixedPort: 8890,
        allowLan: true,
        lanUser: 'synthetic',
        lanPassword: 'test-only',
        sniffer: false,
        advanced: {
          'port': 8088,
          'tun': {'auto-route': false},
        },
      ),
    ),
    _case('invalid final reference', invalid, failureLayer: '覆写后检查'),
  ];
}

Future<List<_Case>> _engines(AppDb db) async {
  final good = await _profile(db, 'Dual engine');
  final locked = await _profile(db, 'Manual lock');
  for (final profile in [good, locked]) {
    final native = await _node(db, profile, 'Native', engine: 'mihomo');
    final xray = await _node(
      db,
      profile,
      'Xray-only',
      xrayOnly: true,
      engine: profile == locked ? 'mihomo' : 'auto',
    );
    await _group(db, profile, 'Main', [NodeRef(native), NodeRef(xray)]);
    await _rules(db, profile, ['MATCH,Main']);
  }
  return [
    _case('mixed native and Xray', good),
    _case('Xray plugin missing', good, xrayPlugin: false, failureLayer: '静态检查'),
    _case('mihomo lock cannot run Xray-only', locked, failureLayer: '静态检查'),
  ];
}

Future<List<_Case>> _library(AppDb db) async {
  final source = await _profile(db, 'Pick source');
  final library = await _profile(
    db,
    'Library',
    kind: 'library',
    ruleSource: 'template:global',
  );
  final solo = await _profile(
    db,
    'Solo library',
    kind: 'library',
    ruleSource: 'borrow:$source',
  );
  final external = await _node(db, source, 'Picked subscription');
  final own = await _node(
    db,
    library,
    'Picked own',
    stale: true,
    source: 'user',
  );
  await _node(db, library, 'Unpicked own', source: 'user');
  final only = await _node(db, solo, 'Solo own', source: 'user');
  final repo = ProfileRepo(db, Directory.current);
  await repo.setLibraryPicks([own, external]);
  await repo.setSolo(solo, only);
  await db
      .into(db.groupAdditions)
      .insert(
        GroupAdditionsCompanion.insert(
          profileId: solo,
          groupName: '节点选择',
          member: jsonEncode(NodeRef(external).toJson()),
        ),
      );
  return [
    _case('ordered library picks', library),
    _case('solo ignores picks and borrow', solo),
  ];
}
