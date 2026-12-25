// Widget and controller tests for V3-D4a:
// - Live connections, search filtering, single/all close, traffic rates & polling lifecycle
// - Profile overrides CRUD, rule source / borrow switching, node favorite/hide

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/ui/desktop_visibility.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';

class _D4aFakeApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  _D4aFakeApi({this.active = true});

  bool active;
  int trafficCalls = 0;
  int connectionsCalls = 0;
  final closedIds = <String>[];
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
  List<V3Connection> liveConnections = const [
    V3Connection(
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
    V3Connection(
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
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': [
      'session.connections',
      'session.closeConnection',
      'session.traffic',
      'node.detail',
      'node.update',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<V3Profile>> profiles() async => noProfiles
      ? const []
      : const [
          V3Profile(id: '1', name: 'MainSub', kind: 'subscription'),
          V3Profile(id: '2', name: 'LenderSub', kind: 'local_yaml'),
        ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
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
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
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
  Future<List<V3ProxyGroup>> proxies() async => const [];

  @override
  Future<V3ConnectionsSnapshot> connections() async {
    connectionsCalls++;
    return V3ConnectionsSnapshot(
      deploymentId: 'd1',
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
  Future<void> closeAllConnections() async {
    closedAll = true;
    liveConnections = const [];
  }

  @override
  Future<V3TrafficSnapshot> traffic() async {
    trafficCalls++;
    return const V3TrafficSnapshot(
      deploymentId: 'd1',
      up: '1024',
      down: '20480',
    );
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({
    'mixedPort': 7891,
    'mode': 'rule',
    'allowLan': false,
    'ipv6': false,
    'sniffer': false,
  });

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
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    if (command == 'stop') active = false;
    return V3Receipt.fromJson({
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

Future<V3Controller> _pumpD4a(
  WidgetTester tester,
  _D4aFakeApi api, {
  bool showCloseToTray = false,
}) async {
  L10n.english = false;
  tester.view.physicalSize = const Size(1200, 900);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final controller = V3Controller(
    api,
    refreshEvery: const Duration(hours: 1),
    telemetryEvery: const Duration(seconds: 5),
  );
  addTearDown(controller.dispose);
  await controller.start();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: V3Workbench(
        controller: controller,
        showCloseToTray: showCloseToTray,
      ),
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
      expect(find.byKey(const Key('v3-overview-traffic')), findsOneWidget);
      // The rates also show in the hero and the sidebar card: read the
      // session details' own traffic card.
      final traffic = find.byKey(const Key('v3-overview-traffic'));
      Finder inTraffic(String text) =>
          find.descendant(of: traffic, matching: find.textContaining(text));
      expect(inTraffic('1.0 KB/s'), findsOneWidget);
      expect(inTraffic('20.0 KB/s'), findsOneWidget);
      expect(inTraffic('16.0 KB'), findsOneWidget);

      // Switch to Connections tab.
      await tester.tap(find.byKey(const Key('v3-nav-connections')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isTrue);
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text('example.org:53'), findsOneWidget);

      // Search filter by rule/host.
      await tester.enterText(find.byKey(const Key('v3-conn-search')), 'github');
      await tester.pumpAndSettle();
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text('example.org:53'), findsNothing);

      // Close single connection.
      await tester.tap(find.byKey(const Key('v3-conn-close-conn-1')));
      await tester.pumpAndSettle();
      expect(api.closedIds, ['conn-1']);

      // Clear search and close all remaining connections.
      await tester.enterText(find.byKey(const Key('v3-conn-search')), '');
      await tester.pumpAndSettle();
      expect(find.text('example.org:53'), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-conn-close-all')));
      await tester.pumpAndSettle();
      expect(api.closedAll, isTrue);
      expect(find.text('暂无匹配连接'), findsOneWidget);

      // Leaving to Settings stops telemetry polling timer.
      await tester.tap(find.byKey(const Key('v3-nav-settings')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isFalse);

      // Back to Overview, then dispose widget -> timer stops.
      await tester.tap(find.byKey(const Key('v3-nav-overview')));
      await tester.pumpAndSettle();
      expect(controller.telemetry.polling, isTrue);
      await tester.pumpWidget(const SizedBox.shrink());
      expect(controller.telemetry.polling, isFalse);
    },
  );

  testWidgets('profile page edits overrides, borrow/rule source, and nodes', (
    tester,
  ) async {
    final api = _D4aFakeApi(active: false);
    await _pumpD4a(tester, api);

    await tester.tap(find.byKey(const Key('v3-nav-profiles')));
    await tester.pumpAndSettle();

    // Switch rule source to built-in template.
    await tester.ensureVisible(
      find.byKey(const Key('v3-rule-source-dropdown')),
    );
    await tester.tap(find.byKey(const Key('v3-rule-source-dropdown')));
    await tester.pumpAndSettle();
    await tester.tap(find.text('内置模板：绕过中国大陆').last);
    await tester.pumpAndSettle();
    expect(api.updatedProfiles.last.$2['ruleSource'], 'template:bypass_cn');

    // Reset existing borrow group mapping.
    await tester.ensureVisible(find.byIcon(Icons.undo));
    await tester.tap(find.byIcon(Icons.undo));
    await tester.pumpAndSettle();
    expect(api.borrowCalls.single['remove'], isTrue);

    // Toggle existing override (must NOT overwrite content).
    await tester.ensureVisible(find.byKey(const Key('v3-override-toggle-11')));
    await tester.tap(find.byKey(const Key('v3-override-toggle-11')));
    await tester.pumpAndSettle();
    expect(api.upsertedOverrides.last['id'], '11');
    expect(api.upsertedOverrides.last['enabled'], isFalse);
    expect(api.upsertedOverrides.last['content'], isNull);

    // Add a new YAML override via dialog.
    await tester.ensureVisible(find.byKey(const Key('v3-override-add')));
    await tester.tap(find.byKey(const Key('v3-override-add')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('v3-override-name-field')),
      'MyYaml',
    );
    await tester.enterText(
      find.byKey(const Key('v3-override-content-field')),
      'log-level: debug',
    );
    await tester.tap(find.byKey(const Key('v3-override-save')));
    await tester.pumpAndSettle();
    expect(api.upsertedOverrides.last['name'], 'MyYaml');
    expect(api.upsertedOverrides.last['content'], 'log-level: debug');
    expect(find.text('MyYaml'), findsOneWidget);

    // Delete override 11.
    await tester.ensureVisible(find.byKey(const Key('v3-override-delete-11')));
    await tester.tap(find.byKey(const Key('v3-override-delete-11')));
    await tester.pumpAndSettle();
    expect(api.deletedOverrides, ['11']);

    // Favorite and hide node 101.
    await tester.ensureVisible(find.byKey(const Key('v3-node-fav-101')));
    await tester.tap(find.byKey(const Key('v3-node-fav-101')));
    await tester.pumpAndSettle();
    expect(api.updatedNodes.last.$2['favorite'], isTrue);

    await tester.tap(find.byKey(const Key('v3-node-hide-101')));
    await tester.pumpAndSettle();
    expect(api.updatedNodes.last.$2['hidden'], isTrue);
  });
}
