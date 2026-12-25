// Widget & unit tests for the Android client flow:
// - ensureControlPlane() runs before attaching in attachOnly mode
// - prepareVpn() granted vs declined branches
// - Android connect/switch always sends systemProxy: true
// - Desktop flow never touches Android MethodChannel("mimox/app")

import 'dart:io';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/app.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/platform/daemon_process.dart';
import 'package:mimox/platform/host_bridge.dart';

const _profileId = '101';

Map<String, dynamic> _snapshot(String status) => {
  'instanceId': 'i',
  'eventSeq': '1',
  'generation': '1',
  'catalogEpoch': '1',
  'status': status,
  if (status != 'Idle')
    'active': {
      'deploymentId': 'd1',
      'planId': 'p1',
      'profileId': _profileId,
      'mixedPort': 43001,
      'selections': {'Main': 'A'},
    },
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': {
      'requested': status != 'Idle',
      'observed': status == 'Idle' ? 'off' : 'on',
      'owner': status == 'Idle' ? 'none' : 'mimox',
      'target': '',
    },
    'systemProxy': {
      'requested': status != 'Idle',
      'observed': status == 'Idle' ? 'off' : 'on',
      'owner': status == 'Idle' ? 'none' : 'mimox',
      'target': status == 'Idle' ? '' : 'vpn:d1',
    },
  },
};

class _FakeApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  _FakeApi(this.snapshot);

  Map<String, dynamic> snapshot;
  final submitted = <(String, Map<String, dynamic>)>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': <String>[],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => const [
    Profile(id: _profileId, name: 'Android Profile', kind: 'subscription'),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Android Profile',
          'kind': 'subscription',
          'urlOrigin': 'https://example.invalid',
        },
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  /// The control plane is gone with `:core`.
  bool dead = false;

  @override
  Future<SessionSnapshot> inspect() async {
    if (dead) throw ApiException(0, 'Transport', 'Connection refused');
    return SessionSnapshot.fromJson(snapshot);
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add((command, payload.toJson()));
    if (command == 'start' || command == 'switch') {
      snapshot = _snapshot('Active');
    } else if (command == 'stop') {
      snapshot = _snapshot('Idle');
    }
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

class _FakeHostBridge implements HostBridge {
  _FakeHostBridge({this.ensureError, this.grantVpn = true});

  Object? ensureError;
  void Function()? onEnsure;
  bool grantVpn;
  int ensureCalls = 0;
  int prepareCalls = 0;

  @override
  Future<void> ensureControlPlane() async {
    ensureCalls++;
    if (ensureError != null) throw ensureError!;
    onEnsure?.call();
  }

  @override
  Future<bool> prepareVpn() async {
    prepareCalls++;
    return grantVpn;
  }
}

void main() {
  TestWidgetsFlutterBinding.ensureInitialized();

  const channel = MethodChannel('mimox/app');

  tearDown(() {
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(channel, null);
  });

  test(
    'MethodChannelHostBridge maps ensureControlPlane and prepareVpn',
    () async {
      final calls = <String>[];
      var grant = true;
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(channel, (call) async {
            calls.add(call.method);
            switch (call.method) {
              case 'ensureControlPlane':
                return null;
              case 'prepareVpn':
                return grant;
              default:
                return null;
            }
          });

      const bridge = MethodChannelHostBridge();
      await bridge.ensureControlPlane();
      expect(await bridge.prepareVpn(), isTrue);
      grant = false;
      expect(await bridge.prepareVpn(), isFalse);
      expect(calls, ['ensureControlPlane', 'prepareVpn', 'prepareVpn']);

      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(channel, (call) async {
            throw PlatformException(code: 'control_plane', message: 'no .so');
          });
      await expectLater(
        bridge.ensureControlPlane(),
        throwsA(
          isA<LaunchException>().having((e) => e.message, 'message', 'no .so'),
        ),
      );
      await expectLater(
        bridge.prepareVpn(),
        throwsA(
          isA<ApiException>().having((e) => e.code, 'code', 'VpnPrepareFailed'),
        ),
      );
    },
  );

  testWidgets(
    'attachOnly calls ensureControlPlane before attach and surfaces errors',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('mimox-v3-android-host-');
      addTearDown(() => dir.deleteSync(recursive: true));
      final bridge = _FakeHostBridge(
        ensureError: LaunchException('libmimox_controlplane.so missing'),
      );

      await tester.runAsync(() async {
        await tester.pumpWidget(
          MimoApp(dataDir: dir.path, attachOnly: true, hostBridge: bridge),
        );
        await Future<void>.delayed(const Duration(milliseconds: 100));
      });
      await tester.pump();

      expect(bridge.ensureCalls, 1);
      expect(find.text(tr('MimoX 控制面尚未就绪')), findsOneWidget);
      expect(
        find.textContaining('libmimox_controlplane.so missing'),
        findsOneWidget,
      );

      // Retry invokes ensureControlPlane again.
      bridge.ensureError = null;
      await tester.runAsync(() async {
        await tester.tap(find.widgetWithText(FilledButton, tr('重试')));
        await Future<void>.delayed(const Duration(milliseconds: 100));
      });
      await tester.pump();
      expect(bridge.ensureCalls, 2);
      expect(find.textContaining('not serving yet'), findsOneWidget);
    },
  );

  test(
    'a lost core process is started again and never shown connected',
    () async {
      final api = _FakeApi(_snapshot('Active'));
      final bridge = _FakeHostBridge();
      final controller = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
        hostBridge: bridge,
        revive: () async {
          await bridge.ensureControlPlane();
          return true;
        },
        captureIsVpn: true,
      );
      addTearDown(controller.dispose);
      final notices = <String>[];
      controller.notices.listen(notices.add);
      await controller.start();
      expect(controller.serving, isTrue);

      // :core died and cannot be bound yet.
      api.dead = true;
      bridge.ensureError = LaunchException('core process exited');
      await controller.refreshSession();
      expect(controller.live, isFalse);
      expect(controller.lastError, contains('core process exited'));

      // The next refresh brings the control plane back, with no session.
      bridge
        ..ensureError = null
        ..onEnsure = () {
          api
            ..dead = false
            ..snapshot = _snapshot('Idle');
        };
      await controller.refreshSession();
      expect(controller.sessionSnapshot?.status, 'Idle');
      expect(controller.lastError, isNull);
      expect(notices, hasLength(1), reason: 'the loss is told once');

      // It connects again without restarting the app.
      await controller.connect(_profileId);
      expect(controller.serving, isTrue);
      expect(api.submitted.last.$1, 'start');
      expect(bridge.ensureCalls, 2);
    },
  );

  test('an engine that exited during a session is told once', () async {
    final api = _FakeApi(_snapshot('Active'));
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
      hostBridge: _FakeHostBridge(),
      captureIsVpn: true,
    );
    addTearDown(controller.dispose);
    final notices = <String>[];
    controller.notices.listen(notices.add);
    await controller.start();

    final lost = _snapshot('Degraded');
    (lost['resources'] as Map<String, dynamic>)['core'] = {
      'requested': true,
      'observed': 'unknown',
      'owner': 'unknown',
      'target': '',
    };
    api.snapshot = lost;
    await controller.refreshSession();
    await controller.refreshSession();
    expect(controller.serving, isFalse);
    expect(notices, hasLength(1));
  });

  testWidgets('Android connect checks prepareVpn and pins systemProxy=true', (
    tester,
  ) async {
    final api = _FakeApi(_snapshot('Idle'));
    final bridge = _FakeHostBridge(grantVpn: false);
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
      hostBridge: bridge,
      captureIsVpn: true,
    );
    addTearDown(controller.dispose);
    await controller.start();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: HomeShell(controller: controller),
      ),
    );
    await tester.pumpAndSettle();

    // Android mode hides the optional desktop system-proxy chip.
    expect(find.text(tr('同时设为系统代理')), findsNothing);

    // Declined VPN consent: shows error and never calls api.submit.
    await tester.ensureVisible(find.byKey(const Key('connect')));
    await tester.tap(find.byKey(const Key('connect')));
    await tester.pumpAndSettle();
    expect(bridge.prepareCalls, 1);
    expect(api.submitted, isEmpty);
    expect(controller.lastError, contains('PermissionDenied'));
    expect(find.text(tr('未获得 VPN 授权，请允许后重试。')), findsOneWidget);

    // Granted VPN consent: sends start with systemProxy: true.
    bridge.grantVpn = true;
    await tester.ensureVisible(find.byKey(const Key('connect')));
    await tester.tap(find.byKey(const Key('connect')));
    await tester.pumpAndSettle();
    expect(bridge.prepareCalls, 2);
    expect(api.submitted.length, 1);
    expect(api.submitted.last.$1, 'start');
    expect(api.submitted.last.$2, {
      'profileId': _profileId,
      'systemProxy': true,
    });
    expect(controller.lastError, isNull);

    // Switching while live also checks prepareVpn and sends systemProxy: true.
    await tester.ensureVisible(find.byKey(const Key('connect')));
    await tester.tap(find.byKey(const Key('connect')));
    await tester.pumpAndSettle();
    expect(bridge.prepareCalls, 3);
    expect(api.submitted.length, 2);
    expect(api.submitted.last.$1, 'switch');
    expect(api.submitted.last.$2, {
      'profileId': _profileId,
      'systemProxy': true,
    });
  });

  testWidgets('The desktop flow never invokes Android MethodChannel', (
    tester,
  ) async {
    var channelCalls = 0;
    TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
        .setMockMethodCallHandler(channel, (call) async {
          channelCalls++;
          return null;
        });

    final api = _FakeApi(_snapshot('Idle'));
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();

    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: HomeShell(controller: controller),
      ),
    );
    await tester.pumpAndSettle();

    // Desktop keeps the optional system-proxy chip and sends no systemProxy when unchecked.
    expect(find.text(tr('同时设为系统代理')), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('connect')));
    await tester.tap(find.byKey(const Key('connect')));
    await tester.pumpAndSettle();

    expect(channelCalls, 0);
    expect(api.submitted.length, 1);
    expect(api.submitted.single.$1, 'start');
    expect(api.submitted.single.$2, {'profileId': _profileId});
  });
}
