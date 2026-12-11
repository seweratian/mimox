// OpenWrt remote control in the app (V3-F1): the pinned HTTPS endpoint,
// pairing links, the saved routers, and a router never being driven through
// this device's VPN, system proxy or daemon lifecycle.

import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart' show sha256;
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_deep_link.dart';
import 'package:mimox/v3/v3_host_bridge.dart';
import 'package:mimox/v3/v3_remote_devices.dart';
import 'package:mimox/v3/v3_remote_ui.dart';

import 'v3_client_test.dart' show FakeDaemon;

// A throwaway self-signed certificate for 127.0.0.1, a test fixture only.
const _testCert = '''-----BEGIN CERTIFICATE-----
MIIBkzCCATigAwIBAgIUXH80vRF2A/asDVqaL4OzDjjrR6UwCgYIKoZIzj0EAwIw
FTETMBEGA1UEAwwKTWltb1ggdGVzdDAgFw0yNjEyMDkxMTM0NTVaGA8yMTI2MTEx
NTExMzQ1NVowFTETMBEGA1UEAwwKTWltb1ggdGVzdDBZMBMGByqGSM49AgEGCCqG
SM49AwEHA0IABCz4qXn7sYhcl//fiff10xlFfa5pDF1b6hcoAHFqkQTNUNLORZ4D
SiLSiXdckVkBPGcJtBsHbhQRwvswDLhbX0ejZDBiMB0GA1UdDgQWBBRyuLkRod7L
HL9eJxPTdBsax57inzAfBgNVHSMEGDAWgBRyuLkRod7LHL9eJxPTdBsax57inzAP
BgNVHRMBAf8EBTADAQH/MA8GA1UdEQQIMAaHBH8AAAEwCgYIKoZIzj0EAwIDSQAw
RgIhAIfCG4zjGbY5QsSIYTb4L9DY06fN4fzyHfMVm2YRWeWOAiEAoQVEUSllqOL4
fumnrobvbdIjtu00JoyVSwm11ykjq/g=
-----END CERTIFICATE-----
''';
const _testKey = '''-----BEGIN PRIVATE KEY-----
MIGHAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBG0wawIBAQQgNX7IrJ9Bx0NC9ery
G254XiRQQ73xRSxE1Vbzgr005XShRANCAAQs+Kl5+7GIXJf/34n39dMZRX2uaQxd
W+oXKABxapEEzVDSzkWeA0oi0ol3XJFZATxnCbQbB24UEcL7MAy4W19H
-----END PRIVATE KEY-----
''';

String _certFingerprint() {
  final body = _testCert
      .split('\n')
      .where((l) => l.isNotEmpty && !l.startsWith('-----'))
      .join();
  return sha256.convert(base64.decode(body)).toString();
}

final _fp = 'ab' * 32;
const _token = 'remote-token-0123456789';

V3RemoteDevice _device({
  String name = 'Router',
  String address = '192.168.1.1:8443',
}) => V3RemoteDevice.create(
  name: name,
  address: address,
  certSha256: _fp,
  token: _token,
);

const _readonlyOps = [
  'profile.list',
  'profile.detail',
  'settings.get',
  'session.inspect',
  'session.watch',
  'session.result',
  'session.proxies',
  'session.connections',
  'session.traffic',
];
const _operatorOps = [
  ..._readonlyOps,
  'session.submit',
  'session.setSystemProxy',
  'session.repairSystemProxy',
  'session.delay',
  'session.mode',
  'session.closeConnection',
  'profile.refresh',
  'selection.set',
];

Map<String, dynamic> _idle() => {
  'instanceId': 'r',
  'eventSeq': '1',
  'generation': '1',
  'catalogEpoch': '1',
  'status': 'Idle',
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': {
      'requested': false,
      'observed': 'off',
      'owner': 'none',
      'target': '',
    },
    'systemProxy': {
      'requested': false,
      'observed': 'off',
      'owner': 'none',
      'target': '',
    },
  },
};

/// A router's API as a role sees it.
class _RemoteApi implements V3Api {
  _RemoteApi(this.role, this.operations);

  final String role;
  final List<String> operations;
  final submitted = <String>[];
  var closed = false;

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': operations,
    'capabilities': {'systemProxySupported': true},
    'remote': true,
    'role': role,
  });

  @override
  Future<List<V3Profile>> profiles() async => const [
    V3Profile(id: '7', name: 'Router Profile', kind: 'subscription'),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Router Profile',
          'kind': 'subscription',
        },
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson(_idle());

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    submitted.add(command);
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
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  void close() => closed = true;

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

class _Bridge implements V3HostBridge {
  var prepareCalls = 0;
  var ensureCalls = 0;

  @override
  Future<void> ensureControlPlane() async => ensureCalls++;

  @override
  Future<bool> prepareVpn() async {
    prepareCalls++;
    return true;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void _wide(WidgetTester tester) {
  tester.view
    ..physicalSize = const Size(1200, 900)
    ..devicePixelRatio = 1;
  addTearDown(tester.view.reset);
}

/// The widget test binding fakes every HttpClient; these tests need real ones.
void _realHttp() {
  final overrides = HttpOverrides.current;
  HttpOverrides.global = null;
  addTearDown(() => HttpOverrides.global = overrides);
}

void main() {
  setUp(() => L10n.english = false);

  group('V3Endpoint.remote', () {
    test('accepts host:port, a token and a 64-digit fingerprint only', () {
      final e = V3Endpoint.remote(
        address: '[fd00::1]:8443',
        token: _token,
        certSha256: _fp,
      );
      expect(e.remote, isTrue);
      expect(e.network, 'https');
      for (final (address, token, fp) in [
        ('192.168.1.1', _token, _fp),
        ('192.168.1.1:0', _token, _fp),
        ('192.168.1.1:70000', _token, _fp),
        ('http://192.168.1.1:8443', _token, _fp),
        ('192.168.1.1:8443', '', _fp),
        ('192.168.1.1:8443', 'a b', _fp),
        ('192.168.1.1:8443', _token, 'AB' * 32),
        ('192.168.1.1:8443', _token, 'ab' * 31),
      ]) {
        expect(
          () =>
              V3Endpoint.remote(address: address, token: token, certSha256: fp),
          throwsFormatException,
          reason: '$address $token $fp',
        );
      }
    });

    test('connects only to the pinned certificate', () async {
      _realHttp();
      final context = SecurityContext()
        ..useCertificateChainBytes(utf8.encode(_testCert))
        ..usePrivateKeyBytes(utf8.encode(_testKey));
      final server = await HttpServer.bindSecure(
        InternetAddress.loopbackIPv4,
        0,
        context,
      );
      final auth = <String?>[];
      server.listen((r) async {
        auth.add(r.headers.value('authorization'));
        r.response.headers.contentType = ContentType.json;
        r.response.write(
          jsonEncode({
            'version': 'v1',
            'operations': ['session.inspect'],
            'capabilities': <String, Object>{},
            'remote': true,
            'role': 'readonly',
          }),
        );
        await r.response.close();
      });
      addTearDown(() => server.close(force: true));
      final address = '127.0.0.1:${server.port}';

      final pinned = V3Client(
        V3Endpoint.remote(
          address: address,
          token: _token,
          certSha256: _certFingerprint(),
        ),
      );
      addTearDown(pinned.close);
      final hello = await pinned.hello();
      expect(hello.remote, isTrue);
      expect(hello.role, 'readonly');
      expect(auth, ['Bearer $_token']);

      final other = V3Client(
        V3Endpoint.remote(address: address, token: _token, certSha256: _fp),
      );
      addTearDown(other.close);
      await expectLater(
        other.hello(),
        throwsA(
          isA<V3ApiException>().having((e) => e.code, 'code', 'Transport'),
        ),
      );
      // The request never reached the server, so the token was not sent.
      expect(auth, hasLength(1));
    });
  });

  group('pairing links', () {
    test('parse mimox://remote with strict checks', () {
      final d = parseV3RemoteLink(
        'mimox://remote?addr=192.168.1.1%3A8443&fp=$_fp&token=$_token&name=OpenWrt',
      )!;
      expect(d.name, 'OpenWrt');
      expect(d.address, '192.168.1.1:8443');
      expect(d.certSha256, _fp);
      expect(d.token, _token);
      expect(d.toString(), isNot(contains(_token)));
      expect(
        parseV3RemoteLink(
          'mimox://remote?addr=router.lan:8443&fp=$_fp&token=t',
        )!.name,
        'router.lan:8443',
      );
      for (final bad in [
        'mimox://remote?addr=192.168.1.1:8443&fp=$_fp',
        'mimox://remote?addr=192.168.1.1&fp=$_fp&token=t',
        'mimox://remote?addr=192.168.1.1:8443&fp=xyz&token=t',
        'mimox://remote?addr=192.168.1.1:8443&fp=${'AB' * 32}&token=t',
        'mimox://remote?addr=192.168.1.1:8443&fp=$_fp&token=t&name=a%0Ab',
        'mimox://import?addr=192.168.1.1:8443&fp=$_fp&token=t',
        'https://remote?addr=192.168.1.1:8443&fp=$_fp&token=t',
        'mimox://remote?addr=192.168.1.1:8443&fp=$_fp&token=t%0Ax',
        'mimox://remote?addr=192.168.1.1:8443&fp=$_fp&tok\nen=t',
      ]) {
        expect(parseV3RemoteLink(bad), isNull, reason: bad);
      }
      // A subscription link stays a subscription link.
      final queue = V3LinkQueue()
        ..add('mimox://install-config?url=https://a.example/sub')
        ..add('mimox://remote?addr=192.168.1.1:8443&fp=$_fp&token=t');
      expect(queue.take(), isA<V3LinkImport>());
      expect(queue.take(), isA<V3RemoteDevice>());
    });

    testWidgets('a pairing link saves nothing until confirmed', (tester) async {
      final added = <V3RemoteDevice>[];
      final tested = <V3RemoteDevice>[];
      final targets = V3RemoteTargets(
        devices: const [],
        current: null,
        onSelect: (_) {},
        onAdd: (d) async => added.add(d),
        onRemove: (_) async {},
        tester: (d) async {
          tested.add(d);
          return V3Hello.fromJson({
            'version': 'v1',
            'operations': <String>[],
            'capabilities': <String, Object>{},
            'remote': true,
            'role': 'operator',
          });
        },
      );
      final controller = V3Controller(_RemoteApi('admin', const []));
      addTearDown(controller.dispose);
      final links = V3LinkQueue();
      await tester.pumpWidget(
        MaterialApp(
          home: V3LinkImporter(
            controller: controller,
            links: links,
            onPair: (context, d) => pairV3Remote(context, d, targets),
            child: const SizedBox(),
          ),
        ),
      );
      final link =
          'mimox://remote?addr=192.168.1.1:8443&fp=$_fp&token=$_token&name=OpenWrt';
      links.add(link);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-remote-pair-dialog')), findsOneWidget);
      expect(
        find.text(tr('证书指纹：{0}…', [_fp.substring(0, 16)])),
        findsOneWidget,
      );
      expect(find.textContaining(_token), findsNothing);
      await tester.tap(find.byKey(const Key('v3-remote-test')));
      await tester.pumpAndSettle();
      expect(tested, hasLength(1));
      expect(find.byKey(const Key('v3-remote-test-result')), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-remote-cancel')));
      await tester.pumpAndSettle();
      expect(added, isEmpty);

      links.add(link);
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-remote-add')));
      await tester.pumpAndSettle();
      expect(added.single.address, '192.168.1.1:8443');
    });
  });

  group('saved routers', () {
    test(
      'persist privately, replace by address and keep no token in toString',
      () async {
        final dir = await Directory.systemTemp.createTemp(
          'mimox-remote-devices',
        );
        addTearDown(() => dir.delete(recursive: true));
        final devices = await V3RemoteDevices.load(dir.path);
        expect(devices.devices, isEmpty);
        expect(File('${dir.path}/remote_devices.json').existsSync(), isFalse);
        final first = await devices.add(_device());
        await devices.updateRole(first.id, 'operator');
        final again = await devices.add(_device(name: 'Renamed'));
        expect(again.id, first.id);
        await devices.add(_device(name: 'Second', address: '10.0.0.1:8443'));

        final reloaded = await V3RemoteDevices.load(dir.path);
        expect(reloaded.devices.map((d) => d.name), ['Renamed', 'Second']);
        expect(reloaded.devices.first.token, _token);
        final file = File('${dir.path}/remote_devices.json');
        if (!Platform.isWindows) {
          expect(file.statSync().modeString(), 'rw-------');
        }
        await reloaded.remove(first.id);
        expect(
          (await V3RemoteDevices.load(dir.path)).devices.single.name,
          'Second',
        );
      },
    );
  });

  test('chmod failures fail the save, except a missing chmod on Android', () {
    ProcessResult exit(int code) => ProcessResult(0, code, '', '');
    Never missing(String _) => throw const ProcessException('chmod', []);
    for (final android in [false, true]) {
      expect(
        restrictV3PrivateFile('f', android: android, chmod: (_) => exit(0)),
        isTrue,
      );
      expect(
        restrictV3PrivateFile('f', android: android, chmod: (_) => exit(1)),
        isFalse,
        reason: 'a non-zero exit fails on android=$android',
      );
    }
    // Linux and macOS refuse; Android's files directory is UID-private.
    expect(restrictV3PrivateFile('f', android: false, chmod: missing), isFalse);
    expect(restrictV3PrivateFile('f', android: true, chmod: missing), isTrue);
  });

  group('workbench', () {
    Future<void> pump(
      WidgetTester tester,
      V3Controller controller,
      V3RemoteTargets targets,
    ) async {
      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: V3Workbench(
            controller: controller,
            legacyDetector: () async => const [],
            remoteTargets: targets,
          ),
        ),
      );
      await tester.pumpAndSettle();
    }

    V3RemoteTargets targetsOf(
      List<V3RemoteDevice> devices, [
      V3RemoteDevice? current,
    ]) => V3RemoteTargets(
      devices: devices,
      current: current,
      onSelect: (_) {},
      onAdd: (_) async {},
      onRemove: (_) async {},
    );

    testWidgets('no saved router means no switcher, only the settings card', (
      tester,
    ) async {
      _wide(tester);
      final controller = V3Controller(_RemoteApi('admin', const []));
      addTearDown(controller.dispose);
      await controller.start();
      await pump(tester, controller, targetsOf(const []));
      expect(find.byKey(const Key('v3-target-switcher')), findsNothing);
      expect(find.byKey(const Key('v3-remote-banner')), findsNothing);
      await tester.tap(find.byKey(const Key('v3-nav-settings')));
      await tester.pumpAndSettle();
      await tester.scrollUntilVisible(
        find.byKey(const Key('v3-remote-card')),
        300,
        scrollable: find.byType(Scrollable).last,
      );
      expect(find.byKey(const Key('v3-remote-add-button')), findsOneWidget);

      // One saved router brings the switcher; removing it hides it again.
      await pump(tester, controller, targetsOf([_device()]));
      expect(find.byKey(const Key('v3-target-switcher')), findsOneWidget);
      await pump(tester, controller, targetsOf(const []));
      expect(find.byKey(const Key('v3-target-switcher')), findsNothing);
    });

    testWidgets('a read-only router offers no writes', (tester) async {
      _wide(tester);
      final device = _device();
      final api = _RemoteApi('readonly', _readonlyOps);
      final controller = V3Controller(api, remote: true);
      addTearDown(controller.dispose);
      await controller.start();
      await pump(tester, controller, targetsOf([device], device));
      expect(find.byKey(const Key('v3-remote-banner')), findsOneWidget);
      expect(
        find.text(
          tr('正在控制远程设备：{0}（{1} · {2}）', [
            'Router',
            '192.168.1.1:8443',
            tr('只读'),
          ]),
        ),
        findsOneWidget,
      );
      final connect = tester.widget<ButtonStyleButton>(
        find.byKey(const Key('v3-connect')),
      );
      expect(connect.onPressed, isNull);
      expect(find.text(tr('网关接管 / 系统代理')), findsWidgets);

      await tester.tap(find.byKey(const Key('v3-nav-settings')));
      await tester.pumpAndSettle();
      expect(find.text(tr('备份')), findsNothing);
      expect(find.text(tr('从旧版 MimoX 迁移')), findsNothing);
      await tester.tap(find.byKey(const Key('v3-nav-profiles')));
      await tester.pumpAndSettle();
      expect(find.text(tr('导入订阅')), findsNothing);
      expect(api.submitted, isEmpty);
    });

    testWidgets('an operator router can connect but not import or back up', (
      tester,
    ) async {
      _wide(tester);
      final device = _device();
      final api = _RemoteApi('operator', _operatorOps);
      final controller = V3Controller(api, remote: true);
      addTearDown(controller.dispose);
      await controller.start();
      await pump(tester, controller, targetsOf([device], device));
      await tester.ensureVisible(find.byKey(const Key('v3-connect')));
      await tester.tap(find.byKey(const Key('v3-connect')));
      await tester.pumpAndSettle();
      expect(api.submitted, ['start']);
      await tester.tap(find.byKey(const Key('v3-nav-settings')));
      await tester.pumpAndSettle();
      expect(find.text(tr('备份')), findsNothing);
      await tester.tap(find.byKey(const Key('v3-nav-profiles')));
      await tester.pumpAndSettle();
      expect(find.text(tr('导入订阅')), findsNothing);
      expect(find.byTooltip(tr('更新订阅')), findsOneWidget);
      expect(find.byTooltip(tr('删除')), findsNothing);
    });
  });

  testWidgets(
    'switching to a router never touches the VPN, and leaving never stops it',
    (tester) async {
      _wide(tester);
      _realHttp();
      late FakeDaemon local;
      await tester.runAsync(() async {
        local = await FakeDaemon.start();
        local.handlers['/v1/hello'] = (_) => (
          200,
          {
            'version': 'v1',
            'operations': ['session.submit', 'session.inspect'],
            'capabilities': {'systemProxySupported': true},
          },
        );
        local.handlers['/v1/profiles'] = (_) => (200, <Object>[]);
        local.handlers['/v1/session/inspect'] = (_) => (200, _idle());
        local.handlers['/v1/settings'] = (_) => (200, {'mode': 'rule'});
        final saved = await V3RemoteDevices.load(local.dir.path);
        await saved.add(_device());
      });
      addTearDown(() => tester.runAsync(local.close));
      final bridge = _Bridge();
      final router = _RemoteApi('operator', _operatorOps);
      await tester.runAsync(() async {
        await tester.pumpWidget(
          V3DesktopApp(
            dataDir: local.dir.path,
            attachOnly: true,
            hostBridge: bridge,
            remoteApi: (_) => router,
          ),
        );
        await Future<void>.delayed(const Duration(milliseconds: 300));
      });
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-target-switcher')), findsOneWidget);
      expect(find.byKey(const Key('v3-remote-banner')), findsNothing);

      await tester.tap(find.byKey(const Key('v3-target-switcher')));
      await tester.pumpAndSettle();
      // Its size before the role the router reports is saved.
      final saved = File('${local.dir.path}/remote_devices.json');
      final before = saved.lengthSync();
      await tester.tap(find.text('Router').last);
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 100)),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-remote-banner')), findsOneWidget);
      // The role the router reported is remembered.
      // Polled by size: reading it would block the rename on Windows.
      for (
        var i = 0;
        i < 40 &&
            (saved.lengthSync() == before ||
                File('${saved.path}.tmp').existsSync());
        i++
      ) {
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 50)),
        );
        await tester.pump();
      }
      expect(saved.readAsStringSync(), contains('"role":"operator"'));

      await tester.ensureVisible(find.byKey(const Key('v3-connect')));

      await tester.tap(find.byKey(const Key('v3-connect')));
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 100)),
      );
      await tester.pumpAndSettle();
      expect(router.submitted, ['start']);
      expect(bridge.prepareCalls, 0);
      expect(local.requests['/v1/session/submit'], isNull);

      // Closing the app releases only this device's resources.
      await tester.pumpWidget(const SizedBox());
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 100)),
      );
      expect(router.submitted, ['start']);
      expect(router.closed, isTrue);
      expect(local.requests['/v1/daemon/shutdown'], isNull);
    },
  );
}
