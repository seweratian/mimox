import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/settings/advanced_settings_page.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/settings/connections_page.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/settings/dns_page.dart';
import 'package:mimox/platform/host_bridge.dart';
import 'package:mimox/profiles/rules_page.dart';
import 'package:mimox/home/session_details.dart';

class _NoopHostBridge implements HostBridge {
  @override
  Future<void> ensureControlPlane() async {}

  @override
  Future<bool> prepareVpn() async => true;
}

class _ParityApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  _ParityApi({required this.capsJson, this.connsJson = const []});

  final Map<String, dynamic> capsJson;
  final List<Map<String, dynamic>> connsJson;
  final List<(String, CommandPayload)> submitted = [];

  static const _ops = [
    'settings.get',
    'settings.set',
    'session.submit',
    'session.inspect',
    'session.connections',
    'session.closeConnection',
    'session.repairSystemProxy',
    'rule.list',
    'rule.upsert',
    'rule.delete',
  ];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': _ops,
    'capabilities': capsJson,
  });

  @override
  Future<SessionSnapshot> inspect() async {
    final active = connsJson.isNotEmpty;
    return SessionSnapshot.fromJson({
      'instanceId': 'inst-1',
      'eventSeq': '1',
      'status': active ? 'Active' : 'Idle',
      'catalogEpoch': '1',
      'generation': '1',
      if (active)
        'active': {
          'deploymentId': 'd1',
          'profileId': '1',
          'planId': 'plan1',
          'mixedPort': 7890,
        },
      'resources': {
        'core': {
          'requested': active,
          'observed': active ? 'on' : 'off',
          'owner': active ? 'mimox' : 'none',
        },
        'systemProxy': {
          'requested': active,
          'observed': active ? 'on' : 'off',
          'owner': active ? 'mimox' : 'none',
        },
      },
      'capabilities': capsJson,
    });
  }

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': '1',
      'name': 'Main',
      'kind': 'subscription',
      'nodeCount': 1,
    }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {'id': id, 'name': 'Main', 'kind': 'subscription'},
        'groups': [
          {'name': 'Proxy'},
        ],
        'nodes': [
          {'id': 'n1', 'name': 'Node 1'},
        ],
      });

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({
    'mixedPort': 7890,
    'ipv6': true,
    'sniffer': true,
    'tunStack': 'gvisor',
    'tunMtu': 1500,
    'advanced': <String, dynamic>{},
  });

  @override
  Future<ConnectionsSnapshot> connections() async =>
      ConnectionsSnapshot.fromJson({
        'deploymentId': 'd1',
        'uploadTotal': '100',
        'downloadTotal': '200',
        'connections': connsJson,
      });

  @override
  Future<TrafficSnapshot> traffic() async =>
      TrafficSnapshot.fromJson({'up': '0', 'down': '0'});

  @override
  Future<LiveGroups> proxies() async => const LiveGroups([]);

  @override
  Future<List<CatalogRule>> rules(RuleSet set, {String? profileId}) async =>
      const [];

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add((command, payload));
    return CommandReceipt.fromJson({
      'clientId': 'test',
      'requestId': 'req-1',
      'command': command,
      'status': 'Succeeded',
      'catalogEpoch': '1',
      'generation': '2',
      'resources': {
        'core': {'requested': false, 'observed': 'off', 'owner': 'none'},
        'systemProxy': {'requested': false, 'observed': 'off', 'owner': 'none'},
      },
    });
  }

  @override
  void close() {}

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget _themed(Widget home) =>
    MaterialApp(theme: buildMimoTheme(Brightness.light), home: home);

void main() {
  setUp(() => L10n.english = false);

  testWidgets('Windows hides Android-only TUN keys and keeps DNS+TUN stack', (
    tester,
  ) async {
    final api = _ParityApi(
      capsJson: {
        'systemProxySupported': true,
        'privileged': {
          'serviceAvailable': false,
          'reason': 'ServiceNotInstalled',
        },
      },
    );
    final c = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
      telemetryEvery: const Duration(hours: 1),
    );
    addTearDown(c.dispose);
    await c.start();

    // AdvancedSettingsPage must NOT show Android-only TUN keys on Windows.
    await tester.pumpWidget(_themed(AdvancedSettingsPage(c)));
    await tester.pumpAndSettle();
    expect(find.text('端点无关 NAT'), findsNothing);
    expect(find.text('UDP 会话超时（秒）'), findsNothing);
    expect(find.text('DNS 与 TUN'), findsOneWidget);

    // DnsPage shows Windows mimox-svc TUN stack/MTU even before service install.
    tester.view.physicalSize = const Size(900, 1600);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(tester.view.resetPhysicalSize);
    addTearDown(tester.view.resetDevicePixelRatio);
    await tester.pumpWidget(_themed(DnsPage(c)));
    await tester.pumpAndSettle();
    expect(find.text('DNS 与 TUN'), findsOneWidget);
    expect(find.text('协议栈'), findsOneWidget);
    expect(find.text('MTU'), findsOneWidget);
  });

  testWidgets(
    'Android labels VPN takeover, hides per-program connections and process rules',
    (tester) async {
      final api = _ParityApi(
        capsJson: {'systemProxySupported': true},
        connsJson: [
          {
            'id': 'c1',
            'network': 'tcp',
            'type': 'HTTP',
            'host': 'example.com',
            'destinationIP': '93.184.216.34',
            'destinationPort': '443',
            'chains': ['Proxy'],
            'rule': 'MATCH',
            'rulePayload': '',
            'upload': '10',
            'download': '20',
          },
        ],
      );
      final c = AppController(
        api,
        hostBridge: _NoopHostBridge(),
        captureIsVpn: true,
        refreshEvery: const Duration(hours: 1),
        telemetryEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();
      await c.telemetry.refreshConnections();

      // Android keeps TUN endpoint-independent-nat / udp-timeout in AdvancedSettingsPage,
      // and hides desktop mimox-svc TUN stack/MTU in DnsPage.
      await tester.pumpWidget(_themed(AdvancedSettingsPage(c)));
      await tester.pumpAndSettle();
      expect(find.text('DNS 与 TUN'), findsNothing);
      await tester.scrollUntilVisible(find.text('端点无关 NAT'), 300);
      expect(find.text('端点无关 NAT'), findsOneWidget);

      await tester.pumpWidget(_themed(DnsPage(c)));
      await tester.pumpAndSettle();
      expect(find.text('协议栈'), findsNothing);

      // Session details says "VPN 接管", never "系统代理".
      await tester.pumpWidget(
        _themed(
          Scaffold(body: SingleChildScrollView(child: SessionDetails(c))),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('VPN 接管'), findsOneWidget);
      expect(find.text('系统代理'), findsNothing);

      // Connections page hides desktop "按程序" segment on Android.
      await tester.pumpWidget(_themed(Scaffold(body: ConnectionsPage(c))));
      await tester.pumpAndSettle();
      expect(find.text('按程序'), findsNothing);

      // Rules editor hides PROCESS-NAME / PROCESS-PATH on Android.
      await tester.pumpWidget(_themed(RulesPage(c)));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('add-rule')));
      await tester.pumpAndSettle();
      await tester.tap(find.text('DOMAIN-SUFFIX').first);
      await tester.pumpAndSettle();
      expect(find.text('PROCESS-NAME'), findsNothing);
      expect(find.text('PROCESS-PATH'), findsNothing);
    },
  );

  test('desktop connect guards saved systemProxy and privileged preferences by capability', () async {
    // Headless Linux: systemProxySupported=false, privileged=null.
    final headlessApi = _ParityApi(capsJson: {'systemProxySupported': false});
    final headless = AppController(
      headlessApi,
      refreshEvery: const Duration(hours: 1),
      telemetryEvery: const Duration(hours: 1),
    );
    headless.configureDesktopTakeover(
      initialCapture: true,
      initialPrivileged: 'tun',
    );
    addTearDown(headless.dispose);
    await headless.start();

    expect(headless.wantCapture, isFalse);
    expect(headless.preselectedPrivileged, 'off');
    await headless.connect('1');
    expect(headlessApi.submitted.single.$1, 'start');
    expect(headlessApi.submitted.single.$2.capture, isNull);
    expect(headlessApi.submitted.single.$2.privileged, isNull);

    // Windows after mimox-svc uninstall: systemProxySupported=true, serviceAvailable=false.
    final winApi = _ParityApi(
      capsJson: {
        'systemProxySupported': true,
        'privileged': {
          'serviceAvailable': false,
          'reason': 'ServiceNotInstalled',
        },
      },
    );
    final win = AppController(
      winApi,
      refreshEvery: const Duration(hours: 1),
      telemetryEvery: const Duration(hours: 1),
    );
    win.configureDesktopTakeover(
      initialCapture: true,
      initialPrivileged: 'tun',
    );
    addTearDown(win.dispose);
    await win.start();

    expect(win.wantCapture, isTrue);
    await win.connect('1');
    expect(winApi.submitted.single.$2.capture, isTrue);
    expect(winApi.submitted.single.$2.privileged, isNull);
  });
}
