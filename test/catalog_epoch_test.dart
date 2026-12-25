// A restore by another client replaces the catalog and reuses its IDs: what
// this client shows, and has open, must not act on the new catalog.

import 'dart:async';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/home/home_shell.dart';
import 'package:mimox/session/ui_prefs.dart';

/// A daemon whose profile 1 is another one after a restore.
class _Api implements DaemonApi {
  var epoch = 1;
  var failReads = false;
  Completer<void>? deleting;

  /// Deletions as (stated epoch, ID).
  final deleted = <(String?, String)>[];

  @override
  Future<String> importBackup(List<int> data, {String passphrase = ''}) async =>
      '${++epoch}';

  @override
  String? catalogEpoch;

  String get name => epoch == 1 ? 'Before' : 'Restored';

  Map<String, dynamic> get _profile => {
    'id': '1',
    'name': name,
    'kind': 'subscription',
    'nodeCount': '0',
  };

  void _gate() {
    if (catalogEpoch != null && catalogEpoch != '$epoch') {
      throw ApiException(409, 'StaleEpoch', 'reload first');
    }
  }

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': ['profile.delete'],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '$epoch',
    'status': 'Idle',
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<List<Profile>> profiles() async {
    if (failReads) throw ApiException(0, 'Transport', 'lost');
    _gate();
    return [Profile.fromJson(_profile)];
  }

  @override
  Future<ProfileDetail> profileDetail(String profileId) async {
    _gate();
    return ProfileDetail.fromJson({'profile': _profile, 'nodes': []});
  }

  @override
  Future<void> deleteProfile(String profileId) async {
    final stated = catalogEpoch;
    await deleting?.future;
    if (stated != '$epoch') {
      throw ApiException(409, 'StaleEpoch', 'reload first');
    }
    deleted.add((stated, profileId));
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<(AppController, _Api)> _started() async {
  final api = _Api();
  final c = AppController(api, refreshEvery: const Duration(days: 1));
  addTearDown(c.dispose);
  await c.start();
  return (c, api);
}

void main() {
  test('a restore elsewhere reloads what is shown', () async {
    final (c, api) = await _started();
    expect((c.profiles.single.name, c.lastError), ('Before', null));
    c.probes.delays['Tokyo'] = 40;
    await c.toggleNodeList('1');
    await c.refreshSession();
    expect((c.profiles.single.name, c.catalogReplacements), ('Before', 0));

    api.epoch = 2;
    await c.refreshSession();
    expect(c.profiles.single.name, 'Restored');
    expect(c.selectedProfileDetail?.profile.name, isNot('Before'));
    expect(c.nodeLists, isEmpty);
    expect(c.probes.delays, isEmpty);
    expect((c.catalogReplacements, api.catalogEpoch), (1, '2'));
  });

  test('a reload that fails shows nothing old and is repeated', () async {
    final (c, api) = await _started();
    api
      ..epoch = 2
      ..failReads = true;
    await c.refreshSession();
    expect(c.profiles, isEmpty);
    api.failReads = false;
    await c.refreshSession();
    expect((c.profiles.single.name, c.lastError), ('Restored', null));
    expect(c.catalogReplacements, 1);
  });

  test('a restore whose reading back fails is still a restore', () async {
    final (c, api) = await _started();
    api.failReads = true;
    expect(await c.importBackup(const [1]), isTrue);
    expect(c.lastError, isNull);
    api.failReads = false;
    await c.refreshSession();
    expect(c.profiles.single.name, 'Restored');
  });

  test('an edit from the old catalog is refused and reloads', () async {
    final (c, api) = await _started();
    api.epoch = 2;
    await c.deleteProfile('1');
    expect(api.deleted, isEmpty);
    expect(c.lastErrorCode, 'StaleEpoch');
    expect(c.profiles.single.name, 'Restored');
  });

  test('a refresh leaves a running command its catalog', () async {
    final (c, api) = await _started();
    api
      ..deleting = Completer()
      ..epoch = 2;
    final refresh = c.refreshSession();
    final edit = c.deleteProfile('1');
    await refresh;
    expect(api.catalogEpoch, '1');
    api.deleting!.complete();
    await edit;
    expect(api.deleted, isEmpty);
    expect((c.profiles.single.name, api.catalogEpoch), ('Restored', '2'));
  });

  testWidgets('a dialog open over the old catalog closes', (tester) async {
    tester.view
      ..physicalSize = const Size(1280, 900)
      ..devicePixelRatio = 1;
    addTearDown(tester.view.reset);
    final (c, api) = await _started();
    final prefs = UiPrefs();
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light, palette: prefs.palette),
        home: HomeShell(controller: c, prefs: prefs),
      ),
    );
    await tester.pump(const Duration(seconds: 1));
    bool? answer = true;
    unawaited(
      showDialog<bool>(
        context: tester.element(find.byType(HomeShell)),
        builder: (_) => const AlertDialog(title: Text('Delete Before?')),
      ).then((v) => answer = v),
    );
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('Delete Before?'), findsOneWidget);

    await c.refreshSession();
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('Delete Before?'), findsOneWidget);

    api.epoch = 2;
    await c.refreshSession();
    await tester.pump();
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('Delete Before?'), findsNothing);
    expect(answer, isNull);
    expect(find.byType(HomeShell), findsOneWidget);
    expect(find.text('配置资料已在别处恢复，已重新载入。'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    await tester.pump(const Duration(seconds: 10));
  });
}
