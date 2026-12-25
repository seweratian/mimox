import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/settings/dns_page.dart';
import 'package:mimox/settings/rule_sets_page.dart';
import 'package:mimox/ui/common.dart' show fmtBytes;
import 'package:mimox/settings/traffic_days_page.dart';
import 'package:mimox/session/policy_view.dart';
import 'package:mimox/home/home_widgets.dart';
import 'package:mimox/profiles/profiles_page.dart';
import 'package:mimox/nodes/proxies_page.dart';
import 'package:mimox/session/ui_prefs.dart';
import 'package:mimox/nodes/node_picker.dart';
import 'package:mimox/profiles/rules_page.dart';

class _SelectionApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  bool isServing = true;

  /// What the daemon reports and receives.
  List<Map<String, dynamic>> selectionWarnings = [];
  Map<String, String> previewSources = {};
  final commands = <String>[];
  bool dnsDisabled = false;
  String? savedPrimaryGroup;
  String previewStatus = 'unset';
  String previewPrimaryGroup = '';
  bool declaredGlobal = false;

  final updatedPatches = <Map<String, dynamic>>[];
  final selectedCalls = <(String, String)>[];
  final unpinnedGroups = <String>[];

  final Map<String, String> choices = {
    '手动切换': 'DIRECT',
    '地区组': '台湾 01',
    '日本自动': '日本 01',
    '负载均衡': '',
    'GLOBAL': '手动切换',
  };
  final Map<String, String> fixedMap = {'日本自动': '日本 01'};

  /// Groups after the usual ones: name to its members, the first one chosen
  /// unless [choices] says otherwise.
  Map<String, List<String>> serviceGroups = {};

  List<ProxyGroup> buildGroups({required bool includeRuntimeGlobal}) => [
    if (declaredGlobal)
      ProxyGroup.fromJson({
        'name': 'GLOBAL',
        'type': 'Selector',
        'current': choices['GLOBAL'] ?? '手动切换',
        'options': ['手动切换', '香港 01', 'DIRECT'],
      }),
    ProxyGroup.fromJson({
      'name': '手动切换',
      'type': 'Selector',
      'current': choices['手动切换'] ?? 'DIRECT',
      'options': ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01'],
    }),
    ProxyGroup.fromJson({
      'name': '地区组',
      'type': 'Selector',
      'current': choices['地区组'] ?? '台湾 01',
      'options': ['台湾 01', '新加坡 01'],
    }),
    ProxyGroup.fromJson({
      'name': '日本自动',
      'type': 'URLTest',
      'current': choices['日本自动'] ?? '日本 01',
      'fixed': fixedMap['日本自动'] ?? '',
      'options': ['日本 01', '日本 02'],
    }),
    ProxyGroup.fromJson({
      'name': '负载均衡',
      'type': 'LoadBalance',
      'current': choices['负载均衡'] ?? '',
      'options': ['美西 01', '美西 02'],
    }),
    for (final MapEntry(key: name, value: options) in serviceGroups.entries)
      ProxyGroup.fromJson({
        'name': name,
        'type': 'Selector',
        'current': choices[name] ?? options.first,
        'options': options,
      }),
    if (includeRuntimeGlobal && !declaredGlobal)
      ProxyGroup.fromJson({
        'name': 'GLOBAL',
        'type': 'Selector',
        'current': choices['GLOBAL'] ?? '手动切换',
        'options': ['DIRECT', '手动切换', '地区组', '香港 01'],
      }),
  ];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': [
      'profiles.list',
      'profile.update',
      'compile.preview',
      'settings.get',
      'session.inspect',
      'session.proxies',
      'session.submit',
      'session.unpin',
      'session.delay',
      'session.rules',
      'session.ruleProviders',
      'session.updateRuleProvider',
      'session.dnsQuery',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'inst-p2',
    'eventSeq': '${commands.length + 1}',
    'generation': '1',
    'catalogEpoch': '1',
    'status': isServing ? 'Active' : 'Idle',
    if (isServing)
      'active': {
        'deploymentId': 'dep-p2',
        'profileId': '1',
        'planId': 'plan-p2',
        'mixedPort': 7890,
        'selectionWarnings': selectionWarnings,
      },
    'resources': {
      'core': {
        'requested': isServing,
        'observed': isServing ? 'on' : 'off',
        'owner': 'mimox',
      },
    },
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': '1',
      'name': 'Airport Sub',
      'kind': 'subscription',
      'nodeCount': '6',
      if (savedPrimaryGroup != null) 'primaryGroup': savedPrimaryGroup,
    }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': id,
          'name': 'Airport Sub',
          'kind': 'subscription',
          'nodeCount': '6',
          'urlOrigin': 'https://airport.example',
          if (savedPrimaryGroup != null) 'primaryGroup': savedPrimaryGroup,
        },
        'groups': [
          {
            'id': '101',
            'sourceProfileId': id,
            'name': '手动切换',
            'type': 'select',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '102',
            'sourceProfileId': id,
            'name': '地区组',
            'type': 'select',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '103',
            'sourceProfileId': id,
            'name': '日本自动',
            'type': 'url-test',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '104',
            'sourceProfileId': id,
            'name': '负载均衡',
            'type': 'load-balance',
            'source': 'subscription',
            'members': [],
          },
        ],
        'nodes': [],
        'ownNodes': [],
        'overrides': [],
        'additions': [],
        'borrow': [],
      });

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<LiveGroups> proxies() async => LiveGroups(
    isServing ? buildGroups(includeRuntimeGlobal: true) : const [],
    primary: livePrimary,
  );

  /// Null as from a 3.0.x daemon.
  String? livePrimary;

  @override
  Future<CompilePreview> preview(String profileId) async {
    final groups = buildGroups(includeRuntimeGlobal: false);
    final status = previewStatus;
    final pg = previewPrimaryGroup.isNotEmpty
        ? previewPrimaryGroup
        : (savedPrimaryGroup ?? '');
    return CompilePreview.fromJson({
      'profileId': profileId,
      'planId': 'plan-p2',
      'catalogEpoch': '1',
      'primary': status == 'bound' ? pg : '',
      'primaryGroup': pg,
      'primaryGroupStatus': status,
      'groups': [for (final g in groups) g.name],
      'nodes': [
        {'id': '10', 'name': '香港 01'},
        {'id': '11', 'name': '台湾 01'},
        {'id': '12', 'name': '新加坡 01'},
        {'id': '13', 'name': '日本 01'},
        {'id': '14', 'name': '日本 02'},
        {'id': '15', 'name': '美西 01'},
        {'id': '16', 'name': '美西 02'},
      ],
      'policyGroups': [
        for (final g in groups)
          {
            'name': g.name,
            'type': g.type,
            'current': previewSources[g.name] == 'auto_unknown'
                ? ''
                : g.current,
            'currentSource': ?previewSources[g.name],
            'fixed': g.fixed,
            'options': g.options,
          },
      ],
    });
  }

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, dynamic> patch,
  ) async {
    updatedPatches.add(Map<String, dynamic>.from(patch));
    if (patch.containsKey('primaryGroup')) {
      final v = patch['primaryGroup'];
      if (v == null) {
        savedPrimaryGroup = null;
        previewPrimaryGroup = '';
        previewStatus = 'unset';
      } else if (v is String) {
        savedPrimaryGroup = v;
        previewPrimaryGroup = v;
        previewStatus = 'bound';
        if (livePrimary != null) livePrimary = v;
      }
    }
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    commands.add(command);
    if (command == 'reconcile_providers') selectionWarnings = [];
    if (command == 'select' &&
        payload.group != null &&
        payload.member != null) {
      selectedCalls.add((payload.group!, payload.member!));
      choices[payload.group!] = payload.member!;
    }
    if (command == 'unpin') {
      unpinnedGroups.add(payload.group!);
      fixedMap.remove(payload.group!);
    }
    return CommandReceipt.fromJson({
      'generation': '2',
      'catalogEpoch': '1',
      'status': 'Succeeded',
    });
  }

  @override
  Future<void> rememberExit(String profileId, String nodeId) async {}

  @override
  Future<int?> tryXray(String profileId, String nodeId) async => null;

  @override
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  ) async {}

  @override
  Future<Map<String, NodeLocation>> nodeLocations() async => const {};

  @override
  Future<List<RuntimeRule>> runtimeRules() async => [
    RuntimeRule.fromJson({
      'type': 'DomainSuffix',
      'payload': 'example.com',
      'proxy': '手动切换',
    }),
    RuntimeRule.fromJson({'type': 'Match', 'payload': '', 'proxy': 'DIRECT'}),
    RuntimeRule.fromJson({
      'type': 'Domain',
      'payload': 'late.example',
      'proxy': 'DIRECT',
    }),
  ];

  final updatedSets = <String>[];

  @override
  Future<TrafficDays> trafficDays() async => TrafficDays.fromJson({
    'today': '2026-03-01',
    'days': [
      {'day': '2026-01-01', 'upload': '9', 'download': '9'},
      {'day': '2026-02-10', 'upload': '1024', 'download': '1024'},
      {'day': '2026-02-27', 'upload': '1024', 'download': '1024'},
      {'day': '2026-03-01', 'upload': '1024', 'download': '2048'},
    ],
  });

  @override
  Future<List<RuleProvider>> ruleProviders() async => [
    for (final (name, kind, count) in [
      ('gfw', 'http', updatedSets.length + 1),
      ('lan', 'inline', 2),
      ('dead', 'http', 0),
    ])
      RuleProvider.fromJson({
        'name': name,
        'vehicleType': kind,
        'ruleCount': count,
        if (count > 0) 'updatedAt': '2026-12-01T08:00:00Z',
      }),
  ];

  @override
  Future<void> updateRuleProvider(String name) async {
    updatedSets.add(name);
    if (name == 'dead') throw ApiException(502, 'RuntimeQueryFailed', '');
  }

  @override
  Future<DnsAnswer> dnsQuery(String name, String type) async =>
      DnsAnswer.fromJson(
        dnsDisabled
            ? {'dnsDisabled': true, 'status': 'dns_disabled'}
            : {
                'name': 'xn--mnchen-3ya.de',
                'type': type,
                'status': 'ok',
                'rcode': 0,
                'answer': [
                  {
                    'name': 'xn--mnchen-3ya.de.',
                    'type': 1,
                    'ttl': 60,
                    'data': '192.0.2.1',
                  },
                ],
              },
      );

  @override
  Future<NodeLocation> locateNode(
    String id, {
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async => const NodeLocation(country: '', source: 'geoip');

  @override
  void close() {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget _app(Widget child) => MaterialApp(
  theme: buildMimoTheme(Brightness.dark, space: true),
  home: child,
);

void main() {
  setUp(() => L10n.english = false);

  testWidgets(
    'an automatic MATCH target is the primary group, shown as automatic and changeable',
    (tester) async {
      final api = _SelectionApi()
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'auto';
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroupStatus, 'auto');
      expect(c.primaryGroup?.name, '手动切换');
      expect(c.homeMembers, ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01']);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-picker'),
                onPressed: () => showPrimaryGroupPicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.byKey(const Key('open-picker')));
      await tester.pumpAndSettle();
      expect(find.text('现在显示的是兜底规则（MATCH）指向的「手动切换」，可以换成别的分组。'), findsOneWidget);
      // Nothing is bound, so there is nothing to go back from.
      expect(find.byKey(const Key('clear-primary-group')), findsNothing);
      await tester.tap(find.byKey(const Key('bind-primary-地区组')));
      await tester.pumpAndSettle();
      expect(api.updatedPatches.last, {'primaryGroup': '地区组'});
    },
  );

  test('the running primary group is the one the daemon names', () async {
    final api = _SelectionApi()
      ..savedPrimaryGroup = '手动切换'
      ..previewPrimaryGroup = '手动切换'
      ..previewStatus = 'bound'
      ..livePrimary = '手动切换';
    final c = AppController(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    expect(c.primaryGroup?.name, '手动切换');

    // Another device binds another group: one refresh shows it, with the
    // binding the pages explain.
    api
      ..savedPrimaryGroup = '地区组'
      ..previewPrimaryGroup = '地区组'
      ..livePrimary = '地区组';
    await c.refreshSession();
    expect(c.primaryGroup?.name, '地区组');
    expect(c.savedPrimaryGroupName, '地区组');
    expect(c.currentProfile?.primaryGroup, '地区组');

    // This device's own binding shows at once.
    expect(await c.editor.setPrimaryGroup('1', '手动切换'), isTrue);
    expect(c.primaryGroup?.name, '手动切换');

    // None in the running deployment, whatever is saved.
    api.livePrimary = '';
    await c.refreshSession();
    expect(c.primaryGroup, isNull);
  });

  testWidgets(
    'unbound subscription never guesses and opens PrimaryGroupPicker with Selectors only',
    (tester) async {
      final api = _SelectionApi();
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroup, isNull);
      expect(c.primaryGroupStatus, 'unset');
      expect(c.homeMembers, isEmpty);
      // Runtime-synthesized GLOBAL is excluded from selectablePrimaryGroups.
      expect(c.selectablePrimaryGroups.map((g) => g.name).toList(), [
        '手动切换',
        '地区组',
      ]);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-picker'),
                onPressed: () => showNodePicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-picker')));
      await tester.pumpAndSettle();

      expect(find.text('选择分组'), findsOneWidget);
      expect(find.byKey(const Key('bind-primary-手动切换')), findsOneWidget);
      expect(find.byKey(const Key('bind-primary-地区组')), findsOneWidget);
      expect(find.byKey(const Key('bind-primary-日本自动')), findsNothing);
      expect(find.byKey(const Key('bind-primary-负载均衡')), findsNothing);
      expect(find.byKey(const Key('bind-primary-GLOBAL')), findsNothing);

      // Bind 手动切换 explicitly.
      await tester.tap(find.byKey(const Key('bind-primary-手动切换')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last, {'primaryGroup': '手动切换'});
      expect(c.primaryGroupStatus, 'bound');
      expect(c.primaryGroup?.name, '手动切换');
      expect(c.primaryGroup?.current, 'DIRECT');
    },
  );

  testWidgets(
    'missing and invalid_type states show explicit notice and support clearing binding',
    (tester) async {
      final api = _SelectionApi()
        ..savedPrimaryGroup = '已删除主组'
        ..previewPrimaryGroup = '已删除主组'
        ..previewStatus = 'missing';
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroupStatus, 'missing');
      expect(c.primaryGroup, isNull);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-missing'),
                onPressed: () => showPrimaryGroupPicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-missing')));
      await tester.pumpAndSettle();

      expect(find.text('原来的分组「已删除主组」在当前配置中不存在，请重新选择。'), findsOneWidget);
      expect(find.byKey(const Key('clear-primary-group')), findsOneWidget);

      await tester.tap(find.byKey(const Key('clear-primary-group')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last, {'primaryGroup': null});
      expect(c.primaryGroupStatus, 'unset');

      // Test invalid_type notice.
      api
        ..savedPrimaryGroup = '日本自动'
        ..previewPrimaryGroup = '日本自动'
        ..previewStatus = 'invalid_type';
      await c.start();
      expect(c.primaryGroupStatus, 'invalid_type');
      expect(c.primaryGroup, isNull);

      await tester.tap(find.byKey(const Key('open-missing')));
      await tester.pumpAndSettle();
      expect(find.text('原来的分组「日本自动」已不能手动选择，请重新选择。'), findsOneWidget);
    },
  );

  testWidgets('direct mode shows no node in use and keeps the choice', (
    tester,
  ) async {
    final api = _SelectionApi()
      ..savedPrimaryGroup = '手动切换'
      ..previewPrimaryGroup = '手动切换'
      ..previewStatus = 'bound';
    api.choices['手动切换'] = '香港 01';
    final c = AppController(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    await tester.pumpWidget(
      _app(
        Scaffold(
          body: ListenableBuilder(
            listenable: c,
            builder: (_, _) => ExitTile(c),
          ),
        ),
      ),
    );
    expect(c.exitNode, '香港 01');
    expect(find.text('香港 01'), findsOneWidget);

    c.settings = c.settings.patched({'mode': 'direct'});
    await tester.pumpWidget(_app(Scaffold(body: ExitTile(c))));
    expect(c.exitNode, isNull);
    expect(c.chosenNode, '香港 01');
    expect(find.text('直连 · 不经过节点'), findsOneWidget);
    expect(find.textContaining('香港 01'), findsNothing);
    expect(find.textContaining('手动切换'), findsNothing);
  });

  // A node chosen in the MATCH group carries only what no rule matched: the
  // home page names the group, and the list shows which group the others
  // follow and that it goes direct. Showing another group chooses nothing.
  testWidgets('home names the group, and the list shows who follows whom', (
    tester,
  ) async {
    final api = _SelectionApi()
      ..serviceGroups = {
        'Google': ['手动切换', '香港 01'],
        '聊天软件': ['手动切换', '香港 01'],
        '漏网之鱼': ['手动切换', '香港 01'],
      }
      ..choices['漏网之鱼'] = '香港 01'
      ..previewPrimaryGroup = '漏网之鱼'
      ..previewStatus = 'auto';
    final c = AppController(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    await tester.pumpWidget(
      _app(
        Scaffold(
          body: ListenableBuilder(
            listenable: c,
            builder: (_, _) => ExitTile(c),
          ),
        ),
      ),
    );
    Finder inGroup(String text) => find.descendant(
      of: find.byKey(const Key('home-group')),
      matching: find.text(text),
    );
    expect(inGroup('漏网之鱼'), findsOneWidget);
    expect(find.text('这个分组的节点'), findsOneWidget);
    expect(find.text('香港 01'), findsOneWidget);
    await tester.tap(find.byKey(const Key('home-group')));
    await tester.pumpAndSettle();
    Finder inRow(String group, String text) => find.descendant(
      of: find.byKey(Key('bind-primary-$group')),
      matching: find.text(text),
    );
    expect(inRow('手动切换', '2 个分组跟随它 · 5 项'), findsOneWidget);
    expect(inRow('手动切换', '直连'), findsOneWidget);
    expect(inRow('Google', '跟随 手动切换 · 2 项'), findsOneWidget);
    expect(inRow('Google', '直连'), findsOneWidget);
    expect(inRow('漏网之鱼', '香港 01'), findsOneWidget);

    api.previewPrimaryGroup = '手动切换';
    api.previewStatus = 'bound';
    await tester.tap(find.byKey(const Key('bind-primary-手动切换')));
    await tester.pumpAndSettle();
    expect(api.updatedPatches, [
      {'primaryGroup': '手动切换'},
    ]);
    expect(api.selectedCalls, isEmpty);
    expect(inGroup('手动切换'), findsOneWidget);
    expect(find.text('直连 · 未选择节点'), findsOneWidget);
    expect(find.text('DIRECT'), findsNothing);

    // A built-in template binds its own group with nothing saved; its other
    // groups follow that one, so the row is left out.
    api.savedPrimaryGroup = null;
    await c.loadProfiles();
    await c.loadPolicy();
    expect(c.primaryGroupStatus, 'bound');
    expect(c.showsHomeGroup, isFalse);
    // Borrowed rules bring the subscription's groups and MATCH.
    api.previewStatus = 'auto';
    await c.loadPolicy();
    expect(c.showsHomeGroup, isTrue);

    // Until the user chooses one, no group is shown as chosen.
    api
      ..previewPrimaryGroup = ''
      ..previewStatus = 'unset';
    await c.run(c.loadPolicy);
    await tester.pumpAndSettle();
    expect(c.primaryGroup, isNull);
    expect(inGroup('请选择分组'), findsOneWidget);
    expect(find.text('还没选分组'), findsOneWidget);
    await tester.tap(find.text('还没选分组'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('primary-group-picker')), findsOneWidget);
    expect(find.byIcon(Icons.radio_button_checked_rounded), findsNothing);
    await tester.tap(find.text('关闭'));
    await tester.pumpAndSettle();

    // Global mode has one group of its own.
    c.settings = c.settings.patched({'mode': 'global'});
    expect(c.showsHomeGroup, isFalse);
  });

  // T02 / T23: the selection path follows each group's current choice
  // down to a leaf, through nested Selector and URLTest groups, and ends at
  // a LoadBalance group, which has no single current exit.
  test('chainOf follows nested choices and stops at LoadBalance', () async {
    final api = _SelectionApi()
      ..savedPrimaryGroup = '手动切换'
      ..previewPrimaryGroup = '手动切换'
      ..previewStatus = 'bound';
    api.choices['手动切换'] = '日本自动';
    final c = AppController(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    expect(c.chainOf('手动切换'), ['日本自动', '日本 01']);
    expect(c.chainOf('地区组'), ['台湾 01']);
    expect(c.chainOf('负载均衡'), isEmpty);
    expect(c.chainOf('不存在'), isEmpty);

    // Even if a core reported one, a LoadBalance group's pick is no exit.
    api.choices['手动切换'] = '负载均衡';
    api.choices['负载均衡'] = '美西 01';
    await c.refreshSession();
    expect(c.chainOf('手动切换'), ['负载均衡']);
    expect(c.primaryGroup?.name, '手动切换');
    expect(c.exitNode, isNull);
    expect(c.homePlaceholder, '负载均衡 · 多个出口');
    expect(c.chainOf('负载均衡'), isEmpty);
  });

  testWidgets(
    'node picker shows direct members, drills into sub-groups, enforces LoadBalance read-only and URLTest unpin',
    (tester) async {
      final api = _SelectionApi()
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      // The picker lists direct members; the globe every node reachable
      // through the groups; those of LoadBalance (美西) cannot be chosen.
      expect(c.homeMembers, ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01']);
      expect(c.homeLeaves, [
        '台湾 01',
        '新加坡 01',
        '日本 01',
        '日本 02',
        '美西 01',
        '美西 02',
        '香港 01',
      ]);
      expect(c.canSelectLeaf('美西 01'), isFalse);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-node-picker'),
                onPressed: () => showNodePicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-node-picker')));
      await tester.pumpAndSettle();

      // Shows live state badge and direct members ONLY (nested 新加坡 01 / 日本 01 not shown at root).
      expect(find.text('Selector · 运行中'), findsOneWidget);
      expect(find.text('DIRECT'), findsOneWidget);
      expect(find.text('地区组'), findsOneWidget);
      expect(find.text('香港 01'), findsOneWidget);
      expect(find.text('新加坡 01'), findsNothing);

      // Selecting direct sub-group '地区组' mutates ONLY 手动切换 (no BFS on 地区组!)
      // and keeps the dialog open so the user can drill into it directly.
      await tester.tap(find.text('地区组'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls, [('手动切换', '地区组')]);
      expect(api.choices['地区组'], '台湾 01');

      // Drill into sub-group '地区组' via chevron.
      await tester.tap(find.byKey(const Key('picker-enter-地区组')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('picker-back')), findsOneWidget);
      expect(find.text('新加坡 01'), findsOneWidget);

      // Select '新加坡 01' inside '地区组' -> mutates ONLY '地区组'.
      await tester.tap(find.text('新加坡 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.last, ('地区组', '新加坡 01'));

      // Return to root and drill into LoadBalance -> read-only notice, tap does not call submit.
      await tester.tap(find.byKey(const Key('picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('picker-enter-负载均衡')));
      await tester.pumpAndSettle();
      expect(find.text('负载均衡组为只读模式，由 Mihomo 自动分配流量。'), findsOneWidget);
      final beforeCalls = api.selectedCalls.length;
      await tester.tap(find.text('美西 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.length, beforeCalls);

      // Return to root via back button, then drill into URLTest '日本自动' and unpin.
      await tester.tap(find.byKey(const Key('picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('picker-enter-日本自动')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('picker-unpin-日本自动')), findsOneWidget);
      await tester.tap(find.byKey(const Key('picker-unpin-日本自动')));
      await tester.pumpAndSettle();
      expect(api.unpinnedGroups, ['日本自动']);

      // Return to root and select direct leaf '香港 01' (auto-closes dialog).
      await tester.tap(find.byKey(const Key('picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('香港 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.last, ('手动切换', '香港 01'));
      expect(find.byKey(const Key('node-picker')), findsNothing);
    },
  );

  testWidgets(
    'GLOBAL mode operates real GLOBAL without confusing primaryGroup, and offline vs live status is distinguished',
    (tester) async {
      final api = _SelectionApi()
        ..isServing = false
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      // Offline static preview.
      expect(c.isLiveGroups, isFalse);
      expect(c.proxyGroups, isNotEmpty);
      expect(c.primaryGroup?.name, '手动切换');

      await tester.pumpWidget(_app(Scaffold(body: ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.text('离线预览'), findsOneWidget);
      // Bound Selector card shows 首页主组 badge.
      expect(find.text('首页主组'), findsOneWidget);
      expect(find.byKey(const Key('proxy-set-primary-手动切换')), findsOneWidget);

      // Switch to online live state and check GLOBAL mode separation.
      api.isServing = true;
      await c.start();
      expect(c.isLiveGroups, isTrue);

      c.settings = ManagedSettings({'mode': 'global'});
      expect(c.primaryGroup?.name, 'GLOBAL');
      expect(c.savedPrimaryGroupName, '手动切换');
      c.settings = ManagedSettings({'mode': 'rule'});
      expect(c.primaryGroup?.name, '手动切换');
    },
  );

  testWidgets(
    'Profile edit dialog exposes Selector-only primaryGroup dropdown and saves patch',
    (tester) async {
      final api = _SelectionApi()
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      tester.view.physicalSize = const Size(1000, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      await tester.pumpWidget(_app(Scaffold(body: ProfilesPage(c))));
      await tester.pumpAndSettle();

      // Open profile overflow menu -> 编辑信息.
      await tester.tap(find.byKey(const Key('profile-menu-1')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('编辑信息'));
      await tester.pumpAndSettle();

      final dropdown = find.byKey(const Key('profile-edit-primary-group'));
      expect(dropdown, findsOneWidget);
      await tester.tap(dropdown);
      await tester.pumpAndSettle();

      // Only Selector groups appear in dropdown, never URLTest/LoadBalance.
      expect(find.text('地区组').last, findsOneWidget);
      expect(find.text('日本自动'), findsNothing);
      expect(find.text('负载均衡'), findsNothing);

      await tester.tap(find.text('地区组').last);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('profile-edit-save')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last['primaryGroup'], '地区组');
    },
  );

  group('selection results', () {
    test('offline current says where it comes from and never guesses', () {
      ProxyGroup g(String source, [String current = 'HK']) =>
          ProxyGroup.fromJson({
            'name': 'G',
            'type': 'Selector',
            'current': current,
            'currentSource': source,
          });
      expect(currentLabel(g('saved')), 'HK（已保存）');
      expect(currentLabel(g('fixed')), 'HK（已保存的固定）');
      expect(currentLabel(g('native_default')), 'HK（默认）');
      expect(currentLabel(g('provider_pending', '')), '等待订阅节点加载');
      expect(currentLabel(g('auto_unknown', '')), '连接后由内核自动选择');
      expect(currentLabel(g('', 'JP')), 'JP'); // a live group
      expect(currentLabel(g('', '')), '-');
    });

    testWidgets('offline groups show the source of their current choice', (
      tester,
    ) async {
      final api = _SelectionApi()
        ..isServing = false
        ..previewSources = {'手动切换': 'saved', '日本自动': 'auto_unknown'};
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(Scaffold(body: ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.textContaining('DIRECT（已保存）'), findsOneWidget);
      expect(find.textContaining('连接后由内核自动选择'), findsOneWidget);
      expect(find.textContaining('负载均衡（只读）'), findsOneWidget);
    });

    testWidgets(
      'unapplied choices are shown and a provider wait is fetched again',
      (tester) async {
        final api = _SelectionApi()
          ..selectionWarnings = [
            {
              'group': '地区组',
              'member': '远程 01',
              'code': 'ProviderFailed',
              'reason': 'provider_initial_failed',
              'pendingProviders': ['proxy:remote'],
            },
            {
              'group': '已删除组',
              'member': '香港 01',
              'code': 'SelectionStale',
              'reason': 'group_missing',
            },
          ];
        final c = AppController(api, refreshEvery: const Duration(hours: 1));
        addTearDown(c.dispose);
        await c.start();
        // The shell rebuilds the page as the controller changes.
        await tester.pumpWidget(
          _app(
            Scaffold(
              body: ListenableBuilder(
                listenable: c,
                builder: (_, _) => ProxiesPage(c),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('2 个已保存的选择未生效'), findsOneWidget);
        expect(find.text('地区组 → 远程 01：订阅节点首次加载失败'), findsOneWidget);
        expect(find.text('已删除组 → 香港 01：策略组已不存在'), findsOneWidget);

        await tester.tap(find.byKey(const Key('selection-reconcile')));
        await tester.pumpAndSettle();
        expect(api.commands, contains('reconcile_providers'));
        expect(find.byKey(const Key('selection-warnings')), findsNothing);
      },
    );

    testWidgets('a stale-only warning offers no provider fetch', (
      tester,
    ) async {
      final api = _SelectionApi()
        ..selectionWarnings = [
          {
            'group': '地区组',
            'member': '旧节点',
            'code': 'SelectionStale',
            'reason': 'member_missing',
          },
        ];
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(Scaffold(body: ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('selection-warnings')), findsOneWidget);
      expect(find.byKey(const Key('selection-reconcile')), findsNothing);
    });

    testWidgets('a closed warning stays closed, a new one shows', (
      tester,
    ) async {
      Map<String, Object> warning(String group, String reason) => {
        'group': group,
        'member': '旧节点',
        'code': reason == 'group_missing' ? 'SelectionStale' : 'ProviderFailed',
        'reason': reason,
      };
      SharedPreferences.setMockInitialValues({});
      final card = find.byKey(const Key('selection-warnings'));
      // Opens the page as after a restart, with the saved preferences.
      Future<void> open(List<Map<String, Object>> warnings) async {
        final c = AppController(
          _SelectionApi()..selectionWarnings = warnings,
          refreshEvery: const Duration(hours: 1),
        );
        addTearDown(c.dispose);
        await c.start();
        final prefs = await UiPrefs.load();
        await tester.pumpWidget(
          _app(
            Scaffold(
              body: ProxiesPage(c, key: UniqueKey(), prefs: prefs),
            ),
          ),
        );
        await tester.pumpAndSettle();
      }

      await open([warning('手动切换', 'group_missing')]);
      expect(card, findsOneWidget);
      await tester.tap(find.byKey(const Key('selection-warnings-close')));
      await tester.pumpAndSettle();
      expect(card, findsNothing);

      await open([warning('手动切换', 'group_missing')]);
      expect(card, findsNothing);
      await open([
        warning('手动切换', 'group_missing'),
        warning('地区组', 'provider_initial_failed'),
      ]);
      expect(find.text('1 个已保存的选择未生效'), findsOneWidget);
    });

    testWidgets('the running rules are listed read-only', (tester) async {
      final api = _SelectionApi();
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(RulesPage(c)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('runtime-rules')));
      await tester.pumpAndSettle();
      expect(find.text('DomainSuffix,example.com'), findsOneWidget);
      expect(find.text('Match'), findsOneWidget);
      expect(
        find.descendant(
          of: find.widgetWithText(ListTile, 'Domain,late.example'),
          matching: find.text('在 MATCH 之后，永远不会命中'),
        ),
        findsOneWidget,
      );
      expect(find.text('在 MATCH 之后，永远不会命中'), findsOneWidget);
    });

    testWidgets('rule sets are listed and updated by hand', (tester) async {
      final api = _SelectionApi();
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(RuleSetsPage(c)));
      await tester.pumpAndSettle();
      expect(find.textContaining('1 条规则 · 更新于'), findsOneWidget);
      expect(find.text('0 条规则 · 还没有加载成功'), findsOneWidget);
      // An inline set has nothing to fetch.
      expect(find.text('2 条规则 · 写在配置里'), findsOneWidget);
      expect(find.byKey(const Key('rule-set-update-lan')), findsNothing);

      await tester.tap(find.byKey(const Key('rule-set-update-gfw')));
      await tester.pumpAndSettle();
      expect(api.updatedSets, ['gfw']);
      expect(find.text('规则集已更新'), findsOneWidget);
      expect(find.textContaining('2 条规则 · 更新于'), findsOneWidget);

      await tester.tap(find.byKey(const Key('rule-sets-update-all')));
      await tester.pumpAndSettle();
      expect(api.updatedSets, ['gfw', 'gfw', 'dead']);
      expect(find.textContaining('dead：更新失败'), findsOneWidget);
      expect(find.textContaining('gfw：'), findsNothing);
    });

    testWidgets('the traffic page sums the days and lists those with any', (
      tester,
    ) async {
      final c = AppController(
        _SelectionApi(),
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(TrafficDaysPage(c)));
      await tester.pumpAndSettle();
      String sum(int days) =>
          tester.widget<Text>(find.byKey(Key('traffic-$days'))).data!;
      expect([sum(1), sum(7), sum(31)], [3072, 5120, 7168].map(fmtBytes));
      expect(find.text('3-1'), findsOneWidget);
      expect(find.text('2-27'), findsOneWidget);
      expect(find.text('2-28'), findsNothing);
    });

    testWidgets('the DNS page asks the running core', (tester) async {
      final api = _SelectionApi();
      final c = AppController(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      tester.view.physicalSize = const Size(1000, 1600);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      await tester.pumpWidget(_app(DnsPage(c)));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const Key('dns-query-name')),
        'münchen.de',
      );
      await tester.tap(find.byKey(const Key('dns-query-run')));
      await tester.pumpAndSettle();
      expect(find.text('xn--mnchen-3ya.de\n192.0.2.1'), findsOneWidget);

      api.dnsDisabled = true;
      await tester.tap(find.byKey(const Key('dns-query-run')));
      await tester.pumpAndSettle();
      expect(find.text('当前配置未启用 DNS，域名由系统解析'), findsOneWidget);

      // With no running core there is nothing to ask.
      final idle = AppController(
        _SelectionApi()..isServing = false,
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(idle.dispose);
      await idle.start();
      await tester.pumpWidget(_app(DnsPage(idle)));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('dns-query-name')), findsNothing);
    });
  });
}
