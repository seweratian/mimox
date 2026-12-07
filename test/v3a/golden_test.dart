import 'dart:convert';
import 'dart:io';

import 'package:drift/drift.dart';
import 'package:drift/native.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/app/config_applier.dart';
import 'package:mimox/core_bridge/desktop_core.dart';
import 'package:mimox/data/custom_repo.dart';
import 'package:mimox/data/db.dart';
import 'package:mimox/data/process_rules_repo.dart';
import 'package:mimox/data/profile_repo.dart';
import 'package:mimox/domain/clash_profile.dart' show tryLoadYamlMap;
import 'package:mimox/domain/compile_plan.dart';
import 'package:mimox/domain/generator.dart';
import 'package:mimox/domain/member_ref.dart';
import 'package:mimox/domain/overrides.dart';
import 'package:mimox/domain/tun_plan.dart';
import 'package:mimox/l10n/l10n.dart';

part 'scenarios.dart';

// Regenerate explicitly with flutter test --dart-define=V3A_UPDATE_GOLDENS=true test/v3a/.
const _update = bool.fromEnvironment('V3A_UPDATE_GOLDENS');
const _root = 'testdata/v3a';

void main() {
  for (final scenario in _scenarios.entries) {
    test('V3-A1 Dart golden: ${scenario.key}', () async {
      final temp = await Directory.systemTemp.createTemp('mimox-v3a-');
      addTearDown(() => temp.delete(recursive: true));
      final oldEnglish = L10n.english;
      L10n.english = false;
      addTearDown(() => L10n.english = oldEnglish);

      final file = File('${temp.path}/catalog.db');
      final db = AppDb(NativeDatabase(file));
      final (inputs, outputs) = await _generate(db, temp, scenario.value);
      final path = '$_root/${scenario.key}';
      final input = File('$path/input.json');
      final output = File('$path/expected.json');
      final stored = File('$path/catalog.db');
      if (_update) {
        await Directory(path).create(recursive: true);
        await file.copy(stored.path);
        await input.writeAsString(_pretty({'cases': inputs}));
        await output.writeAsString(_pretty({'cases': outputs}));
      } else {
        // Compare the SQLite schema and rows, regardless of SQLite's page layout.
        final copy = await stored.copy('${temp.path}/stored.db');
        expect(await _dbContents(copy), await _dbContents(file));
        expect(
          input.readAsStringSync().replaceAll('\r\n', '\n'),
          _pretty({'cases': inputs}),
        );
        expect(
          output.readAsStringSync().replaceAll('\r\n', '\n'),
          _pretty({'cases': outputs}),
        );
      }
    });
  }
}

String _pretty(Map<String, Object?> value) =>
    '${const JsonEncoder.withIndent('  ').convert(canonical(value))}\n';

Future<Map<String, Object?>> _dbContents(File file) async {
  late Map<String, Object?> contents;
  final db = AppDb(
    NativeDatabase(
      file,
      setup: (raw) {
        // Read before Drift can migrate the disposable copy.
        final tables = raw.select(
          "SELECT name, sql FROM sqlite_master WHERE type = 'table' ORDER BY name",
        );
        contents = {
          'version': raw.userVersion,
          for (final row in tables)
            row['name'] as String: [
              row['sql'],
              raw
                  .select('SELECT * FROM "${row['name']}" ORDER BY rowid')
                  .toList(),
            ],
        };
      },
    ),
  );
  try {
    await db.customSelect('SELECT 1').getSingle();
    return contents;
  } finally {
    await db.close();
  }
}

typedef _Case = ({
  String name,
  int profileId,
  ManagedSettings managed,
  bool xrayPlugin,
  String? failureLayer,
});

_Case _case(
  String name,
  int profileId, {
  ManagedSettings managed = const ManagedSettings(sniffer: false),
  bool xrayPlugin = true,
  String? failureLayer,
}) => (
  name: name,
  profileId: profileId,
  managed: managed,
  xrayPlugin: xrayPlugin,
  failureLayer: failureLayer,
);

typedef _Documents = (List<Map<String, Object?>>, List<Map<String, Object?>>);

Future<_Documents> _generate(
  AppDb db,
  Directory temp,
  Future<List<_Case>> Function(AppDb) seed,
) async {
  final inputs = <Map<String, Object?>>[];
  final outputs = <Map<String, Object?>>[];
  final core = DesktopCore(
    startProcess: (_, _) => throw StateError('goldens must not start a core'),
  );
  try {
    final cases = await db.transaction(() => seed(db));
    final repo = ProfileRepo(db, temp);
    final applier = ConfigApplier(repo, core, temp);
    for (final c in cases) {
      final profile = await (db.select(
        db.profiles,
      )..where((p) => p.id.equals(c.profileId))).getSingle();
      final storedSelections =
          await (db.select(db.selections)..where(
                (s) => s.profileId.equals(c.profileId) & s.fixed.equals(true),
              ))
              .get();
      final genInput = await repo.buildGenInput(
        c.profileId,
        managed: c.managed,
        xrayPlugin: c.xrayPlugin,
      );
      final frozen = FrozenCompile.freeze(
        genInput,
        c.managed,
        overrides: await repo.overridesFor(c.profileId),
        profileName: profile.name,
      );
      final tape = ScriptTape();
      Future<FrozenOutcome> compile(ScriptRunner runner) => compileFrozen(
        frozen,
        script: runner,
        staticLayer: '静态检查',
        overrideLayer: '覆写',
        finalLayer: '覆写后检查',
      );
      final recorded = await compile(tape.record(_syntheticScript));
      final replay = tape.session();
      final result = await compile(replay.runner);
      expect(replay.consumed, tape.length);
      expect(result.layer, c.failureLayer);
      expect(result.layer, recorded.layer);
      expect(result.error, recorded.error);
      expect(result.gen.yaml, recorded.gen.yaml);

      final plan = result.ok ? planOf(result.gen) : null;
      if (plan != null) {
        expect(plan.materialize(), tryLoadYamlMap(result.gen.yaml!));
      }
      final selections = result.ok
          ? await applier.selectionsFor(c.profileId, result.gen)
          : <String, String>{};
      final config = result.ok
          ? tryLoadYamlMap(withSelections(result.gen.yaml!, selections))!
          : null;
      final groups = _names(config, 'proxy-groups');
      final processProblems = result.ok
          ? svcRules(
              await ProcessRulesRepo(db).forTun(),
              profileId: c.profileId,
              groups: groups.toSet(),
              groupPorts: const {},
            ).problems
          : <int, String>{};

      inputs.add({
        'name': c.name,
        'profileId': '${c.profileId}',
        'managed': managedToJson(c.managed),
        'xrayPlugin': c.xrayPlugin,
        'scripts': [
          for (final record in tape.records)
            {
              'inputDigest': record.inputDigest!,
              'config': record.outcome!.config,
              'logs': record.outcome!.logs,
              'error': record.outcome!.error,
            },
        ],
      });
      outputs.add({
        'name': c.name,
        'frozenInput': genInputToJson(frozen.input),
        'layer': result.layer,
        'error': result.error,
        'planId': plan?.planId,
        'plan': plan?.body,
        'bindings': plan?.bindings,
        'unbound': plan?.unbound ?? const <String>[],
        'nodes': _names(config, 'proxies'),
        'groups': groups,
        'rules': config?['rules'] ?? const <String>[],
        'selections': selections,
        'fixedSelections': {
          for (final s in storedSelections)
            s.groupName: ?selections[s.groupName],
        },
        'engineIssues': [
          for (final issue in result.gen.engineIssues)
            {...issue.toJson(), 'nodeId': issue.nodeId?.toString()},
        ],
        'warnings': [
          for (final issue in result.gen.warnings)
            {'layer': issue.layer, 'message': issue.message},
        ],
        'processProblems': {
          for (final problem in processProblems.entries)
            '${problem.key}': problem.value,
        },
        'config': config,
      });
    }
    return (inputs, outputs);
  } finally {
    core.dispose();
    await db.close();
  }
}

List<String> _names(Map<String, Object?>? config, String key) => [
  for (final item in (config?[key] as List? ?? const []))
    (item as Map)['name'] as String,
];

// The script source is synthetic. Dart records this one injected execution
// through the same production ScriptTape used by shadow compilation.
Future<ScriptOutcome> _syntheticScript(
  String source,
  Map<String, Object?> config,
  String profileName,
) async {
  expect(source.trim(), _script.trim());
  expect(profileName, 'Overrides');
  return ScriptOutcome(
    config: {
      ...config,
      'rules': ['DOMAIN,script.invalid,DIRECT', ...config['rules'] as List],
      'x-script-saw': config['x-order'],
      'X-Mimox-Xray': {'forged': true},
    },
    logs: const ['synthetic script ran once'],
  );
}
