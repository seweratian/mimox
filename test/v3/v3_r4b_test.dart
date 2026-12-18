import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_compact.dart';
import 'package:mimox/v3/v3_composition_page.dart';
import 'package:mimox/v3/v3_connections_page.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_home_page.dart';
import 'package:mimox/v3/v3_earth_page.dart';
import 'package:mimox/v3/v3_program_picker.dart';
import 'package:mimox/v3/v3_rules_page.dart';
import 'package:mimox/v3/v3_login_start.dart';
import 'package:mimox/v3/v3_ui_prefs.dart';

class _Api implements V3Api {
  final seen = <String>[];
  @override
  Future<List<V3Rule>> rules(RuleSet set, {String? profileId}) async => [
    const V3Rule(id: '1', raw: 'MATCH,DIRECT'),
  ];
  @override
  Future<V3Rule> saveRule(RuleSet set, V3Rule rule, {bool? active}) async {
    seen.add('${rule.raw} $active');
    return rule;
  }

  @override
  Future<List<V3Program>> scanApps(String kind, {bool icons = false}) async {
    seen.add('$kind $icons');
    return [
      V3Program.fromJson({
        'name': 'Sample',
        'dir': r'C:\Example',
        'exe': r'C:\Example\sample.exe',
      }),
    ];
  }

  @override
  Future<V3ProfileDetail> profileDetail(String id) async =>
      V3ProfileDetail.fromJson({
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
  Future<List<V3Addition>> additions(String profileId) async => [];
  @override
  Future<V3Addition> addMember(
    String profileId,
    String group,
    String kind,
    String value,
    String position,
  ) async {
    seen.add('$profileId $group $kind $value $position');
    return V3Addition.fromJson({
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
  theme: buildMimoTheme(Brightness.light, palette: V3UiPrefs().palette),
  home: Scaffold(body: child),
);
void main() {
  late _Api api;
  late V3Controller c;
  setUp(() {
    api = _Api();
    c = V3Controller(api)
      ..hello = V3Hello.fromJson({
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
  test('rule boundaries and folder patterns', () {
    // The form only, as the daemon checks it; meaning is the engine's.
    for (final raw in [
      '',
      'NETWORK',
      'MATCH,',
      'MATCH,a,b',
      'DOMAIN,,DIRECT',
      'DOMAIN,x',
      'A\nB,x,DIRECT',
    ]) {
      expect(validRuleText(raw), isFalse, reason: raw);
    }
    for (final raw in [
      'MATCH,DIRECT',
      'NETWORK,udp,DIRECT',
      'DST-PORT,65536,DIRECT',
      'NEW-TYPE,x,DIRECT',
      'IP-CIDR,10.0.0.0/8,DIRECT,no-resolve',
      'AND,((NETWORK,tcp),(DOMAIN,test)),DIRECT',
    ]) {
      expect(validRuleText(raw), isTrue, reason: raw);
    }
    expect(folderPattern(r'C:\Games\'), r'C:\Games\*');
    expect(
      const V3Rule(
        profileId: '9',
        targetGroup: 'old',
        action: 'direct',
      ).body(RuleSet.process),
      isNot(contains('targetGroup')),
    );
    expect(
      () => V3Rule.read(RuleSet.user, {'id': '-1'}),
      throwsFormatException,
    );
    expect(
      V3Rule.read(RuleSet.user, {'id': '9007199254740993'}).id,
      '9007199254740993',
    );
  });
  test('remote roles cannot scan or mutate without permission', () async {
    final remote = V3Controller(api, remote: true)..hello = c.hello;
    addTearDown(remote.dispose);
    expect(
      () => remote.scanPrograms('running'),
      throwsA(isA<V3ApiException>()),
    );
    expect(await remote.deleteRule(RuleSet.user, '1'), 0);
    expect(api.seen, isEmpty);
  });
  test('startup is quoted, per-user and verified', () async {
    var data = '';
    final startup = V3RegistryStartup(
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
  testWidgets('operator sees process rules without edit controls', (t) async {
    final operator = V3Controller(api, remote: true)
      ..hello = V3Hello.fromJson({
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
    await t.ensureVisible(find.text('Main'));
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
    c.sessionSnapshot = V3Snapshot.fromJson({
      'status': 'Active',
      'eventSeq': '0',
      'generation': '1',
      'catalogEpoch': '1',
      'active': {'profileId': '1'},
    });
    c.connectionsSnapshot = const V3ConnectionsSnapshot(
      connections: [
        V3Connection(id: '1', host: 'alpha', processPath: r'C:\app.exe'),
        V3Connection(id: '2', host: 'beta', processPath: r'C:\app.exe'),
        V3Connection(id: '3', host: 'beta', processPath: r'D:\app.exe'),
      ],
    );
    await t.pumpWidget(app(V3ConnectionsPage(c)));
    await t.tap(find.text('按程序'));
    await t.pumpAndSettle();
    expect(find.text('app.exe (2)'), findsOneWidget);
    await t.enterText(find.byKey(const Key('v3-conn-search')), 'alpha');
    await t.pumpAndSettle();
    expect(find.text('app.exe (1)'), findsOneWidget);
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
      await t.pumpWidget(app(V3EarthPage(c: c, onBack: () {})));
      await t.pump();
      await t.pump(const Duration(milliseconds: 500));
      expect(find.byKey(const Key('v3-power')), findsOneWidget);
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
          compact: (_) => miniHome(c, V3UiPrefs()),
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
        expect(find.byKey(const Key('v3-power')), findsOneWidget);
      }
    }
  });
}
