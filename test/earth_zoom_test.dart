import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/earth/geo_place.dart';
import 'package:mimox/ui/earth/geo_region.dart';
import 'package:mimox/ui/earth/globe.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/earth/earth_page.dart';
import 'package:mimox/earth/earth_regions.dart';
import 'package:mimox/session/policy_view.dart';

const _nodes = ['美国 洛杉矶 01', '美国 洛杉矶 02', '美国 纽约 01', '美国 02', '香港 01'];

/// A running session whose exit group selects what it is told to.
class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  var current = '香港 01';
  final submitted = <String>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': [
      'profiles.list',
      'settings.get',
      'session.inspect',
      'session.proxies',
      'session.submit',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'status': 'Active',
    'catalogEpoch': '1',
    'generation': '1',
    'active': {
      'deploymentId': 'd1',
      'profileId': '1',
      'planId': 'p1',
      'mixedPort': 43001,
    },
    'resources': {
      'core': {'requested': true, 'observed': 'on', 'owner': 'mimox'},
    },
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'primaryGroup': 'Proxy',
    }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': id,
          'name': 'Main',
          'kind': 'subscription',
          'primaryGroup': 'Proxy',
        },
        'groups': [
          {'name': 'Proxy'},
        ],
        'nodes': [
          for (var i = 0; i < _nodes.length; i++)
            {'id': '${i + 1}', 'name': _nodes[i]},
        ],
      });

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mixedPort': 43001});

  @override
  Future<LiveGroups> proxies() async => LiveGroups([
    ProxyGroup.fromJson({
      'name': 'Proxy',
      'type': 'Selector',
      'current': current,
      'options': _nodes,
    }),
  ]);

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add(command);
    if (command == 'select') current = payload.member!;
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
  void close() {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  setUp(() => L10n.english = false);

  group('node placement', () {
    final us = regionByCode['US']!;

    test('a city in the name, else the colo, else the country centre', () {
      expect(placeOf('美国 洛杉矶 01', 'US')?.codes, contains('LAX'));
      expect(placeOf('US-SJC-01 IPLC', 'US')?.codes, ['SJC']);
      expect(placeOf('New York 02', 'US')?.codes, contains('JFK'));
      // Codes and cities count only inside the node's own country.
      expect(placeOf('JP-LAX', 'JP'), isNull);
      expect(placeOf('美国 03', 'US'), isNull);
      expect(placeOfColo('NRT')?.country, 'JP');
      expect(placeOfColo('ZZZ'), isNull);
    });

    test('Washington alone names no place; the state and DC do', () {
      Place? at(String n) => placeOf(n, 'US');
      final seattle = at('Seattle')!, dc = at('Washington DC')!;
      expect(at('美国 华盛顿 01'), isNull);
      expect(at('US Washington 01'), isNull);
      expect(at('美国 华盛顿州'), same(seattle));
      expect(at('Washington State 02'), same(seattle));
      expect(at('美国 华盛顿特区'), same(dc));
      expect(at('US Washington D.C. 03'), same(dc));
      expect(dc.codes, ['DCA']);
      // Ashburn keeps its own names.
      expect(at('Virginia 01')?.codes, ['IAD']);
      expect(at('阿什本')?.codes, ['IAD']);
    });

    test('the longest name wins, and short names stay whole words', () {
      Place? at(String n, [String cc = 'US']) => placeOf(n, cc);
      expect(at('US SAN JOSE 01')?.codes, ['SJC']);
      expect(at('US-SAN-01')?.codes, ['SAN']);
      expect(at('美国 圣地亚哥')?.codes, ['SAN']);
      expect(at('智利 圣地亚哥', 'CL')?.codes, ['SCL']);
      expect(at('US-LA-02')?.codes, contains('LAX'));
      expect(at('US Atlanta 01')?.codes, ['ATL']);
      expect(at('US Lab 01'), isNull);
      expect(at('Brazil Rio 1', 'BR')?.codes, ['GIG']);
      expect(at('Brazil Riot', 'BR'), isNull);
      expect(at('US NYC 3')?.codes, contains('JFK'));
      expect(at('US Secaucus')?.codes, contains('JFK'));
      expect(at('Singapore single'), isNull);
    });

    test('a city is named in the language shown', () {
      String zh(String city, String country) =>
          cityLabel(city, country, english: false);
      expect(zh('Hong Kong', 'HK'), '香港');
      expect(zh('Singapore', 'SG'), '新加坡');
      expect(zh('Tokyo', 'JP'), '东京');
      expect(zh('Frankfurt am Main', 'DE'), '法兰克福');
      expect(zh('Draper', 'US'), '德雷珀');
      expect(zh('Zürich', 'CH'), '苏黎世');
      expect(zh('Nowhere', 'US'), 'Nowhere');
      expect(cityLabel('大阪', 'JP', english: true), 'Osaka');
      expect(cityLabel('Lyon', 'FR', english: true), 'Lyon');
      for (final MapEntry(:key, :value) in cityNames.entries) {
        expect(key, key.toLowerCase());
        expect(value, matches(RegExp(r'^[\u4e00-\u9fff]+$')), reason: key);
      }
    });

    test('the place table is consistent', () {
      final codes = <String>{};
      final names = <String>{};
      for (final p in places) {
        expect(regionByCode[p.country], isNotNull, reason: p.zh.join());
        for (final c in p.codes) {
          expect(codes.add(c), isTrue, reason: 'code $c twice');
        }
        for (final w in [...p.zh, ...p.en]) {
          expect(names.add('${p.country} $w'), isTrue, reason: '$w twice');
        }
      }
      for (final code in countryFrames.keys) {
        expect(regionByCode[code], isNotNull, reason: code);
      }
    });

    test('the zoom frames the country and widens for far nodes', () {
      expect(zoomFor(us, const []).span, countryFrames['US']!.span);
      // Honolulu is far from the middle of the US.
      expect(
        zoomFor(us, const [(lat: 21.31, lon: -157.86)]).span,
        greaterThan(countryFrames['US']!.span),
      );
    });

    test('labels drop the flag and the country name', () {
      expect(shortNodeName('🇺🇸 美国 洛杉矶 01', us), '洛杉矶 01');
      expect(shortNodeName('US-SJC-01', us), 'SJC-01');
      expect(shortNodeName('美国', us), '美国');
    });
  });

  group('zooming into a region', () {
    late _Api api;
    late AppController c;
    var navTaps = 0;

    Future<void> pumpPage(WidgetTester tester) async {
      tester.view
        ..physicalSize = const Size(1280, 900)
        ..devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      api = _Api();
      c = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
        telemetryEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.dark, space: true),
          // Beside a navigation rail, as in the desktop shell.
          home: Scaffold(
            body: Row(
              children: [
                SizedBox(
                  width: 80,
                  child: TextButton(
                    onPressed: () => navTaps++,
                    child: const Text('nav'),
                  ),
                ),
                Expanded(
                  child: EarthPage(c: c, onBack: () {}),
                ),
              ],
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
    }

    GlobeState globe(WidgetTester tester) =>
        tester.state<GlobeState>(find.byType(Globe));

    Future<void> openUs(WidgetTester tester) async {
      // The region row in the side panel.
      await tester.tap(find.text('美国').first);
      await tester.pumpAndSettle();
    }

    testWidgets('tapping a region zooms in and puts its nodes on the land', (
      tester,
    ) async {
      await pumpPage(tester);
      expect(globe(tester).nodeLabels, isEmpty);

      await openUs(tester);
      // The list is up, as before.
      expect(find.byType(BottomSheet), findsOneWidget);
      expect(find.byKey(const Key('earth-sheet-barrier')), findsOneWidget);
      // Every US node has a label; Los Angeles lies west of New York, and
      // the two Los Angeles nodes fan out instead of stacking.
      final labels = globe(tester).nodeLabels;
      expect(labels.keys, unorderedEquals(_nodes.take(4)));
      final la1 = labels['美国 洛杉矶 01']!, la2 = labels['美国 洛杉矶 02']!;
      expect(la1.center.dx, lessThan(labels['美国 纽约 01']!.center.dx));
      expect(la1.overlaps(la2), isFalse);
      // Framed above the list, inside the globe's box.
      final box = tester.getRect(find.byType(Globe));
      for (final r in labels.values) {
        expect(box.contains(r.center), isTrue);
      }
    });

    testWidgets('a label on the globe selects its node like the list', (
      tester,
    ) async {
      await pumpPage(tester);
      await openUs(tester);
      final ny = globe(tester).nodeLabels['美国 纽约 01']!;
      await tester.tapAt(ny.center);
      await tester.pumpAndSettle();
      expect(api.submitted, ['select']);
      expect(c.exitNode, '美国 纽约 01');
      // Picking closes the list and the globe zooms back out.
      expect(find.byKey(const Key('earth-sheet-barrier')), findsNothing);
      expect(find.byType(BottomSheet), findsNothing);
      expect(globe(tester).nodeLabels, isEmpty);
    });

    testWidgets('a tap outside the list and the labels closes and zooms out', (
      tester,
    ) async {
      await pumpPage(tester);
      await openUs(tester);
      // The rail beside the page: it only closes the list, as a modal
      // sheet's barrier would.
      navTaps = 0;
      // The barrier covers it, so the tap misses it on purpose.
      await tester.tap(find.text('nav'), warnIfMissed: false);
      await tester.pumpAndSettle();
      expect(navTaps, 0);
      expect(api.submitted, isEmpty);
      expect(c.exitNode, '香港 01');
      expect(find.byKey(const Key('earth-sheet-barrier')), findsNothing);
      expect(find.byType(BottomSheet), findsNothing);
      expect(globe(tester).nodeLabels, isEmpty);
    });
  });
}
