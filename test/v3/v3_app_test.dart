// Widget tests for the V3 workbench over an in-memory daemon.

import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_app.dart';

const _profileId = '9223372036854775807';

Map<String, dynamic> _resource(
  String observed,
  String owner, {
  bool requested = false,
}) => {
  'requested': requested,
  'observed': observed,
  'owner': owner,
  'target': observed == 'on' ? '127.0.0.1:43001' : '',
};

Map<String, dynamic> _snapshot(
  String status, {
  Map<String, dynamic>? systemProxy,
  Map<String, dynamic>? fault,
}) => {
  'instanceId': 'i',
  'eventSeq': '7',
  'generation': '9007199254740995',
  'catalogEpoch': '3',
  'status': status,
  if (status != 'Idle')
    'active': {
      'deploymentId': 'd1',
      'planId': 'p1',
      'profileId': _profileId,
      'mixedPort': 43001,
      'selections': {'Main': 'A'},
    },
  'fault': ?fault,
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': _resource(status == 'Idle' ? 'off' : 'on', 'mimox'),
    'systemProxy': systemProxy ?? _resource('off', 'none'),
  },
};

class FakeV3Api implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  FakeV3Api(this.snapshot, {this.withProfile = true});

  Map<String, dynamic> snapshot;
  final bool withProfile;
  final submitted = <(String, Map<String, dynamic>)>[];
  final delayed = <String>[];
  String current = 'A';

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': <String>[],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<V3Profile>> profiles() async => [
    if (withProfile)
      const V3Profile(id: _profileId, name: 'Home', kind: 'subscription'),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Home',
          'kind': 'subscription',
          'urlOrigin': 'https://example.invalid',
        },
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson(snapshot);

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    submitted.add((command, payload.toJson()));
    if (command == 'repairSystemProxy') {
      snapshot = _snapshot('Active');
    }
    if (command == 'select') current = payload.member!;
    return V3Receipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '9007199254740996',
      'catalogEpoch': '3',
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
  Future<int> delay(String name, {String url = '', int timeoutMs = 0}) async {
    delayed.add(name);
    return name == 'B' ? 87 : 42;
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({
    'mixedPort': 7891,
    'mode': 'rule',
    'allowLan': false,
    'ipv6': false,
    'sniffer': false,
  });

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<V3Controller> _pump(
  WidgetTester tester,
  FakeV3Api api, {
  Size size = const Size(1100, 800),
}) async {
  tester.view.physicalSize = size;
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final controller = V3Controller(api, refreshEvery: const Duration(hours: 1));
  addTearDown(controller.dispose);
  await controller.start();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: V3Workbench(controller: controller),
    ),
  );
  await tester.pumpAndSettle();
  return controller;
}

void main() {
  testWidgets('an empty daemon asks for a profile first', (tester) async {
    await _pump(tester, FakeV3Api(_snapshot('Idle'), withProfile: false));
    expect(find.text('未连接'), findsWidgets);
    expect(find.text('先在“配置”页导入订阅或文件'), findsOneWidget);
    expect(find.byKey(const Key('v3-disconnect')), findsNothing);
    expect(find.byKey(const Key('v3-repair-restore')), findsNothing);
  });

  testWidgets('an active session shows its port and can be stopped', (
    tester,
  ) async {
    final api = FakeV3Api(_snapshot('Active'));
    await _pump(tester, api);
    expect(find.text('已连接'), findsWidgets);
    expect(find.text('本机代理：127.0.0.1:43001'), findsOneWidget);
    expect(find.text('切换'), findsOneWidget);
    await tester.ensureVisible(find.byKey(const Key('v3-disconnect')));
    await tester.tap(find.byKey(const Key('v3-disconnect')));
    await tester.pumpAndSettle();
    expect(api.submitted.single.$1, 'stop');
  });

  testWidgets('a degraded system proxy conflict offers the repair', (
    tester,
  ) async {
    final api = FakeV3Api(
      _snapshot(
        'Degraded',
        systemProxy: _resource('on', 'mixed', requested: true),
        fault: {
          'code': 'ExternalConflict',
          'stage': 'systemProxy',
          'message': 'changed by another program',
        },
      ),
    );
    await _pump(tester, api);
    expect(find.text('部分可用'), findsWidgets);
    expect(find.text('归属：混合（冲突）'), findsOneWidget);
    expect(find.byKey(const Key('v3-repair-keep')), findsOneWidget);

    await tester.ensureVisible(find.byKey(const Key('v3-repair-restore')));
    await tester.tap(find.byKey(const Key('v3-repair-restore')));
    await tester.pumpAndSettle();
    expect(api.submitted.single.$1, 'repairSystemProxy');
    expect(api.submitted.single.$2, {'action': 'restoreOriginal'});
    expect(find.byKey(const Key('v3-repair-restore')), findsNothing);
    expect(find.text('已连接'), findsWidgets);
  });

  testWidgets('a proxy member is selected and delays are shown', (
    tester,
  ) async {
    final api = FakeV3Api(_snapshot('Active'));
    await _pump(tester, api);
    await tester.tap(find.byKey(const Key('v3-nav-proxies')));
    await tester.pumpAndSettle();
    expect(find.text('Selector · 当前：A'), findsOneWidget);

    await tester.tap(find.byKey(const Key('v3-proxy-Main-B')));
    await tester.pumpAndSettle();
    expect(api.submitted.single.$1, 'select');
    expect(api.submitted.single.$2, {'group': 'Main', 'member': 'B'});
    expect(find.text('Selector · 当前：B'), findsOneWidget);

    await tester.tap(find.byKey(const Key('v3-proxy-test-Main')));
    await tester.pumpAndSettle();
    expect(api.delayed, unorderedEquals(['A', 'B']));
    // Each node tile carries its own delay badge.
    Finder delayOf(String node, String ms) => find.descendant(
      of: find.byKey(Key('v3-proxy-Main-$node')),
      matching: find.text(ms),
    );
    expect(delayOf('A', '42'), findsOneWidget);
    expect(delayOf('B', '87'), findsOneWidget);
  });

  testWidgets('every page fits a narrow window', (tester) async {
    await _pump(
      tester,
      FakeV3Api(
        _snapshot(
          'Degraded',
          systemProxy: _resource('on', 'mixed', requested: true),
        ),
      ),
      size: const Size(360, 640),
    );
    // The floating capsule tab bar, not a rail or a sidebar.
    expect(find.byKey(const Key('v3-tab-bar')), findsOneWidget);
    for (final page in [
      'profiles',
      'proxies',
      'connections',
      'settings',
      'overview',
    ]) {
      await tester.tap(find.byKey(Key('v3-nav-$page')));
      await tester.pumpAndSettle();
      expect(tester.takeException(), isNull, reason: page);
    }
  });

  // V3-D3a: Android attaches only; it never reports a missing mimoxd binary.
  testWidgets('the attach-only app explains readiness and offers a retry', (
    tester,
  ) async {
    final dir = Directory.systemTemp.createTempSync('mimox-v3-attach-');
    addTearDown(() => dir.deleteSync(recursive: true));
    await tester.runAsync(() async {
      await tester.pumpWidget(
        V3DesktopApp(dataDir: dir.path, attachOnly: true),
      );
      await Future<void>.delayed(const Duration(milliseconds: 200));
    });
    await tester.pump();

    expect(find.text(tr('MimoX 控制面尚未就绪')), findsOneWidget);
    expect(find.text(tr('无法启动 MimoX 守护进程')), findsNothing);
    expect(find.textContaining('mimoxd'), findsNothing);
    expect(find.widgetWithText(FilledButton, tr('重试')), findsOneWidget);
  });
}
