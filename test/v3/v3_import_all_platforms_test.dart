import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:archive/archive.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_deep_link.dart';
import 'package:mimox/v3/v3_incoming_import.dart';
import 'package:mimox/v3/v3_ovpn_bundle.dart';
import 'package:mimox/v3/v3_profiles_page.dart';
import 'package:mimox/v3/v3_qr_image_decoder.dart';
import 'package:zxing2/qrcode.dart' as zxing;

const _ca = '-----BEGIN CERTIFICATE-----\nCA-BODY\n-----END CERTIFICATE-----';
const _cert =
    '-----BEGIN CERTIFICATE-----\nCERT-BODY\n-----END CERTIFICATE-----';
const _key = '-----BEGIN PRIVATE KEY-----\nKEY-BODY\n-----END PRIVATE KEY-----';

const _ovpnDoc = '''
client
dev tun
proto udp
remote office.example.invalid 1194
ca ca.crt
cert client.crt
key client.key
auth-user-pass auth.txt
''';

const _wgDoc = '''
[Interface]
PrivateKey = AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
Address = 10.0.0.2/32

[Peer]
PublicKey = BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
Endpoint = wg.example.invalid:51820
''';

const _singboxJson = '''
{
  "outbounds": [
    {"type": "shadowsocks", "tag": "sb-hk", "server": "hk.example.invalid", "server_port": 443}
  ]
}
''';

const _clashYaml = '''
proxies:
  - name: JP-1
    type: ss
    server: jp.example.invalid
    port: 8388
    cipher: aes-128-gcm
    password: secret
''';

const _shareLinksTxt = 'vless://uuid-1@us.example.invalid:443#US-Link\n';

Uint8List _renderQrRgba(String text, {int scale = 6, bool inverted = false}) {
  final qr = zxing.Encoder.encode(text, zxing.ErrorCorrectionLevel.m);
  final matrix = qr.matrix!;
  const quiet = 4;
  final modules = matrix.width;
  final size = (modules + quiet * 2) * scale;
  final rgba = Uint8List(size * size * 4);
  final fg = inverted ? 255 : 0;
  final bg = inverted ? 0 : 255;

  for (var y = 0; y < size; y++) {
    final my = (y ~/ scale) - quiet;
    for (var x = 0; x < size; x++) {
      final mx = (x ~/ scale) - quiet;
      final dark =
          mx >= 0 &&
          mx < modules &&
          my >= 0 &&
          my < modules &&
          matrix.get(mx, my) == 1;
      final v = dark ? fg : bg;
      final offset = (y * size + x) * 4;
      rgba[offset] = v;
      rgba[offset + 1] = v;
      rgba[offset + 2] = v;
      rgba[offset + 3] = 255;
    }
  }
  return rgba;
}

class _ImportApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  final importedOwnTexts = <(String, bool)>[];
  final importedFiles = <(String?, String)>[];
  final importedUrls = <(String, String?)>[];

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
    importedOwnTexts.add((content, pick));
    return V3OwnImport.fromJson({
      'libraryId': '900',
      'nodeIds': ['1'],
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
    if (url != null) {
      importedUrls.add((url, name));
      return V3Profile(id: '10', name: name ?? 'Sub', kind: 'subscription');
    }
    importedFiles.add((name, utf8.decode(content ?? const [])));
    return V3Profile(id: '11', name: name ?? 'File', kind: 'file');
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  test('extractImportBundleFromTexts handles OVPN + WG + sing-box + links + YAML and skips consumed companions & README', () {
    final report = extractImportBundleFromTexts({
      'office/client.ovpn': _ovpnDoc,
      'office/ca.crt': _ca,
      'office/client.crt': _cert,
      'office/client.key': _key,
      'office/auth.txt': 'alice\nsecret\n',
      'wg0.conf': _wgDoc,
      'singbox.json': _singboxJson,
      'links.txt': _shareLinksTxt,
      'airport.yaml': _clashYaml,
      'README.txt': 'Just some plain notes without links',
    });

    expect(report.missingFiles, isEmpty);
    expect(report.items, hasLength(5));
    expect(report.items.map((e) => (e.kind, e.name)).toList(), [
      (ImportBundleKind.ovpn, 'client.ovpn'),
      (ImportBundleKind.yaml, 'airport.yaml'),
      (ImportBundleKind.ownNodes, 'links.txt'),
      (ImportBundleKind.ownNodes, 'singbox.json'),
      (ImportBundleKind.ownNodes, 'wg0.conf'),
    ]);
    final ovpn = report.items.first;
    expect(ovpn.text, contains('<ca>\n$_ca\n</ca>'));
    expect(
      ovpn.text,
      contains('<auth-user-pass>\nalice\nsecret\n</auth-user-pass>'),
    );
  });

  test('extractImportBundleFromZip and loadImportBundleFromPaths support mixed archives, folders, 4-file OVPN, and QR images', () async {
    final dir = await Directory.systemTemp.createTemp('mimox_drop_test_');
    addTearDown(() => dir.delete(recursive: true));

    final ovpn = File('${dir.path}${Platform.pathSeparator}home.ovpn')
      ..writeAsStringSync(_ovpnDoc);
    final ca = File('${dir.path}${Platform.pathSeparator}ca.crt')
      ..writeAsStringSync(_ca);
    final cert = File('${dir.path}${Platform.pathSeparator}client.crt')
      ..writeAsStringSync(_cert);
    final key = File('${dir.path}${Platform.pathSeparator}client.key')
      ..writeAsStringSync(_key);
    final auth = File('${dir.path}${Platform.pathSeparator}auth.txt')
      ..writeAsStringSync('u\np\n');
    final qrImg = File('${dir.path}${Platform.pathSeparator}node.png')
      ..writeAsBytesSync([137, 80, 78, 71]);

    final arch = Archive();
    void addZip(String name, String body) {
      final b = utf8.encode(body);
      arch.addFile(ArchiveFile(name, b.length, b));
    }

    addZip('bundle/wg0.conf', _wgDoc);
    addZip('bundle/airport.yml', _clashYaml);
    final zipFile = File('${dir.path}${Platform.pathSeparator}bundle.zip')
      ..writeAsBytesSync(ZipEncoder().encode(arch));

    final report = await loadImportBundleFromPaths([
      ovpn.path,
      ca.path,
      cert.path,
      key.path,
      auth.path,
      zipFile.path,
      qrImg.path,
    ]);

    expect(report.missingFiles, isEmpty);
    expect(report.imagePaths, [qrImg.path]);
    expect(report.items.map((e) => (e.kind, e.name)).toSet(), {
      (ImportBundleKind.ovpn, 'home.ovpn'),
      (ImportBundleKind.ownNodes, 'wg0.conf'),
      (ImportBundleKind.yaml, 'airport.yml'),
    });
  });

  test('decodeQrFromRgba decodes normal and dark-mode inverted QR codes', () {
    const sample = 'vless://desktop-qr@example.invalid:443?security=reality#JP';
    for (final inverted in [false, true]) {
      final rgba = _renderQrRgba(sample, scale: 6, inverted: inverted);
      final side = (rgba.length ~/ 4);
      var dim = 1;
      while (dim * dim < side) {
        dim++;
      }
      expect(decodeQrFromRgba(rgba, dim, dim), sample);
    }
    expect(decodeQrFromRgba(Uint8List(64), 4, 4), isNull);
  });

  test('parseV3IncomingImport parses text, qrText, qrError, paths, files', () {
    expect(
      parseV3IncomingImport({'kind': 'text', 'text': 'vless://a@b:443'}),
      isA<V3IncomingText>().having((e) => e.fromQr, 'fromQr', false),
    );
    expect(
      parseV3IncomingImport({'kind': 'qrText', 'text': 'ss://abc'}),
      isA<V3IncomingText>().having((e) => e.fromQr, 'fromQr', true),
    );
    expect(
      parseV3IncomingImport({'kind': 'qrError'}),
      isA<V3IncomingQrError>(),
    );
    expect(
      parseV3IncomingImport({
        'kind': 'paths',
        'paths': [r'C:\vpn\client.ovpn', r'C:\vpn\ca.crt'],
      }),
      isA<V3IncomingPaths>().having((e) => e.paths, 'paths', hasLength(2)),
    );
    expect(
      parseV3IncomingImport({
        'kind': 'files',
        'files': [
          {
            'name': 'wg0.conf',
            'bytes': Uint8List.fromList(utf8.encode(_wgDoc)),
          },
        ],
      }),
      isA<V3IncomingFiles>().having(
        (e) => e.files.single.name,
        'name',
        'wg0.conf',
      ),
    );
  });

  testWidgets(
    'Profiles page supports Android SAF folder import and desktop QR image import',
    (tester) async {
      final api = _ImportApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      // 1) Android SAF folder import (OpenVPN + WireGuard + YAML in one folder).
      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(
            body: V3ProfilesPage(
              c,
              scanSupported: true,
              onPickAndroidFolder: (_) async => {
                'client.ovpn': _ovpnDoc,
                'ca.crt': _ca,
                'client.crt': _cert,
                'client.key': _key,
                'auth.txt': 'u\np\n',
                'wg0.conf': _wgDoc,
                'airport.yaml': _clashYaml,
              },
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('v3-import-dial')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-folder')), findsOneWidget);
      expect(find.byKey(const Key('v3-import-qrImage')), findsNothing);
      await tester.tap(find.byKey(const Key('v3-import-folder')));
      await tester.pumpAndSettle();

      expect(api.importedFiles, hasLength(1));
      expect(api.importedFiles.single.$1, 'airport.yaml');
      expect(api.importedOwnTexts, hasLength(2));
      expect(api.importedOwnTexts.first.$1, contains('<ca>\n$_ca\n</ca>'));
      expect(api.importedOwnTexts.last.$1, contains('[Interface]'));

      // 2) Desktop QR image entry (scanSupported: false hides scan, shows qrImage).
      await tester.pumpWidget(
        MaterialApp(
          key: const ValueKey('desktop-qr-test'),
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(
            body: V3ProfilesPage(
              c,
              scanSupported: false,
              onPickQrImage: (_) async => 'clash://install-config?url=https%3A%2F%2Fsub.example.invalid%2Fsub&name=DeskQR',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      await tester.tap(find.byKey(const Key('v3-import-dial')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-scan')), findsNothing);
      expect(find.byKey(const Key('v3-import-qrImage')), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-import-qrImage')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-sub-import-ok')));
      await tester.pumpAndSettle();

      expect(api.importedUrls.single, (
        'https://sub.example.invalid/sub',
        'DeskQR',
      ));
    },
  );

  testWidgets(
    'V3LinkImporter processes Windows dropped paths and Android shared multi-file/text/QR payloads',
    (tester) async {
      final dir = Directory.systemTemp.createTempSync('mimox_link_drop_');
      addTearDown(() {
        if (dir.existsSync()) dir.deleteSync(recursive: true);
      });
      final yamlFile = File('${dir.path}${Platform.pathSeparator}drop.yaml')
        ..writeAsStringSync(_clashYaml);

      final api = _ImportApi();
      final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
      addTearDown(c.dispose);
      await c.start();

      final queue = V3LinkQueue();
      addTearDown(queue.dispose);

      await tester.pumpWidget(
        MaterialApp(
          theme: buildMimoTheme(Brightness.light),
          home: Scaffold(
            body: V3LinkImporter(
              controller: c,
              links: queue,
              child: const SizedBox.expand(),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      // 1) Windows Drag & Drop YAML file path.
      queue.addImport(V3IncomingPaths([yamlFile.path]));
      for (var i = 0; i < 20 && api.importedFiles.isEmpty; i++) {
        await tester.pump();
        await tester.runAsync(
          () => Future<void>.delayed(const Duration(milliseconds: 20)),
        );
      }
      await tester.pumpAndSettle();
      expect(api.importedFiles, hasLength(1));
      expect(api.importedFiles.single.$1, 'drop.yaml');

      // 2) Android ACTION_SEND_MULTIPLE 4-file OpenVPN share.
      queue.addImport(
        V3IncomingFiles([
          (
            name: 'office.ovpn',
            bytes: Uint8List.fromList(utf8.encode(_ovpnDoc)),
          ),
          (name: 'ca.crt', bytes: Uint8List.fromList(utf8.encode(_ca))),
          (name: 'client.crt', bytes: Uint8List.fromList(utf8.encode(_cert))),
          (name: 'client.key', bytes: Uint8List.fromList(utf8.encode(_key))),
          (name: 'auth.txt', bytes: Uint8List.fromList(utf8.encode('u\np\n'))),
        ]),
      );
      await tester.pumpAndSettle();
      expect(api.importedOwnTexts, hasLength(1));
      expect(api.importedOwnTexts.single.$1, contains('<key>\n$_key\n</key>'));

      // 3) Android ACTION_SEND deep link still asks for confirmation first.
      queue.addImport(
        const V3IncomingText(
          'clash://install-config?url=https%3A%2F%2Fshare.example.invalid%2Fsub&name=SharedSub',
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('v3-sub-import-dialog')), findsOneWidget);
      await tester.tap(find.byKey(const Key('v3-sub-import-ok')));
      await tester.pumpAndSettle();
      expect(api.importedUrls.single, (
        'https://share.example.invalid/sub',
        'SharedSub',
      ));

      // 4) Android QR decode failure shows friendly feedback without crashing.
      queue.addImport(const V3IncomingQrError());
      await tester.pumpAndSettle();
      expect(find.text(tr('未在图片中识别到有效二维码')), findsOneWidget);
    },
  );
}
