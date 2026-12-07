import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart';
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/app/config_applier.dart';
import 'package:mimox/app/backup.dart';
import 'package:mimox/core_bridge/desktop_core.dart';
import 'package:mimox/data/catalog_revision.dart';
import 'package:mimox/data/db.dart';
import 'package:mimox/data/profile_repo.dart';
import 'package:mimox/data/subscription_fetcher.dart';
import 'package:mimox/domain/compile_plan.dart';
import 'package:mimox/domain/member_ref.dart';
import 'package:mimox/domain/generator.dart' show ManagedSettings;
import 'package:mimox/domain/node_identity.dart';

const _dir = 'testdata/v3a/data02';
const _update = bool.fromEnvironment('V3A_UPDATE_GOLDENS');

const _old = '''
proxies:
  - {name: Old, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: A}
  - {name: Same, type: ss, server: b.invalid, port: 443, cipher: aes-128-gcm, password: B}
  - {name: Core Old, type: vless, server: c.invalid, port: 443, uuid: C, network: ws, ws-opts: {path: /old}}
  - {name: Ambiguous A, type: vless, server: d.invalid, port: 443, uuid: D, network: ws, ws-opts: {path: /one}}
  - {name: Ambiguous B, type: vless, server: d.invalid, port: 443, uuid: D, network: ws, ws-opts: {path: /two}}
  - {name: Withdrawn, type: ss, server: e.invalid, port: 443, cipher: aes-128-gcm, password: E}
proxy-groups:
  - {name: Main, type: select, proxies: [Old, Same, Core Old, DIRECT]}
  - {name: Retired, type: select, proxies: [Withdrawn, REJECT]}
rules: ["MATCH,Main"]
''';

const _new = '''
proxies:
  - {name: Renamed, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: A}
  - {name: Same, type: ss, server: b2.invalid, port: 443, cipher: aes-128-gcm, password: B}
  - {name: Core New, type: vless, server: c.invalid, port: 443, uuid: C, network: ws, ws-opts: {path: /new}}
  - {name: Candidate A, type: vless, server: d.invalid, port: 443, uuid: D, network: ws, ws-opts: {path: /three}}
  - {name: Candidate B, type: vless, server: d.invalid, port: 443, uuid: D, network: ws, ws-opts: {path: /four}}
proxy-groups:
  - {name: Main, type: select, proxies: [Renamed, Same, Core New, Candidate A, Candidate B, DIRECT]}
  - {name: Retired, type: select, proxies: [DIRECT, REJECT]}
rules: ["MATCH,Main"]
x-fixture-extension: {kept: true}
''';

const _other = '''
proxies:
  - {name: Renamed, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: A}
proxy-groups:
  - {name: Other, type: select, proxies: [Renamed]}
rules: ["MATCH,Other"]
''';

const _borrower = '''
proxies:
  - {name: Borrower, type: ss, server: borrower.invalid, port: 1080, cipher: aes-128-gcm, password: fixture}
''';

void main() {
  test('DATA-02 Dart refresh, sources and A1 compilation', () async {
    final temp = await Directory.systemTemp.createTemp('mimox-data02-');
    addTearDown(() => temp.delete(recursive: true));
    final file = File('${temp.path}/catalog.db');
    var db = AppDb(NativeDatabase(file));
    addTearDown(() => db.close());
    var repo = ProfileRepo(db, temp);
    final other = await repo.createSubscription(url: 'https://other.invalid/f');
    await repo.applySubscriptionContent(other, const FetchResult(body: _other));
    final profile = await repo.createSubscription(
      url: 'https://source.invalid/f',
    );
    await repo.applySubscriptionContent(profile, const FetchResult(body: _old));
    final borrower = await repo.createSubscription(
      url: 'https://borrower.invalid/f',
    );
    await repo.applySubscriptionContent(
      borrower,
      const FetchResult(body: _borrower),
    );
    await (db.update(db.profiles)..where((p) => p.id.equals(borrower))).write(
      const ProfilesCompanion(ruleSource: Value('template:bypass_cn')),
    );
    await repo.setRuleSource(borrower, 'borrow:$profile');
    final old =
        await (db.select(db.nodes)
              ..where((n) => n.ownerProfile.equals(profile))
              ..orderBy([(n) => OrderingTerm.asc(n.id)]))
            .get();
    await (db.update(db.nodes)..where((n) => n.id.equals(old.first.id))).write(
      const NodesCompanion(
        userPatch: Value('{"udp":true}'),
        engine: Value('mihomo'),
        remark: Value('Fixed display'),
      ),
    );
    await (db.update(db.nodes)..where((n) => n.id.equals(old[3].id))).write(
      const NodesCompanion(remark: Value('Review this node')),
    );
    await repo.saveSelection(
      profile,
      'Main',
      NodeRef(old.first.id),
      fixed: true,
    );
    await repo.saveSelection(
      profile,
      'Retired',
      NodeRef(old.last.id),
      fixed: true,
    );
    await db
        .into(db.groupAdditions)
        .insert(
          GroupAdditionsCompanion.insert(
            profileId: borrower,
            groupName: 'Retired',
            member: jsonEncode(NodeRef(old.last.id).toJson()),
          ),
        );
    await db.customStatement('UPDATE profiles SET raw_rel_path=NULL');
    final before = await db.transaction(() => catalogRevision(db));
    final empty = Directory('${temp.path}/empty');
    final backup = await buildBackup(
      db: db,
      dataDir: empty,
      mihomoHome: empty,
      settings: const {'fixture': true},
    );
    await db.close();

    if (_update) {
      await Directory(_dir).create(recursive: true);
      await file.copy('$_dir/catalog.db');
      await File('$_dir/incoming.yaml').writeAsString(_new);
      await File('$_dir/legacy.zip').writeAsBytes(backup);
    } else {
      final checked = AppDb(NativeDatabase(File('$_dir/catalog.db')));
      try {
        expect(
          await checked.transaction(() => catalogRevision(checked)),
          before,
        );
      } finally {
        await checked.close();
      }
      expect(
        File('$_dir/incoming.yaml').readAsStringSync().replaceAll('\r\n', '\n'),
        _new,
      );
      final legacy = readBackup(File('$_dir/legacy.zip').readAsBytesSync());
      final fresh = readBackup(backup);
      // Ignore volatile timestamps and ZIP metadata when reproducing legacy fixtures.
      for (final tables in [legacy.tables, fresh.tables]) {
        for (final row in tables['profiles']!) {
          row.remove('lastUpdatedAt');
        }
      }
      expect(legacy.tables, fresh.tables);
      expect(legacy.settings, fresh.settings);
    }

    db = AppDb(NativeDatabase(file));
    try {
      repo = ProfileRepo(db, temp)..shadowCatalog = true;
      final report = await repo.applySubscriptionContent(
        profile,
        const FetchResult(body: _new),
      );
      final actual = repo.refreshShadows.single.actual!;
      final nodes = await (db.select(
        db.nodes,
      )..orderBy([(n) => OrderingTerm.asc(n.id)])).get();
      final selections =
          await (db.select(db.selections)..orderBy([
                (s) => OrderingTerm.asc(s.profileId),
                (s) => OrderingTerm.asc(s.groupName),
              ]))
              .get();
      final borrowMap =
          await (db.select(db.borrowGroupMap)..orderBy([
                (m) => OrderingTerm.asc(m.profileId),
                (m) => OrderingTerm.asc(m.groupName),
              ]))
              .get();
      // Phase one is exposed by Dart's pure plan even though the historical
      // refresh entry point never passed upstreamIdOf.
      final stable = StoredNode(
        id: old.first.id,
        type: 'ss',
        upstreamName: 'Old',
        fp: NodeFingerprint(old.first.fpCore, old.first.fpFull),
        hasUserData: true,
        upstreamId: 'upstream-fixture',
      );
      final distinct = <String, Object?>{
        'name': 'Provider renamed',
        'type': 'ss',
        'server': 'different.invalid',
        'port': 444,
        'password': 'different',
        'x-id': 'upstream-fixture',
      };
      final complete = planUpdate(
        [stable],
        [distinct],
        upstreamIdOf: (entry) => entry['x-id'] as String?,
      );
      expect(complete.matched[0]?.$2, MatchStep.upstreamId);
      final expected = {
        'profileId': '$profile',
        'borrowerProfileId': '$borrower',
        'revisionBefore': before,
        'phaseOne': {
          'old': {
            'id': '${stable.id}',
            'type': stable.type,
            'name': stable.upstreamName,
            'core': stable.fp.core,
            'full': stable.fp.full,
            'upstreamId': stable.upstreamId,
          },
          'incoming': distinct,
          'id': '${complete.matched[0]!.$1}',
          'step': complete.matched[0]!.$2.name,
        },
        'report': {
          'matched': report.matched,
          'inserted': report.inserted,
          'deleted': report.deleted,
          'stale': report.stale,
          'needsReview': report.needsReview,
          'duplicates': report.duplicates,
        },
        'identity': {
          'matched': {
            for (final e in actual.matched.entries) '${e.key}': '${e.value}',
          },
          'inserted': {
            for (final e in actual.inserted.entries) '${e.key}': '${e.value}',
          },
          'deleted': actual.deleted.map((id) => '$id').toList(),
          'stale': actual.stale.map((id) => '$id').toList(),
          'needsReview': actual.needsReview.map((id) => '$id').toList(),
        },
        'nodes': [
          for (final n in nodes)
            {
              'id': '${n.id}',
              'ownerProfile': '${n.ownerProfile}',
              'type': n.type,
              'upstreamName': n.upstreamName,
              'fpFull': n.fpFull,
              'fpCore': n.fpCore,
              'userPatch': n.userPatch == null
                  ? null
                  : jsonDecode(n.userPatch!),
              'engine': n.engine,
              'remark': n.remark,
              'sortOrder': n.sortOrder,
              'stale': n.stale,
              'needsReview': n.needsReview,
            },
        ],
        'selections': [
          for (final s in selections)
            {
              'profileId': '${s.profileId}',
              'groupName': s.groupName,
              'member': jsonDecode(s.member),
              'fixed': s.fixed,
            },
        ],
        'borrowMap': [
          for (final m in borrowMap)
            {
              'profileId': '${m.profileId}',
              'sourceProfileId': '${m.sourceProfileId}',
              'groupName': m.groupName,
              'mode': m.mode,
              'memberIds': m.memberIdsJson == null
                  ? null
                  : jsonDecode(m.memberIdsJson!),
              'userSet': m.userSet,
            },
        ],
        'compiles': [
          for (final id in [profile, borrower, other])
            await _compiled(repo, id),
        ],
      };
      final encoded =
          '${const JsonEncoder.withIndent('  ').convert(canonical(expected))}\n';
      final output = File('$_dir/expected.json');
      if (_update) {
        await output.writeAsString(encoded);
      } else {
        expect(output.readAsStringSync().replaceAll('\r\n', '\n'), encoded);
      }
    } finally {
      await db.close();
    }
  });
}

Future<Map<String, Object?>> _compiled(ProfileRepo repo, int id) async {
  const managed = ManagedSettings();
  final input = await repo.buildGenInput(id);
  final frozen = FrozenCompile.freeze(input, managed);
  final out = await compileFrozen(
    frozen,
    staticLayer: 'static',
    overrideLayer: 'override',
    finalLayer: 'final',
  );
  expect(out.ok, isTrue, reason: out.error);
  final applier = ConfigApplier(repo, DesktopCore(), repo.dataDir);
  final selections = await applier.selectionsFor(id, out.gen);
  return {
    'profileId': '$id',
    'planId': planOf(out.gen).planId,
    'selections': selections,
  };
}
