import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_lan_sharing.dart';

class _Api implements V3Api {
  _Api(this.stored, {this.listening});

  final Map<String, dynamic> stored;

  /// The running session's LAN address; null: nothing runs.
  final String? listening;
  final patches = <Map<String, Object?>>[];
  final commands = <String>[];
  int connectionReads = 0;

  static const _capabilities = {'systemProxySupported': true};

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': [
      'settings.get',
      'settings.set',
      'session.submit',
      'session.inspect',
      'session.connections',
    ],
    'capabilities': _capabilities,
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'status': listening == null ? 'Idle' : 'Active',
    'catalogEpoch': '1',
    'generation': '1',
    if (listening != null)
      'active': {
        'deploymentId': 'd1',
        'profileId': '1',
        'planId': 'p',
        'mixedPort': 7890,
        'lanAddress': listening,
      },
    'resources': {
      for (final r in ['core', 'systemProxy'])
        r: {
          'requested': listening != null,
          'observed': listening == null ? 'off' : 'on',
          'owner': listening == null ? 'none' : 'mimox',
        },
    },
    'capabilities': _capabilities,
  });

  @override
  Future<List<V3Profile>> profiles() async => const [];
  @override
  Future<List<V3ProxyGroup>> proxies() async => const [];
  @override
  Future<List<V3Rule>> rules(RuleSet set, {String? profileId}) async =>
      const [];

  @override
  Future<Map<String, dynamic>> settings() async => {...stored};

  @override
  Future<Map<String, dynamic>> updateSettings(Map<String, Object?> p) async {
    patches.add(p);
    stored.addAll(p);
    return {...stored};
  }

  @override
  Future<V3ConnectionsSnapshot> connections() async {
    connectionReads++;
    return V3ConnectionsSnapshot.fromJson({
      'deploymentId': 'd1',
      'uploadTotal': '0',
      'downloadTotal': '0',
      'connections': [
        _connection('1', '192.168.1.20', true, '1024'),
        _connection('2', '192.168.1.20', true, '1024'),
        _connection('3', '192.168.1.5', false, '9'),
      ],
    });
  }

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    commands.add(command);
    return V3Receipt.fromJson({
      'clientId': 't',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'catalogEpoch': '1',
      'generation': '2',
    });
  }

  @override
  void close() {}
  @override
  dynamic noSuchMethod(Invocation i) => super.noSuchMethod(i);
}

Map<String, dynamic> _connection(String id, String ip, bool lan, String down) =>
    {'id': id, 'sourceIP': ip, 'lan': lan, 'upload': '0', 'download': down};

Map<String, dynamic> _settings({
  bool on = false,
  String address = '',
  bool password = false,
}) => {
  'allowLan': on,
  'lanAddress': address,
  'lanAddresses': ['192.168.1.5', '10.0.0.5'],
  'lanAutoAddress': '192.168.1.5',
  'hasLanPassword': password,
  if (password) 'lanUser': 'me',
};

Future<V3Controller> _show(WidgetTester tester, _Api api) async {
  final c = V3Controller(
    api,
    refreshEvery: const Duration(hours: 1),
    telemetryEvery: const Duration(hours: 1),
  );
  addTearDown(c.dispose);
  await c.start();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: Scaffold(
        body: SingleChildScrollView(
          child: ListenableBuilder(
            listenable: c,
            builder: (_, _) => LanSharingTile(c),
          ),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
  return c;
}

void main() {
  setUp(() => L10n.english = false);

  testWidgets('one tap shares, without a dialog, address or password', (
    tester,
  ) async {
    // Left by a version that asked for them, on another network.
    final api = _Api({..._settings(address: '172.16.0.9'), 'lanUser': 'old'});
    await _show(tester, api);
    await tester.tap(find.text('允许局域网连接'));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(api.patches.single, {
      'allowLan': true,
      'lanAddress': '',
      'lanUser': null,
      'lanPassword': null,
    });
    expect(find.text('连接后可用'), findsOneWidget);
    expect(find.text('本机地址：192.168.1.5'), findsOneWidget);
    expect(find.byKey(const Key('v3-lan-devices')), findsNothing);
  });

  testWidgets('switching off and on keeps a chosen address and password', (
    tester,
  ) async {
    final api = _Api(_settings(on: true, address: '10.0.0.5', password: true));
    await _show(tester, api);
    await tester.tap(find.text('允许局域网连接'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('允许局域网连接'));
    await tester.pumpAndSettle();
    expect(api.patches, [
      {'allowLan': false},
      {'allowLan': true},
    ]);
  });

  testWidgets('shows the address and the devices using it', (tester) async {
    // Not the automatic address: a TUN may hold the default route.
    final api = _Api(_settings(on: true), listening: '10.0.0.5');
    final c = await _show(tester, api);
    expect(find.text('10.0.0.5:7890'), findsOneWidget);
    expect(find.text('1 台设备正在使用'), findsOneWidget);
    expect(find.text('192.168.1.20 · 2 个连接 · 2.0 KB'), findsOneWidget);

    // The tile's own watch outlives a page that turns its polling off, and
    // ends with the tile.
    c.setLiveTelemetry(traffic: false, connections: false);
    await tester.pump(const Duration(hours: 1));
    expect(api.connectionReads, 2);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(hours: 1));
    expect(api.connectionReads, 2);
  });

  testWidgets('the question mark says where to enter the address', (
    tester,
  ) async {
    tester.view.physicalSize = const Size(360, 720);
    tester.view.devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    await _show(tester, _Api(_settings(on: true), listening: '192.168.1.5'));
    final help = find.byKey(const Key('v3-lan-help'));
    expect(help, findsNothing);
    await tester.tap(find.byTooltip('怎么填写'));
    await tester.pumpAndSettle();
    expect(find.textContaining('主机名 192.168.1.5，端口 7890'), findsOneWidget);
    expect(find.textContaining('服务器 192.168.1.5，端口 7890'), findsOneWidget);
    expect(find.textContaining('用户名和密码'), findsNothing);
    expect(find.byType(SnackBar), findsNothing, reason: 'it must not copy');
    await tester.tapAt(const Offset(5, 715));
    await tester.pumpAndSettle();
    expect(help, findsNothing);
  });

  testWidgets('an address this machine lost is not offered for copying', (
    tester,
  ) async {
    await _show(tester, _Api(_settings(on: true), listening: '192.168.7.7'));
    expect(find.byKey(const Key('v3-lan-address')), findsNothing);
    expect(find.text('重新连接后生效'), findsOneWidget);
  });

  testWidgets('a password is optional and applies to a live session', (
    tester,
  ) async {
    final api = _Api(_settings(on: true), listening: '192.168.1.5');
    await _show(tester, api);
    await tester.tap(find.text('更多设置'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('需要密码'));
    await tester.pumpAndSettle();
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(find.byType(AlertDialog), findsOneWidget, reason: 'no password yet');
    await tester.enterText(find.widgetWithText(TextFormField, '密码'), 'secret');
    await tester.tap(find.text('保存'));
    await tester.pumpAndSettle();
    expect(api.patches.single, {
      'lanAddress': '',
      'lanUser': 'mimox',
      'lanPassword': 'secret',
    });
    expect(api.commands, ['switch']);
  });

  group('following the network', () {
    Future<(V3Controller, _Api)> live(String listening) async {
      final api = _Api(_settings(on: true), listening: listening);
      final c = V3Controller(
        api,
        refreshEvery: const Duration(hours: 1),
        telemetryEvery: const Duration(hours: 1),
      );
      addTearDown(c.dispose);
      await c.start();
      return (c, api);
    }

    test('moves to the new address once two looks agree', () async {
      final (c, api) = await live('192.168.1.5');
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, isEmpty, reason: 'nothing changed');

      api.stored['lanAddresses'] = ['192.168.43.1'];
      api.stored['lanAutoAddress'] = '192.168.43.1';
      await c.refreshSession();
      expect(api.commands, isEmpty, reason: 'one look may be a flicker');
      await c.refreshSession();
      expect(api.commands, ['switch']);
      // It did not take: the same move is not tried again and again.
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, ['switch']);
    });

    test('starts sharing when a hotspot opens after the connect', () async {
      final (c, api) = await live('');
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, ['switch']);
    });

    test('stays put when another adapter becomes the automatic one', () async {
      final (c, api) = await live('10.0.0.5');
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, isEmpty);
    });

    test('keeps the session when no network is left', () async {
      final (c, api) = await live('192.168.1.5');
      api.stored['lanAddresses'] = <String>[];
      api.stored['lanAutoAddress'] = '';
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, isEmpty);
    });

    test('waits while the app is in the background', () async {
      final (c, api) = await live('192.168.7.7');
      c.setPaused(true);
      await c.refreshSession();
      await c.refreshSession();
      expect(api.commands, isEmpty);
    });
  });
}
