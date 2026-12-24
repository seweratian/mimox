import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/platform/android_platform.dart';
import 'package:mimox/platform/android_ui_host.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/policy_view.dart';
import 'package:mimox/session/ui_prefs.dart';

const _lib = '900';
const _subA = '41';
const _subB = '42';

class _Daemon implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  String? solo = '7';
  String? lastProfileId;
  bool active = false;
  String activeProfile = _subA;
  final deleted = <String>{};
  final choices = <String, Map<String, String>>{};
  int previewFailures = 0;

  Map<String, dynamic> _node(String id, String owner, String name) => {
    'id': id,
    'ownerProfileId': owner,
    'source': owner == _lib ? 'user' : 'subscription',
    'inLibrary': owner == _lib,
    'name': name,
    'type': 'ss',
    'engine': 'mihomo',
  };

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': [
      'profile.list',
      'profile.detail',
      'profile.update',
      'profile.delete',
      'compile.preview',
      'selection.set',
      'settings.get',
      'settings.set',
      'session.submit',
      'session.inspect',
      'session.proxies',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': _lib,
      'name': '节点库',
      'kind': 'library',
      'nodeCount': '1',
      'soloNode': solo,
    }),
    if (!deleted.contains(_subA))
      Profile.fromJson({
        'id': _subA,
        'name': 'Sub A',
        'kind': 'subscription',
        'nodeCount': '2',
      }),
    if (!deleted.contains(_subB))
      Profile.fromJson({
        'id': _subB,
        'name': 'Sub B',
        'kind': 'subscription',
        'nodeCount': '2',
      }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': switch (profileId) {
            _lib => '节点库',
            _subA => 'Sub A',
            _ => 'Sub B',
          },
          'kind': profileId == _lib ? 'library' : 'subscription',
          if (profileId == _lib) 'soloNode': solo,
        },
        'nodes': switch (profileId) {
          _lib => [_node('7', _lib, 'Home VPS')],
          _subA => [_node('1', _subA, 'A-HK'), _node('2', _subA, 'A-JP')],
          _ => [_node('3', _subB, 'B-US'), _node('4', _subB, 'B-SG')],
        },
        if (profileId == _lib) 'ownNodes': [_node('7', _lib, 'Home VPS')],
      });

  @override
  Future<void> updateProfile(String profileId, Map<String, Object?> f) async {
    if (profileId == _lib && f.containsKey('soloNode')) {
      solo = f['soloNode'] as String?;
    }
  }

  @override
  Future<void> deleteProfile(String profileId) async {
    deleted.add(profileId);
    if (lastProfileId == profileId) lastProfileId = null;
  }

  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mode': 'rule', 'lastProfileId': lastProfileId});

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    if (patch.containsKey('lastProfileId')) {
      lastProfileId = patch['lastProfileId'] as String?;
    }
    return settings();
  }

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '5',
    'status': active ? 'Active' : 'Idle',
    if (active)
      'active': {
        'deploymentId': 'd-$activeProfile',
        'planId': 'plan-$activeProfile',
        'profileId': activeProfile,
        'mixedPort': 7890,
      },
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {'requested': active, 'observed': active ? 'on' : 'off'},
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  Map<String, String> _nodesFor(String profileId) => switch (profileId) {
    _lib => {'7': 'Home VPS'},
    _subA => {'1': 'A-HK', '2': 'A-JP'},
    _ => {'3': 'B-US', '4': 'B-SG'},
  };

  @override
  Future<LiveGroups> proxies() async {
    if (!active) return const LiveGroups([]);
    final nodes = _nodesFor(activeProfile);
    final chosen = choices[activeProfile]?['Main'] ?? nodes.values.first;
    return LiveGroups([
      ProxyGroup.fromJson({
        'name': 'Main',
        'type': 'Selector',
        'current': chosen,
        'options': nodes.values.toList(),
      }),
    ]);
  }

  @override
  Future<CompilePreview> preview(String profileId) async {
    if (previewFailures > 0) {
      previewFailures--;
      throw ApiException(500, 'Transient', 'preview temporarily unavailable');
    }
    final nodes = _nodesFor(profileId);
    final chosen = choices[profileId]?['Main'] ?? nodes.values.first;
    return CompilePreview.fromJson({
      'profileId': profileId,
      'catalogEpoch': '5',
      'planId': 'plan-$profileId',
      'nodes': [
        for (final e in nodes.entries) {'id': e.key, 'name': e.value},
      ],
      'groups': ['Main'],
      'primary': 'Main',
      'policyGroups': [
        {
          'name': 'Main',
          'type': 'Selector',
          'current': chosen,
          'options': nodes.values.toList(),
        },
      ],
    });
  }

  @override
  Future<void> rememberExit(String profileId, String nodeId) async {}

  @override
  Future<int?> tryXray(String profileId, String nodeId) async => null;

  @override
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  ) async {
    final nodes = _nodesFor(profileId);
    final name = member['node'] != null
        ? nodes[member['node']!]!
        : (member['group'] ?? member['builtin']!);
    (choices[profileId] ??= {})[group] = name;
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    if (command == 'start' || command == 'switch') {
      active = true;
      activeProfile = payload.profileId ?? activeProfile;
      lastProfileId = activeProfile;
    } else if (command == 'stop') {
      active = false;
    } else if (command == 'select') {
      (choices[activeProfile] ??= {})[payload.group!] = payload.member!;
    }
    return CommandReceipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '2',
      'catalogEpoch': '5',
    });
  }

  @override
  Future<int> offlineDelay(String profileId, String name) async => 25;

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

class _FakeAndroidPlatform implements AndroidPlatform {
  final remembered = <(String, String)>[];

  @override
  Stream<bool> get powerSaveChanges => const Stream.empty();

  @override
  Future<void> rememberProfile(String profileId, String catalogEpoch) async {
    remembered.add((profileId, catalogEpoch));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<AppController> _boot(_Daemon daemon) async {
  final c = AppController(daemon, refreshEvery: const Duration(hours: 1));
  addTearDown(c.dispose);
  await c.start();
  return c;
}

void main() {
  test('restarting after switching away from a solo own node to Sub B '
      'restores Sub B and its chosen node', () async {
    final daemon = _Daemon();
    // Initial start with legacy soloNode set and no lastProfileId picks library.
    final first = await _boot(daemon);
    expect(first.selectedProfileId, _lib);

    // Switch to Sub B while idle and pick B-SG.
    await first.useProfile(_subB);
    expect(daemon.lastProfileId, _subB);
    expect(await first.selectLeaf('B-SG'), isTrue);
    expect(first.exitNode, 'B-SG');

    // Simulate app exit and restart: must restore Sub B + B-SG, NOT soloNode or Sub A.
    final restarted = await _boot(daemon);
    expect(restarted.selectedProfileId, _subB);
    expect(restarted.exitNode, 'B-SG');
  });

  test('restarting after connecting on Sub B, switching nodes, and stopping '
      'restores Sub B and the new node', () async {
    final daemon = _Daemon()..solo = null;
    final first = await _boot(daemon);
    expect(first.selectedProfileId, _subA);

    await first.useProfile(_subB);
    await first.connect(_subB);
    expect(await first.selectLeaf('B-SG'), isTrue);
    await first.disconnect();

    final restarted = await _boot(daemon);
    expect(restarted.selectedProfileId, _subB);
    expect(restarted.exitNode, 'B-SG');

    // Deleting Sub B clears lastProfileId and falls back cleanly to Sub A.
    await restarted.deleteProfile(_subB);
    expect(daemon.lastProfileId, isNull);
    expect(restarted.selectedProfileId, _subA);
  });

  test(
    'selectPath reloads policy when initially null so remember is not skipped',
    () async {
      final daemon = _Daemon()
        ..solo = null
        ..active = true
        ..activeProfile = _subB
        ..previewFailures = 1; // initial _loadPolicy during start fails once
      final c = await _boot(daemon);
      expect(c.policy, isNull);

      // Switching live node reloads policy and persists the selection.
      await c.selectProxy('Main', 'B-SG');
      expect(c.policy, isNotNull);
      expect(daemon.choices[_subB]?['Main'], 'B-SG');
    },
  );

  test(
    'Android UI host syncs tile lastProfile when switching profiles while idle',
    () async {
      final daemon = _Daemon()..solo = null;
      final platform = _FakeAndroidPlatform();
      final prefs = UiPrefs();
      final host = AndroidUiHost(platform, prefs);
      addTearDown(host.dispose);

      final c = await _boot(daemon);
      host.controller = c;
      expect(platform.remembered, [(_subA, '5')]);

      await c.useProfile(_subB);
      expect(platform.remembered.last, (_subB, '5'));
    },
  );
}
