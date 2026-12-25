// V3-D4b: deep link import previews.

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/importing/deep_link.dart';

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final imports = <(String?, String?)>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': <String>[],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => const [];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {'id': profileId, 'name': 'Office', 'kind': 'subscription'},
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  @override
  Future<Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async {
    imports.add((url, name));
    return Profile(id: '9', name: name ?? 'Imported', kind: 'subscription');
  }

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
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
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<AppController> _controller(WidgetTester tester, _Api api) async {
  L10n.english = false;
  final controller = AppController(api, refreshEvery: const Duration(hours: 1));
  addTearDown(controller.dispose);
  await tester.runAsync(controller.start);
  return controller;
}

void main() {
  group('parseImportLink', () {
    test('accepts clash and mimox subscription links with a name', () {
      final clash = parseImportLink(
        'clash://install-config?url=https%3A%2F%2Fsub.example%2Fa%3Ft%3D1&name=Work',
      )!;
      expect(clash.url, 'https://sub.example/a?t=1');
      expect(clash.name, 'Work');
      final mimox = parseImportLink('mimox://import?url=http://sub.example/b')!;
      expect(mimox.url, 'http://sub.example/b');
      expect(mimox.name, isNull);
    });

    test('keeps an unencoded subscription query and takes out name', () {
      final link = parseImportLink(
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
        expect(parseImportLink(raw), isNull, reason: raw);
      }
    });
  });

  testWidgets('a deep link opens a preview and never imports by itself', (
    tester,
  ) async {
    final api = _Api();
    final controller = await _controller(tester, api);
    final links = LinkQueue();
    addTearDown(links.dispose);
    links.add('not a link');
    links.add('clash://install-config?url=https://sub.example/a&name=A');
    links.add('mimox://import?url=https://sub.example/b');
    await tester.pumpWidget(
      MaterialApp(
        home: LinkImporter(
          controller: controller,
          links: links,
          child: const Scaffold(body: Text('workbench')),
        ),
      ),
    );
    await tester.pumpAndSettle();

    // The first preview: cancelling imports nothing.
    // One dialog: the preview is the import dialog with its settings.
    expect(find.byKey(const Key('sub-import-dialog')), findsOneWidget);
    expect(find.byType(AlertDialog), findsOneWidget);
    expect(find.text('https://sub.example/a'), findsOneWidget);
    expect(
      tester
          .widget<TextField>(find.byKey(const Key('sub-import-name')))
          .controller!
          .text,
      'A',
    );
    expect(api.imports, isEmpty);
    await tester.tap(find.byKey(const Key('sub-import-cancel')));
    await tester.pumpAndSettle();
    expect(api.imports, isEmpty);

    // The queued second link gets its own preview; confirming imports it.
    expect(find.text('https://sub.example/b'), findsOneWidget);
    await tester.tap(find.byKey(const Key('sub-import-ok')));
    await tester.runAsync(() => Future<void>.delayed(Duration.zero));
    await tester.pumpAndSettle();
    expect(api.imports, [('https://sub.example/b', null)]);
    expect(find.byKey(const Key('sub-import-dialog')), findsNothing);
  });
}
