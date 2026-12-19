import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_dns_page.dart';
import 'package:mimox/v3/v3_home_model.dart';
import 'package:mimox/v3/v3_home_widgets.dart';
import 'package:mimox/v3/v3_profiles_page.dart';
import 'package:mimox/v3/v3_proxies_page.dart';
import 'package:mimox/v3/v3_ui_prefs.dart';
import 'package:mimox/v3/v3_rules_page.dart';

class _Phase2Api implements V3Api, V3PolicyApi, V3DiagnosticsApi {
  bool isServing = true;

  /// Phase 3: what the daemon reports and receives.
  List<Map<String, dynamic>> selectionWarnings = [];
  Map<String, String> previewSources = {};
  final commands = <String>[];
  bool dnsDisabled = false;
  String? savedPrimaryGroup;
  String previewStatus = 'unset';
  String previewPrimaryGroup = '';
  bool declaredGlobal = false;

  final updatedPatches = <Map<String, dynamic>>[];
  final selectedCalls = <(String, String)>[];
  final unpinnedGroups = <String>[];

  final Map<String, String> choices = {
    '手动切换': 'DIRECT',
    '地区组': '台湾 01',
    '日本自动': '日本 01',
    '负载均衡': '',
    'GLOBAL': '手动切换',
  };
  final Map<String, String> fixedMap = {'日本自动': '日本 01'};

  List<V3ProxyGroup> buildGroups({required bool includeRuntimeGlobal}) => [
    if (declaredGlobal)
      V3ProxyGroup.fromJson({
        'name': 'GLOBAL',
        'type': 'Selector',
        'current': choices['GLOBAL'] ?? '手动切换',
        'options': ['手动切换', '香港 01', 'DIRECT'],
      }),
    V3ProxyGroup.fromJson({
      'name': '手动切换',
      'type': 'Selector',
      'current': choices['手动切换'] ?? 'DIRECT',
      'options': ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01'],
    }),
    V3ProxyGroup.fromJson({
      'name': '地区组',
      'type': 'Selector',
      'current': choices['地区组'] ?? '台湾 01',
      'options': ['台湾 01', '新加坡 01'],
    }),
    V3ProxyGroup.fromJson({
      'name': '日本自动',
      'type': 'URLTest',
      'current': choices['日本自动'] ?? '日本 01',
      'fixed': fixedMap['日本自动'] ?? '',
      'options': ['日本 01', '日本 02'],
    }),
    V3ProxyGroup.fromJson({
      'name': '负载均衡',
      'type': 'LoadBalance',
      'current': choices['负载均衡'] ?? '',
      'options': ['美西 01', '美西 02'],
    }),
    if (includeRuntimeGlobal && !declaredGlobal)
      V3ProxyGroup.fromJson({
        'name': 'GLOBAL',
        'type': 'Selector',
        'current': choices['GLOBAL'] ?? '手动切换',
        'options': ['DIRECT', '手动切换', '地区组', '香港 01'],
      }),
  ];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': [
      'profiles.list',
      'profile.update',
      'compile.preview',
      'settings.get',
      'session.inspect',
      'session.proxies',
      'session.submit',
      'session.unpin',
      'session.delay',
      'session.rules',
      'session.dnsQuery',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'inst-p2',
    'eventSeq': '${commands.length + 1}',
    'generation': '1',
    'catalogEpoch': '1',
    'status': isServing ? 'Active' : 'Idle',
    if (isServing)
      'active': {
        'deploymentId': 'dep-p2',
        'profileId': '1',
        'planId': 'plan-p2',
        'mixedPort': 7890,
        'selectionWarnings': selectionWarnings,
      },
    'resources': {
      'core': {
        'requested': isServing,
        'observed': isServing ? 'on' : 'off',
        'owner': 'mimox',
      },
    },
  });

  @override
  Future<List<V3Profile>> profiles() async => [
    V3Profile.fromJson({
      'id': '1',
      'name': 'Airport Sub',
      'kind': 'subscription',
      'nodeCount': '6',
      if (savedPrimaryGroup != null) 'primaryGroup': savedPrimaryGroup,
    }),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String id) async =>
      V3ProfileDetail.fromJson({
        'profile': {
          'id': id,
          'name': 'Airport Sub',
          'kind': 'subscription',
          'nodeCount': '6',
          'urlOrigin': 'https://airport.example',
          if (savedPrimaryGroup != null) 'primaryGroup': savedPrimaryGroup,
        },
        'groups': [
          {
            'id': '101',
            'sourceProfileId': id,
            'name': '手动切换',
            'type': 'select',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '102',
            'sourceProfileId': id,
            'name': '地区组',
            'type': 'select',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '103',
            'sourceProfileId': id,
            'name': '日本自动',
            'type': 'url-test',
            'source': 'subscription',
            'members': [],
          },
          {
            'id': '104',
            'sourceProfileId': id,
            'name': '负载均衡',
            'type': 'load-balance',
            'source': 'subscription',
            'members': [],
          },
        ],
        'nodes': [],
        'ownNodes': [],
        'overrides': [],
        'additions': [],
        'borrow': [],
      });

  @override
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  Future<List<V3ProxyGroup>> proxies() async =>
      isServing ? buildGroups(includeRuntimeGlobal: true) : const [];

  @override
  Future<V3Preview> preview(String profileId) async {
    final groups = buildGroups(includeRuntimeGlobal: false);
    final status = previewStatus;
    final pg = previewPrimaryGroup.isNotEmpty
        ? previewPrimaryGroup
        : (savedPrimaryGroup ?? '');
    return V3Preview.fromJson({
      'profileId': profileId,
      'planId': 'plan-p2',
      'catalogEpoch': '1',
      'primary': status == 'bound' ? pg : '',
      'primaryGroup': pg,
      'primaryGroupStatus': status,
      'groups': [for (final g in groups) g.name],
      'nodes': [
        {'id': '10', 'name': '香港 01'},
        {'id': '11', 'name': '台湾 01'},
        {'id': '12', 'name': '新加坡 01'},
        {'id': '13', 'name': '日本 01'},
        {'id': '14', 'name': '日本 02'},
        {'id': '15', 'name': '美西 01'},
        {'id': '16', 'name': '美西 02'},
      ],
      'policyGroups': [
        for (final g in groups)
          {
            'name': g.name,
            'type': g.type,
            'current': previewSources[g.name] == 'auto_unknown'
                ? ''
                : g.current,
            'currentSource': ?previewSources[g.name],
            'fixed': g.fixed,
            'options': g.options,
          },
      ],
    });
  }

  @override
  Future<void> updateProfile(
    String profileId,
    Map<String, dynamic> patch,
  ) async {
    updatedPatches.add(Map<String, dynamic>.from(patch));
    if (patch.containsKey('primaryGroup')) {
      final v = patch['primaryGroup'];
      if (v == null) {
        savedPrimaryGroup = null;
        previewPrimaryGroup = '';
        previewStatus = 'unset';
      } else if (v is String) {
        savedPrimaryGroup = v;
        previewPrimaryGroup = v;
        previewStatus = 'bound';
      }
    }
  }

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    commands.add(command);
    if (command == 'reconcile_providers') selectionWarnings = [];
    if (command == 'select' &&
        payload.group != null &&
        payload.member != null) {
      selectedCalls.add((payload.group!, payload.member!));
      choices[payload.group!] = payload.member!;
    }
    if (command == 'unpin') {
      unpinnedGroups.add(payload.group!);
      fixedMap.remove(payload.group!);
    }
    return V3Receipt.fromJson({
      'generation': '2',
      'catalogEpoch': '1',
      'status': 'Succeeded',
    });
  }

  @override
  Future<void> rememberExit(String profileId, String nodeId) async {}

  @override
  Future<int?> tryXray(String profileId, String nodeId) async => null;

  @override
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  ) async {}

  @override
  Future<Map<String, V3NodeLocation>> nodeLocations() async => const {};

  @override
  Future<List<V3RuntimeRule>> runtimeRules() async => [
    V3RuntimeRule.fromJson({
      'type': 'DomainSuffix',
      'payload': 'example.com',
      'proxy': '手动切换',
    }),
    V3RuntimeRule.fromJson({'type': 'Match', 'payload': '', 'proxy': 'DIRECT'}),
  ];

  @override
  Future<V3DnsAnswer> dnsQuery(String name, String type) async =>
      V3DnsAnswer.fromJson(
        dnsDisabled
            ? {'dnsDisabled': true, 'status': 'dns_disabled'}
            : {
                'name': 'xn--mnchen-3ya.de',
                'type': type,
                'status': 'ok',
                'rcode': 0,
                'answer': [
                  {
                    'name': 'xn--mnchen-3ya.de.',
                    'type': 1,
                    'ttl': 60,
                    'data': '192.0.2.1',
                  },
                ],
              },
      );

  @override
  Future<V3NodeLocation> locateNode(
    String id, {
    bool allowDoh = false,
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  }) async => const V3NodeLocation(country: '', source: 'geoip');

  @override
  Future<String> country(String id, {bool allowDoh = false}) async => '';

  @override
  void close() {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget _app(Widget child) => MaterialApp(
  theme: buildMimoTheme(Brightness.dark, space: true),
  home: child,
);

void main() {
  setUp(() => L10n.english = false);

  testWidgets(
    'an automatic MATCH target is the primary group, shown as automatic and changeable',
    (tester) async {
      final api = _Phase2Api()
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'auto';
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroupStatus, 'auto');
      expect(c.primaryGroup?.name, '手动切换');
      expect(c.homeMembers, ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01']);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-picker'),
                onPressed: () => showV3PrimaryGroupPicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );
      await tester.tap(find.byKey(const Key('open-picker')));
      await tester.pumpAndSettle();
      expect(
        find.text('当前自动使用兜底规则（MATCH）指向的「手动切换」，可改成其他手动选择组。'),
        findsOneWidget,
      );
      // Nothing is bound, so there is nothing to go back from.
      expect(find.byKey(const Key('v3-clear-primary-group')), findsNothing);
      await tester.tap(find.byKey(const Key('v3-bind-primary-地区组')));
      await tester.pumpAndSettle();
      expect(api.updatedPatches.last, {'primaryGroup': '地区组'});
    },
  );

  testWidgets(
    'unbound subscription never guesses and opens V3PrimaryGroupPicker with Selectors only',
    (tester) async {
      final api = _Phase2Api();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroup, isNull);
      expect(c.primaryGroupStatus, 'unset');
      expect(c.homeMembers, isEmpty);
      // Runtime-synthesized GLOBAL is excluded from selectablePrimaryGroups.
      expect(c.selectablePrimaryGroups.map((g) => g.name).toList(), [
        '手动切换',
        '地区组',
      ]);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-picker'),
                onPressed: () => showV3NodePicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-picker')));
      await tester.pumpAndSettle();

      expect(find.text('选择首页控制组'), findsOneWidget);
      expect(find.byKey(const Key('v3-bind-primary-手动切换')), findsOneWidget);
      expect(find.byKey(const Key('v3-bind-primary-地区组')), findsOneWidget);
      expect(find.byKey(const Key('v3-bind-primary-日本自动')), findsNothing);
      expect(find.byKey(const Key('v3-bind-primary-负载均衡')), findsNothing);
      expect(find.byKey(const Key('v3-bind-primary-GLOBAL')), findsNothing);

      // Bind 手动切换 explicitly.
      await tester.tap(find.byKey(const Key('v3-bind-primary-手动切换')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last, {'primaryGroup': '手动切换'});
      expect(c.primaryGroupStatus, 'bound');
      expect(c.primaryGroup?.name, '手动切换');
      expect(c.primaryGroup?.current, 'DIRECT');
    },
  );

  testWidgets(
    'missing and invalid_type states show explicit notice and support clearing binding',
    (tester) async {
      final api = _Phase2Api()
        ..savedPrimaryGroup = '已删除主组'
        ..previewPrimaryGroup = '已删除主组'
        ..previewStatus = 'missing';
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      expect(c.primaryGroupStatus, 'missing');
      expect(c.primaryGroup, isNull);

      var proxiesOpened = false;
      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-missing'),
                onPressed: () => showV3PrimaryGroupPicker(
                  context,
                  c,
                  onOpenProxies: () => proxiesOpened = true,
                ),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-missing')));
      await tester.pumpAndSettle();

      expect(find.text('原首页控制组「已删除主组」在当前配置中不存在，请重新选择或恢复自动。'), findsOneWidget);
      expect(find.byKey(const Key('v3-clear-primary-group')), findsOneWidget);
      expect(
        find.byKey(const Key('v3-open-proxies-from-picker')),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const Key('v3-clear-primary-group')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last, {'primaryGroup': null});
      expect(c.primaryGroupStatus, 'unset');

      // Test invalid_type notice and open proxies button.
      api
        ..savedPrimaryGroup = '日本自动'
        ..previewPrimaryGroup = '日本自动'
        ..previewStatus = 'invalid_type';
      await c.start();
      expect(c.primaryGroupStatus, 'invalid_type');
      expect(c.primaryGroup, isNull);

      await tester.tap(find.byKey(const Key('open-missing')));
      await tester.pumpAndSettle();
      expect(
        find.text('原首页控制组「日本自动」已不再是手动选择组（Selector），请重新选择。'),
        findsOneWidget,
      );
      await tester.tap(find.byKey(const Key('v3-open-proxies-from-picker')));
      await tester.pumpAndSettle();
      expect(proxiesOpened, isTrue);
    },
  );

  testWidgets('direct mode shows no node in use and keeps the choice', (
    tester,
  ) async {
    final api = _Phase2Api()
      ..savedPrimaryGroup = '手动切换'
      ..previewPrimaryGroup = '手动切换'
      ..previewStatus = 'bound';
    api.choices['手动切换'] = '香港 01';
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    await tester.pumpWidget(
      _app(
        Scaffold(
          body: ListenableBuilder(
            listenable: c,
            builder: (_, _) => V3ExitTile(c),
          ),
        ),
      ),
    );
    expect(c.exitNode, '香港 01');
    expect(find.text('香港 01'), findsOneWidget);

    c.managedSettings = {...c.managedSettings, 'mode': 'direct'};
    await tester.pumpWidget(_app(Scaffold(body: V3ExitTile(c))));
    expect(c.exitNode, isNull);
    expect(c.chosenNode, '香港 01');
    expect(find.text('直连 · 不经过节点'), findsOneWidget);
    expect(find.textContaining('香港 01'), findsNothing);
    expect(find.textContaining('手动切换'), findsNothing);
  });

  // T02 / T23: the selection path follows each group's current choice
  // down to a leaf, through nested Selector and URLTest groups, and ends at
  // a LoadBalance group, which has no single current exit.
  test('chainOf follows nested choices and stops at LoadBalance', () async {
    final api = _Phase2Api()
      ..savedPrimaryGroup = '手动切换'
      ..previewPrimaryGroup = '手动切换'
      ..previewStatus = 'bound';
    api.choices['手动切换'] = '日本自动';
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();
    expect(c.chainOf('手动切换'), ['日本自动', '日本 01']);
    expect(c.chainOf('地区组'), ['台湾 01']);
    expect(c.chainOf('负载均衡'), isEmpty);
    expect(c.chainOf('不存在'), isEmpty);

    // Even if a core reported one, a LoadBalance group's pick is no exit.
    api.choices['手动切换'] = '负载均衡';
    api.choices['负载均衡'] = '美西 01';
    await c.refreshSession();
    expect(c.chainOf('手动切换'), ['负载均衡']);
    expect(c.primaryGroup?.name, '手动切换');
    expect(c.exitNode, isNull);
    expect(c.homePlaceholder, '负载均衡 · 多个出口');
    expect(c.chainOf('负载均衡'), isEmpty);
  });

  testWidgets(
    'node picker shows direct members, drills into sub-groups, enforces LoadBalance read-only and URLTest unpin',
    (tester) async {
      final api = _Phase2Api()
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      // The picker lists direct members; the globe every node reachable
      // through the groups; those of LoadBalance (美西) cannot be chosen.
      expect(c.homeMembers, ['DIRECT', '地区组', '日本自动', '负载均衡', '香港 01']);
      expect(c.homeLeaves, [
        '台湾 01',
        '新加坡 01',
        '日本 01',
        '日本 02',
        '美西 01',
        '美西 02',
        '香港 01',
      ]);
      expect(c.canSelectLeaf('美西 01'), isFalse);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: Builder(
              builder: (context) => FilledButton(
                key: const Key('open-plan-a'),
                onPressed: () => showV3NodePicker(context, c),
                child: const Text('open'),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byKey(const Key('open-plan-a')));
      await tester.pumpAndSettle();

      // Shows live state badge and direct members ONLY (nested 新加坡 01 / 日本 01 not shown at root).
      expect(find.text('Selector · 运行中'), findsOneWidget);
      expect(find.text('DIRECT'), findsOneWidget);
      expect(find.text('地区组'), findsOneWidget);
      expect(find.text('香港 01'), findsOneWidget);
      expect(find.text('新加坡 01'), findsNothing);

      // Selecting direct sub-group '地区组' mutates ONLY 手动切换 (no BFS on 地区组!)
      // and keeps the dialog open so the user can drill into it directly.
      await tester.tap(find.text('地区组'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls, [('手动切换', '地区组')]);
      expect(api.choices['地区组'], '台湾 01');

      // Drill into sub-group '地区组' via chevron.
      await tester.tap(find.byKey(const Key('v3-picker-enter-地区组')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-picker-back')), findsOneWidget);
      expect(find.text('新加坡 01'), findsOneWidget);

      // Select '新加坡 01' inside '地区组' -> mutates ONLY '地区组'.
      await tester.tap(find.text('新加坡 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.last, ('地区组', '新加坡 01'));

      // Return to root and drill into LoadBalance -> read-only notice, tap does not call submit.
      await tester.tap(find.byKey(const Key('v3-picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-picker-enter-负载均衡')));
      await tester.pumpAndSettle();
      expect(find.text('负载均衡组为只读模式，由 Mihomo 自动分配流量。'), findsOneWidget);
      final beforeCalls = api.selectedCalls.length;
      await tester.tap(find.text('美西 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.length, beforeCalls);

      // Return to root via back button, then drill into URLTest '日本自动' and unpin.
      await tester.tap(find.byKey(const Key('v3-picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-picker-enter-日本自动')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-picker-unpin-日本自动')), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-picker-unpin-日本自动')));
      await tester.pumpAndSettle();
      expect(api.unpinnedGroups, ['日本自动']);

      // Return to root and select direct leaf '香港 01' (auto-closes dialog).
      await tester.tap(find.byKey(const Key('v3-picker-back')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('香港 01'));
      await tester.pumpAndSettle();
      expect(api.selectedCalls.last, ('手动切换', '香港 01'));
      expect(find.byKey(const Key('v3-plan-a-node-picker')), findsNothing);
    },
  );

  testWidgets(
    'GLOBAL mode operates real GLOBAL without confusing primaryGroup, and offline vs live status is distinguished',
    (tester) async {
      final api = _Phase2Api()
        ..isServing = false
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      // Offline static preview.
      expect(c.isLiveGroups, isFalse);
      expect(c.proxyGroups, isNotEmpty);
      expect(c.primaryGroup?.name, '手动切换');

      await tester.pumpWidget(_app(Scaffold(body: V3ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.text('离线预览'), findsOneWidget);
      // Bound Selector card shows 首页主组 badge.
      expect(find.text('首页主组'), findsOneWidget);
      expect(
        find.byKey(const Key('v3-proxy-set-primary-手动切换')),
        findsOneWidget,
      );

      // Switch to online live state and check GLOBAL mode separation.
      api.isServing = true;
      await c.start();
      expect(c.isLiveGroups, isTrue);

      c.managedSettings = {'mode': 'global'};
      expect(c.primaryGroup?.name, 'GLOBAL');
      expect(c.savedPrimaryGroupName, '手动切换');
      c.managedSettings = {'mode': 'rule'};
      expect(c.primaryGroup?.name, '手动切换');
    },
  );

  testWidgets(
    'Profile edit dialog exposes Selector-only primaryGroup dropdown and saves patch',
    (tester) async {
      final api = _Phase2Api()
        ..savedPrimaryGroup = '手动切换'
        ..previewPrimaryGroup = '手动切换'
        ..previewStatus = 'bound';
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      tester.view.physicalSize = const Size(1000, 900);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      await tester.pumpWidget(_app(Scaffold(body: V3ProfilesPage(c))));
      await tester.pumpAndSettle();

      // Open profile overflow menu -> 编辑信息.
      await tester.tap(find.byKey(const Key('v3-profile-menu-1')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('编辑信息'));
      await tester.pumpAndSettle();

      final dropdown = find.byKey(const Key('v3-profile-edit-primary-group'));
      expect(dropdown, findsOneWidget);
      await tester.tap(dropdown);
      await tester.pumpAndSettle();

      // Only Selector groups appear in dropdown, never URLTest/LoadBalance.
      expect(find.text('地区组').last, findsOneWidget);
      expect(find.text('日本自动'), findsNothing);
      expect(find.text('负载均衡'), findsNothing);

      await tester.tap(find.text('地区组').last);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-profile-edit-save')));
      await tester.pumpAndSettle();

      expect(api.updatedPatches.last['primaryGroup'], '地区组');
    },
  );

  group('phase 3', () {
    test('offline current says where it comes from and never guesses', () {
      V3ProxyGroup g(String source, [String current = 'HK']) =>
          V3ProxyGroup.fromJson({
            'name': 'G',
            'type': 'Selector',
            'current': current,
            'currentSource': source,
          });
      expect(currentLabel(g('saved')), 'HK（已保存）');
      expect(currentLabel(g('fixed')), 'HK（已保存的固定）');
      expect(currentLabel(g('native_default')), 'HK（默认）');
      expect(currentLabel(g('provider_pending', '')), '等待订阅节点加载');
      expect(currentLabel(g('auto_unknown', '')), '连接后由内核自动选择');
      expect(currentLabel(g('', 'JP')), 'JP'); // a live group
      expect(currentLabel(g('', '')), '-');
    });

    testWidgets('offline groups show the source of their current choice', (
      tester,
    ) async {
      final api = _Phase2Api()
        ..isServing = false
        ..previewSources = {'手动切换': 'saved', '日本自动': 'auto_unknown'};
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(Scaffold(body: V3ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.textContaining('DIRECT（已保存）'), findsOneWidget);
      expect(find.textContaining('连接后由内核自动选择'), findsOneWidget);
      expect(find.textContaining('负载均衡（只读）'), findsOneWidget);
    });

    testWidgets(
      'unapplied choices are shown and a provider wait is fetched again',
      (tester) async {
        final api = _Phase2Api()
          ..selectionWarnings = [
            {
              'group': '地区组',
              'member': '远程 01',
              'code': 'ProviderFailed',
              'reason': 'provider_initial_failed',
              'pendingProviders': ['proxy:remote'],
            },
            {
              'group': '已删除组',
              'member': '香港 01',
              'code': 'SelectionStale',
              'reason': 'group_missing',
            },
          ];
        final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
        addTearDown(c.dispose);
        await c.start();
        // The shell rebuilds the page as the controller changes.
        await tester.pumpWidget(
          _app(
            Scaffold(
              body: ListenableBuilder(
                listenable: c,
                builder: (_, _) => V3ProxiesPage(c),
              ),
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('2 个已保存的选择未生效'), findsOneWidget);
        expect(find.text('地区组 → 远程 01：订阅节点首次加载失败'), findsOneWidget);
        expect(find.text('已删除组 → 香港 01：策略组已不存在'), findsOneWidget);

        await tester.tap(find.byKey(const Key('v3-selection-reconcile')));
        await tester.pumpAndSettle();
        expect(api.commands, contains('reconcile_providers'));
        expect(find.byKey(const Key('v3-selection-warnings')), findsNothing);
      },
    );

    testWidgets('a stale-only warning offers no provider fetch', (
      tester,
    ) async {
      final api = _Phase2Api()
        ..selectionWarnings = [
          {
            'group': '地区组',
            'member': '旧节点',
            'code': 'SelectionStale',
            'reason': 'member_missing',
          },
        ];
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(Scaffold(body: V3ProxiesPage(c))));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-selection-warnings')), findsOneWidget);
      expect(find.byKey(const Key('v3-selection-reconcile')), findsNothing);
    });

    testWidgets('a closed warning stays closed, a new one shows', (
      tester,
    ) async {
      Map<String, Object> warning(String group, String reason) => {
        'group': group,
        'member': '旧节点',
        'code': reason == 'group_missing' ? 'SelectionStale' : 'ProviderFailed',
        'reason': reason,
      };
      SharedPreferences.setMockInitialValues({});
      final card = find.byKey(const Key('v3-selection-warnings'));
      // Opens the page as after a restart, with the saved preferences.
      Future<void> open(List<Map<String, Object>> warnings) async {
        final c = V3Controller(
          _Phase2Api()..selectionWarnings = warnings,
          refreshEvery: const Duration(hours: 1),
        );
        addTearDown(c.dispose);
        await c.start();
        final prefs = await V3UiPrefs.load();
        await tester.pumpWidget(
          _app(
            Scaffold(
              body: V3ProxiesPage(c, key: UniqueKey(), prefs: prefs),
            ),
          ),
        );
        await tester.pumpAndSettle();
      }

      await open([warning('手动切换', 'group_missing')]);
      expect(card, findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-selection-warnings-close')));
      await tester.pumpAndSettle();
      expect(card, findsNothing);

      await open([warning('手动切换', 'group_missing')]);
      expect(card, findsNothing);
      await open([
        warning('手动切换', 'group_missing'),
        warning('地区组', 'provider_initial_failed'),
      ]);
      expect(find.text('1 个已保存的选择未生效'), findsOneWidget);
    });

    testWidgets('the running rules are listed read-only', (tester) async {
      final api = _Phase2Api();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      await tester.pumpWidget(_app(RulesPage(c)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-runtime-rules')));
      await tester.pumpAndSettle();
      expect(find.text('DomainSuffix,example.com'), findsOneWidget);
      expect(find.text('Match'), findsOneWidget);
    });

    testWidgets('the DNS page asks the running core', (tester) async {
      final api = _Phase2Api();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();
      tester.view.physicalSize = const Size(1000, 1600);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);
      await tester.pumpWidget(_app(DnsPage(c)));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const Key('v3-dns-query-name')),
        'münchen.de',
      );
      await tester.tap(find.byKey(const Key('v3-dns-query-run')));
      await tester.pumpAndSettle();
      expect(find.text('xn--mnchen-3ya.de\n192.0.2.1'), findsOneWidget);

      api.dnsDisabled = true;
      await tester.tap(find.byKey(const Key('v3-dns-query-run')));
      await tester.pumpAndSettle();
      expect(find.text('当前配置未启用 DNS，域名由系统解析'), findsOneWidget);

      // With no running core there is nothing to ask.
      final idle = V3Controller(
        _Phase2Api()..isServing = false,
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(idle.dispose);
      await idle.start();
      await tester.pumpWidget(_app(DnsPage(idle)));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-dns-query-name')), findsNothing);
    });
  });
}
