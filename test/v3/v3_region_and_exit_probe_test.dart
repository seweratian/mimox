import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/earth/geo_region.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_earth_page.dart';
import 'package:mimox/v3/v3_node_draft.dart';
import 'package:mimox/v3/v3_node_form.dart';

import 'v3_r5b_test.dart' show app;

class _LocationTestApi implements V3Api, V3PolicyApi {
  final calls = <String>[];
  Map<String, V3NodeLocation> cached = {};
  Map<String, V3NodeLocation> geoResponses = {};
  Map<String, V3NodeLocation> exitResponses = {};
  bool isServing = false;

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'operations': [
      'compile.preview',
      'node.location',
      'session.inspect',
      'session.proxies',
      'session.submit',
    ],
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'status': isServing ? 'Active' : 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    if (isServing)
      'active': {'deploymentId': 'dep-1', 'planId': 'plan-1', 'profileId': '1'},
  });

  @override
  Future<List<V3ProxyGroup>> proxies() async => [
    V3ProxyGroup.fromJson({
      'name': 'Proxy',
      'type': 'Selector',
      'current': '🇯🇵 Japan-1',
      'options': ['🇯🇵 Japan-1', 'opaque-relay', 'unknown-2'],
    }),
  ];

  @override
  Future<V3Preview> preview(String profileId) async => V3Preview.fromJson({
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
  Future<Map<String, V3NodeLocation>> nodeLocations() async {
    calls.add('list');
    return Map<String, V3NodeLocation>.from(cached);
  }

  @override
  Future<V3NodeLocation> locateNode(
    String id, {
    bool allowDoh = false,
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async {
    calls.add(exitProbe ? 'exit:$id:$refresh' : 'geo:$id:$allowDoh');
    if (exitProbe) {
      return exitResponses[id] ??
          const V3NodeLocation(country: '', source: 'exit');
    }
    return geoResponses[id] ??
        const V3NodeLocation(country: '', source: 'geoip');
  }

  @override
  Future<String> country(String id, {bool allowDoh = false}) async =>
      (await locateNode(id, allowDoh: allowDoh)).country;

  @override
  Future<List<V3Profile>> profiles() async => [
    const V3Profile(
      id: '1',
      name: 'Main',
      kind: 'local_yaml',
      nodeCount: 3,
      primaryGroup: 'Proxy',
    ),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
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
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  Future<List<V3Snapshot>> watch(String instanceId, String after) async => [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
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
        '11': const V3NodeLocation(country: 'CN', source: 'geoip'),
      }
      ..exitResponses = {
        '11': const V3NodeLocation(
          country: 'JP',
          exitIp: '203.0.113.7',
          source: 'exit',
        ),
        '12': const V3NodeLocation(
          country: 'DE',
          exitIp: '198.51.100.8',
          source: 'exit',
        ),
      };
    final c = V3Controller(api);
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
    expect(api.calls, contains('geo:11:false'));
    expect(c.resolvedRegionOf('opaque-relay')?.code, 'CN');
    expect(c.locationOf('opaque-relay')?.isExit, isFalse);
    expect(api.calls.any((e) => e.startsWith('exit:')), isFalse);
    // Already-named Japan node is never queried automatically.
    expect(api.calls.any((e) => e.contains(':10:')), isFalse);

    // Transition to connected (serving == true) triggers Stage 2 real exit calibration.
    api.isServing = true;
    await c.refreshSession();
    await Future<void>.delayed(const Duration(milliseconds: 40));

    expect(c.resolvedRegionOf('opaque-relay')?.code, 'JP');
    expect(c.locationOf('opaque-relay')?.isExit, isTrue);
    expect(c.locationOf('opaque-relay')?.exitIp, '203.0.113.7');
    expect(c.resolvedRegionOf('unknown-2')?.code, 'DE');
  });

  testWidgets(
    'Earth locate button opens secondary sheet with unrecognized nodes first and probes exit',
    (t) async {
      final api = _LocationTestApi()
        ..isServing = true
        ..exitResponses = {
          '11': const V3NodeLocation(
            country: 'SG',
            exitIp: '203.0.113.55',
            source: 'exit',
          ),
        };
      final c = V3Controller(api);
      addTearDown(c.dispose);
      c.hello = await api.hello();
      c.profiles = await api.profiles();
      c.selectedProfileId = '1';
      c.sessionSnapshot = await api.inspect();
      c.proxyGroups = await api.proxies();

      t.view.physicalSize = const Size(420, 820);
      t.view.devicePixelRatio = 1.0;
      addTearDown(t.view.resetPhysicalSize);
      addTearDown(t.view.resetDevicePixelRatio);
      await t.pumpWidget(
        app(
          Scaffold(
            body: V3EarthPage(c: c, onBack: () {}),
          ),
        ),
      );
      await t.pump();

      // Open secondary exit-probe sheet via Earth locate button.
      await t.tap(find.byKey(const Key('v3-earth-locate')));
      await t.pumpAndSettle();

      expect(find.text('真实落地地区检测'), findsOneWidget);
      final unknownPos = t.getTopLeft(
        find.byKey(const Key('v3-exit-probe-node-opaque-relay')),
      );
      final knownPos = t.getTopLeft(
        find.byKey(const Key('v3-exit-probe-node-🇯🇵 Japan-1')),
      );
      expect(unknownPos.dy, lessThan(knownPos.dy));

      // Tap unrecognized node to probe real exit location.
      await t.tap(find.byKey(const Key('v3-exit-probe-node-opaque-relay')));
      await t.pumpAndSettle();

      expect(c.resolvedRegionOf('opaque-relay')?.code, 'SG');
      expect(c.locationOf('opaque-relay')?.exitIp, '203.0.113.55');
      await t.ensureVisible(
        find.byKey(const Key('v3-exit-probe-node-opaque-relay')),
      );
      await t.pump();
      expect(find.textContaining('203.0.113.55'), findsWidgets);
    },
  );

  testWidgets(
    'Node builder country selector sits before name input and replaces flags cleanly',
    (t) async {
      final draft = V3NodeDraft();
      var gen = 0;

      await t.pumpWidget(
        app(
          StatefulBuilder(
            builder: (context, setState) => Scaffold(
              body: SingleChildScrollView(
                child: V3NodeFields(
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

      final pickerFinder = find.byKey(const Key('v3-node-country-picker'));
      final nameFinder = find.byKey(
        ValueKey('v3-node-field-name-${draft.proto.name}-$gen'),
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
      expect(find.byKey(const Key('v3-country-picker-sheet')), findsOneWidget);
      await t.tap(find.byKey(const Key('v3-country-pick-JP')));
      await t.pumpAndSettle();
      expect(draft.name, '🇯🇵 日本');

      // Type custom name, then pick Myanmar -> prepends Myanmar flag cleanly.
      draft.name = 'my-relay';
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.scrollUntilVisible(
        find.byKey(const Key('v3-country-pick-MM')),
        120,
        scrollable: find
            .descendant(
              of: find.byKey(const Key('v3-country-picker-sheet')),
              matching: find.byType(Scrollable),
            )
            .last,
      );
      await t.tap(find.byKey(const Key('v3-country-pick-MM')));
      await t.pumpAndSettle();
      expect(draft.name, '🇲🇲 my-relay');

      // Switch to Germany -> replaces Myanmar flag without stacking flags.
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('v3-country-pick-DE')));
      await t.pumpAndSettle();
      expect(draft.name, '🇩🇪 my-relay');

      // Clear flag -> preserves custom name cleanly.
      await t.tap(pickerFinder);
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('v3-country-pick-clear')));
      await t.pumpAndSettle();
      expect(draft.name, 'my-relay');
    },
  );
}
