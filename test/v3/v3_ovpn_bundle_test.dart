import 'dart:convert';
import 'dart:io';

import 'package:archive/archive.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_ovpn_bundle.dart';
import 'package:mimox/v3/v3_profiles_page.dart';

const _ca = '-----BEGIN CERTIFICATE-----\nCA-BODY\n-----END CERTIFICATE-----';
const _cert =
    '-----BEGIN CERTIFICATE-----\nCERT-BODY\n-----END CERTIFICATE-----';
const _key = '-----BEGIN PRIVATE KEY-----\nKEY-BODY\n-----END PRIVATE KEY-----';
const _ta =
    '-----BEGIN OpenVPN Static key V1-----\nTA-BODY\n-----END OpenVPN Static key V1-----';

const _ovpnWithExternalFiles = '''
client
dev tun
proto udp
remote vpn.example.invalid 1194
ca ca.crt
cert "keys/client.crt"
key client.key
tls-auth ta.key 1
auth-user-pass auth.txt
''';

class _FolderImportApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  final importedTexts = <String>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': [
      'profile.import',
      'profile.list',
      'profile.detail',
      'library.import',
      'library.ensure',
      'settings.get',
      'session.inspect',
    ],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<V3Profile>> profiles() async => const [];

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': 'Idle',
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {'requested': false, 'observed': 'off'},
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<V3OwnImport> importOwnNodes(
    String content, {
    required bool pick,
  }) async {
    importedTexts.add(content);
    return V3OwnImport.fromJson({
      'libraryId': '900',
      'nodeIds': ['1'],
      'warnings': <String>[],
    });
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  test(
    'inlineOvpnBundle inlines 4-file OpenVPN + tls-auth direction + auth file',
    () {
      final res = inlineOvpnBundle(_ovpnWithExternalFiles, {
        'ca.crt': _ca,
        'keys/client.crt': _cert,
        'client.key': _key,
        'ta.key': _ta,
        'auth.txt': 'alice\nmy pass word\n',
      });
      expect(res.missing, isEmpty);
      expect(res.text, contains('key-direction 1'));
      expect(res.text, contains('<ca>\n$_ca\n</ca>'));
      expect(res.text, contains('<cert>\n$_cert\n</cert>'));
      expect(res.text, contains('<key>\n$_key\n</key>'));
      expect(res.text, contains('<tls-auth>\n$_ta\n</tls-auth>'));
      expect(
        res.text,
        contains('<auth-user-pass>\nalice\nmy pass word\n</auth-user-pass>'),
      );
      expect(res.text, isNot(contains('ca ca.crt')));
      expect(res.text, isNot(contains('key client.key')));
    },
  );

  test('inlineOvpnBundle rejects path traversal and reports missing files', () {
    const evil = '''
client
dev tun
remote vpn.example.invalid 1194
ca ../secret.crt
cert /etc/passwd
key C:\\secret.key
''';
    final res = inlineOvpnBundle(evil, {
      'secret.crt': _ca,
      'passwd': _cert,
      'secret.key': _key,
    });
    expect(res.missing, ['../secret.crt', '/etc/passwd', r'C:\secret.key']);
    expect(res.text, isNot(contains('<ca>')));
  });

  test(
    'extractImportBundleFromZip extracts nested 4-file OpenVPN folder cleanly',
    () {
      final arch = Archive();
      void add(String name, String body) {
        final bytes = utf8.encode(body);
        arch.addFile(ArchiveFile(name, bytes.length, bytes));
      }

      add('myvpn/client.ovpn', '''
client
dev tun
remote vpn.example.invalid 1194
ca ca.crt
cert client.crt
key client.key
''');
      add('myvpn/ca.crt', _ca);
      add('myvpn/client.crt', _cert);
      add('myvpn/client.key', _key);

      final zipBytes = ZipEncoder().encode(arch);
      final bundles = extractImportBundleFromZip(zipBytes).items;
      expect(bundles, hasLength(1));
      expect(bundles.single.name, 'client.ovpn');
      expect(bundles.single.missing, isEmpty);
      expect(bundles.single.text, contains('<ca>\n$_ca\n</ca>'));
      expect(bundles.single.text, contains('<cert>\n$_cert\n</cert>'));
      expect(bundles.single.text, contains('<key>\n$_key\n</key>'));
    },
  );

  test('loadImportBundleFromDirectory and loadOvpnWithSiblings resolve 4-file folder on disk', () async {
    final dir = await Directory.systemTemp.createTemp('mimox_ovpn_test_');
    addTearDown(() => dir.delete(recursive: true));
    final ovpnFile = File('${dir.path}${Platform.pathSeparator}office.ovpn');
    await ovpnFile.writeAsString('''
client
dev tun
remote office.example.invalid 1194
ca ca.crt
cert client.crt
key client.key
''');
    await File('${dir.path}${Platform.pathSeparator}ca.crt').writeAsString(_ca);
    await File('${dir.path}${Platform.pathSeparator}client.crt')
        .writeAsString(_cert);
    await File('${dir.path}${Platform.pathSeparator}client.key')
        .writeAsString(_key);

    final fromDir = (await loadImportBundleFromDirectory(dir)).items;
    expect(fromDir, hasLength(1));
    expect(fromDir.single.missing, isEmpty);
    expect(fromDir.single.text, contains('<ca>\n$_ca\n</ca>'));
    expect(fromDir.single.text, contains('<cert>\n$_cert\n</cert>'));
    expect(fromDir.single.text, contains('<key>\n$_key\n</key>'));

    final fromSibling = await loadOvpnWithSiblings(
      ovpnFile.path,
      await ovpnFile.readAsString(),
    );
    expect(fromSibling.missing, isEmpty);
    expect(fromSibling.text, contains('<key>\n$_key\n</key>'));
  });

  testWidgets(
    'Profiles page folder import inlines 4-file OpenVPN and uploads to daemon',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('mimox_ovpn_ui_');
      addTearDown(() {
        if (dir.existsSync()) dir.deleteSync(recursive: true);
      });
      File('${dir.path}${Platform.pathSeparator}home.ovpn')
          .writeAsStringSync('''
client
dev tun
remote home.example.invalid 1194
ca ca.crt
cert client.crt
key client.key
''');
      File('${dir.path}${Platform.pathSeparator}ca.crt').writeAsStringSync(_ca);
      File('${dir.path}${Platform.pathSeparator}client.crt')
          .writeAsStringSync(_cert);
      File('${dir.path}${Platform.pathSeparator}client.key')
          .writeAsStringSync(_key);

      final api = _FolderImportApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(
            body: V3ProfilesPage(c, onPickDirectory: (_) async => dir.path),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('v3-import-dial')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-folder')), findsOneWidget);
      await tester.runAsync(() async {
        await tester.tap(find.byKey(const Key('v3-import-folder')));
        for (var i = 0; i < 40 && api.importedTexts.isEmpty; i++) {
          await Future<void>.delayed(const Duration(milliseconds: 25));
        }
      });
      await tester.pumpAndSettle();

      expect(api.importedTexts, hasLength(1));
      expect(api.importedTexts.single, contains('<ca>\n$_ca\n</ca>'));
      expect(api.importedTexts.single, contains('<cert>\n$_cert\n</cert>'));
      expect(api.importedTexts.single, contains('<key>\n$_key\n</key>'));
    },
  );
}
