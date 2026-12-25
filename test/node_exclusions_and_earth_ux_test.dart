import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/earth/earth_page.dart';
import 'package:mimox/nodes/node_builder_page.dart';
import 'package:mimox/nodes/node_draft.dart';

class _EarthApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final probed = <String>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': [
      'profiles.list',
      'settings.get',
      'session.inspect',
      'session.proxies',
      'session.delay',
      'session.submit',
      'library.node',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'inst-1',
    'eventSeq': '1',
    'status': 'Active',
    'catalogEpoch': '1',
    'generation': '1',
    'active': {
      'deploymentId': 'd1',
      'profileId': '1',
      'planId': 'plan1',
      'mixedPort': 7890,
    },
    'resources': {
      'core': {'requested': true, 'observed': 'on', 'owner': 'mimox'},
      'systemProxy': {'requested': true, 'observed': 'on', 'owner': 'mimox'},
    },
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'nodeCount': '2',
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
          {'id': '1', 'name': '香港 01'},
          {'id': '2', 'name': '美国 01'},
        ],
      });

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mixedPort': 7890});

  @override
  Future<LiveGroups> proxies() async => LiveGroups([
    ProxyGroup.fromJson({
      'name': 'Proxy',
      'type': 'Selector',
      'current': '香港 01',
      'options': ['香港 01', '美国 01'],
    }),
  ]);

  @override
  Future<int> delay(
    String name, {
    String url = 'https://www.gstatic.com/generate_204',
    int timeoutMs = 5000,
  }) async {
    probed.add(name);
    return 42;
  }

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

  group('node parameter mutual exclusions', () {
    test('VMess/Trojan + XHTTP disables mihomo, insecure and dialer-proxy', () {
      final d = NodeDraft()
        ..proto = NodeProto.vmess
        ..net = NodeNet.xhttp
        ..sec = NodeSec.tls
        ..insecure = true
        ..dialerProxy = 'Transit-VLESS';
      d.normalize();
      expect(d.mihomoOk, isFalse);
      expect(d.xrayOk, isTrue);
      expect(d.recommended, 'xray');
      expect(d.insecureAllowed, isFalse);
      expect(d.insecure, isFalse);
      expect(d.dialerProxy, isEmpty);
    });

    test('pinned SHA-256 disables insecure skip-cert-verify', () {
      final d = NodeDraft()
        ..proto = NodeProto.trojan
        ..sec = NodeSec.tls
        ..insecure = true
        ..pinSha256 = 'a' * 64;
      d.normalize();
      expect(d.insecureAllowed, isFalse);
      expect(d.insecure, isFalse);
    });

    test('REALITY disables ECH and keeps non-empty client-fingerprint', () {
      final d = NodeDraft()
        ..proto = NodeProto.vless
        ..net = NodeNet.tcp
        ..sec = NodeSec.reality
        ..echEnable = true
        ..fingerprint = '';
      d.normalize();
      expect(d.echEnable, isFalse);
      expect(d.fingerprint, 'chrome');
    });

    test(
      'UDP protocols require UDP front proxy and disable Xray when chained',
      () {
        final d = NodeDraft()
          ..proto = NodeProto.hysteria2
          ..dialerProxy = 'Airport-VLESS';
        d.normalize();
        expect(d.requiresUdpFront, isTrue);
        expect(d.dialerProxy, 'Airport-VLESS');
        expect(d.xrayOk, isFalse);
        expect(d.mihomoOk, isTrue);
      },
    );

    test('Xray runs VLESS without encryption only on private servers', () {
      NodeDraft plain(String server, [String encryption = 'none']) =>
          NodeDraft.fromSpec({
            'type': 'vless',
            'server': server,
            'port': 80,
            'network': 'ws',
            'encryption': encryption,
          });
      for (final s in ['edge.example.com', '8.8.8.8', '2606:4700::1111']) {
        expect(plain(s).xrayOk, isFalse, reason: s);
        expect(plain(s).recommended, 'mihomo');
        expect(plain(s, 'mlkem768x25519plus.native.1rtt.x').xrayOk, isTrue);
      }
      for (final s in ['192.168.1.2', '172.20.0.1', '[fd00::1]', 'nas.lan']) {
        expect(plain(s).xrayOk, isTrue, reason: s);
      }
      expect(
        (NodeDraft()
              ..proto = NodeProto.shadowsocks
              ..ssCipher = 'none')
            .xrayOk,
        isFalse,
      );
    });

    test('Xray blockers for h2, SS plugin, AWG, low Hy2 bw', () {
      expect(
        (NodeDraft()
              ..proto = NodeProto.vless
              ..net = NodeNet.h2)
            .xrayOk,
        isFalse,
      );
      expect(
        (NodeDraft()
              ..proto = NodeProto.shadowsocks
              ..ssObfs = 'http')
            .xrayOk,
        isFalse,
      );
      expect(
        (NodeDraft()
              ..proto = NodeProto.wireguard
              ..awg['jc'] = '4')
            .xrayOk,
        isFalse,
      );
      expect(
        (NodeDraft()
              ..proto = NodeProto.hysteria2
              ..up = '100 Kbps')
            .xrayOk,
        isFalse,
      );
      expect((NodeDraft()..proto = NodeProto.tuic).xrayOk, isFalse);
      expect((NodeDraft()..proto = NodeProto.openvpn).xrayOk, isFalse);
    });

    testWidgets('builder hides ALPN under REALITY and incompatible engines', (
      tester,
    ) async {
      final api = _EarthApi();
      final c = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
        telemetryEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();

      tester.view.physicalSize = const Size(900, 1600);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      await tester.pumpWidget(_app(NodeBuilderPage(c)));
      await tester.pumpAndSettle();

      // Default is VLESS + TCP + REALITY: ALPN must be hidden, both engines shown.
      expect(find.text('ALPN'), findsNothing);
      expect(find.byKey(const Key('node-engine-mihomo')), findsOneWidget);
      expect(find.byKey(const Key('node-engine-xray')), findsOneWidget);

      // Switch to TUIC v5: Xray engine option must disappear.
      await tester.tap(find.text('VLESS').first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('TUIC v5').last);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('node-engine-mihomo')), findsOneWidget);
      expect(find.byKey(const Key('node-engine-xray')), findsNothing);
    });
  });

  group('Earth home region probe and node-list expand cue', () {
    testWidgets(
      'desktop Earth probes region on bolt tap and expands all nodes',
      (tester) async {
        final api = _EarthApi();
        final c = AppController(
          api,
          refreshEvery: const Duration(hours: 1),
          telemetryEvery: const Duration(hours: 1),
        );
        addTearDown(c.dispose);
        await c.start();

        tester.view.physicalSize = const Size(1280, 900);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(tester.view.resetPhysicalSize);
        addTearDown(tester.view.resetDevicePixelRatio);

        await tester.pumpWidget(
          _app(
            Scaffold(
              body: EarthPage(c: c, onBack: () {}),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Clicking region DelayPill probes that region without opening bottom sheet.
        await tester.tap(find.byKey(const Key('earth-region-probe-HK')));
        await tester.pumpAndSettle();
        expect(api.probed, ['香港 01']);

        // Desktop current node shows expand cue and opens full node picker dialog.
        expect(find.byKey(const Key('earth-expand-nodes')), findsOneWidget);
        expect(find.text('2 节点'), findsOneWidget);
        await tester.tap(find.byKey(const Key('earth-current-node')));
        await tester.pumpAndSettle();
        expect(find.byType(Dialog), findsOneWidget);
        expect(find.text('美国 01'), findsOneWidget);
      },
    );

    testWidgets('phone Earth shows node-list expand cue and opens all nodes', (
      tester,
    ) async {
      final api = _EarthApi();
      final c = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
        telemetryEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();

      tester.view.physicalSize = const Size(420, 860);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(tester.view.resetPhysicalSize);
      addTearDown(tester.view.resetDevicePixelRatio);

      await tester.pumpWidget(
        _app(
          Scaffold(
            body: EarthPage(c: c, onBack: () {}),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('earth-expand-nodes')), findsOneWidget);
      expect(find.text('2 节点'), findsOneWidget);
      await tester.tap(find.byKey(const Key('earth-current-node')));
      await tester.pumpAndSettle();
      expect(find.byType(Dialog), findsOneWidget);
      expect(find.text('美国 01'), findsOneWidget);
    });
  });

  test('availableDialerTargets returns any protocol node/group and filters HTTP for UDP', () async {
    final api = _ChainApi();
    final c = AppController(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    await c.start();

    final all = await c.editor.dialerTargets(excludeNodeId: '1');
    expect(all.groups, ['Proxy']);
    expect(all.nodes.map((n) => (n.name, n.type)).toList(), [
      ('Transit-VLESS', 'vless'),
      ('Jump-HTTP', 'http'),
      ('Exit-S5', 'socks5'),
    ]);

    final udpOnly = await c.editor.dialerTargets(
      excludeNodeId: '1',
      requireUdp: true,
    );
    expect(udpOnly.nodes.map((n) => (n.name, n.type)).toList(), [
      ('Transit-VLESS', 'vless'),
      ('Exit-S5', 'socks5'),
    ]);
  });
}

class _ChainApi extends _EarthApi {
  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'nodeCount': '4',
    }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {'id': id, 'name': 'Main', 'kind': 'subscription'},
        'groups': [
          {'name': 'Proxy'},
          {'name': 'GLOBAL'},
        ],
        'nodes': [
          {'id': '1', 'name': 'Self-Trojan', 'type': 'trojan'},
          {'id': '2', 'name': 'Transit-VLESS', 'type': 'vless'},
          {'id': '3', 'name': 'Jump-HTTP', 'type': 'http'},
          {'id': '4', 'name': 'Exit-S5', 'type': 'socks5'},
        ],
      });
}
