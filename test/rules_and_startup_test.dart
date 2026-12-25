import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/home/compact_window.dart';
import 'package:mimox/profiles/composition_page.dart';
import 'package:mimox/settings/connections_page.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/home/home_page.dart';
import 'package:mimox/earth/earth_page.dart';
import 'package:mimox/profiles/program_picker.dart';
import 'package:mimox/profiles/rules_page.dart';
import 'package:mimox/platform/login_start.dart';
import 'package:mimox/session/ui_prefs.dart';

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final seen = <String>[];
  bool refuse = false;
  @override
  Future<List<CatalogRule>> rules(RuleSet set, {String? profileId}) async =>
      stored;
  List<CatalogRule> stored = [const CatalogRule(id: '1', raw: 'MATCH,DIRECT')];
  @override
  Future<CompilePreview> preview(String profileId) async =>
      CompilePreview.fromJson({
        'profileId': profileId,
        'groups': ['Main', 'Game'],
      });
  @override
  Future<CatalogRule> saveRule(
    RuleSet set,
    CatalogRule rule, {
    bool? active,
  }) async {
    if (refuse) throw ApiException(400, 'InvalidRequest', 'bad rule');
    seen.add(
      set == RuleSet.user
          ? '${rule.raw} $active'
          : '${rule.pattern} ${rule.action} ${rule.targetProfileId} ${rule.targetGroup}',
    );
    return rule;
  }

  @override
  Future<List<LocalProgram>> scanApps(String kind, {bool icons = false}) async {
    seen.add('$kind $icons');
    return [
      LocalProgram.fromJson({
        'name': 'Sample',
        'dir': r'C:\Example',
        'exe': r'C:\Example\sample.exe',
      }),
    ];
  }

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    seen.add('$patch');
    return ManagedSettings(patch);
  }

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': id,
          'name': 'Profile $id',
          if (id == '1') 'ruleSource': 'borrow:2',
        },
        'groups': [
          {'name': 'Main'},
        ],
        'nodes': [
          {'id': id, 'name': 'Node $id'},
        ],
      });
  @override
  Future<List<ImportAddition>> additions(String profileId) async => [];
  @override
  Future<ImportAddition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  ) async {
    seen.add('$profileId $group $kind $value $position');
    return ImportAddition.fromJson({
      'id': '5',
      'profileId': profileId,
      'groupName': group,
      'member': {kind: value},
      'position': position,
    });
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
    seen.add('$profileId $sourceProfileId $group $mode $nodeIds');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget app(Widget child) => MaterialApp(
  theme: buildMimoTheme(Brightness.light, palette: UiPrefs().palette),
  home: Scaffold(body: child),
);
void main() {
  late _Api api;
  late AppController c;
  setUp(() {
    api = _Api();
    c = AppController(api)
      ..hello = DaemonHello.fromJson({
        'operations': [
          'apps.scan',
          'rule.list',
          'rule.upsert',
          'addition.add',
          'borrow.set',
        ],
      });
  });
  tearDown(() => c.dispose());
  test('folder patterns and rule ids', () {
    expect(folderPattern(r'C:\Games\'), r'C:\Games\*');
    expect(
      () => CatalogRule.read(RuleSet.user, {'id': '-1'}),
      throwsFormatException,
    );
    expect(
      CatalogRule.read(RuleSet.user, {'id': '9007199254740993'}).id,
      '9007199254740993',
    );
  });
  test('remote roles cannot scan or mutate without permission', () async {
    final remote = AppController(api, remote: true)..hello = c.hello;
    addTearDown(remote.dispose);
    expect(
      () => remote.editor.scanPrograms('running'),
      throwsA(isA<ApiException>()),
    );
    expect(await remote.editor.deleteRule(RuleSet.user, '1'), 0);
    expect(api.seen, isEmpty);
  });
  test('startup is quoted, per-user and verified', () async {
    var data = '';
    final startup = RegistryStartup(
      r'C:\Program Files\MimoX.exe',
      reg: (args) async {
        expect(args[1], startsWith('HKCU\\'));
        if (args.first == 'add') data = args[args.indexOf('/d') + 1];
        if (args.first == 'delete') data = '';
        return (exitCode: 0, stdout: data);
      },
    );
    expect(await startup.enabled(), isFalse);
    expect(await startup.set(true), isTrue);
    expect(data, r'"C:\Program Files\MimoX.exe" --minimized');
    expect(await startup.set(false), isTrue);
  });
  testWidgets('rule switch and add editor persist global changes', (t) async {
    await t.pumpWidget(app(RulesPage(c)));
    await t.pumpAndSettle();
    await t.tap(find.byType(Switch));
    await t.pumpAndSettle();
    expect(api.seen.single, 'MATCH,DIRECT false');
    await t.tap(find.byKey(const Key('add-rule')));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextFormField), 'example.com');
    await t.tap(find.byKey(const Key('save-rule')));
    await t.pumpAndSettle();
    expect(api.seen.last, 'DOMAIN-SUFFIX,example.com,DIRECT null');
  });
  testWidgets('rules after an enabled MATCH are marked', (t) async {
    CatalogRule rule(String id, String raw, {bool on = true}) =>
        CatalogRule(id: id, raw: raw, enabled: on);
    api.stored = [
      rule('1', 'MATCH,DIRECT', on: false),
      rule('2', 'DOMAIN,a.example,DIRECT'),
      rule('3', 'match,DIRECT'),
      rule('4', 'DOMAIN,b.example,DIRECT'),
      const CatalogRule(
        id: '5',
        raw: 'DOMAIN,c.example,DIRECT',
        position: 'prepend',
      ),
    ];
    await t.pumpWidget(app(RulesPage(c)));
    await t.pumpAndSettle();
    final mark = find.text('在 MATCH 之后，永远不会命中');
    expect(mark, findsOneWidget);
    expect(
      find.descendant(of: find.byKey(const ValueKey('rule-4')), matching: mark),
      findsOneWidget,
    );
    await t.tap(find.text('所有订阅规则之前'));
    await t.pumpAndSettle();
    expect(find.text('DOMAIN,c.example,DIRECT'), findsOneWidget);
    expect(mark, findsNothing);
  });
  testWidgets('a refused rule stays in the editor to be corrected', (t) async {
    await t.pumpWidget(app(RulesPage(c)));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('add-rule')));
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextFormField), 'a,b');
    api.refuse = true;
    await t.tap(find.byKey(const Key('save-rule')));
    await t.pumpAndSettle();
    expect(find.text('输入参数有误，请检查后重试。'), findsOneWidget);
    expect(find.text('a,b'), findsOneWidget);
    api.refuse = false;
    await t.enterText(find.byType(TextFormField), 'example.com');
    await t.tap(find.byKey(const Key('save-rule')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('save-rule')), findsNothing);
    expect(api.seen.single, 'DOMAIN-SUFFIX,example.com,DIRECT null');
  });
  group('a forced policy group', () {
    CatalogRule forced(String id, String? profile, String group) => CatalogRule(
      id: id,
      pattern: '$id.exe',
      action: 'force_group',
      targetProfileId: profile,
      targetGroup: group,
    );
    setUp(() async {
      c
        ..hello = DaemonHello.fromJson({
          'operations': [
            'apps.scan',
            'compile.preview',
            'proxifierRule.list',
            'proxifierRule.upsert',
          ],
        })
        ..profiles = [(await api.profileDetail('1')).profile]
        ..selectedProfileId = '1';
    });
    testWidgets('is marked and picked again when this profile lacks it', (
      t,
    ) async {
      api.stored = [
        forced('2', '1', 'Game'),
        forced('3', '1', 'Gone'),
        forced('4', '9', 'Game'), // the same name in another profile
        forced('5', null, 'Game'), // its profile was deleted
      ];
      await t.pumpWidget(app(RulesPage(c, set: RuleSet.process)));
      await t.pumpAndSettle();
      expect(find.text('强制走「Game」'), findsOneWidget);
      expect(find.textContaining('不在当前配置'), findsNWidgets(3));
      await t.tap(find.text('4.exe'));
      await t.pumpAndSettle();
      FilledButton save() => t.widget(find.byKey(const Key('save-rule')));
      expect(save().onPressed, isNull);
      await t.tap(find.byKey(const Key('forced-group')));
      await t.pumpAndSettle();
      await t.tap(find.text('Game').last);
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('save-rule')));
      await t.pumpAndSettle();
      expect(api.seen.last, '4.exe force_group 1 Game');
    });
    testWidgets('is one choice for the picked programs', (t) async {
      api.stored = [];
      await t.pumpWidget(app(RulesPage(c, set: RuleSet.process)));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('add-rule')));
      await t.pumpAndSettle();
      await t.tap(find.text('Sample').first);
      await t.pumpAndSettle();
      await t.tap(find.byType(FilledButton).last);
      await t.pumpAndSettle();
      await t.tap(find.text('强制走指定策略组'));
      await t.pumpAndSettle();
      FilledButton add() => t.widget(find.byKey(const Key('add-programs')));
      expect(add().onPressed, isNull);
      await t.tap(find.byKey(const Key('forced-group')));
      await t.pumpAndSettle();
      await t.tap(find.text('Main').last);
      await t.pumpAndSettle();
      await t.ensureVisible(find.byKey(const Key('add-programs')));
      await t.tap(find.byKey(const Key('add-programs')));
      await t.pumpAndSettle();
      expect(api.seen.last, endsWith('force_group 1 Main'));
    });
  });
  testWidgets('the process proxy says what UDP needs and can skip the LAN', (
    t,
  ) async {
    api.stored = [];
    c.hello = DaemonHello.fromJson({
      'operations': ['proxifierRule.list', 'settings.set'],
    });
    await t.pumpWidget(app(RulesPage(c, set: RuleSet.process)));
    await t.pumpAndSettle();
    expect(find.textContaining('节点本身得支持 UDP'), findsOneWidget);
    final skip = find.byKey(const Key('process-skip-lan'));
    expect(skip, findsNothing); // a daemon without the setting
    c.settings = ManagedSettings({'processSkipLan': false});
    await t.pumpWidget(
      app(RulesPage(c, key: UniqueKey(), set: RuleSet.process)),
    );
    await t.pumpAndSettle();
    await t.tap(skip);
    await t.pumpAndSettle();
    expect(api.seen, ['{processSkipLan: true}']);
    expect(t.widget<SwitchListTile>(skip).value, isTrue);
  });
  testWidgets('operator sees process rules without edit controls', (t) async {
    final operator = AppController(api, remote: true)
      ..hello = DaemonHello.fromJson({
        'operations': ['proxifierRule.list'],
      });
    addTearDown(operator.dispose);
    await t.pumpWidget(app(RulesPage(operator, set: RuleSet.process)));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('add-rule')), findsNothing);
    expect(t.widget<Switch>(find.byType(Switch)).onChanged, isNull);
    expect(find.byIcon(Icons.delete_outline), findsNothing);
    expect(api.seen, isEmpty);
  });
  testWidgets('installed and running tabs request icons', (t) async {
    await t.pumpWidget(app(ProgramPickerPage(c)));
    await t.pumpAndSettle();
    expect(api.seen, ['installed true', 'running true']);
    expect(find.text('Sample'), findsOneWidget);
  });
  testWidgets('composition selects a node from another subscription', (
    t,
  ) async {
    final d = await api.profileDetail('1');
    c.profiles = [d.profile, (await api.profileDetail('2')).profile];
    await t.pumpWidget(app(CompositionPage(c, d)));
    await t.pumpAndSettle();
    for (final label in ['从其他来源加入', 'Main', 'Node 2', '确定（1）']) {
      await t.tap(find.text(label));
      await t.pumpAndSettle();
    }
    expect(api.seen.single, '1 Main node 2 tail');
  });
  testWidgets('borrow picks from borrower only', (t) async {
    final d = await api.profileDetail('1');
    c.profiles = [d.profile, (await api.profileDetail('2')).profile];
    await t.pumpWidget(app(CompositionPage(c, d, borrow: true)));
    await t.pumpAndSettle();
    await t.scrollUntilVisible(find.byType(PopupMenuButton<String>), 200);
    await t.pumpAndSettle();
    await t.tap(find.byType(PopupMenuButton<String>));
    await t.pumpAndSettle();
    for (final label in ['指定节点', 'Node 1', '确定（1）']) {
      await t.tap(find.text(label));
      await t.pumpAndSettle();
    }
    expect(api.seen.single, '1 2 Main pick [1]');
  });
  testWidgets('group by full executable path then search', (t) async {
    c.sessionSnapshot = SessionSnapshot.fromJson({
      'status': 'Active',
      'eventSeq': '0',
      'generation': '1',
      'catalogEpoch': '1',
      'active': {'profileId': '1'},
    });
    c.telemetry.connections = const ConnectionsSnapshot(
      connections: [
        EngineConnection(id: '1', host: 'alpha', processPath: r'C:\app.exe'),
        EngineConnection(id: '2', host: 'beta', processPath: r'C:\app.exe'),
        EngineConnection(
          id: '3',
          host: 'beta',
          processPath: r'D:\app.exe',
          processProxy: true,
        ),
      ],
    );
    await t.pumpWidget(app(ConnectionsPage(c)));
    await t.tap(find.text('按程序'));
    await t.pumpAndSettle();
    expect(find.text('app.exe (2)'), findsOneWidget);
    await t.enterText(find.byKey(const Key('conn-search')), 'alpha');
    await t.pumpAndSettle();
    expect(find.text('app.exe (1)'), findsOneWidget);
    // Only what the process proxy took over, still searched.
    await t.enterText(find.byKey(const Key('conn-search')), '');
    await t.tap(find.text('进程代理'));
    await t.pumpAndSettle();
    expect(find.textContaining('活跃连接 1 '), findsOneWidget);
    expect(find.textContaining('beta'), findsOneWidget);
    await t.enterText(find.byKey(const Key('conn-search')), 'alpha');
    await t.pumpAndSettle();
    expect(find.text('暂无匹配连接'), findsOneWidget);
  });
  testWidgets('earth panel measures and changes density with hysteresis', (
    t,
  ) async {
    t.view.devicePixelRatio = 1;
    addTearDown(() {
      t.view.resetPhysicalSize();
      t.view.resetDevicePixelRatio();
    });
    for (final h in [800, 460, 360, 410, 510, 800]) {
      t.view.physicalSize = Size(340, h.toDouble());
      await t.pumpWidget(app(EarthPage(c: c, onBack: () {})));
      await t.pump();
      await t.pump(const Duration(milliseconds: 500));
      expect(find.byKey(const Key('power')), findsOneWidget);
      expect(find.text('当前节点'), h == 800 ? findsOneWidget : findsNothing);
      expect(
        find.text('规则'),
        h == 360 || h == 410 ? findsNothing : findsOneWidget,
      );
    }
  });
  testWidgets('program panel and picker fit a mini window', (t) async {
    t.view.devicePixelRatio = 1;
    t.view.physicalSize = const Size(384, 300);
    addTearDown(() {
      t.view.resetPhysicalSize();
      t.view.resetDevicePixelRatio();
    });
    await t.pumpWidget(
      app(
        Builder(
          builder: (context) => TextButton(
            onPressed: () => showProgramRules(context, c),
            child: const Text('open'),
          ),
        ),
      ),
    );
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    expect(find.byType(RulesPage), findsOneWidget);
    await t.pumpWidget(app(ProgramPickerPage(c)));
    await t.pumpAndSettle();
    expect(find.text('Sample'), findsOneWidget);
  });
  testWidgets('wide, narrow and mini keep the normal navigator alive', (
    t,
  ) async {
    addTearDown(() async {
      compactWindowSize.value = null;
      t.view.resetPhysicalSize();
      t.view.resetDevicePixelRatio();
    });
    t.view.devicePixelRatio = 1;
    t.view.physicalSize = const Size(1040, 720);
    await t.pumpWidget(
      app(
        CompactSwitch(
          snapWindow: false,
          compact: (_) => miniHome(c, UiPrefs()),
          child: const Text('normal'),
        ),
      ),
    );
    for (final size in [
      const Size(410, 720),
      const Size(384, 300),
      const Size(1040, 720),
    ]) {
      t.view.physicalSize = size;
      await t.pump();
      await t.pump();
      await t.pump(const Duration(milliseconds: 500));
      await t.pump();
      expect(
        find.text('normal'),
        size.height == 300 ? findsNothing : findsOneWidget,
      );
      if (size.height == 300) {
        expect(find.byKey(const Key('power')), findsOneWidget);
      }
    }
  });
}
