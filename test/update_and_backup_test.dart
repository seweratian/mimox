import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';
import 'package:mimox/settings/backup_page.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/settings/update_ui.dart';
import 'package:mimox/platform/updater.dart';

import 'advanced_settings_test.dart' show app, snapshot;

const payload = [1, 2, 3];
final digest = sha256.convert(payload).toString();
Map<String, dynamic> release() => {
  'tag': 'v3.1.0',
  'available': true,
  'notes': 'Release notes',
  'assets': [
    for (final name in [
      'app-release.apk',
      'MimoX-3.1.0-android-arm64-v8a.apk',
      'MimoX-3.1.0-setup.exe',
    ])
      {'name': name, 'size': 3, 'sha256': digest},
  ],
};

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final calls = <String>[];
  Map<String, dynamic> Function() releaseBuilder = release;
  @override
  Future<AppRelease> checkUpdate() async {
    calls.add('check');
    return AppRelease.fromJson(releaseBuilder());
  }

  @override
  Future<List<String>> davFiles(DavAccount account, {bool test = false}) async {
    calls.add(test ? 'test' : 'list');
    return ['cloud.mimoxbak'];
  }

  @override
  Future<void> davTransfer(
    DavAccount account,
    String name,
    String passphrase, {
    required bool restore,
  }) async {
    expect(account.password, 'secret');
    expect(passphrase, 'phrase');
    calls.add('$restore $name');
  }

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'status': 'Idle',
    'eventSeq': '0',
    'generation': '0',
    'catalogEpoch': '2',
  });
  @override
  Future<ManagedSettings> settings() async =>
      ManagedSettings({'mixedPort': 9090});
  @override
  Future<List<Profile>> profiles() async => [];
  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  test('version follows pubspec and only suitable artifacts are offered', () {
    expect(
      File('pubspec.yaml').readAsStringSync(),
      contains('version: $appVersion+'),
    );
    final beta = AppRelease.fromJson({...release(), 'tag': 'v3.0.0-beta.5'});
    beta.assets.add(
      UpdateAsset('MimoX-3.0.0-beta.5-windows-x64-setup.exe', 3, digest),
    );
    expect(
      beta.forDevice(android: false)?.name,
      endsWith('-windows-x64-setup.exe'),
    );
    final r = AppRelease.fromJson(release());
    expect(r.forDevice(android: false)?.name, 'MimoX-3.1.0-setup.exe');
    expect(
      r.forDevice(android: true, abi: 'arm64-v8a')?.name,
      endsWith('-arm64-v8a.apk'),
    );
    expect(r.forDevice(android: true, abi: 'x86_64')?.name, 'app-release.apk');
    r.assets.clear();
    r.assets.addAll([
      UpdateAsset('../MimoX-3.1.0-setup.exe', 3, digest),
      const UpdateAsset('MimoX-3.1.0-setup.exe', 1, ''),
    ]);
    expect(r.forDevice(android: false), isNull);
  });
  test('invalid, truncated and oversized downloads never survive', () async {
    final dir = await Directory.systemTemp.createTemp();
    addTearDown(() => dir.delete(recursive: true));
    final f = File('${dir.path}/installer');
    for (final bytes in [
      [1, 2, 4],
      [1],
      [1, 2, 3, 4],
    ]) {
      await expectLater(
        writeUpdate(
          Stream.value(bytes),
          f,
          UpdateAsset('app-release.apk', 3, digest),
          (_) {},
        ),
        throwsFormatException,
      );
      expect(f.existsSync(), isFalse);
    }
  });
  late _Api api;
  late AppController c;
  setUp(() {
    SharedPreferences.setMockInitialValues({});
    api = _Api();
    c = AppController(api)
      ..hello = DaemonHello.fromJson({
        'operations': [
          'update.check',
          'update.download',
          'webdav.test',
          'webdav.list',
          'webdav.restore',
          'webdav.upload',
        ],
      })
      ..sessionSnapshot = snapshot();
  });
  tearDown(() => c.dispose());
  test('six hour throttle and skips apply only to automatic checks', () async {
    final p = await SharedPreferences.getInstance();
    final u = UpdateController(c, p);
    addTearDown(u.dispose);
    expect((await u.check(automatic: true))?.version, '3.1.0');
    expect(await u.check(automatic: true), isNull);
    expect(api.calls, ['check']);
    await u.skip('3.1.0');
    await p.setInt(
      'update.lastCheck',
      DateTime.now().subtract(const Duration(hours: 7)).millisecondsSinceEpoch,
    );
    expect(await u.check(automatic: true), isNull);
    expect(api.calls, hasLength(2));
    u.checkOnConnect = false;
    await p.remove('update.lastCheck');
    expect(await u.check(automatic: true), isNull);
    expect((await u.check())?.version, '3.1.0');
    expect(api.calls, hasLength(3));
  });
  test('remote controllers cannot initiate a local update', () async {
    final remote = AppController(api, remote: true)..hello = c.hello;
    final u = UpdateController(remote, await SharedPreferences.getInstance());
    expect(await u.check(), isNull);
    expect(await u.install(AppRelease.fromJson(release())), isNotNull);
    expect(api.calls, isEmpty);
    u.dispose();
    remote.dispose();
  });
  test(
    'releases without a matching platform package are not offered as updates',
    () async {
      final prefs = await SharedPreferences.getInstance();
      api.releaseBuilder = () => {
        'tag': 'v3.0.0-beta.13',
        'available': true,
        'notes': 'Windows only',
        'assets': [
          {
            'name': 'MimoX-3.0.0-beta.13-windows-x64-setup.exe',
            'size': 3,
            'sha256': digest,
          },
        ],
      };
      final androidUpdater = UpdateController(
        c,
        prefs,
        isAndroid: () => true,
        getAbi: () async => 'arm64-v8a',
      );
      addTearDown(androidUpdater.dispose);
      expect(await androidUpdater.check(), isNull);
      expect(androidUpdater.hasUpdate, isFalse);
      expect(androidUpdater.latest?.tag, 'v3.0.0-beta.13');

      final windowsUpdater = UpdateController(c, prefs, isAndroid: () => false);
      addTearDown(windowsUpdater.dispose);
      expect((await windowsUpdater.check())?.version, '3.0.0-beta.13');
      expect(windowsUpdater.hasUpdate, isTrue);
    },
  );
  testWidgets('manual check shows notes and stores skipped version', (t) async {
    final prefs = await SharedPreferences.getInstance();
    final u = UpdateController(c, prefs);
    addTearDown(u.dispose);
    await t.pumpWidget(
      app(
        Scaffold(
          body: UpdateTiles(s: u, icon: Icon.new),
        ),
      ),
    );
    await t.tap(find.text('检查更新'));
    await t.pumpAndSettle();
    expect(find.text('Release notes'), findsOneWidget);
    await t.tap(find.text('跳过此版本'));
    await t.pumpAndSettle();
    expect(prefs.getString('update.skip'), '3.1.0');
  });
  testWidgets(
    'update dialog displays inline failure even when opened above Scaffold',
    (t) async {
      final prefs = await SharedPreferences.getInstance();
      final u = UpdateController(c, prefs);
      addTearDown(u.dispose);
      final rel = AppRelease.fromJson(release());
      await t.pumpWidget(
        app(
          Builder(
            builder: (context) => TextButton(
              onPressed: () => showUpdateDialog(context, u, rel),
              child: const Text('open'),
            ),
          ),
        ),
      );
      await t.tap(find.text('open'));
      await t.pumpAndSettle();
      await t.tap(find.text('立即更新'));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('update-dialog-message')), findsOneWidget);
      expect(find.textContaining('更新失败'), findsOneWidget);
    },
  );
  testWidgets('cloud controls require advertised capabilities', (t) async {
    c.hello = DaemonHello.fromJson({
      'operations': ['backup.export'],
    });
    await t.pumpWidget(app(BackupPage(c)));
    expect(find.text('WebDAV 服务器'), findsNothing);
  });
  testWidgets('test connection, encrypted upload, choose and confirm restore', (
    t,
  ) async {
    await t.pumpWidget(app(BackupPage(c)));
    Future<void> tap(String s) async {
      final f = find.text(s).last;
      await t.ensureVisible(f);
      await t.pumpAndSettle();
      await t.tap(f);
      await t.pumpAndSettle();
    }

    await tap('WebDAV 服务器');
    for (final (i, v) in ['http://dav.example.org', 'user', 'secret'].indexed) {
      await t.enterText(find.byType(TextFormField).at(i), v);
    }
    await tap('测试连接');
    expect(api.calls, isEmpty);
    await t.enterText(
      find.byType(TextFormField).first,
      'https://dav.example.org',
    );
    await tap('测试连接');
    await tap('保存');
    expect(api.calls, ['test']);
    await tap('加密上传到云端');
    expect(find.byType(Switch), findsNothing);
    for (final f in [
      find.byType(TextField).first,
      find.byType(TextField).last,
    ]) {
      await t.enterText(f, 'phrase');
    }
    await tap('加密上传');
    expect(api.calls, ['test']);
    await tap('加密上传');
    expect(api.calls.last, 'false backup.mimoxbak');
    await tap('从云端下载恢复');
    await tap('cloud.mimoxbak');
    await t.enterText(find.byType(TextField), 'phrase');
    await tap('解密');
    expect(api.calls.last, 'list');
    await tap('恢复');
    expect(api.calls.last, 'true cloud.mimoxbak');
    expect(c.settings.mixedPort, 9090);
    expect((await SharedPreferences.getInstance()).getKeys(), isEmpty);
  });
}
