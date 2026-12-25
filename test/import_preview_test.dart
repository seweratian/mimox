import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/importing/incoming_import.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/profiles/profiles_page.dart';
import 'package:mimox/session/controller.dart';

import 'advanced_settings_test.dart' show app;

class _Api implements DaemonApi {
  _Api({
    this.kind = 'subscription',
    this.canPreview = true,
    this.active = false,
  });
  final String kind;
  final bool canPreview, active;

  Map<String, Object?> previewed = {
    'nodes': [
      {'name': 'New', 'type': 'vless', 'duplicateOf': null},
      {'name': 'Again', 'type': 'ss', 'duplicateOf': 'Known'},
    ],
    'failed': ['line 3: missing server or port'],
  };
  ApiException? refusal;
  final imports = <ImportTarget>[];
  final submitted = <String>[];
  var cleaned = 0;
  ({int deleted, int inUse}) cleanUp = (deleted: 2, inUse: 0);

  @override
  set catalogEpoch(String? value) {}

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'operations': [
      'profile.list',
      'profile.import',
      'library.import',
      'compile.preview',
      'node.cleanup',
      'session.submit',
      if (canPreview) 'library.preview',
    ],
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'status': active ? 'Active' : 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    if (active)
      'active': {'deploymentId': 'd', 'planId': 'p', 'profileId': '42'},
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile(id: '42', name: 'Airport', kind: kind, nodeCount: 3),
  ];

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {'id': id, 'name': 'Airport', 'kind': kind},
        'nodes': [
          for (final (i, stale) in [false, cleaned == 0, cleaned == 0].indexed)
            {
              'id': '${i + 1}',
              'ownerProfileId': id,
              'source': 'subscription',
              'name': 'N$i',
              'type': 'ss',
              'engine': 'auto',
              'stale': stale,
            },
        ],
      });

  @override
  Future<CompilePreview> preview(String profileId) async =>
      CompilePreview.fromJson({
        'profileId': profileId,
        'catalogEpoch': '1',
        'policyGroups': [
          {'name': 'Auto', 'type': 'URLTest', 'options': <String>[]},
          {'name': 'Proxy', 'type': 'Selector', 'options': <String>[]},
          {'name': 'Video', 'type': 'Selector', 'options': <String>[]},
        ],
      });

  @override
  Future<ImportPreview> previewOwnNodes(String content) async {
    if (refusal case final e?) throw e;
    return ImportPreview.fromJson(previewed);
  }

  @override
  Future<OwnImport> importOwnNodes(String content, ImportTarget target) async {
    imports.add(target);
    return OwnImport.fromJson({
      'libraryId': '900',
      'nodeIds': ['10', '11'],
      'warnings': previewed['failed'],
    });
  }

  @override
  Future<({int deleted, int inUse})> cleanUpNodes(String profileId) async {
    cleaned++;
    return cleanUp;
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add('$command ${payload.profileId}');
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
  Future<LiveGroups> proxies() async => const LiveGroups([]);

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<AppController> _start(_Api api) async {
  final c = AppController(api, refreshEvery: const Duration(hours: 1));
  addTearDown(c.dispose);
  c.hello = await api.hello();
  c.sessionSnapshot = await api.inspect();
  await c.loadProfiles();
  return c;
}

Future<void> _import(WidgetTester t, AppController c) async {
  await t.pumpWidget(
    app(
      Scaffold(
        body: Builder(
          builder: (context) => TextButton(
            onPressed: () => importOwnNodesWithFeedback(context, c, 'text'),
            child: const Text('go'),
          ),
        ),
      ),
    ),
  );
  await t.tap(find.text('go'));
  await t.pumpAndSettle();
}

Future<void> _tap(WidgetTester t, String key) async {
  await t.tap(find.byKey(Key(key)));
  await t.pumpAndSettle();
}

void main() {
  testWidgets('the preview lists every item and imports into the first '
      'manual group unless told otherwise', (t) async {
    final api = _Api();
    final c = await _start(api);
    await _import(t, c);
    expect(
      find.text(tr('新增 {0} · 重复 {1} · 失败 {2}', [1, 1, 1])),
      findsOneWidget,
    );
    expect(find.textContaining(tr('与「{0}」重复', ['Known'])), findsOneWidget);
    expect(find.text('line 3: missing server or port'), findsOneWidget);
    expect(api.imports, isEmpty);

    await _tap(t, 'import-preview-ok');
    expect(api.imports.single.profileId, '42');
    expect(api.imports.single.groups, ['Proxy']);
    expect(api.imports.single.pick, isFalse);
    expect(find.text(tr('已导入 {0} 个节点并加入「{1}」', [2, 'Proxy'])), findsOneWidget);
    // The failure was in the preview: it is not told twice.
    expect(find.byKey(const Key('import-warnings')), findsNothing);
    expect(api.submitted, isEmpty);
  });

  testWidgets('groups can be several but not none; the library and saving '
      'alone are the other targets; cancelling imports nothing', (t) async {
    final api = _Api();
    final c = await _start(api);
    FilledButton ok() => t.widget(find.byKey(const Key('import-preview-ok')));
    await _import(t, c);
    await _tap(t, 'import-group-Proxy');
    expect(ok().onPressed, isNull);
    await _tap(t, 'import-group-Auto');
    await _tap(t, 'import-group-Video');
    await _tap(t, 'import-preview-ok');
    expect(api.imports.single.groups, ['Auto', 'Video']);

    for (final (place, pick) in [('library', true), ('alone', false)]) {
      await _import(t, c);
      await _tap(t, 'import-to-$place');
      await _tap(t, 'import-preview-ok');
      expect(api.imports.last.pick, pick);
      expect(api.imports.last.groups, isEmpty);
    }

    await _import(t, c);
    await t.tap(find.text(tr('取消')));
    await t.pumpAndSettle();
    expect(api.imports, hasLength(3));
  });

  testWidgets('a long preview fits a small screen', (t) async {
    t.view
      ..physicalSize = const Size(360, 480)
      ..devicePixelRatio = 1;
    addTearDown(t.view.reset);
    final api = _Api()
      ..previewed = {
        'nodes': [
          for (var i = 0; i < 300; i++) {'name': 'Node $i', 'type': 'ss'},
        ],
        'failed': <String>[],
      };
    final c = await _start(api);
    await _import(t, c);
    expect(t.takeException(), isNull);
    await t.scrollUntilVisible(
      find.text('Node 0'),
      50,
      scrollable: find
          .descendant(
            of: find.byKey(const Key('import-preview')),
            matching: find.byType(Scrollable),
          )
          .first,
    );
    expect(find.text('Node 0'), findsOneWidget);
    expect(find.text('Node 299'), findsNothing);
    await _tap(t, 'import-preview-ok');
    expect(api.imports, hasLength(1));
  });

  testWidgets('what a config loses in the import is listed', (t) async {
    final api = _Api();
    api.previewed = {
      ...api.previewed,
      'ignored': ['dns', 'freedom (direct)'],
    };
    final c = await _start(api);
    await _import(t, c);
    expect(
      find.text(tr('只导入节点，配置里的这些内容不会导入：{0}', ['dns、freedom (direct)'])),
      findsOneWidget,
    );
  });

  testWidgets('with the library in use the nodes join it by default', (
    t,
  ) async {
    final api = _Api(kind: 'library');
    final c = await _start(api);
    await _import(t, c);
    expect(find.byKey(const Key('import-to-group')), findsNothing);
    await _tap(t, 'import-preview-ok');
    expect(api.imports.single.pick, isTrue);
  });

  testWidgets('a refused text shows why and cannot be imported', (t) async {
    final api = _Api()
      ..refusal = ApiException(422, 'SourceRejected', 'invalid JSON config');
    final c = await _start(api);
    await _import(t, c);
    expect(find.text('invalid JSON config'), findsOneWidget);
    final ok = t.widget<FilledButton>(
      find.byKey(const Key('import-preview-ok')),
    );
    expect(ok.onPressed, isNull);
    expect(c.displayError, isNull);
  });

  testWidgets('importing into a group of the running profile applies it', (
    t,
  ) async {
    final api = _Api(active: true);
    final c = await _start(api);
    await _import(t, c);
    await _tap(t, 'import-preview-ok');
    expect(api.submitted, ['switch 42']);
  });

  testWidgets('a daemon without the preview imports at once', (t) async {
    final api = _Api(canPreview: false);
    final c = await _start(api);
    await _import(t, c);
    expect(find.byKey(const Key('import-preview')), findsNothing);
    expect(api.imports.single.groups, isEmpty);
    expect(find.byKey(const Key('import-warnings')), findsOneWidget);
  });

  testWidgets('removed nodes are cleaned up in one tap after a confirmation', (
    t,
  ) async {
    final api = _Api()..cleanUp = (deleted: 1, inUse: 1);
    final c = await _start(api);
    await t.pumpWidget(
      app(
        Scaffold(
          body: ListenableBuilder(
            listenable: c,
            builder: (_, _) => ProfilesPage(c),
          ),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.byKey(const Key('profile-cleanup-42')), findsNothing);
    await _tap(t, 'profile-expand-42');
    expect(find.text(tr('清理已移除（{0}）', [2])), findsOneWidget);

    await t.tap(find.byKey(const Key('profile-cleanup-42')));
    await t.pumpAndSettle();
    expect(api.cleaned, 0);
    await t.tap(find.text(tr('清理')));
    await t.pumpAndSettle();
    expect(api.cleaned, 1);
    expect(
      find.text('${tr('已清理 {0} 个节点', [1])}；${tr('{0} 个正被当前连接使用，断开后再清理', [1])}'),
      findsOneWidget,
    );
    expect(find.byKey(const Key('profile-cleanup-42')), findsNothing);
  });
}
