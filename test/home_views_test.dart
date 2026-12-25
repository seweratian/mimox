// The shell, themes and home views over a fake
// daemon.

import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/palettes.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart' show SettingsGroup;
import 'package:mimox/app.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/remote_devices.dart';
import 'package:mimox/settings/remote_ui.dart';
import 'package:mimox/session/ui_prefs.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _profileId = '42';

Map<String, dynamic> _resource(String observed, String owner) => {
  'requested': false,
  'observed': observed,
  'owner': owner,
  'target': observed == 'on' ? '127.0.0.1:43001' : '',
};

Map<String, dynamic> _snapshot(
  bool active, [
  List<String> blocked = const [],
]) => {
  'instanceId': 'i',
  'eventSeq': '1',
  'generation': '1',
  'catalogEpoch': '1',
  'status': active ? 'Active' : 'Idle',
  if (active)
    'active': {
      'deploymentId': 'd1',
      'planId': 'p1',
      'profileId': _profileId,
      'mixedPort': 43001,
      'selections': {'Main': 'A'},
    },
  'blockedPrograms': blocked,
  'capabilities': {
    'systemProxySupported': true,
    if (blocked.isNotEmpty)
      'privileged': {'serviceAvailable': true, 'tunSupported': true},
  },
  'resources': {
    'core': _resource(active ? 'on' : 'off', active ? 'mimox' : 'none'),
    'systemProxy': _resource('off', 'none'),
    if (blocked.isNotEmpty)
      'privileged': {..._resource('on', 'mimox'), 'target': 'tun:d1'},
  },
};

/// A daemon whose session follows start / stop, and whose mode follows
/// settings updates.
class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  _Api({this.remote = false});

  final bool remote;
  var active = false;
  var blocked = const <String>[];
  var operations = const <String>[];
  int? memoryBytes = 64 << 20;
  var mode = 'rule';
  var current = 'A';
  final submitted = <String>[];
  final delayed = <String>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': remote
        ? [
            'session.inspect',
            'session.submit',
            'session.setSystemProxy',
            'session.mode',
            'settings.get',
          ]
        : operations,
    'capabilities': {'systemProxySupported': true},
    if (remote) 'remote': true,
    if (remote) 'role': 'operator',
  });

  @override
  Future<List<Profile>> profiles() async => const [
    Profile(id: _profileId, name: 'Home', kind: 'subscription'),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Home',
          'kind': 'subscription',
          'lastUpdatedAt': '1700000000000',
        },
        'nodes': [
          {'id': '1', 'name': 'A', 'type': 'Shadowsocks', 'engine': 'mihomo'},
          {'id': '2', 'name': 'B', 'type': 'VLESS', 'engine': 'xray'},
        ],
        'groups': [
          {'name': 'Main'},
        ],
      });

  @override
  Future<SessionSnapshot> inspect() async =>
      SessionSnapshot.fromJson(_snapshot(active, blocked));

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add(command);
    if (command == 'start' || command == 'switch') active = true;
    if (command == 'stop') active = false;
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
  Future<LiveGroups> proxies() async => LiveGroups([
    ProxyGroup.fromJson({
      'name': 'Main',
      'type': 'Selector',
      'current': current,
      'options': ['A', 'B'],
    }),
  ]);

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mixedPort': 7891, 'mode': mode});

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    if (patch['mode'] case final String m) mode = m;
    return settings();
  }

  @override
  Future<ModeResult> setMode(String m) async {
    mode = m;
    return ModeResult(mode: m);
  }

  @override
  Future<int> memory() async =>
      memoryBytes ?? (throw ApiException(503, 'RuntimeUnavailable', ''));

  @override
  Future<TrafficSnapshot> traffic() async =>
      const TrafficSnapshot(up: '1024', down: '2048');

  @override
  Future<int> delay(String name, {String url = '', int timeoutMs = 0}) async {
    delayed.add(name);
    return name == 'B' ? 520 : 88;
  }

  @override
  Future<ConnectionsSnapshot> connections() async =>
      ConnectionsSnapshot.fromJson({
        'deploymentId': 'd1',
        'uploadTotal': '4096',
        'downloadTotal': '8192',
        'connections': [
          {
            'id': 'c1',
            'network': 'tcp',
            'type': 'HTTPS',
            'host': 'api.github.com',
            'destinationPort': '443',
            'processPath': r'C:\Apps\browser.exe',
            'chains': ['A', 'Main'],
            'rule': 'DomainSuffix',
            'rulePayload': 'github.com',
            'upload': '1024',
            'download': '2048',
          },
        ],
      });

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void _size(WidgetTester tester, Size size) {
  tester.view
    ..physicalSize = size
    ..devicePixelRatio = 1;
  addTearDown(tester.view.reset);
}

Future<AppController> _start(_Api api) async {
  final c = AppController(
    api,
    remote: api.remote,
    refreshEvery: const Duration(hours: 1),
  );
  addTearDown(c.dispose);
  await c.start();
  return c;
}

/// The workbench under the themes [prefs] chooses, as MimoApp builds
/// them.
Future<void> _pump(
  WidgetTester tester,
  AppController c,
  UiPrefs prefs, {
  RemoteTargets? targets,
}) async {
  await tester.pumpWidget(
    ListenableBuilder(
      listenable: prefs,
      builder: (context, _) => MaterialApp(
        themeMode: prefs.space ? ThemeMode.dark : prefs.themeMode,
        theme: buildMimoTheme(Brightness.light, palette: prefs.palette),
        darkTheme: buildMimoTheme(
          Brightness.dark,
          palette: prefs.palette,
          space: prefs.space,
        ),
        home: HomeShell(controller: c, remoteTargets: targets, prefs: prefs),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

/// Lets a flip or page transition finish; the globe never settles.
Future<void> _settle(WidgetTester tester) async {
  for (var i = 0; i < 20; i++) {
    await tester.pump(const Duration(milliseconds: 50));
  }
}

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  testWidgets('a wide window has the sidebar and its live status card', (
    tester,
  ) async {
    _size(tester, const Size(1280, 800));
    final c = await _start(_Api());
    await _pump(tester, c, UiPrefs());
    expect(find.text('MimoX'), findsWidgets);
    expect(find.byKey(const Key('status-card')), findsOneWidget);
    expect(find.byKey(const Key('mini-power')), findsOneWidget);
    expect(find.byKey(const Key('tab-bar')), findsNothing);
    for (final page in [
      'overview',
      'proxies',
      'profiles',
      'connections',
      'settings',
    ]) {
      expect(find.byKey(Key('nav-$page')), findsOneWidget, reason: page);
    }
  });

  testWidgets('a phone has the floating capsule tab bar, no sidebar', (
    tester,
  ) async {
    _size(tester, const Size(390, 844));
    final c = await _start(_Api());
    await _pump(tester, c, UiPrefs());
    expect(find.byKey(const Key('tab-bar')), findsOneWidget);
    expect(find.byKey(const Key('status-card')), findsNothing);
    await tester.tap(find.byKey(const Key('nav-settings')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('appearance')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('the dashboard shows the memory mihomo holds', (tester) async {
    _size(tester, const Size(1280, 800));
    final api = _Api()
      ..operations = ['session.memory']
      ..active = true;
    final c = await _start(api);
    await _pump(tester, c, UiPrefs());
    expect(find.textContaining(tr('内存 {0}', ['64.0 MB'])), findsOneWidget);
    api.memoryBytes = null;
    await tester.pump(const Duration(seconds: 10));
    await tester.pumpAndSettle();
    expect(find.textContaining('MB'), findsNothing);
  });

  for (final size in const [Size(1280, 800), Size(390, 844)]) {
    testWidgets('the three home views switch without errors at $size', (
      tester,
    ) async {
      _size(tester, size);
      final c = await _start(_Api());
      final prefs = UiPrefs();
      await _pump(tester, c, prefs);
      expect(find.byKey(const Key('pro-stats')), findsOneWidget);

      Future<void> pick(String view) async {
        await tester.tap(find.byKey(const Key('home-view')).first);
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(Key('view-$view')).last);
        await _settle(tester);
        expect(tester.takeException(), isNull, reason: view);
      }

      await pick('simple');
      expect(prefs.homeView, HomeView.simple);
      expect(find.byKey(const Key('compact-card')), findsOneWidget);

      await pick('earth');
      expect(prefs.homeView, HomeView.earth);
      expect(find.byKey(const Key('earth-page')), findsOneWidget);
      // Earth paints every page in the space theme.
      expect(
        Theme.of(tester.element(find.byKey(const Key('earth-page'))))
            .brightness,
        Brightness.dark,
      );

      // Back to the last panel the user had.
      await tester.tap(find.byKey(const Key('earth-back')));
      await _settle(tester);
      expect(tester.takeException(), isNull);
      expect(prefs.homeView, HomeView.simple);
      expect(find.byKey(const Key('earth-page')), findsNothing);

      await pick('pro');
      expect(find.byKey(const Key('pro-stats')), findsOneWidget);
      expect(find.byKey(const Key('status')), findsOneWidget);
    });
  }

  testWidgets('palette and light / dark apply and are saved', (tester) async {
    _size(tester, const Size(1280, 800));
    SharedPreferences.setMockInitialValues({
      UiPrefs.themeKey: 'light',
      UiPrefs.paletteKey: 'aurora',
      UiPrefs.homeKey: 'advanced',
    });
    final prefs = await UiPrefs.load();
    expect(prefs.themeMode, ThemeMode.light);
    final c = await _start(_Api());
    await _pump(tester, c, prefs);
    await tester.tap(find.byKey(const Key('nav-settings')));
    await tester.pumpAndSettle();

    Brightness brightness() =>
        Theme.of(tester.element(find.byKey(const Key('appearance'))))
            .brightness;
    expect(brightness(), Brightness.light);

    await tester.tap(
      find.descendant(
        of: find.byKey(const Key('theme-mode')),
        matching: find.text(tr('深色')),
      ),
    );
    await tester.pumpAndSettle();
    expect(brightness(), Brightness.dark);

    final other = palettes.firstWhere((p) => p.id != 'aurora');
    await tester.ensureVisible(find.byKey(Key('palette-${other.id}')));
    await tester.tap(find.byKey(Key('palette-${other.id}')));
    await tester.pumpAndSettle();
    expect(prefs.palette.id, other.id);
    final m = Mimo.of(tester.element(find.byKey(const Key('appearance'))));
    expect(m.accent.colors, other.accent);

    final saved = await SharedPreferences.getInstance();
    expect(saved.getString(UiPrefs.themeKey), 'dark');
    expect(saved.getString(UiPrefs.paletteKey), other.id);

    // A fresh start reads them back.
    final again = await UiPrefs.load();
    expect(again.themeMode, ThemeMode.dark);
    expect(again.palette.id, other.id);
    again.dispose();
    prefs.dispose();
  });

  testWidgets('the home view is saved and read back', (tester) async {
    // A first run (no ui.mode yet) opens on the globe.
    final prefs = await UiPrefs.load();
    expect(prefs.homeView, HomeView.earth);
    expect(prefs.space, isTrue);
    prefs.homeView = HomeView.simple;
    await tester.pump();
    final saved = await SharedPreferences.getInstance();
    expect(saved.getString(UiPrefs.homeKey), 'standard');
    final again = await UiPrefs.load();
    expect(again.homeView, HomeView.simple);
    expect(again.space, isFalse);
    again.dispose();
    prefs.dispose();
  });

  testWidgets('the big switch starts and stops; the mode switch sets mode', (
    tester,
  ) async {
    _size(tester, const Size(1280, 800));
    final api = _Api();
    final c = await _start(api);
    await _pump(tester, c, UiPrefs());
    await c.selectProfile(_profileId);
    await tester.pumpAndSettle();

    final power = find.byKey(const Key('power'));
    expect(power, findsOneWidget);
    await tester.tap(power);
    await tester.pumpAndSettle();
    expect(api.submitted, ['start']);
    expect(c.sessionSnapshot?.active, isNotNull);
    expect(find.text(tr('已连接')), findsWidgets);

    await tester.tap(power);
    await tester.pumpAndSettle();
    expect(api.submitted, ['start', 'stop']);
    expect(c.sessionSnapshot?.active, isNull);

    final modes = find.byKey(const Key('mode-switch')).first;
    await tester.ensureVisible(modes);
    await tester.tap(find.descendant(of: modes, matching: find.text(tr('全局'))));
    await tester.pumpAndSettle();
    expect(api.mode, 'global');
    expect(c.settings.mode, 'global');
  });

  testWidgets('a router shows the remote banner, not local takeover', (
    tester,
  ) async {
    _size(tester, const Size(1280, 800));
    final device = RemoteDevice.create(
      name: 'Router',
      address: '192.168.1.1:8443',
      certSha256: 'ab' * 32,
      token: 'remote-token-0123456789',
    );
    String? selected = 'unset';
    final c = await _start(_Api(remote: true));
    await _pump(
      tester,
      c,
      UiPrefs(),
      targets: RemoteTargets(
        devices: [device],
        current: device,
        onSelect: (id) => selected = id,
        onAdd: (_) async {},
        onRemove: (_) async {},
      ),
    );
    expect(find.byKey(const Key('remote-banner')), findsOneWidget);
    expect(find.byKey(const Key('target-switcher')), findsOneWidget);
    // No local system proxy, process or TUN pills for a router.
    expect(find.byKey(const Key('takeover-sys')), findsNothing);
    expect(find.byKey(const Key('takeover-tun')), findsNothing);
    expect(find.text(tr('设置为系统代理')), findsNothing);
    expect(find.text(tr('开启路由器的网关接管')), findsOneWidget);

    await tester.tap(find.byKey(const Key('remote-back')));
    await tester.pumpAndSettle();
    expect(selected, isNull);
  });

  testWidgets('programs whose policy group is gone are named at home', (
    tester,
  ) async {
    _size(tester, const Size(1280, 800));
    final api = _Api()
      ..active = true
      ..blocked = ['game.exe'];
    await _pump(tester, await _start(api), UiPrefs());
    expect(
      find.descendant(
        of: find.byKey(const Key('takeover-blocked-hint')).first,
        matching: find.textContaining('1 条程序规则'),
      ),
      findsOneWidget,
    );
  });

  testWidgets('a local session offers the system proxy pill', (tester) async {
    _size(tester, const Size(1280, 800));
    final c = await _start(_Api());
    await _pump(tester, c, UiPrefs());
    expect(find.byKey(const Key('remote-banner')), findsNothing);
    expect(find.byKey(const Key('target-switcher')), findsNothing);
    expect(find.byKey(const Key('takeover-sys')), findsWidgets);
  });

  /// Connected, with a profile chosen: every inner page has content.
  Future<(_Api, AppController)> serving(WidgetTester tester, Size size) async {
    _size(tester, size);
    final api = _Api()..active = true;
    final c = await _start(api);
    await c.selectProfile(_profileId);
    await _pump(tester, c, UiPrefs());
    return (api, c);
  }

  for (final size in const [Size(1280, 800), Size(390, 844)]) {
    testWidgets('the four inner pages draw their cards at $size', (
      tester,
    ) async {
      final (_, c) = await serving(tester, size);
      Future<void> open(String page) async {
        await tester.tap(find.byKey(Key('nav-$page')));
        await tester.pumpAndSettle();
        expect(tester.takeException(), isNull, reason: page);
      }

      await open('proxies');
      expect(find.byKey(const Key('proxy-group-Main')), findsOneWidget);
      expect(find.byKey(const Key('proxy-Main-A')), findsOneWidget);
      // The node's protocol from the profile, beside its name.
      expect(
        find.descendant(
          of: find.byKey(const Key('proxy-Main-A')),
          matching: find.text('Shadowsocks'),
        ),
        findsOneWidget,
      );

      await open('profiles');
      expect(find.byKey(const Key('profile-card-42')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('profile-card-42')),
          matching: find.text(tr('当前')),
        ),
        findsOneWidget,
      );
      expect(find.byKey(const Key('rule-source-dropdown')), findsOneWidget);
      expect(find.byKey(const Key('node-fav-1')), findsOneWidget);

      await open('connections');
      await c.telemetry.refreshConnections();
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('conn-summary')), findsOneWidget);
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text(tr('出口：{0}', ['Main → A'])), findsOneWidget);
      expect(find.byKey(const Key('conn-close-c1')), findsOneWidget);

      await open('settings');
      expect(find.byKey(const Key('legacy-migrate')), findsNothing);
      expect(find.byType(SettingsGroup), findsAtLeastNWidgets(4));
      for (final key in ['appearance', 'palette', 'language']) {
        expect(find.byKey(Key(key)), findsOneWidget, reason: key);
      }
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull);
    });
  }

  testWidgets('a node tile selects the node and probes the group', (
    tester,
  ) async {
    final (api, c) = await serving(tester, const Size(1280, 800));
    await tester.tap(find.byKey(const Key('nav-proxies')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('proxy-Main-B')));
    await tester.pumpAndSettle();
    expect(api.submitted, ['select']);
    expect(c.proxyGroups.single.current, 'B');
    expect(find.text(tr('{0} · 当前：{1}', ['Selector', 'B'])), findsOneWidget);

    await tester.tap(find.byKey(const Key('proxy-test-Main')));
    await tester.pumpAndSettle();
    expect(api.delayed, unorderedEquals(['A', 'B']));
    Finder badge(String node, String ms) => find.descendant(
      of: find.byKey(Key('proxy-Main-$node')),
      matching: find.text(ms),
    );
    expect(badge('A', '88'), findsOneWidget);
    expect(badge('B', '520'), findsOneWidget);
    // Green under 150 ms, red over 400 ms.
    final m = Mimo.of(tester.element(find.byKey(const Key('proxy-Main-A'))));
    expect(tester.widget<Text>(badge('A', '88')).style?.color, m.good);
    expect(tester.widget<Text>(badge('B', '520')).style?.color, m.bad);

    // One tile's own badge probes just that node.
    api.delayed.clear();
    await tester.tap(badge('A', '88'));
    await tester.pumpAndSettle();
    expect(api.delayed, ['A']);
  });

  test('the globe shader has a single exit (flutter#190809)', () {
    final src = File('shaders/earth.frag').readAsStringSync();
    final start = src.indexOf('void main()');
    expect(start, isNonNegative);
    var depth = 0;
    var end = src.indexOf('{', start);
    for (var i = end; i < src.length; i++) {
      if (src[i] == '{') depth++;
      if (src[i] == '}' && --depth == 0) {
        end = i;
        break;
      }
    }
    final body = src.substring(start, end).replaceAll(RegExp(r'//[^\n]*'), '');
    // impellerc warns when main() returns early beside texture samples.
    expect(RegExp(r'\breturn\b').hasMatch(body), isFalse);
    expect(body, contains('texture('));
    // Horizontal UVs are folded around 0.5 to prevent +-180 deg and cloud-wrap
    // 2x2 quad mipmap seams.
    expect(src, contains('abs(uv.x - 0.5)'));
    expect(src, contains('abs(cu - 0.5)'));
  });
}
