import 'dart:async';

import 'package:mimox/l10n/l10n.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/policy_view.dart';

SessionSnapshot _active(String deployment) => SessionSnapshot.fromJson({
  'catalogEpoch': '1',
  'eventSeq': '1',
  'generation': '1',
  'status': 'Active',
  'active': {'deploymentId': deployment, 'profileId': '1', 'planId': 'p'},
});

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  String deployment = 'first';
  final selections = <String>[];
  final paths = <(String, String)>[];
  bool fail = false;
  bool failPath = false;
  final choices = {'root': 'auto', 'manual': 'A', 'auto': 'A'};
  final samples = <Completer<TrafficSnapshot>>[];
  final reads = <Completer<ConnectionsSnapshot>>[];
  final probes = <Completer<int>>[];
  @override
  Future<SessionSnapshot> inspect() async => _active(deployment);
  @override
  Future<LiveGroups> proxies() async => LiveGroups([
    for (final g in choices.keys)
      ProxyGroup.fromJson({
        'name': g,
        'type': g == 'auto' ? 'URLTest' : 'Selector',
        'current': choices[g],
        'options': g == 'root' ? ['auto', 'manual'] : ['A', 'B'],
      }),
  ]);
  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    selections.add(payload.group!);
    if (fail) throw ApiException(409, 'Conflict', 'selection failed');
    if (payload.path == true && failPath) {
      choices['auto'] = payload.member!;
      return CommandReceipt.fromJson({
        'generation': '2',
        'catalogEpoch': '1',
        'status': 'Failed',
        'failure': {'code': 'SelectionFailed', 'message': 'engine refused'},
        'changed': ['auto'],
      });
    }
    if (payload.path == true) {
      // What the daemon does for root → B: the shortest path runs through
      // 'auto', the earlier member, inner group first.
      paths.add((payload.group!, payload.member!));
      choices['auto'] = payload.member!;
      choices[payload.group!] = 'auto';
      return CommandReceipt.fromJson({
        'generation': '2',
        'catalogEpoch': '1',
        'status': 'Succeeded',
        'changed': ['auto', payload.group],
      });
    }
    choices[payload.group!] = payload.member!;
    return CommandReceipt.fromJson({
      'generation': '2',
      'catalogEpoch': '1',
      'status': 'Succeeded',
    });
  }

  @override
  Future<TrafficSnapshot> traffic() {
    samples.add(Completer());
    return samples.last.future;
  }

  @override
  Future<ConnectionsSnapshot> connections() {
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
  late AppController c;
  late _Api api;
  setUp(() async {
    api = _Api();
    c = AppController(api)
      ..sessionSnapshot = _active(api.deployment)
      ..liveGroups = await api.proxies();
  });
  tearDown(() => c.dispose());
  test(
    'home does not guess from GLOBAL and uses real GLOBAL only in global mode',
    () {
      ProxyGroup group(String name, String current, List<String> options) =>
          ProxyGroup.fromJson({
            'name': name,
            'type': 'Selector',
            'current': current,
            'options': options,
          });
      c.profiles = [const Profile(id: '1', name: 'Sub', kind: 'subscription')];
      c.selectedProfileId = '1';
      c.liveGroups = LiveGroups([
        group('Domestic', 'DIRECT', ['DIRECT', 'Main']),
        group('GLOBAL', 'Main', ['DIRECT', 'us', 'vir jp', 'Main', 'Domestic']),
        group('Main', 'vir jp', ['us', 'vir jp']),
      ]);
      // Unbound rule mode never guesses from GLOBAL or first Selector.
      expect(c.primaryGroup, isNull);
      expect(c.primaryGroupStatus, 'unset');
      expect(c.exitNode, isNull);

      // Explicitly binding primaryGroup uses that Selector only.
      c.profiles = [
        const Profile(
          id: '1',
          name: 'Sub',
          kind: 'subscription',
          primaryGroup: 'Main',
        ),
      ];
      expect(c.primaryGroup?.name, 'Main');
      expect(c.exitNode, 'vir jp');
      expect(c.homeMembers, ['us', 'vir jp']);
      expect(c.homeLeaves, ['us', 'vir jp']);

      // Global mode operates Mihomo's real GLOBAL group directly, and says
      // so when its exit is DIRECT.
      c.settings = ManagedSettings({'mode': 'global'});
      expect(c.primaryGroup?.name, 'GLOBAL');
      expect(c.homeMembers, ['DIRECT', 'us', 'vir jp', 'Main', 'Domestic']);
      expect(c.homeLeaves, ['us', 'vir jp']);
      expect(c.exitNode, 'vir jp');
      expect(c.isDirect, isFalse);
      c.liveGroups = LiveGroups([
        group('GLOBAL', 'DIRECT', ['DIRECT', 'Main']),
        group('Main', 'vir jp', ['us', 'vir jp']),
      ]);
      expect(c.exitNode, isNull);
      expect(c.homePlaceholder, tr('直连 · 不经过节点'));
      // In rule mode a group on DIRECT is only one of several exits; it says
      // that no node is chosen.
      c.settings = ManagedSettings({'mode': 'rule'});
      expect(c.isDirect, isFalse);
      c.liveGroups = LiveGroups([
        group('Main', 'DIRECT', ['DIRECT', 'us', 'vir jp']),
      ]);
      expect(c.chosenNode, 'DIRECT');
      expect(c.exitNode, isNull);
      expect(c.homePlaceholder, tr('直连 · 未选择节点'));
    },
  );
  test('load balancing members are on the globe but not selectable', () {
    c.profiles = [
      const Profile(
        id: '1',
        name: 'Sub',
        kind: 'subscription',
        primaryGroup: 'Main',
      ),
    ];
    c.selectedProfileId = '1';
    ProxyGroup group(String name, String type, List<String> options) =>
        ProxyGroup.fromJson({
          'name': name,
          'type': type,
          'current': options.first,
          'options': options,
        });
    c.liveGroups = LiveGroups([
      group('Main', 'Selector', ['pick', 'spread']),
      group('pick', 'Selector', ['A', 'B']),
      group('spread', 'LoadBalance', ['B', 'C']),
    ]);
    expect(c.homeLeaves, ['A', 'B', 'C']);
    expect(c.canSelectLeaf('B'), isTrue);
    expect(c.canSelectLeaf('C'), isFalse);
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
  test(
    'a nested node is selected by the daemon along the shortest path',
    () async {
      c.profiles = [
        const Profile(
          id: '1',
          name: 'Sub',
          kind: 'subscription',
          primaryGroup: 'root',
        ),
      ];
      c.selectedProfileId = '1';
      // 'B' sits only inside the nested groups, not directly in 'root'.
      expect(c.homeMembers, ['auto', 'manual']);
      expect(c.homeLeaves, ['A', 'B']);
      expect(c.canSelectLeaf('B'), isTrue);
      expect(await c.selectLeaf('B'), isTrue);
      expect(api.paths, [('root', 'B')]);
      expect(api.selections, ['root']);
      expect(c.exitNode, 'B');
      api.selections.clear();

      // Selecting direct members one group at a time works cleanly.
      expect(await c.selectDirectMember('root', 'manual'), isTrue);
      expect(await c.selectDirectMember('manual', 'B'), isTrue);
      expect(api.selections, ['root', 'manual']);
      expect(c.exitNode, 'B');
    },
  );
  test('a path select that stops half way says what it changed', () async {
    c.profiles = [
      const Profile(
        id: '1',
        name: 'Sub',
        kind: 'subscription',
        primaryGroup: 'root',
      ),
    ];
    c.selectedProfileId = '1';
    await c.selectDirectMember('root', 'manual');
    api.failPath = true;
    expect(await c.selectLeaf('B'), isFalse);
    expect(c.lastErrorCode, 'SelectionFailed');
    expect(c.lastError, contains(tr('部分完成，已切换：{0}', ['auto'])));
  });
  test('direct selector failure keeps the old choice and error', () async {
    c.profiles = [
      const Profile(
        id: '1',
        name: 'Sub',
        kind: 'subscription',
        primaryGroup: 'root',
      ),
    ];
    c.selectedProfileId = '1';
    api.fail = true;
    expect(await c.selectDirectMember('root', 'manual'), isFalse);
    expect(api.selections, ['root']);
    expect(c.lastErrorCode, 'Conflict');
    expect(c.exitNode, 'A');
  });
  test(
    'late traffic and connection responses cannot replace a new sample',
    () async {
      final first = c.telemetry.refreshTraffic(),
          second = c.telemetry.refreshTraffic(),
          read = c.telemetry.refreshConnections();
      api.samples.last.complete(const TrafficSnapshot(up: '42'));
      await second;
      api.samples.first.complete(const TrafficSnapshot(up: '1'));
      await first;
      expect(c.telemetry.traffic?.up, '42');
      c.sessionSnapshot = _active('second');
      c.telemetry.connections = const ConnectionsSnapshot(uploadTotal: '2');
      api.reads.single.complete(const ConnectionsSnapshot(uploadTotal: '1'));
      await read;
      expect(c.telemetry.connections?.uploadTotal, '2');
    },
  );
  test('stale probe errors do not clear the new deployment', () async {
    final first = c.probes.test('A');
    c.sessionSnapshot = _active('second');
    c.probes.delays['A'] = 11;
    api.probes.single.completeError(const FormatException());
    await first;
    expect(c.probes.delays['A'], 11);
  });
}
