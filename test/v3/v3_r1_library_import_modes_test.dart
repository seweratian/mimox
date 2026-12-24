// V3-R1: the node library, own nodes, subscription usage, the import menu,
// takeover chosen before connecting, and the interface mode, over a fake
// daemon that keeps the library in memory.

import 'dart:async';
import 'dart:convert';

import 'package:archive/archive.dart';
import 'package:mimox/ui/earth/geo_region.dart';
import 'package:mimox/v3/v3_tools_page.dart' show diagnosticBundle;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_app.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_home_model.dart';
import 'package:mimox/v3/v3_host_bridge.dart';
import 'package:mimox/v3/v3_profiles_page.dart';
import 'package:mimox/v3/v3_ui_prefs.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _sub = '42';
const _lib = '900';

/// A daemon with one subscription (nodes 1 and 2) and the node library
/// with one own node (7); [fresh], no library yet: the first pick or
/// own-node import makes it, as mimoxd does.
class _Api implements V3Api {
  @override
  Future<Uint8List> diagnostics() async =>
      throw V3ApiException(0, 'Transport', 'sensitive endpoint');

  _Api({
    this.privileged,
    this.fresh = false,
    this.subscription = true,
    this.operations,
    this.usage = const {},
  }) : libraryMade = !fresh {
    if (!fresh) own.add('7');
  }

  final Map<String, dynamic>? privileged;
  final bool fresh;

  /// What hello offers; null: every library operation.
  final List<String>? operations;

  /// Replaces the subscription's usage and expiry fields.
  final Map<String, String> usage;

  /// A deployment runs but its core is down: live, not serving.
  var degraded = false;
  var activeProfile = _sub;

  /// Holds inspect, or the next pick, until completed.
  Completer<void>? inspectGate, pickGate;

  /// Whether the catalog holds the subscription.
  final bool subscription;
  bool libraryMade;
  String? libraryRule = "template:bypass_cn";
  final picks = <String>[];
  final own = <String>[];
  String? solo;
  var active = false;
  final calls = <String>[];
  final payloads = <(String, V3Payload)>[];
  final imported = <(String, bool)>[];
  final importedUrls = <String>[];

  static const _names = {
    '1': 'Tokyo',
    '2': 'Osaka',
    '7': 'Home VPS',
    '8': 'Paste',
  };

  Map<String, dynamic> _node(String id) => {
    'id': id,
    'ownerProfileId': own.contains(id) ? _lib : _sub,
    'source': own.contains(id) ? 'user' : 'subscription',
    'inLibrary': picks.contains(id),
    'name': _names[id],
    'type': 'ss',
    'engine': 'mihomo',
  };

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations':
        operations ??
        [
          'library.ensure',
          'library.import',
          'library.pick',
          'library.unpick',
          'library.reorder',
        ],
    'capabilities': {'systemProxySupported': true, 'privileged': ?privileged},
  });

  @override
  Future<String> ensureLibrary() async {
    calls.add('ensure');
    libraryMade = true;
    return _lib;
  }

  @override
  Future<List<V3Profile>> profiles() async => [
    if (libraryMade)
      V3Profile.fromJson({
        'id': _lib,
        'name': '节点库',
        'kind': 'library',
        'nodeCount': '${picks.length}',
        'soloNode': solo,
      }),
    if (subscription)
      V3Profile.fromJson({
        'id': _sub,
        'name': 'Airport',
        'kind': 'subscription',
        'nodeCount': '2',
        'infoUpload': '${1 << 30}',
        'infoDownload': '${3 << 30}',
        'infoTotal': '${10 << 30}',
        // 2001-09-09: long past.
        'infoExpire': '1000000000',
        'lastUpdatedAt': '1700000000000',
        'lastError': 'FetchFailed',
        ...usage,
      }),
  ];

  @override
  Future<V3ProfileDetail> profileDetail(String profileId) async =>
      V3ProfileDetail.fromJson({
        'profile': {
          'id': profileId,
          'name': profileId == _lib ? '节点库' : 'Airport',
          'kind': profileId == _lib ? 'library' : 'subscription',
          'ruleSource': profileId == _lib ? libraryRule : null,
        },
        'nodes': [
          for (final id in profileId == _lib ? picks : const ['1', '2'])
            _node(id),
        ],
        if (profileId == _lib) 'ownNodes': [for (final id in own) _node(id)],
      });

  @override
  Future<void> addLibraryPick(String nodeId) async {
    calls.add('pick $nodeId');
    await pickGate?.future;
    libraryMade = true;
    picks.add(nodeId);
  }

  @override
  Future<void> removeLibraryPick(String nodeId) async {
    calls.add('unpick $nodeId');
    picks.remove(nodeId);
  }

  @override
  Future<void> reorderLibraryPicks(List<String> nodeIds) async {
    calls.add('reorder ${nodeIds.join(',')}');
    picks
      ..clear()
      ..addAll(nodeIds);
  }

  @override
  Future<V3OwnImport> importOwnNodes(
    String content, {
    required bool pick,
  }) async {
    imported.add((content, pick));
    libraryMade = true;
    own.add('8');
    if (pick) picks.add('8');
    return V3OwnImport.fromJson({
      'libraryId': _lib,
      'nodeIds': ['8'],
      'warnings': <String>[],
    });
  }

  @override
  Future<V3Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async {
    importedUrls.add(url ?? '<file>');
    return const V3Profile(id: _sub, name: 'Airport', kind: 'subscription');
  }

  @override
  Future<void> updateProfile(String profileId, Map<String, Object?> f) async {
    if (f.containsKey('soloNode')) {
      calls.add('update $profileId ${f['soloNode']}');
      solo = f['soloNode'] as String?;
    }
    if (profileId == _lib && f.containsKey('ruleSource')) {
      libraryRule = f['ruleSource'] as String?;
    }
    if (f.containsKey('ruleSource')) calls.add('rule ${f['ruleSource']}');
  }

  @override
  Future<V3Snapshot> inspect() async {
    await inspectGate?.future;
    return _snapshot();
  }

  V3Snapshot _snapshot() => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': !active
        ? 'Idle'
        : degraded
        ? 'Degraded'
        : 'Active',
    if (active)
      'active': {
        'deploymentId': 'd1',
        'planId': 'p1',
        'profileId': activeProfile,
        'mixedPort': 43001,
      },
    'capabilities': {'systemProxySupported': true, 'privileged': ?privileged},
    'resources': {
      'core': {
        'requested': active,
        'observed': active && !degraded ? 'on' : 'off',
      },
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    payloads.add((command, payload));
    if (command == 'start' || command == 'switch') {
      active = true;
      activeProfile = payload.profileId ?? activeProfile;
    }
    if (command == 'stop') active = false;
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
  Future<List<V3ProxyGroup>> proxies() async => const [];

  @override
  Future<Map<String, dynamic>> settings() async => {'mode': 'rule'};

  @override
  Future<V3TrafficSnapshot> traffic() async =>
      const V3TrafficSnapshot(deploymentId: 'd1', up: '0', down: '0');

  @override
  Future<V3ConnectionsSnapshot> connections() async =>
      V3ConnectionsSnapshot.fromJson({'deploymentId': 'd1'});

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

/// [_Api] whose daemon migrates the subscription's relay groups; [refuse]
/// makes the engine's check of the saved profile fail.
class _MigrationApi extends _Api implements V3RelayMigrationApi {
  _MigrationApi()
    : super(operations: const ['library.ensure', 'profile.migrateRelay']);

  final saved = <(String, String?)>[];
  var refuse = false;
  V3Profile? made;

  @override
  Future<List<V3Profile>> profiles() async => [
    ...await super.profiles(),
    ?made,
  ];

  @override
  Future<V3RelayMigration> previewRelayMigration(String profileId) async =>
      V3RelayMigration.fromJson({
        'profileId': profileId,
        'migrated': [
          {
            'group': 'Chain',
            'hops': ['Tokyo', 'Osaka'],
            'exit': 'Chain » Osaka',
          },
        ],
        'refused': [],
      });

  @override
  Future<V3Profile> saveRelayMigration(String profileId, {String? name}) async {
    saved.add((profileId, name));
    if (refuse) {
      throw V3ApiException(
        422,
        'EngineCheckFailed',
        'mihomo configuration check: group[0]: proxy group[0]: refused',
      );
    }
    return made = V3Profile(id: '77', name: name!, kind: 'local_yaml');
  }
}

Future<V3Controller> _start(_Api api, {bool remote = false}) async {
  final c = V3Controller(
    api,
    refreshEvery: const Duration(hours: 1),
    remote: remote,
  );
  addTearDown(c.dispose);
  await c.start();
  return c;
}

Future<void> _pump(
  WidgetTester tester,
  V3Controller c, {
  V3UiPrefs? prefs,
  Size size = const Size(1280, 900),
}) async {
  tester.view
    ..physicalSize = size
    ..devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final p = prefs ?? V3UiPrefs();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light, palette: p.palette),
      home: V3Workbench(controller: c, prefs: p),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _open(WidgetTester tester, String page) async {
  await tester.tap(find.byKey(Key('v3-nav-$page')));
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, Finder f) async {
  await tester.ensureVisible(f);
  await tester.pumpAndSettle();
  await tester.tap(f);
  await tester.pumpAndSettle();
}

/// A picked file of [size] bytes, or of unknown size; counts its reads.
final class _File extends PlatformFile {
  _File(this.size, {this.known = true});
  final int size;
  final bool known;
  var reads = 0;

  @override
  Future<int?> length() async => known ? size : null;

  @override
  Future<Uint8List> readAsBytes() async {
    reads++;
    return Uint8List(size);
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

class _PolicyFixture extends _Api implements V3PolicyApi {
  _PolicyFixture()
    : super(
        operations: [
          'compile.preview',
          'selection.set',
          'selection.exit',
          'session.delay',
          'session.offlineDelay',
          'node.tryXray',
        ],
      ) {
    picks.add('7');
  }
  final choices = <String, String>{};
  @override
  Future<void> remember(
    String profileId,
    String group,
    Map<String, String> member,
  ) async {
    expect(group, 'Main');
    choices[profileId] = member['node']!;
  }

  @override
  Future<void> rememberExit(String profileId, String nodeId) async {
    calls.add('exit $profileId $nodeId');
    choices[profileId] = nodeId;
  }

  /// Nodes mihomo cannot reach, and of those the ones Xray can.
  final dead = <String>{}, onXray = <String>{};

  @override
  Future<int?> tryXray(String profileId, String nodeId) async {
    calls.add('xray $nodeId');
    if (!onXray.contains(nodeId)) return null;
    dead.remove(_Api._names[nodeId]);
    return 33;
  }

  @override
  Future<int> delay(String name, {String? url, int? timeoutMs}) async =>
      dead.contains(name) ? throw V3ApiException(502, 'ProbeFailed', '') : 33;

  @override
  Future<Map<String, dynamic>> settings() async => {'ownNodeRules': ownRules};
  String ownRules = 'template:bypass_cn';

  @override
  Future<Map<String, dynamic>> updateSettings(
    Map<String, Object?> patch,
  ) async {
    ownRules = patch['ownNodeRules'] as String? ?? ownRules;
    return settings();
  }

  @override
  Future<List<V3ProxyGroup>> proxies() async =>
      active ? (await preview(activeProfile)).policyGroups : const [];

  @override
  Future<V3Receipt> submit(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    if (command == 'select') {
      choices[activeProfile] = const {
        'Home VPS': '7',
        'Paste': '8',
      }[payload.member]!;
    }
    return super.submit(command, payload);
  }

  @override
  Future<int> offlineDelay(String profileId, String name) async {
    expect(active, isFalse);
    if (dead.contains(name)) throw V3ApiException(502, 'ProbeFailed', '');
    expect(profileId, _sub);
    expect(name, 'Osaka');
    return 42;
  }

  @override
  Future<V3Preview> preview(String profileId) async {
    final names = profileId == _sub
        ? {'1': 'Tokyo', '2': 'Osaka'}
        : {
            for (final id in solo == null ? picks : [solo!])
              id: _Api._names[id]!,
          };
    return V3Preview.fromJson({
      'profileId': profileId,
      'catalogEpoch': '1',
      'planId': 'plan$profileId',
      'nodes': [
        for (final e in names.entries) {'id': e.key, 'name': e.value},
      ],
      'groups': ['Main'],
      'primary': 'Main',
      'policyGroups': [
        {
          'name': 'Main',
          'type': 'Selector',
          'current': profileId == _lib && solo != null
              ? names[solo]
              : names[choices[profileId]] ?? 'DIRECT',
          'options': ['DIRECT', ...names.values],
        },
      ],
    });
  }
}

void main() {
  test('desktop process rules preserve matching semantics and reject unsupported features', () {
    expect(
      const V3Rule(
        pattern: '*.exe',
        matchKind: 'name_glob',
        children: true,
      ).toCaptureRule().toJson(),
      {
        'pattern': '*.exe',
        'kind': 'name-wildcard',
        'action': 'core',
        'children': true,
      },
    );
    for (final rule in [
      const V3Rule(protocols: 'udp'),
      const V3Rule(action: 'force_group'),
    ]) {
      expect(rule.toCaptureRule, throwsA(isA<V3ApiException>()));
    }
  });
  test('desktop preflight timeout has an actionable message', () {
    expect(
      v3ErrorText(
        'DeployFailed: mihomo configuration check: context deadline exceeded',
      ),
      tr('配置检查超时，请检查地理数据库和远程规则集能否下载。'),
    );
  });

  for (final platform in ['desktop', 'android', 'remote']) {
    test(
      'idle selectors remember stable node IDs and probe on $platform',
      () async {
        final api = _PolicyFixture();
        final c = V3Controller(
          api,
          remote: platform == 'remote',
          hostBridge: platform == 'android'
              ? const MethodChannelV3HostBridge()
              : null,
        );
        addTearDown(c.dispose);
        await c.start();
        expect(c.primaryGroup?.name, 'Main');
        expect(c.canProbe, isTrue);
        expect(await c.selectLeaf('Osaka'), isTrue);
        expect(api.choices[_sub], '2');
        await c.testDelay('Osaka');
        expect(c.delayOf('Osaka'), 42);
        await c.useProfile(_lib);
        expect(c.delayOf('Osaka'), isNull);
        expect(c.homeLeaves, ['Home VPS']);
        await c.useProfile(_sub);
        expect(c.exitNode, 'Osaka');
        expect(api.payloads, isEmpty);
      },
    );
  }
  setUp(() => SharedPreferences.setMockInitialValues({}));

  test(
    'idle library shows both nodes, or only the one it runs alone',
    () async {
      final api = _Api()
        ..own.add('8')
        ..picks.addAll(['7', '8']);
      final c = await _start(api);
      expect(c.homeLeaves, ['Tokyo', 'Osaka']);
      await c.useProfile(_lib);
      expect(c.homeLeaves, ['Home VPS', 'Paste']);
      expect(c.exitNode, isNull);
      await c.useProfile(_lib, soloNode: '8');
      expect(api.solo, '8');
      expect(c.homeLeaves, ['Paste']);
      expect(c.exitNode, 'Paste');
      expect(c.nameInUse(c.library!), 'Paste');
      expect(api.picks, ['7', '8']);
      await c.useProfile(_sub);
      expect(c.homeLeaves, ['Tokyo', 'Osaka']);
      expect(c.exitNode, isNull);
      expect(regionOf('us')?.code, 'US');
      expect(regionOf('vir jp')?.code, 'JP');
    },
  );

  testWidgets('the same own node runs on the library\'s rules from the '
      'library, and alone from its own list', (tester) async {
    final api = _PolicyFixture()
      ..own.add('8')
      ..picks.add('8');
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');

    await _tap(tester, find.byKey(const Key('v3-own-node-8')));
    expect(api.calls, ['update $_lib 8']);
    expect(c.homeLeaves, ['Paste']);
    expect(c.exitNode, 'Paste');

    api.calls.clear();
    await _tap(tester, find.byKey(const Key('v3-library-expand')));
    await _tap(tester, find.byKey(const Key('v3-lib-node-8')));
    expect(api.calls, ['exit $_lib 8', 'update $_lib null']);
    expect(c.homeLeaves, ['Home VPS', 'Paste']);
    expect(c.exitNode, 'Paste');

    // Running: the engine's group changes, and only leaving the lone node
    // needs a switch.
    api.active = true;
    api.activeProfile = _lib;
    await c.refreshSession();
    await tester.pumpAndSettle();
    api.calls.clear();
    await _tap(tester, find.byKey(const Key('v3-lib-node-7')));
    expect(api.calls, isEmpty);
    expect(api.payloads.map((p) => p.$1), ['select']);
    expect(c.exitNode, 'Home VPS');
    await c.useProfile(_lib, soloNode: '8');
    api.payloads.clear();
    await _tap(tester, find.byKey(const Key('v3-lib-node-8')));
    expect(api.payloads.map((p) => p.$1), ['switch', 'select']);
    expect(api.solo, isNull);
    expect(c.exitNode, 'Paste');

    // The rules of a node run alone are a setting; a change re-runs it.
    await c.useProfile(_lib, soloNode: '8');
    api.payloads.clear();
    await c.setOwnNodeRules('library');
    expect(api.ownRules, 'library');
    expect(api.payloads.map((p) => p.$1), ['switch']);
  });

  test('a node mihomo cannot reach moves to Xray, with a notice', () async {
    final api = _PolicyFixture()
      ..dead.addAll(['Tokyo', 'Osaka'])
      ..onXray.add('1');
    final c = await _start(api);
    final heard = <String>[];
    final sub = c.notices.listen(heard.add);
    addTearDown(sub.cancel);
    await c.testBatch(['Tokyo', 'Osaka']);
    await pumpEventQueue();
    expect(api.calls.toSet(), {'xray 1', 'xray 2'});
    expect(c.delayOf('Tokyo'), 33);
    expect(c.delayOf('Osaka'), -1);
    expect(heard, [
      tr('「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行', ['Tokyo']),
    ]);
    expect(api.payloads, isEmpty);

    // Connected, the node in use is tested at once, and the session is
    // restarted for it alone.
    api
      ..choices[_sub] = '1'
      ..dead.add('Tokyo');
    api.calls.clear();
    await c.connect(_sub);
    await pumpEventQueue();
    expect(api.calls, ['xray 1']);
    expect(api.payloads.map((p) => p.$1), ['start', 'switch']);
    expect(c.delayOf('Tokyo'), 33);
    api.payloads.clear();
    api.onXray.add('2');
    await c.testDelay('Osaka');
    await pumpEventQueue();
    expect(api.payloads, isEmpty);
    expect(heard.last, tr('「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行', ['Osaka']));
  });

  testWidgets('the home switcher offers the library, own nodes and '
      'subscriptions', (tester) async {
    final api = _PolicyFixture()..own.add('8');
    final c = await _start(api);
    await _pump(tester, c);
    final chip = find.byKey(const Key('v3-profile-chip')).first;
    Finder inChip(String text) =>
        find.descendant(of: chip, matching: find.text(text));

    await _tap(tester, chip);
    expect(find.byKey(const Key('v3-profile-pick-$_lib')), findsOneWidget);
    expect(find.byKey(const Key('v3-profile-pick-$_sub')), findsOneWidget);
    expect(find.byKey(const Key('v3-profile-own-8')), findsNothing);
    await _tap(tester, find.byKey(const Key('v3-profile-section-own')));
    await _tap(tester, find.byKey(const Key('v3-profile-own-8')));
    expect(api.solo, '8');
    expect(c.selectedProfileId, _lib);
    expect(inChip('Paste'), findsOneWidget);

    // Open on the node in use: another is one tap away.
    await _tap(tester, chip);
    await _tap(tester, find.byKey(const Key('v3-profile-own-7')));
    expect(api.solo, '7');
    await _tap(tester, chip);
    await _tap(tester, find.byKey(const Key('v3-profile-pick-$_lib')));
    expect(api.solo, isNull);
    expect(inChip('节点库'), findsOneWidget);
  });

  test('offline diagnostics exports only local aggregate data', () async {
    final c = await _start(_Api());
    final zip = ZipDecoder().decodeBytes(await diagnosticBundle(c));
    final report = utf8.decode(zip.single.content);
    expect(jsonDecode(report)['controlPlaneReachable'], false);
    expect(jsonDecode(report)['ownNodeCount'], 1);
    expect(report, isNot(contains('Home VPS')));
    expect(report, isNot(contains('sensitive endpoint')));
    final remote = await _start(_Api(), remote: true);
    await expectLater(diagnosticBundle(remote), throwsA(isA<V3ApiException>()));
  });

  test('library summary follows the saved borrowed source', () async {
    final c = await _start(_Api()..picks.add('7'));
    await c.useProfile(_lib);
    await c.setProfileRuleSource(_lib, 'borrow:$_sub');
    expect(c.libraryDetail?.ruleSource, 'borrow:$_sub');
  });

  testWidgets(
    'library settings are inline and independent of the current subscription',
    (tester) async {
      final api = _Api()..picks.add('7');
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      expect(find.byKey(const Key('v3-library-rule-source')), findsNothing);
      await _tap(tester, find.byKey(const Key('v3-library-settings')));
      await _tap(tester, find.byKey(const Key('v3-library-rule-source')));
      await _tap(tester, find.text(tr('借用：{0}', ['Airport'])).last);
      expect(c.libraryDetail?.ruleSource, 'borrow:$_sub');
      expect(c.selectedProfileId, _sub);
      expect(
        find.text(
          tr('规则：{0}', [
            tr('借用：{0}', ['Airport']),
          ]),
        ),
        findsOneWidget,
      );
    },
  );

  test('after a restart the library left on one own node is chosen, even '
      'beside a subscription', () async {
    final api = _Api()..solo = '7';
    final c = await _start(api);
    expect(c.library?.nodeCount, 0);
    expect(c.selectedProfileId, _lib);
  });

  test('the profile in use is chosen however the answers arrive', () async {
    final api = _Api()
      ..picks.add('7')
      ..active = true
      ..activeProfile = _lib
      ..inspectGate = Completer();
    final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
    addTearDown(c.dispose);
    final started = c.start();
    // The profiles could answer now; the session has not.
    await pumpEventQueue();
    api.inspectGate!.complete();
    await started;
    expect(c.selectedProfileId, _lib);
  });

  test('a command while another runs is dropped, and busy holds', () async {
    final api = _Api()..pickGate = Completer();
    final c = await _start(api);
    final first = c.addToLibrary('1');
    await pumpEventQueue();
    expect(c.busy, isTrue);
    await c.addToLibrary('2');
    await c.useProfile(_lib, soloNode: '7');
    expect(api.calls, ['pick 1']);
    expect(c.busy, isTrue);
    api.pickGate!.complete();
    await first;
    expect(c.busy, isFalse);
    expect(api.picks, ['1']);
  });

  test(
    'an imported file past the limit or of unknown size is not read',
    () async {
      final big = _File(11);
      expect(await readImportFile(big, 10), isNull);
      expect(big.reads, 0);
      final unknown = _File(5, known: false);
      expect(await readImportFile(unknown, 10), isNull);
      expect(unknown.reads, 0);
      final ok = _File(10);
      expect((await readImportFile(ok, 10))?.length, 10);
    },
  );

  testWidgets('relays migrate from the profile menu: preview, then a new '
      'profile saved only when the engine passes it', (tester) async {
    final api = _MigrationApi()..refuse = true;
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    Future<void> migrate() async {
      await _tap(tester, find.byKey(const Key('v3-profile-menu-$_sub')));
      await _tap(
        tester,
        find.byKey(const Key('v3-profile-migrate-relay-$_sub')),
      );
      expect(
        find.byKey(const Key('v3-relay-migration-dialog')),
        findsOneWidget,
      );
      expect(find.text('Tokyo → Osaka'), findsOneWidget);
      expect(api.saved, hasLength(api.refuse ? 0 : 1)); // preview saves nothing
      await _tap(tester, find.byKey(const Key('v3-relay-migration-save')));
    }

    await migrate();
    expect(api.saved.single, (_sub, tr('{0}（Relay 迁移）', ['Airport'])));
    expect(c.selectedProfileId, isNot('77'));
    expect(c.lastErrorCode, 'EngineCheckFailed');

    api.refuse = false;
    await migrate();
    expect(c.selectedProfileId, '77');
    expect(
      find.text(
        tr('已另存为新配置「{0}」', [
          tr('{0}（Relay 迁移）', ['Airport']),
        ]),
      ),
      findsOneWidget,
    );
  });

  testWidgets('a daemon without relay migration offers no menu entry', (
    tester,
  ) async {
    final c = await _start(_Api());
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(const Key('v3-profile-menu-$_sub')));
    expect(
      find.byKey(const Key('v3-profile-migrate-relay-$_sub')),
      findsNothing,
    );
  });

  testWidgets('stars, removal and a solo node go to the daemon', (
    tester,
  ) async {
    final api = _Api();
    final c = await _start(api);
    expect(api.calls, isEmpty);
    await _pump(tester, c);
    await _open(tester, 'profiles');

    expect(find.byKey(const Key('v3-library-card')), findsOneWidget);
    expect(find.text('Home VPS'), findsOneWidget);
    expect(find.text(tr('不在库中')), findsOneWidget);

    // Star a subscription node into the library.
    await _tap(tester, find.byKey(const Key('v3-profile-expand-42')));
    await _tap(tester, find.byKey(const Key('v3-node-star-1')));
    expect(api.calls, contains('pick 1'));
    expect(find.text(tr('已加入节点库：{0}', ['Tokyo'])), findsOneWidget);

    // The own node joins from its menu; the library lists both in order.
    await _tap(tester, find.byKey(const Key('v3-node-menu-own-7')));
    await _tap(tester, find.text(tr('加入节点库')).last);
    expect(api.picks, ['1', '7']);
    await _tap(tester, find.byKey(const Key('v3-library-expand')));
    expect(find.byKey(const Key('v3-lib-node-1')), findsOneWidget);
    expect(find.byKey(const Key('v3-lib-node-7')), findsOneWidget);

    // Tapping the own node prefers it. The library card clears this preference.
    await _tap(tester, find.byKey(const Key('v3-own-node-7')));
    expect(api.calls, contains('update $_lib 7'));
    expect(c.selectedProfileId, _lib);
    expect(c.library?.soloNode, '7');
    await _tap(
      tester,
      find.descendant(
        of: find.byKey(const Key('v3-library-card')),
        matching: find.text(tr('节点库')),
      ),
    );
    expect(api.calls, contains('update $_lib null'));
    expect(c.library?.soloNode, isNull);

    // Take the subscription node out again with its star.
    await _tap(tester, find.byKey(const Key('v3-node-star-1')));
    expect(api.picks, ['7']);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a fresh install keeps an empty catalog until the first own '
      'node; the library card shows meanwhile', (tester) async {
    final api = _Api(fresh: true, subscription: false);
    final c = await _start(api);
    expect(api.calls, isEmpty);
    expect(c.profiles, isEmpty);
    expect(c.library, isNull);

    await _pump(tester, c);

    await _open(tester, 'profiles');
    final card = find.byKey(const Key('v3-library-card'));
    expect(card, findsOneWidget);
    expect(
      find.descendant(of: card, matching: find.text('0')),
      findsNWidgets(2),
    );
    expect(api.calls, isEmpty);

    await tester.tap(find.byKey(const Key('v3-import-dial')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-import-links')));
    await tester.pumpAndSettle();
    await tester.enterText(
      find.byKey(const Key('v3-import-links-field')),
      'ss://YWVzLTEyOC1nY206eA@a.invalid:1#Paste',
    );
    await tester.tap(find.byKey(const Key('v3-import-links-pick')));
    await tester.pumpAndSettle();
    expect(api.calls, isEmpty, reason: 'the daemon makes the library');
    expect(c.library?.id, _lib);
    expect(find.byKey(const Key('v3-lib-node-8')), findsNothing);
    await _tap(tester, find.byKey(const Key('v3-library-expand')));
    expect(find.byKey(const Key('v3-lib-node-8')), findsOneWidget);
  });

  testWidgets('starring a subscription node makes the library; tapping the '
      'empty card makes it on request', (tester) async {
    final api = _Api(fresh: true);
    final c = await _start(api);
    expect(c.library, isNull);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(const Key('v3-profile-expand-42')));
    await _tap(tester, find.byKey(const Key('v3-node-star-1')));
    expect(api.calls, ['pick 1']);
    expect(c.library?.id, _lib);

    final fresh = _Api(fresh: true, subscription: false);
    final c2 = await _start(fresh);
    await _pump(tester, c2);
    await _open(tester, 'profiles');
    await _tap(
      tester,
      find.descendant(
        of: find.byKey(const Key('v3-library-card')),
        matching: find.text(tr('节点库')),
      ),
    );
    expect(fresh.calls, ['ensure']);
    expect(c2.selectedProfileDetail?.profile.id, _lib);
    expect(find.byKey(const Key('v3-rule-source-dropdown')), findsOneWidget);
  });

  testWidgets('an empty library made on request starts nothing', (
    tester,
  ) async {
    final api = _Api(fresh: true, subscription: false);
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(
      tester,
      find.descendant(
        of: find.byKey(const Key('v3-library-card')),
        matching: find.text(tr('节点库')),
      ),
    );
    expect(api.calls, ['ensure']);
    expect(c.library?.id, _lib);
    // Shown for its rules, not chosen as what the power button starts.
    expect(c.selectedProfileId, isNull);
    expect(c.hasRunnableProfile, isFalse);
    expect(c.togglePower, isNull);

    await _open(tester, 'overview');
    await tester.tap(find.byKey(const Key('v3-power')).first);
    await tester.pumpAndSettle();
    expect(api.payloads, isEmpty);
  });

  test(
    'a library that runs one own node is chosen again after a restart',
    () async {
      final api = _Api(fresh: true, subscription: false)
        ..libraryMade = true
        ..own.add('7')
        ..solo = '7';
      final c = await _start(api);
      expect(c.library?.nodeCount, 0);
      expect(c.selectedProfileId, _lib);
      expect(c.hasRunnableProfile, isTrue);
      c.togglePower!();
      await pumpEventQueue();
      expect(api.payloads.single.$1, 'start');
      expect(api.payloads.single.$2.profileId, _lib);
    },
  );

  test('while a deployment is being repaired, a profile change switches it; '
      'without the right to switch nothing is stored', () async {
    final api = _Api()
      ..active = true
      ..degraded = true;
    final c = await _start(api);
    expect(c.live, isTrue);
    expect(c.serving, isFalse);
    await c.useProfile(_lib, soloNode: '7');
    expect(api.calls, ['update $_lib 7']);
    expect(api.payloads.single.$1, 'switch');
    expect(api.payloads.single.$2.profileId, _lib);

    final remote = _Api(operations: ['profile.update'])
      ..active = true
      ..degraded = true;
    final r = await _start(remote, remote: true);
    await r.useProfile(_lib, soloNode: '7');
    expect(remote.calls, isEmpty);
    expect(remote.solo, isNull);
    expect(remote.payloads, isEmpty);
    expect(r.lastErrorCode, 'Forbidden');
  });

  testWidgets('a remote viewer cannot use a card while connected; an '
      'operator cannot clear the single node', (tester) async {
    InkWell libraryTap() => tester.widget<InkWell>(
      find
          .descendant(
            of: find.byKey(const Key('v3-library-card')),
            matching: find.byType(InkWell),
          )
          .first,
    );

    final viewer = _Api()
      ..picks.add('7')
      ..active = true;
    final v = await _start(viewer, remote: true);
    expect(v.canActivateProfile(v.library!), isFalse);
    await _pump(tester, v);
    await _open(tester, 'profiles');
    expect(libraryTap().onTap, isNull);
    await tester.pumpWidget(const SizedBox());

    final operator = _Api(operations: ['session.submit'])
      ..picks.add('7')
      ..solo = '7';
    final o = await _start(operator, remote: true);
    expect(o.canActivateProfile(o.library!), isFalse);
    expect(o.canActivateProfile(o.library!, soloNode: '7'), isTrue);
    await _pump(tester, o);
    await _open(tester, 'profiles');
    expect(libraryTap().onTap, isNull);
    await o.useProfile(_lib);
    expect(operator.calls, isEmpty);
    expect(operator.solo, '7');
  });

  test('edits to the running library switch the deployment; emptying it '
      'asks for a node or a disconnect', () async {
    final api = _Api()
      ..picks.addAll(['1', '7'])
      ..active = true
      ..activeProfile = _lib;
    final c = await _start(api);
    int switches() => api.payloads.where((p) => p.$1 == 'switch').length;

    await c.addToLibrary('2');
    expect(switches(), 1);
    expect(api.payloads.last.$2.profileId, _lib);
    await c.reorderLibrary(['7', '1', '2']);
    expect(switches(), 2);
    await c.removeFromLibrary('2');
    expect(switches(), 3);
    await c.importLinks(
      'ss://YWVzLTEyOC1nY206eA@a.invalid:1#Paste',
      pick: true,
    );
    expect(switches(), 4);
    for (final id in ['1', '7', '8']) {
      await c.removeFromLibrary(id);
    }
    expect(switches(), 6);
    expect(c.lastErrorCode, 'LibraryEmpty');
    expect(api.picks, isEmpty);
  });

  testWidgets('an out-of-range expiry and huge usage still draw the card', (
    tester,
  ) async {
    final c = await _start(
      _Api(
        usage: {
          'infoExpire': '10000000000000',
          'infoUpload': '9223372036854775807',
          'infoDownload': '9223372036854775807',
          'infoTotal': '${10 << 30}',
        },
      ),
    );
    await _pump(tester, c);
    await _open(tester, 'profiles');
    final card = find.byKey(const Key('v3-profile-card-42'));
    expect(card, findsOneWidget);
    expect(
      find.descendant(of: card, matching: find.text(tr('未提供'))),
      findsOneWidget,
    );
    expect(tester.takeException(), isNull);
  });

  testWidgets('dragging a library node onto another reorders the library', (
    tester,
  ) async {
    final api = _Api()..picks.addAll(['1', '7']);
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(const Key('v3-library-expand')));

    final from = tester.getCenter(find.byKey(const Key('v3-lib-node-7')));
    final to = tester.getCenter(find.byKey(const Key('v3-lib-node-1')));
    final g = await tester.startGesture(from);
    await tester.pump(const Duration(milliseconds: 700));
    await g.moveTo(to);
    await tester.pump();
    await g.up();
    await tester.pumpAndSettle();
    expect(api.calls, contains('reorder 7,1'));
    expect(api.picks, ['7', '1']);
  });

  testWidgets('a subscription card shows usage, expiry, node count and '
      'a failed update', (tester) async {
    final c = await _start(_Api());
    await _pump(tester, c);
    await _open(tester, 'profiles');

    final card = find.byKey(const Key('v3-profile-card-42'));
    Finder inCard(String text) =>
        find.descendant(of: card, matching: find.text(text));
    expect(inCard(tr('{0} 个节点', [2])), findsOneWidget);
    expect(find.byKey(const Key('v3-profile-usage-42')), findsOneWidget);
    expect(inCard('6.0 GB'), findsOneWidget);
    expect(inCard(tr('共 {0}', ['10.0 GB'])), findsOneWidget);
    expect(inCard('2001-09-09'), findsOneWidget);
    expect(inCard(tr('已过期')), findsOneWidget);
    expect(
      inCard(tr('上次更新失败（仍在用旧数据）：{0}', [tr('无法下载订阅，请检查网址和网络。')])),
      findsOneWidget,
    );
    final badge = tester.widget<Badge>(
      find.byKey(const Key('v3-profile-error-42')),
    );
    expect(badge.isLabelVisible, isTrue);
  });

  testWidgets('the import button unfolds its menu over a scrim; a lone '
      'http address asks which it is', (tester) async {
    var clip = 'http://user:pass@10.0.0.1:8080';
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async =>
          call.method == 'Clipboard.getData' ? {'text': clip} : null,
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );
    final api = _Api();
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    expect(find.byKey(const Key('v3-import-bar')), findsNothing);

    // A snack bar from the last import may cover the button for a moment.
    Future<void> openDial() async {
      final dial = find.byKey(const Key('v3-import-dial'));
      ScaffoldMessenger.of(tester.element(dial)).clearSnackBars();
      await tester.pumpAndSettle();
      await tester.tap(dial);
      await tester.pumpAndSettle();
    }

    await tester.tap(find.byKey(const Key('v3-import-dial')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-import-scrim')), findsOneWidget);
    for (final label in ['剪贴板导入', '订阅链接', '粘贴分享链接/文本', '本地文件']) {
      expect(find.text(tr(label)), findsOneWidget, reason: label);
    }

    // The scrim closes it.
    await tester.tapAt(const Offset(20, 20));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-import-scrim')), findsNothing);

    // Clipboard: an http address with user info could be either.
    await openDial();
    await tester.tap(find.byKey(const Key('v3-import-clipboard')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-import-http-choice')), findsOneWidget);
    await tester.tap(find.byKey(const Key('v3-import-as-node')));
    await tester.pumpAndSettle();
    expect(api.imported, [(clip, false)]);
    expect(api.importedUrls, isEmpty);

    await openDial();
    await tester.tap(find.byKey(const Key('v3-import-clipboard')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-import-as-subscription')));
    await tester.pumpAndSettle();
    await tester.tap(find.byKey(const Key('v3-sub-import-ok')));
    await tester.pumpAndSettle();
    expect(api.importedUrls, [clip]);

    // A subscription-shaped address goes to the import dialog; share links
    // ask whether to add them to the library.
    clip = 'https://sub.example.invalid/api/v1/client?token=x';
    await openDial();
    await tester.tap(find.byKey(const Key('v3-import-clipboard')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-import-http-choice')), findsNothing);
    await tester.tap(find.byKey(const Key('v3-sub-import-ok')));
    await tester.pumpAndSettle();
    expect(api.importedUrls.last, clip);

    clip = 'ss://YWVzLTEyOC1nY206eA@a.invalid:1#A\nvless://u@b.invalid:2#B';
    await openDial();
    await tester.tap(find.byKey(const Key('v3-import-clipboard')));
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-import-links-dialog')), findsOneWidget);
    await tester.tap(find.byKey(const Key('v3-import-links-pick')));
    await tester.pumpAndSettle();
    expect(api.imported.last, (clip, true));
    expect(api.picks, ['8']);
    expect(find.text(tr('已导入 {0} 个节点并加入节点库', [1])), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('takeover chosen while disconnected goes with the start', (
    tester,
  ) async {
    final api = _Api(
      privileged: {
        'serviceAvailable': true,
        'tunSupported': true,
        'proxifierSupported': true,
        'ndisAvailable': false,
      },
    );
    final c = await _start(api);
    await _pump(tester, c);

    await _tap(tester, find.byKey(const Key('v3-takeover-sys')).first);
    await _tap(tester, find.byKey(const Key('v3-takeover-tun')).first);
    expect(c.wantSystemProxy, isTrue);
    expect(c.preselectedPrivileged, 'tun');
    expect(api.payloads, isEmpty);

    // Without NDIS, process-only TUN remains available.
    await _tap(tester, find.byKey(const Key('v3-takeover-proc')).first);
    expect(c.preselectedPrivileged, 'tun_only');
    await _tap(tester, find.byKey(const Key('v3-takeover-tun')).first);
    c.managedSettings = {
      ...c.managedSettings,
      'tunMtu': 1420,
      'tunStack': 'mixed',
    };
    await _tap(tester, find.byKey(const Key('v3-power')).first);
    final (command, payload) = api.payloads.single;
    expect(command, 'start');
    expect(payload.profileId, _sub);
    expect(payload.systemProxy, isTrue);
    expect(payload.privileged?.mode, 'tun');
    expect(payload.privileged?.mtu, 1420);
    expect(payload.privileged?.stack, 'mixed');

    // Connected, a tap acts on the running session.
    await _tap(tester, find.byKey(const Key('v3-takeover-sys')).first);
    expect(api.payloads.last.$1, 'setSystemProxy');
  });

  testWidgets(
    'missing Windows service opens setup without requesting capture',
    (tester) async {
      final api = _Api(privileged: {'serviceAvailable': false});
      final c = await _start(api);
      await _pump(tester, c);
      expect(find.byKey(const Key('v3-takeover-proc')), findsWidgets);
      await _tap(tester, find.byKey(const Key('v3-takeover-tun')).first);
      expect(find.text(tr('未安装或未运行 mimox-svc 特权服务')), findsOneWidget);
      expect(c.preselectedPrivileged, 'off');
    },
  );

  test(
    'deployment messages distinguish engine rejection and selection errors',
    () {
      expect(
        v3ErrorText(
          'DeployFailed: mihomo configuration check: proxy[2]: exit status 1',
        ),
        tr('Mihomo 校验失败，请检查第 {0} 项{1}。', [3, tr('节点')]),
      );
      expect(
        v3ErrorText(
          'DeployFailed: mihomo configuration check: relay-unsupported: proxy group[0]: relay type was removed',
        ),
        tr('配置含已移除的 relay 策略组，请在配置菜单中迁移 Relay 并另存为新配置。'),
      );
      expect(
        v3ErrorText(
          'DeployFailed: mihomo configuration check: dns-config: if DNS configuration is turned on, NameServer cannot be empty',
        ),
        tr('DNS 配置无效，请检查订阅或覆写中的 dns 设置。'),
      );
      expect(
        v3ErrorText('DeployFailed: restore captured selection: failed'),
        tr('无法恢复节点选择，请检查策略组中是否仍有该节点。'),
      );
      for (final listener in [
        'LAN TCP listener 7890 unavailable',
        'deployment TCP listener 7890 is occupied',
      ]) {
        expect(
          v3ErrorText('DeployFailed: $listener: bind: in use'),
          tr('监听端口已占用，请修改端口或退出其他代理。'),
        );
      }
    },
  );

  testWidgets('an old service explains the protocol mismatch', (tester) async {
    final c = await _start(
      _Api(
        privileged: {
          'serviceAvailable': true,
          'serviceVersion': '5',
          'reason': 'ProtocolMismatch',
        },
      ),
    );
    await _pump(tester, c);
    await _tap(tester, find.byKey(const Key('v3-takeover-proc')).first);
    expect(find.text(tr('当前服务协议为 v{0}，与此版本不兼容。', ['5'])), findsOneWidget);
    expect(c.preselectedPrivileged, 'off');
  });

  testWidgets('界面模式 is the first setting and sets the navigation', (
    tester,
  ) async {
    final prefs = V3UiPrefs();
    final c = await _start(_Api());
    await _pump(tester, c, prefs: prefs);
    await _open(tester, 'settings');

    final first = find.byKey(const Key('v3-ui-mode'));
    expect(first, findsOneWidget);
    expect(find.text(tr('界面模式')), findsOneWidget);
    expect(
      tester.getTopLeft(first).dy,
      lessThan(tester.getTopLeft(find.text(tr('主题模式'))).dy),
    );
    expect(find.byKey(const Key('v3-nav-connections')), findsOneWidget);

    await _tap(tester, find.text(tr('标准')).last);
    expect(prefs.homeView, V3HomeView.simple);
    expect(find.byKey(const Key('v3-nav-connections')), findsNothing);
    expect(find.byKey(const Key('v3-nav-settings')), findsOneWidget);

    await _tap(tester, find.text(tr('高级')).last);
    expect(prefs.homeView, V3HomeView.pro);
    expect(find.text(tr('高级：显示全部开发和调试入口')), findsOneWidget);
    expect(find.byKey(const Key('v3-nav-connections')), findsOneWidget);

    await _tap(tester, find.text(tr('地球')).last);
    expect(prefs.homeView, V3HomeView.earth);
    expect(find.byKey(const Key('v3-nav-connections')), findsNothing);
    expect(find.text(tr('地球：首页是地球，节点按地区显示为地标')), findsOneWidget);
    expect(tester.takeException(), isNull);
  });

  testWidgets('the rule source offers DustinWin fine routing', (tester) async {
    final api = _Api();
    final c = await _start(api);
    await c.selectProfile(_sub);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(const Key('v3-rule-source-dropdown')));
    expect(find.text(tr('精细分流（DustinWin）')), findsWidgets);
    await _tap(tester, find.text(tr('精细分流（DustinWin）')).last);
    expect(api.calls, contains('rule template:fine'));
  });
}
