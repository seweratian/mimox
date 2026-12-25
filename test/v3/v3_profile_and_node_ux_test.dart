import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_node_detail_page.dart';
import 'package:mimox/v3/v3_profiles_page.dart';
import 'package:mimox/v3/v3_settings_page.dart';

class _UxApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  final profileUpdates = <(String, Map<String, Object?>)>[];
  final nodePatches = <(String, Map<String, Object?>?)>[];
  final deletedNodes = <String>[];
  final savedSettings = <Map<String, Object?>>[];

  Map<String, Object?>? currentPatch;

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': [
      'profile.list',
      'profile.detail',
      'profile.import',
      'profile.refresh',
      'profile.update',
      'profile.source',
      'profile.delete',
      'library.ensure',
      'library.import',
      'library.pick',
      'library.unpick',
      'library.node',
      'node.detail',
      'node.update',
      'node.export',
      'node.delete',
      'settings.get',
      'settings.set',
      'session.inspect',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': 'Idle',
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {'requested': false, 'observed': 'off'},
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  @override
  Future<List<V3Profile>> profiles() async => [
    V3Profile.fromJson({
      'id': '900',
      'name': '节点库',
      'kind': 'library',
      'nodeCount': '1',
    }),
    V3Profile.fromJson({
      'id': '42',
      'name': 'Yukihasu',
      'kind': 'subscription',
      'nodeCount': '2',
      'lastUpdatedAt': '1700000000000',
    }),
  ];

  @override
  Future<String> profileSource(String profileId) async =>
      'https://old.example.invalid/sub?token=t';

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async {
    if (profileId == '900') {
      return V3ProfileDetail.fromJson({
        'profile': {'id': '900', 'name': '节点库', 'kind': 'library'},
        'nodes': [
          {
            'id': '7',
            'ownerProfileId': '900',
            'source': 'user',
            'inLibrary': true,
            'name': 'Landing-JP',
            'type': 'vless',
            'engine': 'mihomo',
          },
          {
            'id': '8',
            'ownerProfileId': '900',
            'source': 'user',
            'inLibrary': true,
            'name': 'Relay-HK',
            'type': 'ss',
            'engine': 'mihomo',
          },
        ],
        'ownNodes': [
          {
            'id': '7',
            'ownerProfileId': '900',
            'source': 'user',
            'inLibrary': true,
            'name': 'Landing-JP',
            'type': 'vless',
            'engine': 'mihomo',
          },
          {
            'id': '8',
            'ownerProfileId': '900',
            'source': 'user',
            'inLibrary': true,
            'name': 'Relay-HK',
            'type': 'ss',
            'engine': 'mihomo',
          },
        ],
      });
    }
    return V3ProfileDetail.fromJson({
      'profile': {
        'id': '42',
        'name': 'Yukihasu',
        'kind': 'subscription',
        'urlOrigin': 'https://sub.example.invalid',
        'autoUpdate': true,
        'useProxyUpdate': false,
        'updateIntervalMin': '720',
        'hasUserAgent': false,
      },
      'nodes': [
        {
          'id': '1',
          'ownerProfileId': '42',
          'source': 'subscription',
          'inLibrary': false,
          'name': 'HK-Sub',
          'type': 'ss',
          'engine': 'mihomo',
        },
      ],
      'groups': [
        {
          'id': '1',
          'sourceProfileId': '42',
          'name': 'Manual',
          'type': 'select',
        },
      ],
    });
  }

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    profileUpdates.add((profileId, Map<String, Object?>.from(fields)));
  }

  @override
  Future<V3NodeDetail> nodeDetail(String nodeId) async =>
      V3NodeDetail.fromJson({
        'id': nodeId,
        'ownerProfileId': '900',
        'source': 'user',
        'inLibrary': true,
        'name': 'Landing-JP',
        'type': 'vless',
        'engine': 'mihomo',
        'mihomoSpec': {
          'name': 'Landing-JP',
          'type': 'vless',
          'server': 'jp.example.invalid',
          'port': 443,
          'uuid': '11111111-1111-1111-1111-111111111111',
          'tls': true,
        },
        if (currentPatch != null) 'userPatch': currentPatch,
        'supportedEngines': ['auto', 'mihomo', 'xray'],
      });

  @override
  Future<void> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    String? engine,
    bool? favorite,
    bool? hidden,
    bool? needsReview,
    ({Map<String, Object?>? value})? userPatch,
  }) async {
    if (userPatch != null) {
      currentPatch = userPatch.value;
      nodePatches.add((nodeId, userPatch.value));
    }
  }

  @override
  Future<V3NodeExport> exportNode(String nodeId) async =>
      V3NodeExport.fromJson({
        'link': 'vless://11111111-1111-1111-1111-111111111111@jp.example.invalid:443#Landing-JP',
        'yaml': '- {name: Landing-JP, type: vless}',
        'warnings': const <String>[],
      });

  @override
  Future<void> deleteNode(String nodeId) async {
    deletedNodes.add(nodeId);
  }

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mode': 'rule', 'mixedPort': 7890});

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    savedSettings.add(Map<String, Object?>.from(patch));
    return ManagedSettings({
      'mode': 'rule',
      'mixedPort': patch['mixedPort'] ?? 7890,
    });
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  testWidgets(
    'subscription card menu edits name, URL, interval, proxy update, and UA',
    (tester) async {
      final api = _UxApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(body: V3ProfilesPage(c)),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('v3-profile-menu-42')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-profile-edit-42')), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-profile-edit-42')));
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('v3-profile-edit-dialog')), findsOneWidget);
      await tester.enterText(
        find.byKey(const Key('v3-profile-edit-name')),
        'Yukihasu Pro',
      );
      await tester.enterText(
        find.byKey(const Key('v3-profile-edit-url')),
        'https://new.example.invalid/sub',
      );
      await tester.tap(find.text(tr('6 小时')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-profile-edit-proxy')));
      await tester.enterText(
        find.byKey(const Key('v3-profile-edit-ua')),
        'clash-verge/v2.0',
      );
      await tester.tap(find.byKey(const Key('v3-profile-edit-save')));
      await tester.pumpAndSettle();

      expect(api.profileUpdates, hasLength(1));
      expect(api.profileUpdates.single.$1, '42');
      expect(api.profileUpdates.single.$2, {
        'name': 'Yukihasu Pro',
        'url': 'https://new.example.invalid/sub',
        'updateIntervalMin': '360',
        'useProxyUpdate': true,
        'userAgent': 'clash-verge/v2.0',
      });
    },
  );

  testWidgets('the subscription address is shown and can be copied', (
    tester,
  ) async {
    final api = _UxApi();
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    String? copied;
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String;
        }
        return null;
      },
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: Scaffold(body: V3ProfilesPage(c)),
      ),
    );
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-profile-menu-42')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-profile-edit-42')));
    await tester.pumpAndSettle();
    expect(
      find.text('https://old.example.invalid/sub?token=t'),
      findsOneWidget,
    );
    await tester.tap(find.byKey(const Key('v3-profile-edit-url-copy')));
    await tester.pumpAndSettle();
    expect(copied, 'https://old.example.invalid/sub?token=t');
    // Left as it is, it is no change.
    await tester.tap(find.byKey(const Key('v3-profile-edit-save')));
    await tester.pumpAndSettle();
    expect(api.profileUpdates, isEmpty);
  });

  testWidgets(
    'own node row consolidates chevron and menu into a single overflow menu',
    (tester) async {
      final api = _UxApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(body: V3ProfilesPage(c)),
        ),
      );
      await tester.pumpAndSettle();

      // No separate chevron icon outside the overflow menu.
      expect(find.byIcon(Icons.chevron_right_rounded), findsNothing);
      await tester.tap(find.byKey(const Key('v3-node-menu-own-7')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-node-open-own-7')), findsOneWidget);
      expect(find.text(tr('移出节点库')), findsOneWidget);
      expect(find.text(tr('复制分享链接')), findsOneWidget);
      expect(find.text(tr('复制 YAML')), findsOneWidget);
      expect(find.text(tr('删除')), findsOneWidget);
    },
  );

  testWidgets(
    'node detail chain proxy tile opens direct target picker and saves dialer-proxy',
    (tester) async {
      final api = _UxApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: V3NodeDetailPage(c, '7'),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('v3-node-front')));
      await tester.pumpAndSettle();

      // Opens chain target sheet directly (not the full parameter builder page).
      expect(find.text(tr('选择前置节点或策略组')), findsOneWidget);
      expect(find.byKey(const Key('v3-node-fields')), findsNothing);
      await tester.tap(find.text('Relay-HK'));
      await tester.pumpAndSettle();

      expect(api.nodePatches, hasLength(1));
      expect(api.nodePatches.single.$2?['dialer-proxy'], 'Relay-HK');
      expect(find.text('Relay-HK'), findsOneWidget);
    },
  );

  testWidgets('settings page shows fixed default mixedPort 7890', (
    tester,
  ) async {
    final api = _UxApi();
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: Scaffold(body: V3SettingsPage(c, showCloseToTray: false)),
      ),
    );
    await tester.pumpAndSettle();

    expect(find.text('7890'), findsOneWidget);
  });
}
