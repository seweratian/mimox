// Widget tests for Windows privileged capture (TUN / Process proxy) in the V3 workbench.

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';

Map<String, dynamic> _privSnapshot({
  String status = 'Active',
  Map<String, dynamic>? privCaps,
  Map<String, dynamic>? privResource,
}) => {
  'instanceId': 'i',
  'eventSeq': '2',
  'generation': '2',
  'catalogEpoch': '1',
  'status': status,
  if (status != 'Idle')
    'active': {
      'deploymentId': 'd1',
      'planId': 'p1',
      'profileId': '101',
      'mixedPort': 43001,
      'selections': {'Main': 'A'},
    },
  'capabilities': {'systemProxySupported': true, 'privileged': ?privCaps},
  'resources': {
    'core': {
      'requested': status != 'Idle',
      'observed': status == 'Idle' ? 'off' : 'on',
      'owner': status == 'Idle' ? 'none' : 'mimox',
      'target': '',
    },
    'systemProxy': {
      'requested': false,
      'observed': 'off',
      'owner': 'none',
      'target': '',
    },
    'privileged': ?privResource,
  },
};

class _PrivFakeApi implements V3Api {
  _PrivFakeApi(this.snapshot);

  Map<String, dynamic> snapshot;
  final submitted = <(String, Map<String, dynamic>)>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': ['session.set_privileged'],
    'capabilities': snapshot['capabilities'],
  });

  @override
  Future<List<V3Profile>> profiles() async => const [
    V3Profile(id: '101', name: 'Work', kind: 'subscription'),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': 'Work',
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
    final json = payload.toJson();
    submitted.add((command, json));
    if (command == 'set_privileged' && payload.privileged != null) {
      final mode = payload.privileged!.mode;
      final res = (snapshot['resources'] as Map<String, dynamic>);
      res['privileged'] = mode == 'off'
          ? {
              'requested': false,
              'observed': 'off',
              'owner': 'none',
              'target': '',
            }
          : {
              'requested': true,
              'observed': 'on',
              'owner': 'mimox',
              'target': '$mode:d1',
            };
    }
    return V3Receipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '3',
      'catalogEpoch': '1',
    });
  }

  @override
  Future<List<V3ProxyGroup>> proxies() async => const [];

  @override
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<void> _pumpWorkbench(WidgetTester tester, _PrivFakeApi api) async {
  tester.view.physicalSize = const Size(1200, 900);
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
}

void main() {
  testWidgets(
    'Windows privileged section renders capabilities and submits set_privileged',
    (tester) async {
      final api = _PrivFakeApi(
        _privSnapshot(
          privCaps: {
            'serviceAvailable': true,
            'serviceVersion': '6',
            'tunSupported': true,
            'proxifierSupported': true,
            'ndisAvailable': true,
          },
          privResource: {
            'requested': false,
            'observed': 'off',
            'owner': 'none',
            'target': '',
          },
        ),
      );
      await _pumpWorkbench(tester, api);

      expect(find.byKey(const Key('v3-privileged-section')), findsOneWidget);
      expect(find.byKey(const Key('v3-privileged-card')), findsOneWidget);
      expect(find.text(tr('服务状态：已连接（协议 v{0}）', ['6'])), findsOneWidget);
      expect(find.text(tr('NDIS 驱动：已就绪')), findsOneWidget);

      await tester.ensureVisible(find.byKey(const Key('v3-priv-tun')));
      await tester.tap(find.byKey(const Key('v3-priv-tun')));
      await tester.pumpAndSettle();
      expect(api.submitted.length, 1);
      expect(api.submitted.last.$1, 'set_privileged');
      expect(api.submitted.last.$2, {
        'privileged': {'mode': 'tun'},
      });

      await tester.tap(find.byKey(const Key('v3-priv-proxify')));
      await tester.pumpAndSettle();
      expect(api.submitted.length, 2);
      expect(api.submitted.last.$1, 'set_privileged');
      expect(api.submitted.last.$2, {
        'privileged': {'mode': 'proxify'},
      });
    },
  );

  testWidgets('unavailable service and missing NDIS disable modes with hints', (
    tester,
  ) async {
    final notInstalled = _PrivFakeApi(
      _privSnapshot(
        privCaps: {
          'serviceAvailable': false,
          'tunSupported': false,
          'proxifierSupported': false,
          'ndisAvailable': false,
          'reason': 'ServiceNotInstalled',
        },
        privResource: {
          'requested': false,
          'observed': 'unavailable',
          'owner': 'none',
          'target': '',
          'reason': {
            'code': 'ServiceNotInstalled',
            'stage': 'privileged',
            'message': 'not installed',
          },
        },
      ),
    );
    await _pumpWorkbench(tester, notInstalled);

    expect(find.textContaining(tr('未安装或未运行 mimox-svc 特权服务')), findsOneWidget);
    final tunChip = tester.widget<ChoiceChip>(
      find.byKey(const Key('v3-priv-tun')),
    );
    final proxChip = tester.widget<ChoiceChip>(
      find.byKey(const Key('v3-priv-proxify')),
    );
    expect(tunChip.onSelected, isNull);
    expect(proxChip.onSelected, isNull);

    // Service available, NDIS missing: TUN enabled, Proxify disabled.
    final noNdis = _PrivFakeApi(
      _privSnapshot(
        privCaps: {
          'serviceAvailable': true,
          'serviceVersion': '6',
          'tunSupported': true,
          'proxifierSupported': true,
          'ndisAvailable': false,
        },
        privResource: {
          'requested': false,
          'observed': 'off',
          'owner': 'none',
          'target': '',
        },
      ),
    );
    await _pumpWorkbench(tester, noNdis);

    expect(find.text(tr('NDIS 驱动：未检测到（进程代理不可用）')), findsOneWidget);
    expect(
      tester
          .widget<ChoiceChip>(find.byKey(const Key('v3-priv-tun')))
          .onSelected,
      isNotNull,
    );
    expect(
      tester
          .widget<ChoiceChip>(find.byKey(const Key('v3-priv-proxify')))
          .onSelected,
      isNull,
    );
  });

  testWidgets('non-Windows platforms omit the privileged section completely', (
    tester,
  ) async {
    final api = _PrivFakeApi(_privSnapshot());
    await _pumpWorkbench(tester, api);
    expect(find.byKey(const Key('v3-privileged-section')), findsNothing);
    expect(find.byKey(const Key('v3-privileged-card')), findsNothing);
  });
}
