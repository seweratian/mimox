import 'dart:async';

import 'package:mimox/l10n/l10n.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_home_model.dart';

V3Snapshot _active(String deployment) => V3Snapshot.fromJson({
  'catalogEpoch': '1',
  'eventSeq': '1',
  'generation': '1',
  'status': 'Active',
  'active': {'deploymentId': deployment, 'profileId': '1', 'planId': 'p'},
});

class _Api implements V3Api {
  String deployment = 'first';
  final selections = <String>[];
  bool fail = false;
  final choices = {'root': 'auto', 'manual': 'A', 'auto': 'A'};
  final samples = <Completer<V3TrafficSnapshot>>[];
  final reads = <Completer<V3ConnectionsSnapshot>>[];
  final probes = <Completer<int>>[];
  @override
  Future<V3Snapshot> inspect() async => _active(deployment);
  @override
  Future<List<V3ProxyGroup>> proxies() async => [
    for (final g in choices.keys)
      V3ProxyGroup.fromJson({
        'name': g,
        'type': g == 'auto' ? 'URLTest' : 'Selector',
        'current': choices[g],
        'options': g == 'root' ? ['auto', 'manual'] : ['A', 'B'],
      }),
  ];
  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    selections.add(payload.group!);
    if (fail) throw V3ApiException(409, 'Conflict', 'selection failed');
    choices[payload.group!] = payload.member!;
    return V3Receipt.fromJson({
      'generation': '2',
      'catalogEpoch': '1',
      'status': 'Succeeded',
    });
  }

  @override
  Future<V3TrafficSnapshot> traffic() {
    samples.add(Completer());
    return samples.last.future;
  }

  @override
  Future<V3ConnectionsSnapshot> connections() {
    reads.add(Completer());
    return reads.last.future;
  }

  @override
  Future<int> delay(String name, {String url = '', int timeoutMs = 0}) {
    probes.add(Completer());
    return probes.last.future;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  late V3Controller c;
  late _Api api;
  setUp(() async {
    api = _Api();
    c = V3Controller(api)
      ..sessionSnapshot = _active(api.deployment)
      ..proxyGroups = await api.proxies();
  });
  tearDown(() => c.dispose());
  test('home respects profile order and follows the global selector', () {
    V3ProxyGroup group(String name, String current, List<String> options) =>
        V3ProxyGroup.fromJson({
          'name': name,
          'type': 'Selector',
          'current': current,
          'options': options,
        });
    c.proxyGroups = [
      group('Domestic', 'DIRECT', ['DIRECT', 'Main']),
      group('GLOBAL', 'Main', ['DIRECT', 'us', 'vir jp', 'Main', 'Domestic']),
      group('Main', 'vir jp', ['us', 'vir jp']),
    ];
    expect(c.exitNode, 'vir jp');
    c.managedSettings = {'mode': 'global'};
    expect(c.exitNode, 'vir jp');
    expect(c.homeLeaves, ['us', 'vir jp']);
  });
  test('visible errors follow the selected language', () {
    final previous = L10n.english;
    addTearDown(() => L10n.english = previous);
    c.lastError = 'ProfileInUse: cannot delete';
    L10n.english = false;
    expect(c.displayError, contains('断开'));
    L10n.english = true;
    expect(c.displayError, contains('Disconnect'));
    for (final code in [
      'StopFailed',
      'StartupCleanupFailed',
      'CleanupRequired',
      'CleanupFailed',
    ]) {
      c.lastError = '$code: internal error';
      expect(c.displayError, contains('previous connection'));
      L10n.english = false;
      expect(c.displayError, contains('上次连接'));
      L10n.english = true;
    }
    c.dismissError();
    expect(c.displayError, isNull);
  });
  test('automatic groups cannot hide a reachable manual route', () async {
    expect(await c.selectLeaf('B'), isTrue);
    expect(api.selections, ['manual', 'root']);
    expect(c.exitNode, 'B');
  });
  test('inner selector failure keeps the old exit and error', () async {
    api.fail = true;
    expect(await c.selectLeaf('B'), isFalse);
    expect(api.selections, ['manual']);
    expect(c.lastErrorCode, 'Conflict');
    expect(c.exitNode, 'A');
  });
  test(
    'late traffic and connection responses cannot replace a new sample',
    () async {
      final first = c.refreshTraffic(),
          second = c.refreshTraffic(),
          read = c.refreshConnections();
      api.samples.last.complete(const V3TrafficSnapshot(up: '42'));
      await second;
      api.samples.first.complete(const V3TrafficSnapshot(up: '1'));
      await first;
      expect(c.trafficSnapshot?.up, '42');
      c.sessionSnapshot = _active('second');
      c.connectionsSnapshot = const V3ConnectionsSnapshot(
        deploymentId: 'second',
      );
      api.reads.single.complete(
        const V3ConnectionsSnapshot(deploymentId: 'first'),
      );
      await read;
      expect(c.connectionsSnapshot?.deploymentId, 'second');
    },
  );
  test('stale probe errors do not clear the new deployment', () async {
    final first = c.testDelay('A');
    c.sessionSnapshot = _active('second');
    c.delays['A'] = 11;
    api.probes.single.completeError(const FormatException());
    await first;
    expect(c.delays['A'], 11);
  });
}
