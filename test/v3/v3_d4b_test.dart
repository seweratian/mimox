// V3-D4b: deep link import previews and the first-run migration banner.

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_deep_link.dart';

class _Api implements V3Api {
  _Api({this.profileList = const []});

  final List<V3Profile> profileList;
  final imports = <(String?, String?)>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': <String>[],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<V3Profile>> profiles() async => profileList;

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
        'profile': {'id': profileId, 'name': 'Office', 'kind': 'subscription'},
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  @override
  Future<V3Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
  }) async {
    imports.add((url, name));
    return V3Profile(id: '9', name: name ?? 'Imported', kind: 'subscription');
  }

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': 'Idle',
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {
        'requested': false,
        'observed': 'off',
        'owner': 'none',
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
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<V3Controller> _controller(WidgetTester tester, _Api api) async {
  L10n.english = false;
  final controller = V3Controller(api, refreshEvery: const Duration(hours: 1));
  addTearDown(controller.dispose);
  await tester.runAsync(controller.start);
  return controller;
}

const _legacy = V3LegacyCandidate(
  dbPath: r'C:\Users\demo\Documents\mimox.sqlite',
  legacyDataDir: r'C:\Users\demo\AppData\Roaming\mimox',
);

Future<void> _pumpWorkbench(
  WidgetTester tester,
  V3Controller controller,
  V3LegacyDetector detector,
) async {
  tester.view.physicalSize = const Size(1200, 560);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: V3Workbench(controller: controller, legacyDetector: detector),
    ),
  );
  await tester.pumpAndSettle();
}

void main() {
  group('parseV3ImportLink', () {
    test('accepts clash and mimox subscription links with a name', () {
      final clash = parseV3ImportLink(
        'clash://install-config?url=https%3A%2F%2Fsub.example%2Fa%3Ft%3D1&name=Work',
      )!;
      expect(clash.url, 'https://sub.example/a?t=1');
      expect(clash.name, 'Work');
      final mimox = parseV3ImportLink(
        'mimox://import?url=http://sub.example/b',
      )!;
      expect(mimox.url, 'http://sub.example/b');
      expect(mimox.name, isNull);
    });

    test('keeps an unencoded subscription query and takes out name', () {
      final link = parseV3ImportLink(
        'clash://install-config?url=https://sub.example/s?token=x&flag=clash&name=%E5%B7%A5%E4%BD%9C',
      )!;
      expect(link.url, 'https://sub.example/s?token=x&flag=clash');
      expect(link.name, '工作');
    });

    test('rejects other schemes, actions and payloads', () {
      for (final raw in [
        'https://sub.example/a',
        'clash://import?url=https://sub.example/a',
        'mimox://settings?url=https://sub.example/a',
        'mimox://import?url=file:///etc/passwd',
        'clash://install-config?url=javascript:alert(1)',
        'clash://install-config',
        'mimox://',
        '--minimized',
      ]) {
        expect(parseV3ImportLink(raw), isNull, reason: raw);
      }
    });
  });

  testWidgets('a deep link opens a preview and never imports by itself', (
    tester,
  ) async {
    final api = _Api();
    final controller = await _controller(tester, api);
    final links = V3LinkQueue();
    addTearDown(links.dispose);
    links.add('not a link');
    links.add('clash://install-config?url=https://sub.example/a&name=A');
    links.add('mimox://import?url=https://sub.example/b');
    await tester.pumpWidget(
      MaterialApp(
        home: V3LinkImporter(
          controller: controller,
          links: links,
          child: const Scaffold(body: Text('workbench')),
        ),
      ),
    );
    await tester.pumpAndSettle();

    // The first preview: cancelling imports nothing.
    expect(find.byKey(const Key('v3-link-dialog')), findsOneWidget);
    expect(find.text('https://sub.example/a'), findsOneWidget);
    expect(find.text('名称：A'), findsOneWidget);
    expect(api.imports, isEmpty);
    await tester.tap(find.byKey(const Key('v3-link-cancel')));
    await tester.pumpAndSettle();
    expect(api.imports, isEmpty);

    // The queued second link gets its own preview; confirming imports it.
    expect(find.text('https://sub.example/b'), findsOneWidget);
    await tester.tap(find.byKey(const Key('v3-link-import')));
    await tester.runAsync(() => Future<void>.delayed(Duration.zero));
    await tester.pumpAndSettle();
    expect(api.imports, [('https://sub.example/b', null)]);
    expect(find.byKey(const Key('v3-link-dialog')), findsNothing);
  });

  testWidgets('first run with old data offers the migration card', (
    tester,
  ) async {
    final controller = await _controller(tester, _Api());
    await _pumpWorkbench(tester, controller, () async => const [_legacy]);

    expect(find.byKey(const Key('v3-legacy-banner')), findsOneWidget);
    await tester.tap(find.byKey(const Key('v3-legacy-banner-open')));
    await tester.pumpAndSettle();

    // The settings page opened with the migration card scrolled into view.
    final path = find.byKey(const Key('v3-legacy-db-path'));
    expect(tester.getRect(path).bottom, lessThanOrEqualTo(560));
    expect(tester.widget<TextField>(path).controller?.text, _legacy.dbPath);

    // Back on the overview, a dismissed banner stays closed.
    await tester.tap(find.byKey(const Key('v3-nav-overview')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-legacy-banner-dismiss')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-legacy-banner')), findsNothing);
  });

  testWidgets('no banner without old data or once V3 has profiles', (
    tester,
  ) async {
    final empty = await _controller(tester, _Api());
    await _pumpWorkbench(tester, empty, () async => const []);
    expect(find.byKey(const Key('v3-legacy-banner')), findsNothing);

    final withProfiles = await _controller(
      tester,
      _Api(
        profileList: const [
          V3Profile(id: '7', name: 'Office', kind: 'subscription'),
        ],
      ),
    );
    await _pumpWorkbench(tester, withProfiles, () async => const [_legacy]);
    expect(find.byKey(const Key('v3-legacy-banner')), findsNothing);
  });
}
