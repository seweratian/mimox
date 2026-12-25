// Widget and controller tests:
// - Live connections, search filtering, single/all close, traffic rates & polling lifecycle
// - Profile overrides CRUD, rule source / borrow switching, node favorite/hide

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/ui/desktop_visibility.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/app.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/profiles/overrides.dart';
import 'package:mimox/profiles/yaml_editor.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/settings/connections_page.dart' show ruleSuffix;

class _D4aFakeApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  _D4aFakeApi({this.active = true});

  bool active;
  int trafficCalls = 0;
  int connectionsCalls = 0;
  final closedIds = <String>[];
  final savedRules = <CatalogRule>[];
  bool closedAll = false;
  final upsertedOverrides = <Map<String, Object?>>[];
  final deletedOverrides = <String>[];
  final updatedProfiles = <(String, Map<String, Object?>)>[];
  final updatedNodes = <(String, Map<String, Object?>)>[];
  final borrowCalls = <Map<String, Object?>>[];

  bool noProfiles = false;

  String? ruleSource;
  bool nodeFav = false;
  bool nodeHidden = false;
  List<Map<String, dynamic>> overrides = [
    {
      'id': '11',
      'profileId': '1',
      'name': 'CustomDNS',
      'scope': 'profile',
      'kind': 'yaml_merge',
      'enabled': true,
      'priority': '5',
      'hasContent': true,
    },
  ];
  List<Map<String, dynamic>> borrow = [
    {
      'sourceProfileId': '2',
      'group': 'Proxy',
      'mode': 'all_nodes',
      'nodeIds': <String>[],
      'userSet': true,
    },
  ];
  List<EngineConnection> liveConnections = const [
    EngineConnection(
      id: 'conn-1',
      network: 'tcp',
      type: 'HTTP',
      host: 'api.github.com',
      destinationPort: '443',
      chains: ['Proxy', 'HK-01'],
      rule: 'DOMAIN-SUFFIX',
      rulePayload: 'github.com',
      upload: '2048',
      download: '8192',
    ),
    EngineConnection(
      id: 'conn-2',
      network: 'udp',
      type: 'SOCKS5',
      host: 'example.org',
      destinationPort: '53',
      chains: ['DIRECT'],
      rule: 'MATCH',
      upload: '512',
      download: '1024',
    ),
  ];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': [
      'session.connections',
      'session.closeConnection',
      'session.traffic',
      'node.detail',
      'node.update',
      'rule.upsert',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => noProfiles
      ? const []
      : const [
          Profile(id: '1', name: 'MainSub', kind: 'subscription'),
          Profile(id: '2', name: 'LenderSub', kind: 'local_yaml'),
        ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': profileId == '1' ? 'MainSub' : 'LenderSub',
          'kind': profileId == '1' ? 'subscription' : 'local_yaml',
          'urlOrigin': 'https://example.invalid',
          'ruleSource': ruleSource,
        },
        'nodes': [
          {
            'id': '101',
            'ownerProfileId': profileId,
            'name': 'HK-01',
            'type': 'ss',
            'source': 'subscription',
            'engine': 'mihomo',
            'favorite': nodeFav,
            'hidden': nodeHidden,
            'stale': false,
          },
        ],
        'groups': [
          {'name': 'Main'},
        ],
        'overrides': overrides,
        'borrow': borrow,
      });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': active ? 'Active' : 'Idle',
    if (active)
      'active': {
        'deploymentId': 'd1',
        'planId': 'p1',
        'profileId': '1',
        'mixedPort': 7891,
        'selections': {'Main': 'HK-01'},
      },
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {
        'requested': active,
        'observed': active ? 'on' : 'off',
        'owner': active ? 'mimox' : 'none',
        'target': '',
      },
      'systemProxy': {
        'requested': false,
        'observed': 'off',
        'owner': 'none',
        'target': '',
      },
    },
  });

  @override
  Future<LiveGroups> proxies() async => const LiveGroups([]);

  @override
  Future<ConnectionsSnapshot> connections() async {
    connectionsCalls++;
    return ConnectionsSnapshot(
      uploadTotal: '4096',
      downloadTotal: '16384',
      connections: liveConnections,
    );
  }

  @override
  Future<void> closeConnection(String id) async {
    closedIds.add(id);
    liveConnections = liveConnections.where((c) => c.id != id).toList();
  }

  @override
  Future<CatalogRule> saveRule(
    RuleSet set,
    CatalogRule rule, {
    bool? active,
  }) async {
    savedRules.add(rule);
    return rule;
  }

  @override
  Future<void> closeAllConnections() async {
    closedAll = true;
    liveConnections = const [];
  }

  @override
  Future<TrafficSnapshot> traffic() async {
    trafficCalls++;
    return const TrafficSnapshot(up: '1024', down: '20480');
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({
    'mixedPort': 7891,
    'mode': 'rule',
    'allowLan': false,
    'ipv6': false,
    'sniffer': false,
  });

  ScriptRun scriptRun = (output: const [], error: null);
  final tested = <(String, String?, String?)>[];
  @override
  Future<ScriptRun> testOverride({
    required String profileId,
    String? id,
    required String name,
    String? content,
    int priority = 0,
  }) async {
    tested.add((profileId, id, content));
    return scriptRun;
  }

  String yaml = 'rules: []\n';
  ApiException? refuseYaml;
  final savedYaml = <(String, String, String)>[];
  @override
  Future<({String text, String revision, int unreachableRules})> profileYaml(
    String id,
  ) async => (text: yaml, revision: 'r1', unreachableRules: 3);
  @override
  Future<int> saveProfileYaml(String id, String revision, String text) async {
    if (refuseYaml != null) throw refuseYaml!;
    savedYaml.add((id, revision, text));
    return 1;
  }

  bool refuseOverride = false;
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
    upsertedOverrides.add({
      'id': id,
      'profileId': profileId,
      'name': name,
      'kind': kind,
      'content': content,
      'enabled': enabled,
      'priority': priority,
    });
    if (refuseOverride) throw ApiException(400, 'InvalidRequest', 'refused');
    if (id == null) {
      overrides = [
        ...overrides,
        {
          'id': '12',
          'profileId': profileId,
          'name': name,
          'scope': profileId == null ? 'global' : 'profile',
          'kind': kind,
          'enabled': enabled,
          'priority': '$priority',
          'hasContent': content != null && content.isNotEmpty,
        },
      ];
      return '12';
    }
    overrides = [
      for (final o in overrides)
        if (o['id'] == id) {...o, 'name': name, 'enabled': enabled} else o,
    ];
    return id;
  }

  @override
  Future<void> deleteOverride(String id) async {
    deletedOverrides.add(id);
    overrides = overrides.where((o) => o['id'] != id).toList();
  }

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    updatedProfiles.add((profileId, fields));
    if (fields.containsKey('ruleSource')) {
      ruleSource = fields['ruleSource'] as String?;
    }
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
    borrowCalls.add({'profileId': profileId, 'group': group, 'remove': remove});
    if (remove) {
      borrow = borrow.where((b) => b['group'] != group).toList();
    }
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
    updatedNodes.add((
      nodeId,
      {'favorite': favorite, 'hidden': hidden, 'remark': remark},
    ));
    if (favorite != null) nodeFav = favorite;
    if (hidden != null) nodeHidden = hidden;
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    if (command == 'stop') active = false;
    return CommandReceipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '2',
      'catalogEpoch': '1',
    });
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<AppController> _pumpD4a(
  WidgetTester tester,
  _D4aFakeApi api, {
  bool showCloseToTray = false,
}) async {
  L10n.english = false;
  tester.view.physicalSize = const Size(1200, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final controller = AppController(
    api,
    refreshEvery: const Duration(hours: 1),
    telemetryEvery: const Duration(seconds: 5),
  );
  addTearDown(controller.dispose);
  await controller.start();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: HomeShell(controller: controller, showCloseToTray: showCloseToTray),
    ),
  );
  await tester.pumpAndSettle();
  return controller;
}

void main() {
  testWidgets(
    'hidden desktop suspends samples but keeps the session and refresh timer',
    (tester) async {
      final api = _D4aFakeApi();
      final c = await _pumpD4a(tester, api);
      addTearDown(() => desktopWindowHidden.value = false);
      expect(c.serving, isTrue);
      expect(c.telemetry.polling, isTrue);
      desktopWindowHidden.value = true;
      final counts = (api.trafficCalls, api.connectionsCalls);
      await tester.pump(const Duration(seconds: 12));
      expect((api.trafficCalls, api.connectionsCalls), counts);
      expect(c.telemetry.connections, isNull);
      expect(c.telemetry.polling, isFalse);
      expect(c.hasRefreshTimer, isTrue);
      expect(c.serving, isTrue);
      desktopWindowHidden.value = false;
      await tester.pump();
      expect(c.telemetry.polling, isTrue);
      expect(api.trafficCalls, greaterThan(counts.$1));
      expect(api.connectionsCalls, greaterThan(counts.$2));
      expect(c.telemetry.connections, isNotNull);
    },
  );

  testWidgets(
    'overview shows traffic/totals, connections page filters and closes, and polling stops on leave/dispose',
    (tester) async {
      final api = _D4aFakeApi(active: true);
      final controller = await _pumpD4a(tester, api);

      // Overview enables live telemetry and displays traffic + totals.
      expect(controller.telemetry.polling, isTrue);
      expect(find.byKey(const Key('overview-traffic')), findsOneWidget);
      // The rates also show in the hero and the sidebar card: read the
      // session details' own traffic card.
      final traffic = find.byKey(const Key('overview-traffic'));
      Finder inTraffic(String text) =>
          find.descendant(of: traffic, matching: find.textContaining(text));
      expect(inTraffic('1.0 KB/s'), findsOneWidget);
      expect(inTraffic('20.0 KB/s'), findsOneWidget);
      expect(inTraffic('16.0 KB'), findsOneWidget);

      // Switch to Connections tab.
      await tester.tap(find.byKey(const Key('nav-connections')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isTrue);
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text('example.org:53'), findsOneWidget);

      // Search filter by rule/host.
      await tester.enterText(find.byKey(const Key('conn-search')), 'github');
      await tester.pumpAndSettle();
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text('example.org:53'), findsNothing);

      // Close single connection.
      await tester.tap(find.byKey(const Key('conn-close-conn-1')));
      await tester.pumpAndSettle();
      expect(api.closedIds, ['conn-1']);

      // Clear search and close all remaining connections.
      await tester.enterText(find.byKey(const Key('conn-search')), '');
      await tester.pumpAndSettle();
      expect(find.text('example.org:53'), findsOneWidget);
      await tester.tap(find.byKey(const Key('conn-close-all')));
      await tester.pumpAndSettle();
      expect(api.closedAll, isTrue);
      expect(find.text('暂无匹配连接'), findsOneWidget);

      // Leaving to Settings stops telemetry polling timer.
      await tester.tap(find.byKey(const Key('nav-settings')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isFalse);

      // Back to Overview, then dispose widget -> timer stops.
      await tester.tap(find.byKey(const Key('nav-overview')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isTrue);
      await tester.pumpWidget(const SizedBox.shrink());
      expect(controller.telemetry.polling, isFalse);
    },
  );

  testWidgets('a connection becomes a rule for its host', (tester) async {
    final api = _D4aFakeApi(active: true);
    await _pumpD4a(tester, api);
    await tester.tap(find.byKey(const Key('nav-connections')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('conn-rule-conn-1')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('添加到规则'));
    await tester.pumpAndSettle();
    final rule = api.savedRules.single;
    expect(
      (rule.raw, rule.position, rule.profileId),
      ('DOMAIN,api.github.com,DIRECT', 'prepend', '1'),
      reason: 'the groups offered are those of the running profile only',
    );
  });

  test('a suffix rule stays below what a registry sells', () {
    for (final (host, suffix) in [
      ('www.example.com', 'example.com'),
      ('example.com', 'example.com'),
      ('www.example.co.uk', 'example.co.uk'),
      ('example.co.uk', 'example.co.uk'),
      ('a.b.example.com.cn', 'example.com.cn'),
      ('www.bilibili.tv', 'bilibili.tv'),
      ('localhost', 'localhost'),
    ]) {
      expect(ruleSuffix(host), suffix, reason: host);
    }
  });

  testWidgets('a script shows its console output before it is saved', (
    tester,
  ) async {
    final api = _D4aFakeApi();
    final c = AppController(api);
    addTearDown(c.dispose);
    await c.start();
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: Builder(
          builder: (context) => TextButton(
            onPressed: () => editOverride(context, c, profileId: '1'),
            child: const Text('open'),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('override-test')), findsNothing);
    await tester.tap(find.text('YAML 合并'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('脚本').last);
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('override-content-field')),
      'function main(c) {}',
    );
    Future<String> run() async {
      await tester.ensureVisible(find.byKey(const Key('override-test')));
      await tester.tap(find.byKey(const Key('override-test')));
      await tester.pumpAndSettle();
      return tester
          .widget<SelectableText>(
            find.descendant(
              of: find.byKey(const Key('override-console')),
              matching: find.byType(SelectableText),
            ),
          )
          .textSpan!
          .toPlainText();
    }

    expect(await run(), '运行成功，没有输出');
    api.scriptRun = (output: ['one', 'two'], error: 'TypeError: x');
    expect(await run(), 'one\ntwo\nTypeError: x');
    expect(api.tested.last, ('1', null, 'function main(c) {}'));
    expect(api.upsertedOverrides, isEmpty);
  });

  testWidgets('a local profile is edited as text', (tester) async {
    final api = _D4aFakeApi();
    final c = AppController(api);
    addTearDown(c.dispose);
    await c.start();
    final local = c.profiles.last;
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => Navigator.push(
                context,
                MaterialPageRoute<void>(
                  builder: (_) => YamlEditorPage(c, local),
                ),
              ),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await tester.tap(find.text('open'));
    await tester.pumpAndSettle();
    final text = find.byKey(const Key('yaml-text'));
    expect(find.text('rules: []\n'), findsOneWidget);
    expect(find.text('MATCH 之后还有 3 条规则，它们永远不会命中'), findsOneWidget);
    await tester.enterText(text, 'rules: [');
    await tester.pump();

    // Leaving asks first.
    await tester.pageBack();
    await tester.pumpAndSettle();
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(find.text('rules: ['), findsOneWidget);

    // Refused: the text stays, with the reason.
    api.refuseYaml = ApiException(422, 'InvalidSource', 'yaml: line 1: x');
    await tester.tap(find.byKey(const Key('yaml-save')));
    await tester.pumpAndSettle();
    expect(find.text('内容无法使用：yaml: line 1: x'), findsOneWidget);
    expect(find.text('rules: ['), findsOneWidget);

    api.refuseYaml = null;
    await tester.enterText(text, 'rules: [a]');
    await tester.pump();
    await tester.tap(find.byKey(const Key('yaml-save')));
    await tester.pumpAndSettle();
    expect(api.savedYaml, [('2', 'r1', 'rules: [a]')]);
    expect(find.byType(YamlEditorPage), findsNothing);
    expect(find.text('已保存源文件\nMATCH 之后还有 1 条规则，它们永远不会命中'), findsOneWidget);
  });

  testWidgets('profile page edits overrides, borrow/rule source, and nodes', (
    tester,
  ) async {
    final api = _D4aFakeApi(active: false);
    await _pumpD4a(tester, api);

    await tester.tap(find.byKey(const Key('nav-profiles')));
    await tester.pumpAndSettle();

    // Switch rule source to built-in template.
    await tester.ensureVisible(find.byKey(const Key('rule-source-dropdown')));
    await tester.tap(find.byKey(const Key('rule-source-dropdown')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('绕过大陆').last);
    await tester.pumpAndSettle();
    expect(api.updatedProfiles.last.$2['ruleSource'], 'template:bypass_cn');

    // Reset existing borrow group mapping.
    await tester.ensureVisible(find.byIcon(Icons.undo));
    await tester.tap(find.byIcon(Icons.undo));
    await tester.pumpAndSettle();
    expect(api.borrowCalls.single['remove'], isTrue);

    // Toggle existing override (must NOT overwrite content).
    await tester.ensureVisible(find.byKey(const Key('override-toggle-11')));
    await tester.tap(find.byKey(const Key('override-toggle-11')));
    await tester.pumpAndSettle();
    expect(api.upsertedOverrides.last['id'], '11');
    expect(api.upsertedOverrides.last['enabled'], isFalse);
    expect(api.upsertedOverrides.last['content'], isNull);

    // Add a new YAML override via dialog.
    await tester.ensureVisible(find.byKey(const Key('override-add')));
    await tester.tap(find.byKey(const Key('override-add')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('override-name-field')),
      'MyYaml',
    );
    await tester.enterText(
      find.byKey(const Key('override-content-field')),
      'log-level: debug',
    );
    // Refused: the dialog stays, with the text and the reason.
    api.refuseOverride = true;
    await tester.tap(find.byKey(const Key('override-save')));
    await tester.pumpAndSettle();
    expect(find.text('log-level: debug'), findsOneWidget);
    expect(
      find.descendant(
        of: find.byType(AlertDialog),
        matching: find.text('输入参数有误，请检查后重试。'),
      ),
      findsOneWidget,
    );
    api.refuseOverride = false;
    await tester.tap(find.byKey(const Key('override-save')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('override-save')), findsNothing);
    expect(api.upsertedOverrides.last['name'], 'MyYaml');
    expect(api.upsertedOverrides.last['content'], 'log-level: debug');
    expect(find.text('MyYaml'), findsOneWidget);

    // Delete override 11.
    await tester.ensureVisible(find.byKey(const Key('override-delete-11')));
    await tester.tap(find.byKey(const Key('override-delete-11')));
    await tester.pumpAndSettle();
    expect(api.deletedOverrides, ['11']);

    // Favorite and hide node 101.
    await tester.ensureVisible(find.byKey(const Key('node-fav-101')));
    await tester.tap(find.byKey(const Key('node-fav-101')));
    await tester.pumpAndSettle();
    expect(api.updatedNodes.last.$2['favorite'], isTrue);

    await tester.tap(find.byKey(const Key('node-hide-101')));
    await tester.pumpAndSettle();
    expect(api.updatedNodes.last.$2['hidden'], isTrue);
  });
}
