import 'dart:async';

// The subscription import dialog (settings saved after the import, an
// optional exit probe) and the exit probe after a share-link import.

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/exit_batch.dart';
import 'package:mimox/importing/incoming_import.dart';
import 'package:mimox/importing/subscription_import.dart';

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final imports = <(String?, String?, String?)>[];
  final updates = <Map<String, Object?>>[];
  final probes = <(String, String?)>[];
  final ownTexts = <String>[];
  final profileIds = <String>['1'];
  var failUpdate = false;
  var ownIds = <String>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'operations': [
      'compile.preview',
      'node.location',
      'library.import',
      'profile.import',
    ],
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'status': 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
  });

  /// How many of the next profile lists fail to arrive.
  var failLists = 0;

  @override
  Future<List<Profile>> profiles() async {
    if (failLists > 0) {
      failLists--;
      throw ApiException(0, 'Transport', 'lost');
    }
    return [
      for (final id in profileIds)
        Profile(id: id, name: 'P$id', kind: 'subscription', nodeCount: 3),
    ];
  }

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'P$profileId',
          'kind': 'subscription',
          'nodeCount': '3',
          'urlOrigin': '',
          'lastError': '',
        },
        'nodes': [],
        'ownNodes': [],
        'groups': [],
        'overrides': [],
        'additions': [],
        'borrow': [],
      });

  /// Holds back the import until it completes.
  Completer<void>? importing;

  @override
  Future<Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async {
    imports.add((url, name, userAgent));
    await importing?.future;
    profileIds.add('2');
    return const Profile(id: '2', name: 'P2', kind: 'subscription');
  }

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    if (failUpdate) throw ApiException(500, 'Internal', 'boom');
    updates.add(fields);
  }

  @override
  Future<CompilePreview> preview(String profileId) async =>
      CompilePreview.fromJson({
        'profileId': profileId,
        'planId': 'plan-$profileId',
        'catalogEpoch': '1',
        'primary': 'Proxy',
        'primaryGroup': 'Proxy',
        'primaryGroupStatus': 'bound',
        'nodes': [
          {'id': '${profileId}1', 'name': '🇯🇵 Japan-1'},
          {'id': '${profileId}2', 'name': 'relay-a'},
          {'id': '${profileId}3', 'name': 'relay-b'},
        ],
        'policyGroups': [],
        'groups': ['Proxy'],
      });

  @override
  Future<Map<String, NodeLocation>> nodeLocations() async => {};

  @override
  Future<NodeLocation> locateNode(
    String id, {
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async {
    if (exitProbe) probes.add((id, profileId));
    return const NodeLocation(country: 'SG', source: 'exit');
  }

  @override
  Future<OwnImport> importOwnNodes(String content, ImportTarget target) async {
    ownTexts.add(content);
    return OwnImport.fromJson({
      'libraryId': '900',
      'nodeIds': ownIds,
      'warnings': <String>[],
    });
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Future<AppController> _controller(_Api api) async {
  final c = AppController(api);
  c.hello = await api.hello();
  c.profiles = await api.profiles();
  c.sessionSnapshot = await api.inspect();
  return c;
}

Future<void> _pump(WidgetTester t, void Function(BuildContext) go) async {
  t.view.physicalSize = const Size(900, 1400);
  t.view.devicePixelRatio = 1.0;
  addTearDown(t.view.resetPhysicalSize);
  addTearDown(t.view.resetDevicePixelRatio);
  await t.pumpWidget(
    MaterialApp(
      home: Scaffold(
        body: Builder(
          builder: (context) => TextButton(
            key: const Key('go'),
            onPressed: () => go(context),
            child: const Text('go'),
          ),
        ),
      ),
    ),
  );
  await t.tap(find.byKey(const Key('go')));
  await t.pumpAndSettle();
}

void main() {
  test('only settings that differ from an import are patched', () {
    SubscriptionImport o({
      bool auto = true,
      int? interval,
      bool proxy = false,
    }) => (
      url: 'https://sub.example/x',
      name: null,
      userAgent: null,
      autoUpdate: auto,
      intervalMin: interval,
      useProxy: proxy,
      probe: null,
    );
    expect(importSettingsPatch(o()), isEmpty);
    expect(importSettingsPatch(o(interval: 360, proxy: true)), {
      'updateIntervalMin': '360',
      'useProxyUpdate': true,
    });
    // Without auto update an interval means nothing.
    expect(importSettingsPatch(o(auto: false, interval: 360)), {
      'autoUpdate': false,
    });
  });

  testWidgets('the import dialog imports, then saves only what changed', (
    t,
  ) async {
    final api = _Api();
    final c = await _controller(api);
    addTearDown(c.dispose);
    await _pump(
      t,
      (ctx) => importSubscription(ctx, c, url: 'https://sub.example/x'),
    );
    expect(find.byType(AlertDialog), findsOneWidget);
    await t.enterText(find.byKey(const Key('sub-import-name')), 'Mine');
    await t.enterText(find.byKey(const Key('sub-import-ua')), 'v2rayN/7');
    await t.tap(find.text('6 小时'));
    await t.tap(find.byKey(const Key('sub-import-proxy')));
    await t.pump();
    await t.tap(find.byKey(const Key('sub-import-ok')));
    await t.pumpAndSettle();

    expect(api.imports, [('https://sub.example/x', 'Mine', 'v2rayN/7')]);
    expect(api.updates, [
      {'updateIntervalMin': '360', 'useProxyUpdate': true},
    ]);
    expect(api.probes, isEmpty);
  });

  testWidgets('an import whose reading back fails keeps its settings', (
    t,
  ) async {
    final api = _Api();
    final c = await _controller(api);
    addTearDown(c.dispose);
    await _pump(
      t,
      (ctx) => importSubscription(ctx, c, url: 'https://sub.example/x'),
    );
    api.failLists = 1;
    await t.tap(find.byKey(const Key('sub-import-auto')));
    await t.pump();
    await t.tap(find.byKey(const Key('sub-import-ok')));
    await t.pumpAndSettle();

    expect(api.imports, hasLength(1));
    expect(api.updates, [
      {'autoUpdate': false},
    ]);
    expect((c.lastError, c.selectedProfileId), (null, '2'));
  });

  testWidgets('a failed settings save keeps the subscription and says so', (
    t,
  ) async {
    final api = _Api()..failUpdate = true;
    final c = await _controller(api);
    addTearDown(c.dispose);
    await _pump(
      t,
      (ctx) => importSubscription(ctx, c, url: 'https://sub.example/x'),
    );
    await t.tap(find.byKey(const Key('sub-import-auto')));
    await t.pump();
    await t.tap(find.byKey(const Key('sub-import-ok')));
    await t.pumpAndSettle();

    expect(find.byKey(const Key('sub-import-settings-failed')), findsOneWidget);
    expect(c.profiles.map((p) => p.id), contains('2'));
    expect(c.selectedProfileId, '2');
    expect(c.lastError, isNull);
  });

  for (final fails in [false, true]) {
    testWidgets('settings survive the page the import started on '
        '(save fails: $fails)', (t) async {
      final api = _Api()
        ..failUpdate = fails
        ..importing = Completer();
      final c = await _controller(api);
      addTearDown(c.dispose);
      final open = ValueNotifier(true);
      addTearDown(open.dispose);
      await t.pumpWidget(
        MaterialApp(
          home: ValueListenableBuilder(
            valueListenable: open,
            builder: (_, shown, _) => !shown
                ? const SizedBox()
                : Builder(
                    builder: (context) => TextButton(
                      onPressed: () => importSubscription(
                        context,
                        c,
                        url: 'https://sub.example/x',
                      ),
                      child: const Text('go'),
                    ),
                  ),
          ),
        ),
      );
      await t.tap(find.text('go'));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('sub-import-auto')));
      await t.pump();
      await t.tap(find.byKey(const Key('sub-import-ok')));
      await t.pumpAndSettle();
      open.value = false;
      await t.pumpAndSettle();
      api.importing!.complete();
      await t.pumpAndSettle();
      expect(api.updates, [
        if (!fails) {'autoUpdate': false},
      ]);
      expect(
        find.byKey(const Key('sub-import-settings-failed')),
        fails ? findsOneWidget : findsNothing,
      );
    });
  }

  testWidgets('the probe switch probes the chosen scope of the import', (
    t,
  ) async {
    final api = _Api();
    final c = await _controller(api);
    addTearDown(c.dispose);
    await _pump(
      t,
      (ctx) => importSubscription(ctx, c, url: 'https://sub.example/x'),
    );
    expect(find.byKey(const Key('exit-probe-scope-all')), findsNothing);
    await t.tap(find.byKey(const Key('sub-import-probe')));
    await t.pump();
    await t.tap(find.byKey(const Key('sub-import-ok')));
    await t.pumpAndSettle();
    // 未识别节点 by default: the two relays, through the new profile.
    expect(api.probes, [('22', '2'), ('23', '2')]);
    expect(find.text('已识别落地 2/2 个节点'), findsOneWidget);

    api.probes.clear();
    await t.tap(find.byKey(const Key('go')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('sub-import-probe')));
    await t.pump();
    await t.tap(find.byKey(const Key('exit-probe-scope-all')));
    await t.pump();
    await t.tap(find.byKey(const Key('sub-import-ok')));
    await t.pumpAndSettle();
    expect(api.probes.map((p) => p.$1), ['21', '22', '23']);
  });

  testWidgets('a link import probes up to ten new nodes, and asks above', (
    t,
  ) async {
    final api = _Api()..ownIds = [for (var i = 1; i <= 10; i++) '$i'];
    final c = await _controller(api);
    addTearDown(c.dispose);
    await _pump(
      t,
      (ctx) => importOwnNodesWithFeedback(ctx, c, 'ss://x', pick: false),
    );
    expect(api.probes, [for (var i = 1; i <= 10; i++) ('$i', '900')]);

    api
      ..probes.clear()
      ..ownIds = [for (var i = 1; i <= autoProbeLimit + 1; i++) '$i'];
    await t.tap(find.byKey(const Key('go')));
    await t.pumpAndSettle();
    expect(api.probes, isEmpty);
    expect(find.byKey(const Key('import-probe-offer')), findsOneWidget);
    await t.tap(find.byKey(const Key('import-probe-start')));
    await t.pumpAndSettle();
    expect(api.probes, hasLength(autoProbeLimit + 1));
  });
}
