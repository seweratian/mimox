// V3-UI1: the restored 1.0.x shell, themes and home views over a fake
// daemon.

import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/palettes.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart' show SettingsGroup;
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_remote_devices.dart';
import 'package:mimox/v3/v3_remote_ui.dart';
import 'package:mimox/v3/v3_ui_prefs.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _profileId = '42';

Map<String, dynamic> _resource(String observed, String owner) => {
  'requested': false,
  'observed': observed,
  'owner': owner,
  'target': observed == 'on' ? '127.0.0.1:43001' : '',
};

Map<String, dynamic> _snapshot(bool active) => {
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
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': _resource(active ? 'on' : 'off', active ? 'mimox' : 'none'),
    'systemProxy': _resource('off', 'none'),
  },
};

/// A daemon whose session follows start / stop, and whose mode follows
/// settings updates.
class _Api implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  _Api({this.remote = false});

  final bool remote;
  var active = false;
  var mode = 'rule';
  var current = 'A';
  final submitted = <String>[];
  final delayed = <String>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': remote
        ? [
            'session.inspect',
            'session.submit',
            'session.setSystemProxy',
            'session.mode',
            'settings.get',
          ]
        : <String>[],
    'capabilities': {'systemProxySupported': true},
    if (remote) 'remote': true,
    if (remote) 'role': 'operator',
  });

  @override
  Future<List<V3Profile>> profiles() async => const [
    V3Profile(id: _profileId, name: 'Home', kind: 'subscription'),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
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
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson(_snapshot(active));

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    submitted.add(command);
    if (command == 'start' || command == 'switch') active = true;
    if (command == 'stop') active = false;
    if (command == 'select') current = payload.member!;
    return V3Receipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '2',
      'catalogEpoch': '1',
    });
  }

  @override
  Future<List<V3ProxyGroup>> proxies() async => [
    V3ProxyGroup.fromJson({
      'name': 'Main',
      'type': 'Selector',
      'current': current,
      'options': ['A', 'B'],
    }),
  ];

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mixedPort': 7891, 'mode': mode});

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    if (patch['mode'] case final String m) mode = m;
    return settings();
  }

  @override
  Future<V3ModeResult> setMode(String m) async {
    mode = m;
    return V3ModeResult(mode: m, appliedLive: true);
  }

  @override
  Future<V3TrafficSnapshot> traffic() async =>
      const V3TrafficSnapshot(deploymentId: 'd1', up: '1024', down: '2048');

  @override
  Future<int> delay(String name, {String url = '', int timeoutMs = 0}) async {
    delayed.add(name);
    return name == 'B' ? 520 : 88;
  }

  @override
  Future<V3ConnectionsSnapshot> connections() async =>
      V3ConnectionsSnapshot.fromJson({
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

Future<V3Controller> _start(_Api api) async {
  final c = V3Controller(
    api,
    remote: api.remote,
    refreshEvery: const Duration(hours: 1),
  );
  addTearDown(c.dispose);
  await c.start();
  return c;
}

/// The workbench under the themes [prefs] chooses, as V3DesktopApp builds
/// them.
Future<void> _pump(
  WidgetTester tester,
  V3Controller c,
  V3UiPrefs prefs, {
  V3RemoteTargets? targets,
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
        home: V3Workbench(controller: c, remoteTargets: targets, prefs: prefs),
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
    await _pump(tester, c, V3UiPrefs());
    expect(find.text('MimoX'), findsWidgets);
    expect(find.byKey(const Key('v3-status-card')), findsOneWidget);
    expect(find.byKey(const Key('v3-mini-power')), findsOneWidget);
    expect(find.byKey(const Key('v3-tab-bar')), findsNothing);
    for (final page in [
      'overview',
      'proxies',
      'profiles',
      'connections',
      'settings',
    ]) {
      expect(find.byKey(Key('v3-nav-$page')), findsOneWidget, reason: page);
    }
  });

  testWidgets('a phone has the floating capsule tab bar, no sidebar', (
    tester,
  ) async {
    _size(tester, const Size(390, 844));
    final c = await _start(_Api());
    await _pump(tester, c, V3UiPrefs());
    expect(find.byKey(const Key('v3-tab-bar')), findsOneWidget);
    expect(find.byKey(const Key('v3-status-card')), findsNothing);
    await tester.tap(find.byKey(const Key('v3-nav-settings')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-appearance')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  for (final size in const [Size(1280, 800), Size(390, 844)]) {
    testWidgets('the three home views switch without errors at $size', (
      tester,
    ) async {
      _size(tester, size);
      final c = await _start(_Api());
      final prefs = V3UiPrefs();
      await _pump(tester, c, prefs);
      expect(find.byKey(const Key('v3-pro-stats')), findsOneWidget);

      Future<void> pick(String view) async {
        await tester.tap(find.byKey(const Key('v3-home-view')).first);
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(Key('v3-view-$view')).last);
        await _settle(tester);
        expect(tester.takeException(), isNull, reason: view);
      }

      await pick('simple');
      expect(prefs.homeView, V3HomeView.simple);
      expect(find.byKey(const Key('v3-compact-card')), findsOneWidget);

      await pick('earth');
      expect(prefs.homeView, V3HomeView.earth);
      expect(find.byKey(const Key('v3-earth')), findsOneWidget);
      // Earth paints every page in the space theme.
      expect(
        Theme.of(tester.element(find.byKey(const Key('v3-earth')))).brightness,
        Brightness.dark,
      );

      // Back to the last panel the user had.
      await tester.tap(find.byKey(const Key('v3-earth-back')));
      await _settle(tester);
      expect(tester.takeException(), isNull);
      expect(prefs.homeView, V3HomeView.simple);
      expect(find.byKey(const Key('v3-earth')), findsNothing);

      await pick('pro');
      expect(find.byKey(const Key('v3-pro-stats')), findsOneWidget);
      expect(find.byKey(const Key('v3-status')), findsOneWidget);
    });
  }

  testWidgets('palette and light / dark apply and are saved', (tester) async {
    _size(tester, const Size(1280, 800));
    SharedPreferences.setMockInitialValues({
      V3UiPrefs.themeKey: 'light',
      V3UiPrefs.paletteKey: 'aurora',
      V3UiPrefs.homeKey: 'advanced',
    });
    final prefs = await V3UiPrefs.load();
    expect(prefs.themeMode, ThemeMode.light);
    final c = await _start(_Api());
    await _pump(tester, c, prefs);
    await tester.tap(find.byKey(const Key('v3-nav-settings')));
    await tester.pumpAndSettle();

    Brightness brightness() =>
        Theme.of(tester.element(find.byKey(const Key('v3-appearance'))))
            .brightness;
    expect(brightness(), Brightness.light);

    await tester.tap(
      find.descendant(
        of: find.byKey(const Key('v3-theme-mode')),
        matching: find.text(tr('深色')),
      ),
    );
    await tester.pumpAndSettle();
    expect(brightness(), Brightness.dark);

    final other = palettes.firstWhere((p) => p.id != 'aurora');
    await tester.ensureVisible(find.byKey(Key('v3-palette-${other.id}')));
    await tester.tap(find.byKey(Key('v3-palette-${other.id}')));
    await tester.pumpAndSettle();
    expect(prefs.palette.id, other.id);
    final m = Mimo.of(tester.element(find.byKey(const Key('v3-appearance'))));
    expect(m.accent.colors, other.accent);

    final saved = await SharedPreferences.getInstance();
    expect(saved.getString(V3UiPrefs.themeKey), 'dark');
    expect(saved.getString(V3UiPrefs.paletteKey), other.id);

    // A fresh start reads them back.
    final again = await V3UiPrefs.load();
    expect(again.themeMode, ThemeMode.dark);
    expect(again.palette.id, other.id);
    again.dispose();
    prefs.dispose();
  });

  testWidgets('the home view is saved and read back', (tester) async {
    // A first run (no ui.mode yet) opens on the globe, as 1.0.x did.
    final prefs = await V3UiPrefs.load();
    expect(prefs.homeView, V3HomeView.earth);
    expect(prefs.space, isTrue);
    prefs.homeView = V3HomeView.simple;
    await tester.pump();
    final saved = await SharedPreferences.getInstance();
    expect(saved.getString(V3UiPrefs.homeKey), 'standard');
    final again = await V3UiPrefs.load();
    expect(again.homeView, V3HomeView.simple);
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
    await _pump(tester, c, V3UiPrefs());
    await c.selectProfile(_profileId);
    await tester.pumpAndSettle();

    final power = find.byKey(const Key('v3-power'));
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

    final modes = find.byKey(const Key('v3-mode-switch')).first;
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
    final device = V3RemoteDevice.create(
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
      V3UiPrefs(),
      targets: V3RemoteTargets(
        devices: [device],
        current: device,
        onSelect: (id) => selected = id,
        onAdd: (_) async {},
        onRemove: (_) async {},
      ),
    );
    expect(find.byKey(const Key('v3-remote-banner')), findsOneWidget);
    expect(find.byKey(const Key('v3-target-switcher')), findsOneWidget);
    // No local system proxy, process or TUN pills for a router.
    expect(find.byKey(const Key('v3-takeover-sys')), findsNothing);
    expect(find.byKey(const Key('v3-takeover-tun')), findsNothing);
    expect(find.text(tr('设置为系统代理')), findsNothing);
    expect(find.text(tr('开启路由器的网关接管')), findsOneWidget);

    await tester.tap(find.byKey(const Key('v3-remote-back')));
    await tester.pumpAndSettle();
    expect(selected, isNull);
  });

  testWidgets('a local session offers the system proxy pill', (tester) async {
    _size(tester, const Size(1280, 800));
    final c = await _start(_Api());
    await _pump(tester, c, V3UiPrefs());
    expect(find.byKey(const Key('v3-remote-banner')), findsNothing);
    expect(find.byKey(const Key('v3-target-switcher')), findsNothing);
    expect(find.byKey(const Key('v3-takeover-sys')), findsWidgets);
  });

  /// Connected, with a profile chosen: every inner page has content.
  Future<(_Api, V3Controller)> serving(WidgetTester tester, Size size) async {
    _size(tester, size);
    final api = _Api()..active = true;
    final c = await _start(api);
    await c.selectProfile(_profileId);
    await _pump(tester, c, V3UiPrefs());
    return (api, c);
  }

  for (final size in const [Size(1280, 800), Size(390, 844)]) {
    testWidgets('the four inner pages draw the 1.0.x cards at $size', (
      tester,
    ) async {
      final (_, c) = await serving(tester, size);
      Future<void> open(String page) async {
        await tester.tap(find.byKey(Key('v3-nav-$page')));
        await tester.pumpAndSettle();
        expect(tester.takeException(), isNull, reason: page);
      }

      await open('proxies');
      expect(find.byKey(const Key('v3-proxy-group-Main')), findsOneWidget);
      expect(find.byKey(const Key('v3-proxy-Main-A')), findsOneWidget);
      // The node's protocol from the profile, beside its name.
      expect(
        find.descendant(
          of: find.byKey(const Key('v3-proxy-Main-A')),
          matching: find.text('Shadowsocks'),
        ),
        findsOneWidget,
      );

      await open('profiles');
      expect(find.byKey(const Key('v3-profile-card-42')), findsOneWidget);
      expect(
        find.descendant(
          of: find.byKey(const Key('v3-profile-card-42')),
          matching: find.text(tr('当前')),
        ),
        findsOneWidget,
      );
      expect(find.byKey(const Key('v3-rule-source-dropdown')), findsOneWidget);
      expect(find.byKey(const Key('v3-node-fav-1')), findsOneWidget);

      await open('connections');
      await c.telemetry.refreshConnections();
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-conn-summary')), findsOneWidget);
      expect(find.text('api.github.com:443'), findsOneWidget);
      expect(find.text(tr('出口：{0}', ['Main → A'])), findsOneWidget);
      expect(find.byKey(const Key('v3-conn-close-c1')), findsOneWidget);

      await open('settings');
      expect(find.byKey(const Key('v3-legacy-migrate')), findsNothing);
      expect(find.byType(SettingsGroup), findsAtLeastNWidgets(4));
      for (final key in ['v3-appearance', 'v3-palette', 'v3-language']) {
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
    await tester.tap(find.byKey(const Key('v3-nav-proxies')));
    await tester.pumpAndSettle();

    await tester.tap(find.byKey(const Key('v3-proxy-Main-B')));
    await tester.pumpAndSettle();
    expect(api.submitted, ['select']);
    expect(c.proxyGroups.single.current, 'B');
    expect(find.text(tr('{0} · 当前：{1}', ['Selector', 'B'])), findsOneWidget);

    await tester.tap(find.byKey(const Key('v3-proxy-test-Main')));
    await tester.pumpAndSettle();
    expect(api.delayed, unorderedEquals(['A', 'B']));
    Finder badge(String node, String ms) => find.descendant(
      of: find.byKey(Key('v3-proxy-Main-$node')),
      matching: find.text(ms),
    );
    expect(badge('A', '88'), findsOneWidget);
    expect(badge('B', '520'), findsOneWidget);
    // Green under 150 ms, red over 400 ms.
    final m = Mimo.of(tester.element(find.byKey(const Key('v3-proxy-Main-A'))));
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
