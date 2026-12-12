// Widget and controller tests for V3-D4a:
// - Live connections, search filtering, single/all close, traffic rates & polling lifecycle
// - Profile overrides CRUD, rule source / borrow switching, node favorite/hide
// - Legacy Drift v6 read-only migration UI (auto-detect, confirm, summary, error)

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';

class _D4aFakeApi implements V3Api {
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
  final migrateCalls = <(String, String?)>[];
  final migrateReplace = <bool>[];
  V3ApiException? migrateError;

  /// The catalog holds data a migration would overwrite.
  bool catalogHasData = true;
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
      'migration.legacy',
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
  Future<Map<String, dynamic>> settings() async => {
    'mixedPort': 7891,
    'mode': 'rule',
    'allowLan': false,
    'ipv6': false,
    'sniffer': false,
  };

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
  Future<V3LegacyMigrationResult> migrateLegacy({
    required String dbPath,
    String? legacyDataDir,
    bool replace = false,
  }) async {
    migrateCalls.add((dbPath, legacyDataDir));
    migrateReplace.add(replace);
    if (migrateError != null) throw migrateError!;
    if (catalogHasData && !replace) {
      throw V3ApiException(
        409,
        'CatalogNotEmpty',
        'the V3 catalog already has data',
      );
    }
    return V3LegacyMigrationResult(
      backupPath: replace ? 'backups/pre-migration-20261209-101500.zip' : null,
      catalogEpoch: '5',
      profiles: '2',
      nodes: '12',
      overrides: '3',
      rules: '9',
    );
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
  V3LegacyDetector? detector,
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
        legacyDetector: detector ?? () async => const [],
        showCloseToTray: showCloseToTray,
      ),
    ),
  );
  await tester.pumpAndSettle();
  return controller;
}

void main() {
  testWidgets(
    'overview shows traffic/totals, connections page filters and closes, and polling stops on leave/dispose',
    (tester) async {
      final api = _D4aFakeApi(active: true);
      final controller = await _pumpD4a(tester, api);

      // Overview enables live telemetry and displays traffic + totals.
      expect(controller.hasActiveTelemetryTimer, isTrue);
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
      expect(controller.hasActiveTelemetryTimer, isTrue);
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
      expect(controller.hasActiveTelemetryTimer, isFalse);

      // Back to Overview, then dispose widget -> timer stops.
      await tester.tap(find.byKey(const Key('v3-nav-overview')));
      await tester.pumpAndSettle();
      expect(controller.hasActiveTelemetryTimer, isTrue);
      await tester.pumpWidget(const SizedBox.shrink());
      expect(controller.hasActiveTelemetryTimer, isFalse);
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

  testWidgets('legacy migration auto-detects, confirms, and surfaces errors', (
    tester,
  ) async {
    final api = _D4aFakeApi(active: false);
    await _pumpD4a(
      tester,
      api,
      detector: () async => const [
        V3LegacyCandidate(
          dbPath: r'C:\Users\demo\Documents\mimox.sqlite',
          legacyDataDir: r'C:\Users\demo\AppData\Roaming\mimox',
        ),
      ],
    );

    await tester.tap(find.byKey(const Key('v3-nav-settings')));
    await tester.pumpAndSettle();

    expect(find.byKey(const Key('v3-legacy-notice')), findsOneWidget);
    final field = tester.widget<TextField>(
      find.byKey(const Key('v3-legacy-db-path')),
    );
    expect(field.controller?.text, r'C:\Users\demo\Documents\mimox.sqlite');

    // Confirm migration succeeds and renders counts.
    await tester.ensureVisible(find.byKey(const Key('v3-legacy-migrate')));
    await tester.tap(find.byKey(const Key('v3-legacy-migrate')));
    await tester.pumpAndSettle();
    // V3 already has profiles: the dialog warns that they are replaced.
    expect(find.byKey(const Key('v3-legacy-replace-warning')), findsOneWidget);
    await tester.tap(find.byKey(const Key('v3-legacy-confirm')));
    await tester.pumpAndSettle();

    expect(api.migrateReplace, [true]);
    expect(find.textContaining('backups/pre-migration-'), findsOneWidget);
    expect(api.migrateCalls.single.$1, r'C:\Users\demo\Documents\mimox.sqlite');
    expect(api.migrateCalls.single.$2, r'C:\Users\demo\AppData\Roaming\mimox');
    expect(find.byKey(const Key('v3-legacy-result')), findsOneWidget);
    expect(find.textContaining('2 个配置'), findsWidgets);

    // Surface error when daemon rejects migration (e.g. SessionActive).
    api.migrateError = V3ApiException(
      409,
      'SessionActive',
      'stop the active session before migrating legacy data',
    );
    await tester.ensureVisible(find.byKey(const Key('v3-legacy-migrate')));
    await tester.tap(find.byKey(const Key('v3-legacy-migrate')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-legacy-confirm')));
    await tester.pumpAndSettle();
    expect(find.textContaining('SessionActive'), findsOneWidget);
  });

  testWidgets('CatalogNotEmpty without profiles asks again before replacing', (
    tester,
  ) async {
    // Overrides or rules but no profile: the first dialog cannot know.
    final api = _D4aFakeApi(active: false)..noProfiles = true;
    await _pumpD4a(
      tester,
      api,
      detector: () async => const [
        V3LegacyCandidate(dbPath: '/legacy/mimox.sqlite', legacyDataDir: ''),
      ],
    );
    await tester.tap(find.byKey(const Key('v3-nav-settings')));
    await tester.pumpAndSettle();
    await tester.ensureVisible(find.byKey(const Key('v3-legacy-migrate')));
    await tester.tap(find.byKey(const Key('v3-legacy-migrate')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-legacy-replace-warning')), findsNothing);
    await tester.tap(find.byKey(const Key('v3-legacy-confirm')));
    await tester.pumpAndSettle();

    // The daemon refused; nothing was replaced until the user confirms.
    expect(api.migrateReplace, [false]);
    expect(find.byKey(const Key('v3-legacy-replace-warning')), findsOneWidget);
    await tester.tap(find.text('取消'));
    await tester.pumpAndSettle();
    expect(api.migrateReplace, [false]);

    await tester.tap(find.byKey(const Key('v3-legacy-migrate')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-legacy-confirm')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-legacy-confirm')));
    await tester.pumpAndSettle();
    expect(api.migrateReplace, [false, false, true]);
    expect(find.textContaining('backups/pre-migration-'), findsOneWidget);
  });
}
