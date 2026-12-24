import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_earth_page.dart';
import 'package:mimox/v3/v3_node_builder_page.dart';
import 'package:mimox/v3/v3_node_draft.dart';

class _EarthApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  final probed = <String>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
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
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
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
  Future<List<V3Profile>> profiles() async => [
    V3Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'nodeCount': '2',
      'primaryGroup': 'Proxy',
    }),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String id) async =>
      V3ProfileDetail.fromJson({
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
  Future<List<V3ProxyGroup>> proxies() async => [
    V3ProxyGroup.fromJson({
      'name': 'Proxy',
      'type': 'Selector',
      'current': '香港 01',
      'options': ['香港 01', '美国 01'],
    }),
  ];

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

  group('1.0.15 node parameter mutual exclusions', () {
    test('VMess/Trojan + XHTTP disables mihomo, insecure and dialer-proxy', () {
      final d = V3NodeDraft()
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
      final d = V3NodeDraft()
        ..proto = NodeProto.trojan
        ..sec = NodeSec.tls
        ..insecure = true
        ..pinSha256 = 'a' * 64;
      d.normalize();
      expect(d.insecureAllowed, isFalse);
      expect(d.insecure, isFalse);
    });

    test('REALITY disables ECH and keeps non-empty client-fingerprint', () {
      final d = V3NodeDraft()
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
        final d = V3NodeDraft()
          ..proto = NodeProto.hysteria2
          ..dialerProxy = 'Airport-VLESS';
        d.normalize();
        expect(d.requiresUdpFront, isTrue);
        expect(d.dialerProxy, 'Airport-VLESS');
        expect(d.xrayOk, isFalse);
        expect(d.mihomoOk, isTrue);
      },
    );

    test('Xray blockers match 1.0.15 for h2, SS plugin, AWG, low Hy2 bw', () {
      expect(
        (V3NodeDraft()
              ..proto = NodeProto.vless
              ..net = NodeNet.h2)
            .xrayOk,
        isFalse,
      );
      expect(
        (V3NodeDraft()
              ..proto = NodeProto.shadowsocks
              ..ssObfs = 'http')
            .xrayOk,
        isFalse,
      );
      expect(
        (V3NodeDraft()
              ..proto = NodeProto.wireguard
              ..awg['jc'] = '4')
            .xrayOk,
        isFalse,
      );
      expect(
        (V3NodeDraft()
              ..proto = NodeProto.hysteria2
              ..up = '100 Kbps')
            .xrayOk,
        isFalse,
      );
      expect((V3NodeDraft()..proto = NodeProto.tuic).xrayOk, isFalse);
      expect((V3NodeDraft()..proto = NodeProto.openvpn).xrayOk, isFalse);
    });

    testWidgets('builder hides ALPN under REALITY and incompatible engines', (
      tester,
    ) async {
      final api = _EarthApi();
      final c = V3Controller(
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

      await tester.pumpWidget(_app(V3NodeBuilderPage(c)));
      await tester.pumpAndSettle();

      // Default is VLESS + TCP + REALITY: ALPN must be hidden, both engines shown.
      expect(find.text('ALPN'), findsNothing);
      expect(find.byKey(const Key('v3-node-engine-mihomo')), findsOneWidget);
      expect(find.byKey(const Key('v3-node-engine-xray')), findsOneWidget);

      // Switch to TUIC v5: Xray engine option must disappear.
      await tester.tap(find.text('VLESS').first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('TUIC v5').last);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-node-engine-mihomo')), findsOneWidget);
      expect(find.byKey(const Key('v3-node-engine-xray')), findsNothing);
    });
  });

  group('Earth home region probe and node-list expand cue', () {
    testWidgets(
      'desktop Earth probes region on bolt tap and expands all nodes',
      (tester) async {
        final api = _EarthApi();
        final c = V3Controller(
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
              body: V3EarthPage(c: c, onBack: () {}),
            ),
          ),
        );
        await tester.pumpAndSettle();

        // Clicking region DelayPill probes that region without opening bottom sheet.
        await tester.tap(find.byKey(const Key('v3-earth-region-probe-HK')));
        await tester.pumpAndSettle();
        expect(api.probed, ['香港 01']);

        // Desktop current node shows expand cue and opens full node picker dialog.
        expect(find.byKey(const Key('v3-earth-expand-nodes')), findsOneWidget);
        expect(find.text('2 节点'), findsOneWidget);
        await tester.tap(find.byKey(const Key('v3-earth-current-node')));
        await tester.pumpAndSettle();
        expect(find.byType(Dialog), findsOneWidget);
        expect(find.text('美国 01'), findsOneWidget);
      },
    );

    testWidgets('phone Earth shows node-list expand cue and opens all nodes', (
      tester,
    ) async {
      final api = _EarthApi();
      final c = V3Controller(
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
            body: V3EarthPage(c: c, onBack: () {}),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.byKey(const Key('v3-earth-expand-nodes')), findsOneWidget);
      expect(find.text('2 节点'), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-earth-current-node')));
      await tester.pumpAndSettle();
      expect(find.byType(Dialog), findsOneWidget);
      expect(find.text('美国 01'), findsOneWidget);
    });
  });

  test('availableDialerTargets returns any protocol node/group and filters HTTP for UDP', () async {
    final api = _ChainApi();
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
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
  Future<List<V3Profile>> profiles() async => [
    V3Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'nodeCount': '4',
    }),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String id) async =>
      V3ProfileDetail.fromJson({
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
