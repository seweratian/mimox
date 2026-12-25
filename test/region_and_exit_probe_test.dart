import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/earth/geo_region.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/earth/earth_page.dart';
import 'package:mimox/session/exit_batch.dart';
import 'package:mimox/nodes/node_draft.dart';
import 'package:mimox/nodes/node_form.dart';
import 'package:mimox/nodes/node_place.dart';

import 'package:mimox/earth/earth_regions.dart';

import 'advanced_settings_test.dart' show app;

class _LocationTestApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final calls = <String>[];
  Map<String, NodeLocation> cached = {};
  Map<String, NodeLocation> geoResponses = {};
  Map<String, NodeLocation> exitResponses = {};

  /// Nodes whose probe fails.
  Set<String> unreachable = {};

  /// Other profiles' nodes by name; each is one node in one group.
  Map<String, (String, String)> others = {};

  /// When set, the next GeoIP lookup waits on it.
  Completer<void>? geoGate;
  bool isServing = false;

  /// When set, each exit probe waits on a gate of its own.
  bool holdExit = false;
  final exitGates = <Completer<void>>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'operations': [
      'compile.preview',
      'node.location',
      'session.inspect',
      'session.proxies',
      'session.submit',
    ],
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'status': isServing ? 'Active' : 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    if (isServing)
      'active': {'deploymentId': 'dep-1', 'planId': 'plan-1', 'profileId': '1'},
  });

  @override
  Future<LiveGroups> proxies() async => LiveGroups([
    ProxyGroup.fromJson({
      'name': 'Proxy',
      'type': 'Selector',
      'current': '🇯🇵 Japan-1',
      'options': ['🇯🇵 Japan-1', 'opaque-relay', 'unknown-2'],
    }),
  ]);

  @override
  Future<CompilePreview> preview(String profileId) async {
    final other = others[profileId];
    if (other == null) return _main(profileId);
    return CompilePreview.fromJson({
      'profileId': profileId,
      'planId': 'plan-$profileId',
      'catalogEpoch': '1',
      'nodes': [
        {'id': other.$1, 'name': other.$2},
      ],
      'policyGroups': [],
      'groups': [],
    });
  }

  CompilePreview _main(String profileId) => CompilePreview.fromJson({
    'profileId': profileId,
    'planId': 'plan-1',
    'catalogEpoch': '1',
    'primary': 'Proxy',
    'primaryGroup': 'Proxy',
    'primaryGroupStatus': 'bound',
    'nodes': [
      {'id': '10', 'name': '🇯🇵 Japan-1'},
      {'id': '11', 'name': 'opaque-relay'},
      {'id': '12', 'name': 'unknown-2'},
    ],
    'policyGroups': [
      {
        'name': 'Proxy',
        'type': 'Selector',
        'current': '🇯🇵 Japan-1',
        'options': ['🇯🇵 Japan-1', 'opaque-relay', 'unknown-2'],
      },
    ],
    'groups': ['Proxy'],
  });

  @override
  Future<Map<String, NodeLocation>> nodeLocations() async {
    calls.add('list');
    return Map<String, NodeLocation>.from(cached);
  }

  final places = <String, NodePlace>{};

  @override
  Future<void> setNodePlace(String id, NodePlace? place) async =>
      place == null ? places.remove(id) : places[id] = place;

  @override
  Future<NodeLocation> locateNode(
    String id, {
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async {
    calls.add(exitProbe ? 'exit:$id:$refresh' : 'geo:$id');
    if (exitProbe && holdExit) {
      final gate = Completer<void>();
      exitGates.add(gate);
      await gate.future;
    }
    if (!exitProbe && geoGate != null) {
      final gate = geoGate!;
      geoGate = null;
      await gate.future;
    }
    if (exitProbe) {
      if (unreachable.contains(id)) {
        throw ApiException(502, 'ExitProbeFailed', '');
      }
      return exitResponses[id] ??
          const NodeLocation(country: '', source: 'exit');
    }
    return geoResponses[id] ?? const NodeLocation(country: '', source: 'geoip');
  }

  @override
  Future<List<Profile>> profiles() async => [
    const Profile(
      id: '1',
      name: 'Main',
      kind: 'local_yaml',
      nodeCount: 3,
      primaryGroup: 'Proxy',
    ),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Main',
          'kind': 'local_yaml',
          'nodeCount': '3',
          'urlOrigin': '',
          'lastError': '',
          'primaryGroup': 'Proxy',
        },
        'nodes': [],
        'ownNodes': [],
        'groups': [],
        'overrides': [],
        'additions': [],
        'borrow': [],
      });

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({
    'mode': 'rule',
    'nodePlaces': {
      for (final e in places.entries)
        e.key: Map<String, dynamic>.of(e.value.toJson()),
    },
  });

  @override
  Future<List<SessionSnapshot>> watch(String instanceId, String after) async =>
      [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  test('a new GeoIP lookup is answered without a time', () {
    final loc = NodeLocation.fromJson({
      'nodeId': '10',
      'country': '',
      'source': 'geoip',
      'ipFamily': 'v4',
    });
    expect((loc.source, loc.checkedAt), ('geoip', null));
  });

  test('country picker ordering follows regional major countries first and covers all regions', () {
    final codes = [for (final r in orderedPickerRegions) r.code];
    expect(codes.take(18).toList(), [
      'JP',
      'KR',
      'TW',
      'HK',
      'SG',
      'US',
      'CA',
      'DE',
      'GB',
      'FR',
      'IT',
      'RU',
      'AU',
      'TR',
      'NG',
      'TH',
      'MM',
      'MY',
    ]);
    expect(codes.toSet().length, codes.length);
    expect(codes.toSet(), {for (final r in regions) r.code});
    expect(flagOf('MM'), '🇲🇲');
    expect(regionOf('🇲🇲 仰光')?.code, 'MM');
    expect(stripLeadingFlag('🇯🇵 my-node'), 'my-node');
  });

  test('two-stage auto recognition: offline MMDB first, then real exit calibration on connect', () async {
    final api = _LocationTestApi()
      ..geoResponses = {
        '11': const NodeLocation(country: 'CN', source: 'geoip'),
      }
      ..exitResponses = {
        '11': const NodeLocation(
          country: 'JP',
          exitIp: '203.0.113.7',
          source: 'exit',
        ),
        '12': const NodeLocation(
          country: 'DE',
          exitIp: '198.51.100.8',
          source: 'exit',
        ),
      };
    final c = AppController(api);
    addTearDown(c.dispose);
    c.hello = await api.hello();
    c.profiles = await api.profiles();
    c.selectedProfileId = '1';
    c.sessionSnapshot = await api.inspect();

    // Selecting profile triggers preview + Stage 1 offline GeoIP only (not connected yet).
    await c.selectProfile('1');
    await Future<void>.delayed(const Duration(milliseconds: 30));

    expect(c.lastError, isNull);
    expect(c.policy?.nodeIds, isNotEmpty);
    expect(api.calls, contains('geo:11'));
    expect(c.locations.regionOfNode('opaque-relay')?.code, 'CN');
    expect(c.locations.of('opaque-relay')?.isExit, isFalse);
    expect(api.calls.any((e) => e.startsWith('exit:')), isFalse);
    // Already-named Japan node is never queried automatically.
    expect(api.calls.any((e) => e.contains(':10:')), isFalse);

    // Transition to connected (serving == true) triggers Stage 2 real exit calibration.
    api.isServing = true;
    await c.refreshSession();
    await Future<void>.delayed(const Duration(milliseconds: 40));

    expect(c.locations.regionOfNode('opaque-relay')?.code, 'JP');
    expect(c.locations.of('opaque-relay')?.isExit, isTrue);
    expect(c.locations.of('opaque-relay')?.exitIp, '203.0.113.7');
    expect(c.locations.regionOfNode('unknown-2')?.code, 'DE');
  });

  testWidgets(
    'Earth locate button opens secondary sheet with unrecognized nodes first and probes exit',
    (t) async {
      final api = _LocationTestApi()
        ..isServing = true
        ..exitResponses = {
          '11': const NodeLocation(
            country: 'SG',
            exitIp: '203.0.113.55',
            source: 'exit',
          ),
        };
      final c = AppController(api);
      addTearDown(c.dispose);
      c.hello = await api.hello();
      c.profiles = await api.profiles();
      c.selectedProfileId = '1';
      c.sessionSnapshot = await api.inspect();
      c.liveGroups = await api.proxies();

      t.view.physicalSize = const Size(420, 820);
      t.view.devicePixelRatio = 1.0;
      addTearDown(t.view.resetPhysicalSize);
      addTearDown(t.view.resetDevicePixelRatio);
      await t.pumpWidget(
        app(
          Scaffold(
            body: EarthPage(c: c, onBack: () {}),
          ),
        ),
      );
      await t.pump();

      // Open secondary exit-probe sheet via Earth locate button.
      await t.tap(find.byKey(const Key('earth-locate')));
      await t.pumpAndSettle();

      expect(find.text('真实落地地区检测'), findsOneWidget);
      final unknownPos = t.getTopLeft(
        find.byKey(const Key('exit-probe-node-opaque-relay')),
      );
      final knownPos = t.getTopLeft(
        find.byKey(const Key('exit-probe-node-🇯🇵 Japan-1')),
      );
      expect(unknownPos.dy, lessThan(knownPos.dy));

      // Tap unrecognized node to probe real exit location.
      await t.tap(find.byKey(const Key('exit-probe-node-opaque-relay')));
      await t.pumpAndSettle();

      expect(c.locations.regionOfNode('opaque-relay')?.code, 'SG');
      expect(c.locations.of('opaque-relay')?.exitIp, '203.0.113.55');
      await t.ensureVisible(
        find.byKey(const Key('exit-probe-node-opaque-relay')),
      );
      await t.pump();
      expect(find.textContaining('203.0.113.55'), findsWidgets);
    },
  );

  test(
    'batch probe scopes pick their nodes; refresh off skips exit results',
    () {
      const exit = NodeLocation(country: 'US', source: 'exit');
      const exitFra = NodeLocation(country: 'DE', source: 'exit', colo: 'FRA');
      const exitBerlin = NodeLocation(
        country: 'DE',
        source: 'exit',
        colo: 'FRA',
        city: 'Berlin',
        lat: 52.5,
        lon: 13.4,
      );
      const geo = NodeLocation(country: 'US', source: 'geoip');
      final region = <String, Region?>{
        'relay-a': null,
        'relay-b': null,
        '美国 洛杉矶 01': regionByCode['US'],
        '美国 01': regionByCode['US'],
        '美国 02': regionByCode['US'],
        '德国 01': regionByCode['DE'],
        '德国 02': regionByCode['DE'],
        '德国 03': regionByCode['DE'],
      };
      final location = <String, NodeLocation>{
        'relay-b': exit, // probed, nothing better than the name
        '美国 02': geo,
        '美国 01': exit, // exit result without a colo
        '德国 01': exitFra,
        '德国 02': exitBerlin,
      };
      List<String> pick(ExitProbeScope s, {bool refresh = false}) =>
          exitProbeTargets(
            region.keys.toList(),
            s,
            refresh: refresh,
            regionOf: (n) => region[n],
            locationOf: (n) => location[n],
            isPlaced: (n) => n == '德国 03',
          );

      expect(pick(ExitProbeScope.unrecognized), ['relay-a']);
      expect(pick(ExitProbeScope.unrecognized, refresh: true), [
        'relay-a',
        'relay-b',
      ]);
      // Only a city of the exit IP or a place set by hand counts: a name or
      // a colo is a guess.
      expect(pick(ExitProbeScope.missingCity), [
        '美国 洛杉矶 01',
        '美国 01',
        '美国 02',
        '德国 01',
      ]);
      expect(pick(ExitProbeScope.all), [
        'relay-a',
        '美国 洛杉矶 01',
        '美国 02',
        '德国 03',
      ]);
      expect(pick(ExitProbeScope.all, refresh: true), region.keys.toList());

      // A stale exit result is probed again without asking for a refresh.
      location['德国 01'] = const NodeLocation(
        country: 'DE',
        source: 'exit',
        colo: 'FRA',
        stale: true,
      );
      expect(pick(ExitProbeScope.all), contains('德国 01'));
    },
  );

  test('stopping a batch probe starts no new probe', () async {
    final api = _LocationTestApi()
      ..isServing = true
      ..holdExit = true;
    final c = AppController(api);
    addTearDown(c.dispose);
    c.hello = await api.hello();
    c.profiles = await api.profiles();
    c.selectedProfileId = '1';
    c.sessionSnapshot = await api.inspect();

    final run = c.locations.probeExits([
      '🇯🇵 Japan-1',
      'opaque-relay',
      'unknown-2',
    ]);
    await pumpEventQueue();
    expect(api.exitGates, hasLength(2)); // two at a time
    expect(c.locations.batch?.total, 3);

    c.locations.stopBatch();
    for (final g in api.exitGates) {
      g.complete();
    }
    final done = await run;
    expect(api.calls.where((e) => e.startsWith('exit:')), hasLength(2));
    expect((done?.done, done?.stopped), (2, true));
    expect(c.locations.batch, isNull);
  });

  group('locations belong to a node, not to its name', () {
    late _LocationTestApi api;
    late AppController c;
    setUp(() async {
      api = _LocationTestApi()..others = {'2': ('21', 'opaque-relay')};
      c = AppController(api);
      c.hello = await api.hello();
      c.profiles = await api.profiles();
      c.sessionSnapshot = await api.inspect();
    });
    tearDown(() => c.dispose());

    test('another profile with the same name starts without one', () async {
      api.geoResponses = {
        '11': const NodeLocation(country: 'US', source: 'geoip'),
      };
      await c.selectProfile('1');
      await pumpEventQueue();
      expect(c.locations.of('opaque-relay')?.country, 'US');

      await c.selectProfile('2');
      await pumpEventQueue();
      expect(c.locations.of('opaque-relay')?.country, isNull);
      expect(api.calls, contains('geo:21'));
    });

    test('a probe that ends after a switch stays with its node', () async {
      api
        ..holdExit = true
        ..exitResponses = {
          '11': const NodeLocation(country: 'JP', source: 'exit'),
        };
      await c.selectProfile('1');
      await pumpEventQueue();
      final run = c.locations.probeExits(['opaque-relay']);
      await pumpEventQueue();
      expect(c.locations.isProbing('opaque-relay'), isTrue);

      await c.selectProfile('2');
      expect(c.locations.isProbing('opaque-relay'), isFalse);
      api.exitGates.single.complete();
      expect((await run)?.found, 1);
      expect(c.locations.of('opaque-relay')?.country, isNull);
    });

    test('a switch during the automatic lookup still looks up', () async {
      final gate = api.geoGate = Completer<void>();
      await c.selectProfile('1');
      await pumpEventQueue();
      await c.selectProfile('2');
      await pumpEventQueue();
      expect(api.calls, isNot(contains('geo:21')));
      gate.complete();
      await pumpEventQueue();
      expect(api.calls, contains('geo:21'));
    });

    test('a result the daemon dropped goes away', () async {
      api.cached = {'11': const NodeLocation(country: 'JP', source: 'exit')};
      await c.selectProfile('1');
      await pumpEventQueue();
      expect(c.locations.of('opaque-relay')?.country, 'JP');
      api.cached = {};
      await c.selectProfile('1');
      await pumpEventQueue();
      expect(c.locations.of('opaque-relay')?.country, isNull);
    });

    test('a batch counts what failed', () async {
      api
        ..unreachable = {'11'}
        ..exitResponses = {
          '10': const NodeLocation(country: 'JP', source: 'exit'),
        };
      await c.selectProfile('1');
      await pumpEventQueue();
      final done = await c.locations.probeExits([
        '🇯🇵 Japan-1',
        'opaque-relay',
        'unknown-2',
      ]);
      expect(exitBatchSummary(done!), '已识别落地 1/3 个节点，2 个检测失败');
    });
  });

  test(
    'the city: by hand, else of the exit IP, else named, else the colo',
    () async {
      final api = _LocationTestApi();
      final c = AppController(api);
      addTearDown(c.dispose);
      c.hello = await api.hello();
      c.profiles = await api.profiles();
      await c.selectProfile('1');
      await pumpEventQueue();
      const node = 'opaque-relay';
      Future<(String, String)?> city(
        NodeLocation exit, {
        String name = node,
      }) async {
        api.cached = {'10': exit, '11': exit};
        await c.selectProfile('1');
        await pumpEventQueue();
        final at = nodeCity(c, name, c.locations.regionOfNode(name)!);
        return at == null ? null : (at.city, at.basis);
      }

      const tokyo = NodeLocation(
        country: 'JP',
        source: 'exit',
        checkedAt: 1,
        colo: 'KIX',
        city: 'Tokyo',
        lat: 35.69,
        lon: 139.69,
      );
      expect(await city(tokyo), ('东京', '城市按出口 IP 定位'));
      expect(
        await city(
          const NodeLocation(country: 'JP', source: 'exit', checkedAt: 2),
        ),
        isNull,
      );
      expect(
        (await city(
          const NodeLocation(
            country: 'JP',
            source: 'exit',
            checkedAt: 3,
            colo: 'KIX',
          ),
        ))?.$2,
        '城市按 Cloudflare 机房估算',
      );
      // A city the table does not have keeps its own name.
      expect(
        await city(
          const NodeLocation(
            country: 'JP',
            source: 'exit',
            checkedAt: 4,
            city: 'Nagano',
            lat: 36.65,
            lon: 138.18,
          ),
        ),
        ('Nagano', '城市按出口 IP 定位'),
      );

      await c.locations.setPlace(
        node,
        const NodePlace('US', city: 'Boise', lat: 43.6, lon: -116.2),
      );
      expect(await city(tokyo), ('Boise', '手动设置'));
      // Only a country: its centre, whatever the probe saw.
      await c.locations.setPlace(node, const NodePlace('JP'));
      expect(await city(tokyo), isNull);
      await c.locations.setPlace(node, null);
      expect(await city(tokyo), ('东京', '城市按出口 IP 定位'));
    },
  );

  testWidgets('a place is set by hand and given back', (t) async {
    final api = _LocationTestApi();
    final c = AppController(api);
    addTearDown(c.dispose);
    c.hello = await api.hello();
    c.profiles = await api.profiles();
    await c.selectProfile('1');
    await t.pumpAndSettle();
    await t.pumpWidget(
      app(
        Scaffold(
          body: Builder(
            builder: (context) => TextButton(
              onPressed: () => showNodePlaceDialog(context, c, '🇯🇵 Japan-1'),
              child: const Text('open'),
            ),
          ),
        ),
      ),
    );
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('place-auto')), findsNothing);
    await t.tap(find.byKey(const Key('place-city-JP')));
    await t.pumpAndSettle();
    await t.tap(find.text('其他城市…').last);
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('place-name')), '长野');
    await t.enterText(find.byKey(const Key('place-lat')), '136');
    await t.enterText(find.byKey(const Key('place-lon')), '138.18');
    await t.pump();
    final save = find.byKey(const Key('place-save'));
    expect(t.widget<FilledButton>(save).onPressed, isNull);
    await t.enterText(find.byKey(const Key('place-lat')), '36.65');
    await t.pump();
    await t.tap(save);
    await t.pumpAndSettle();
    expect(api.places['10']?.toJson(), {
      'country': 'JP',
      'city': '长野',
      'lat': 36.65,
      'lon': 138.18,
    });

    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('place-auto')));
    await t.pumpAndSettle();
    expect(api.places, isEmpty);
  });

  testWidgets('batch probe dialog counts the scope, then probes it', (t) async {
    final api = _LocationTestApi()..isServing = true;
    final c = AppController(api);
    addTearDown(c.dispose);
    c.hello = await api.hello();
    c.profiles = await api.profiles();
    c.selectedProfileId = '1';
    c.sessionSnapshot = await api.inspect();
    c.liveGroups = await api.proxies();

    t.view.physicalSize = const Size(420, 820);
    t.view.devicePixelRatio = 1.0;
    addTearDown(t.view.resetPhysicalSize);
    addTearDown(t.view.resetDevicePixelRatio);
    await t.pumpWidget(
      app(
        Scaffold(
          body: EarthPage(c: c, onBack: () {}),
        ),
      ),
    );
    await t.pump();
    await t.tap(find.byKey(const Key('earth-locate')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('exit-probe-batch')));
    await t.pumpAndSettle();

    String estimate() =>
        t.widget<Text>(find.byKey(const Key('exit-probe-estimate'))).data!;
    expect(estimate(), startsWith('2 个节点，最多约 10 秒'));
    await t.tap(find.byKey(const Key('exit-probe-scope-all')));
    await t.pump();
    expect(estimate(), startsWith('3 个节点，最多约 20 秒'));
    await t.tap(find.byKey(const Key('exit-probe-scope-unrecognized')));
    await t.pump();

    await t.tap(find.byKey(const Key('exit-probe-start')));
    await t.pumpAndSettle();
    expect(api.calls.where((e) => e.startsWith('exit:')).toSet(), {
      'exit:11:false',
      'exit:12:false',
    });
    expect(find.byKey(const Key('exit-probe-batch')), findsOneWidget);
  });

  testWidgets(
    'Node builder country selector sits before name input and replaces flags cleanly',
    (t) async {
      final draft = NodeDraft();
      var gen = 0;

      await t.pumpWidget(
        app(
          StatefulBuilder(
            builder: (context, setState) => Scaffold(
              body: SingleChildScrollView(
                child: NodeFields(
                  d: draft,
                  gen: gen,
                  onChange: (fn) => setState(fn),
                  onFill: (fn) => setState(() {
                    fn();
                    gen++;
                  }),
                ),
              ),
            ),
          ),
        ),
      );

      final pickerFinder = find.byKey(const Key('node-country-picker'));
      final nameFinder = find.byKey(
        ValueKey('node-field-name-${draft.proto.name}-$gen'),
      );
      expect(pickerFinder, findsOneWidget);
      expect(nameFinder, findsOneWidget);
      expect(
        t.getTopLeft(pickerFinder).dx,
        lessThan(t.getTopLeft(nameFinder).dx),
      );

      // Pick Japan on an empty name -> fills flag + default country name.
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      expect(find.byKey(const Key('country-picker-sheet')), findsOneWidget);
      await t.tap(find.byKey(const Key('country-pick-JP')));
      await t.pumpAndSettle();
      expect(draft.name, '🇯🇵 日本');

      // Type custom name, then pick Myanmar -> prepends Myanmar flag cleanly.
      draft.name = 'my-relay';
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.scrollUntilVisible(
        find.byKey(const Key('country-pick-MM')),
        120,
        scrollable: find
            .descendant(
              of: find.byKey(const Key('country-picker-sheet')),
              matching: find.byType(Scrollable),
            )
            .last,
      );
      await t.tap(find.byKey(const Key('country-pick-MM')));
      await t.pumpAndSettle();
      expect(draft.name, '🇲🇲 my-relay');

      // Switch to Germany -> replaces Myanmar flag without stacking flags.
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('country-pick-DE')));
      await t.pumpAndSettle();
      expect(draft.name, '🇩🇪 my-relay');

      // Clear flag -> preserves custom name cleanly.
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('country-pick-clear')));
      await t.pumpAndSettle();
      expect(draft.name, 'my-relay');
    },
  );
}
