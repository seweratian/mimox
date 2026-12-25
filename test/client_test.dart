import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/api/client.dart';

/// Beyond 2^53: a double would round these.
const bigProfile = '9223372036854775807';
const bigEpoch = '9007199254740993';
const bigGeneration = '9007199254740995';
final token = 'ab' * 32;

/// A scripted /v1 daemon on loopback. Each handler returns (status, body).
class FakeDaemon {
  FakeDaemon._(this.server, this.dir);

  final HttpServer server;
  final Directory dir;
  final requests = <String, List<Map<String, dynamic>>>{};
  final handlers =
      <String, FutureOr<(int, Object?)> Function(Map<String, dynamic>)>{};

  static Future<FakeDaemon> start() async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    final dir = await Directory.systemTemp.createTemp('mimox-v3-client');
    final daemon = FakeDaemon._(server, dir);
    await File('${dir.path}/daemon.json').writeAsString(
      jsonEncode({
        'network': 'tcp',
        'address': '127.0.0.1:${server.port}',
        'token': token,
      }),
    );
    server.listen(daemon._serve);
    return daemon;
  }

  Future<void> _serve(HttpRequest r) async {
    final body = await utf8.decoder.bind(r).join();
    final json = body.isEmpty
        ? <String, dynamic>{...r.uri.queryParameters}
        : jsonDecode(body) as Map<String, dynamic>;
    (requests[r.uri.path] ??= []).add(json);
    final (
      int status,
      Object? out,
    ) = r.headers.value('authorization') != 'Bearer $token'
        ? (
            401,
            {
              'code': 'Unauthorized',
              'message': 'local authentication required',
            },
          )
        : await (handlers[r.uri.path]?.call(json) ??
              (404, {'code': 'NotFound', 'message': 'unknown route'}));
    r.response.statusCode = status;
    if (out is List<int>) {
      r.response.headers.contentType = ContentType.binary;
      r.response.add(out);
    } else {
      r.response.headers.contentType = ContentType.json;
      r.response.write(jsonEncode(out));
    }
    await r.response.close();
  }

  Future<void> close() async {
    await server.close(force: true);
    await dir.delete(recursive: true);
  }
}

Map<String, dynamic> snapshot({String status = 'Idle', Object? active}) => {
  'instanceId': 'i1',
  'eventSeq': '7',
  'generation': bigGeneration,
  'catalogEpoch': bigEpoch,
  'status': status,
  'active': ?active,
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': {'requested': false, 'observed': 'off', 'owner': 'none'},
    'systemProxy': {
      'requested': false,
      'observed': 'on',
      'owner': 'external',
      'target': '127.0.0.1:7890',
    },
  },
  'pendingApply': false,
};

Map<String, dynamic> receipt(String status) => {
  'clientId': 'c',
  'requestId': 'r',
  'command': 'start',
  'status': status,
  'generation': '9007199254740996',
  'catalogEpoch': bigEpoch,
  'active': status == 'Succeeded'
      ? {
          'deploymentId': 'd1',
          'planId': 'p1',
          'profileId': bigProfile,
          'mixedPort': 41000,
          'xrayActive': false,
          'selections': {'Main': 'DIRECT'},
        }
      : null,
  'capabilities': {'systemProxySupported': true},
  'resources': {
    'core': {'requested': true, 'observed': 'on', 'owner': 'mimox'},
    'systemProxy': {
      'requested': true,
      'observed': 'on',
      'owner': 'mimox',
      'target': '127.0.0.1:41000',
    },
  },
};

void main() {
  late FakeDaemon daemon;
  late DaemonClient client;

  setUp(() async {
    daemon = await FakeDaemon.start();
    client = (await DaemonClient.discover(daemon.dir.path))!;
  });

  tearDown(() async {
    client.close();
    await daemon.close();
  });

  test(
    'all six R6a routes use authenticated daemon and pin the selected digest',
    () async {
      final d = daemon;
      const payload = [1, 2, 3];
      final digest = sha256.convert(payload).toString();
      for (final route in ['test', 'list', 'upload', 'restore']) {
        d.handlers['/v1/webdav/$route'] = (_) => (
          200,
          {
            'ok': true,
            'names': ['a.mimoxbak'],
            'catalogEpoch': '5',
          },
        );
      }
      const a = DavAccount('https://dav.example.org', 'user', 'password');
      await client.davFiles(a, test: true);
      expect(await client.davFiles(a), ['a.mimoxbak']);
      for (final restore in [false, true]) {
        await client.davTransfer(a, 'a.mimoxbak', 'phrase', restore: restore);
      }
      expect(d.requests['/v1/webdav/test']!.single, a.json);
      expect(d.requests['/v1/webdav/restore']!.single, {
        ...a.json,
        'name': 'a.mimoxbak',
        'passphrase': 'phrase',
      });
      d.handlers['/v1/update/check'] = (_) => (
        200,
        {
          'tag': 'v3.1.0',
          'notes': '',
          'available': true,
          'assets': [
            {'name': 'app-release.apk', 'size': 3, 'sha256': digest},
          ],
        },
      );
      d.handlers['/v1/update/download'] = (_) => (200, payload);
      final r = await client.checkUpdate();
      final f = File('${d.dir.path}/installer');
      final progress = <double>[];
      await client.downloadUpdate(r.tag, r.assets.last, f, progress.add);
      expect(progress.last, 1);
      expect(f.readAsBytesSync(), payload);
      final expectedPlatform = Platform.isAndroid
          ? 'android'
          : Platform.isWindows
          ? 'windows'
          : null;
      expect(d.requests['/v1/update/check']!.single, {
        'currentVersion': appVersion,
        'platform': ?expectedPlatform,
      });
      expect(d.requests['/v1/update/download']!.single, {
        'currentVersion': appVersion,
        'platform': ?expectedPlatform,
        'name': r.assets.last.name,
        'tag': r.tag,
        'sha256': digest,
      });
    },
  );

  test('discovery accepts only loopback TCP with a token or a Unix path', () {
    expect(
      () => DaemonEndpoint.parse(
        jsonEncode({'network': 'tcp', 'address': '10.0.0.2:1', 'token': token}),
      ),
      throwsFormatException,
    );
    expect(
      () => DaemonEndpoint.parse(
        jsonEncode({'network': 'tcp', 'address': '127.0.0.1:1', 'token': 'x'}),
      ),
      throwsFormatException,
    );
    expect(
      () => DaemonEndpoint.parse(
        jsonEncode({'network': 'unix', 'address': 'relative.sock'}),
      ),
      throwsFormatException,
    );
    final unix = DaemonEndpoint.parse(
      jsonEncode({'network': 'unix', 'address': '/run/mimox/api.sock'}),
    );
    expect(unix.token, isEmpty);
    expect(
      DaemonEndpoint.parse(
        jsonEncode({'network': 'tcp', 'address': '[::1]:9', 'token': token}),
      ).address,
      '[::1]:9',
    );
  });

  test('missing discovery means no daemon', () async {
    final empty = await Directory.systemTemp.createTemp('mimox-v3-none');
    addTearDown(() => empty.delete(recursive: true));
    expect(await DaemonClient.discover(empty.path), isNull);
  });

  test('64-bit IDs and counters stay exact decimal strings', () async {
    daemon.handlers['/v1/profiles'] = (_) => (
      200,
      [
        {'id': bigProfile, 'name': 'Big', 'kind': 'subscription'},
      ],
    );
    daemon.handlers['/v1/session/inspect'] = (_) => (200, snapshot());
    final profiles = await client.profiles();
    expect(profiles.single.id, bigProfile);
    final s = await client.inspect();
    expect(s.catalogEpoch, bigEpoch);
    expect(s.generation, bigGeneration);
    expect(s.capture.owner, 'external');
    expect(s.capabilities.captureSupported, isTrue);

    daemon.handlers['/v1/profiles'] = (_) => (
      200,
      [
        {'id': 9223372036854775807, 'name': 'Number', 'kind': 'x'},
      ],
    );
    await expectLater(client.profiles(), throwsFormatException);
  });

  test(
    'submit carries the inspected cursor and polls to a terminal receipt',
    () async {
      daemon.handlers['/v1/session/inspect'] = (_) => (200, snapshot());
      daemon.handlers['/v1/session/submit'] = (_) => (202, receipt('Accepted'));
      var polls = 0;
      daemon.handlers['/v1/session/result'] = (_) =>
          (200, receipt(++polls < 3 ? 'Accepted' : 'Succeeded'));
      final done =
          await DaemonClient(
            client.endpoint,
            pollInterval: Duration.zero,
          ).submit(
            'start',
            const CommandPayload(profileId: bigProfile, capture: true),
          );
      expect(done.succeeded, isTrue);
      expect(done.active!.profileId, bigProfile);
      expect(done.capture.target, '127.0.0.1:41000');
      expect(polls, 3);

      final sent = daemon.requests['/v1/session/submit']!.single;
      expect(sent['catalogEpoch'], bigEpoch);
      expect(sent['expectedGeneration'], bigGeneration);
      expect(sent['payload'], {'profileId': bigProfile, 'systemProxy': true});
      final poll = daemon.requests['/v1/session/result']!.first;
      expect(poll['clientId'], sent['clientId']);
      expect(poll['requestId'], sent['requestId']);
      expect(poll['catalogEpoch'], bigEpoch);
    },
  );

  test('protocol errors keep their codes', () async {
    daemon.handlers['/v1/session/inspect'] = (_) => (200, snapshot());
    daemon.handlers['/v1/session/submit'] = (_) => (
      409,
      {'code': 'StaleGeneration', 'message': 'session generation changed'},
    );
    daemon.handlers['/v1/session/proxies'] = (_) => (
      409,
      {
        'code': 'RuntimeChanged',
        'message': 'deployment changed during the query',
      },
    );
    daemon.handlers['/v1/session/delay'] = (_) => (
      409,
      {
        'code': 'SessionInactive',
        'message': 'an active session is required',
        'status': 'Recovering',
      },
    );
    daemon.handlers['/v1/profiles/delete'] = (_) =>
        (409, {'code': 'ProfileInUse', 'message': 'profile cannot be deleted'});
    await expectLater(
      client.submit('stop'),
      throwsA(
        isA<ApiException>().having((e) => e.staleGeneration, 'stale', isTrue),
      ),
    );
    await expectLater(
      client.proxies(),
      throwsA(
        isA<ApiException>().having((e) => e.runtimeChanged, 'changed', isTrue),
      ),
    );
    await expectLater(
      client.delay('Fixture'),
      throwsA(
        isA<ApiException>()
            .having((e) => e.sessionInactive, 'inactive', isTrue)
            .having((e) => e.sessionStatus, 'status', 'Recovering'),
      ),
    );
    await expectLater(
      client.deleteProfile('1'),
      throwsA(
        isA<ApiException>().having((e) => e.profileInUse, 'in use', isTrue),
      ),
    );
  });

  test(
    'session mode posts the mode and keeps a failed live switch typed',
    () async {
      daemon.handlers['/v1/session/mode'] = (j) => j['mode'] == 'global'
          ? (200, {'mode': 'global', 'appliedLive': true, 'deploymentId': 'd'})
          : (
              502,
              {
                'code': 'ModeApplyFailed',
                'message': 'saved but not applied',
                'mode': j['mode'],
                'appliedLive': false,
              },
            );
      final result = await client.setMode('global');
      expect(result.mode, 'global');
      expect(result.appliedLive, isTrue);
      expect(daemon.requests['/v1/session/mode']!.single, {'mode': 'global'});
      await expectLater(
        client.setMode('direct'),
        throwsA(
          isA<ApiException>()
              .having((e) => e.code, 'code', 'ModeApplyFailed')
              .having((e) => e.status, 'status', 502),
        ),
      );
    },
  );

  test('a wrong bearer token is Unauthorized', () async {
    await File('${daemon.dir.path}/daemon.json').writeAsString(
      jsonEncode({
        'network': 'tcp',
        'address': '127.0.0.1:${daemon.server.port}',
        'token': 'cd' * 32,
      }),
    );
    final wrong = (await DaemonClient.discover(daemon.dir.path))!;
    addTearDown(wrong.close);
    await expectLater(
      wrong.hello(),
      throwsA(
        isA<ApiException>().having((e) => e.unauthorized, 'auth', isTrue),
      ),
    );
  });

  test('imports send base64 content and backups round-trip bytes', () async {
    daemon.handlers['/v1/profiles/import'] = (_) =>
        (201, {'id': bigProfile, 'name': 'Local YAML', 'kind': 'local_yaml'});
    daemon.handlers['/v1/backup/export'] = (_) => (200, [0, 1, 2, 255]);
    daemon.handlers['/v1/backup/import'] = (_) => (200, {'catalogEpoch': '8'});
    final p = await client.importProfile(content: utf8.encode('proxies: []'));
    expect(p.id, bigProfile);
    expect(
      daemon.requests['/v1/profiles/import']!.single['content'],
      base64Encode(utf8.encode('proxies: []')),
    );
    final data = await client.exportBackup(passphrase: 'pw');
    expect(data, [0, 1, 2, 255]);
    expect(daemon.requests['/v1/backup/export']!.single, {'passphrase': 'pw'});
    expect(await client.importBackup(data), '8');
    expect(
      daemon.requests['/v1/backup/import']!.single['data'],
      base64Encode(data),
    );
  });

  test(
    'settings, preview, detail, refresh, proxies and delay decode',
    () async {
      daemon.handlers['/v1/settings'] = (body) =>
          (200, {'mixedPort': body['mixedPort'] ?? 7890, 'mode': 'rule'});
      daemon.handlers['/v1/compile/preview'] = (_) => (
        200,
        {
          'profileId': bigProfile,
          'catalogEpoch': bigEpoch,
          'planId': 'plan',
          'nodes': [
            {'id': '5', 'name': 'A'},
          ],
          'groups': ['Main'],
          'ruleCount': 3,
          'selections': {},
          'xrayRequired': true,
        },
      );
      daemon.handlers['/v1/profiles/detail'] = (q) => (
        200,
        {
          'profile': {
            'id': q['profileId'],
            'name': 'Sub',
            'kind': 'subscription',
            'urlOrigin': 'https://example.com',
            'autoUpdate': true,
            'lastUpdatedAt': '1700000000000',
          },
          'nodes': [
            {'id': '5', 'name': 'A', 'type': 'ss', 'engine': 'mihomo'},
          ],
          'groups': [
            {'name': 'Main'},
          ],
        },
      );
      daemon.handlers['/v1/profiles/refresh'] = (_) => (
        200,
        {
          'profileId': '1',
          'matched': 1,
          'inserted': 2,
          'stale': 0,
          'deleted': 0,
          'warningCount': 1,
        },
      );
      daemon.handlers['/v1/session/proxies'] = (_) => (
        200,
        {
          'deploymentId': 'd',
          'groups': [
            {
              'name': 'Main',
              'type': 'Selector',
              'current': 'A',
              'options': ['A', 'DIRECT'],
            },
          ],
        },
      );
      daemon.handlers['/v1/session/delay'] = (b) =>
          (200, {'deploymentId': 'd', 'name': b['name'], 'delayMs': 42});

      expect(
        (await client.updateSettings({'mixedPort': 7891})).mixedPort,
        7891,
      );
      expect((await client.settings()).mixedPort, 7890);
      final preview = await client.preview(bigProfile);
      expect(
        (preview.planId, preview.nodeCount, preview.xrayRequired),
        ('plan', 1, true),
      );
      final detail = await client.profileDetail(bigProfile);
      expect(detail.profile.id, bigProfile);
      expect(detail.lastUpdatedAt, '1700000000000');
      expect(detail.nodes.single.id, '5');
      expect(detail.groups, ['Main']);
      expect((await client.refreshProfile('1')).inserted, 2);
      final live = await client.proxies();
      expect(live.groups.single.selectable, isTrue);
      expect(live.primary, isNull); // a 3.0.x daemon does not say
      expect(await client.delay('A'), 42);
      expect(
        daemon.requests['/v1/session/delay']!.single['url'],
        DaemonClient.delayUrl,
      );
    },
  );

  test('an unreachable daemon is a transport error', () async {
    final port = daemon.server.port;
    await daemon.server.close(force: true);
    final dead = DaemonClient(
      DaemonEndpoint.parse(
        jsonEncode({
          'network': 'tcp',
          'address': '127.0.0.1:$port',
          'token': token,
        }),
      ),
    );
    addTearDown(dead.close);
    await expectLater(
      dead.hello(),
      throwsA(isA<ApiException>().having((e) => e.code, 'code', 'Transport')),
    );
  });

  test('Unix socket transport', () async {
    final dir = await Directory.systemTemp.createTemp('mimox-v3-unix');
    addTearDown(() => dir.delete(recursive: true));
    final path = '${dir.path}/api.sock';
    final server = await HttpServer.bind(
      InternetAddress(path, type: InternetAddressType.unix),
      0,
    );
    addTearDown(() => server.close(force: true));
    server.listen((r) async {
      r.response.headers.contentType = ContentType.json;
      r.response.write(
        jsonEncode({
          'version': 'v1',
          'operations': ['session.submit'],
          'auth': r.headers.value('authorization'),
        }),
      );
      await r.response.close();
    });
    final unix = DaemonClient(
      DaemonEndpoint.parse(jsonEncode({'network': 'unix', 'address': path})),
    );
    addTearDown(unix.close);
    expect((await unix.hello()).version, 'v1');
  }, skip: Platform.isWindows ? 'mimoxd uses loopback TCP on Windows' : false);

  test('the client states its catalog with every request', () async {
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    final stated = <String?>[];
    server.listen((r) async {
      stated.add(r.headers.value('x-mimox-catalog-epoch'));
      r.response.headers.contentType = ContentType.json;
      r.response.write('{}');
      await r.response.close();
    });
    final client = DaemonClient(
      DaemonEndpoint.parse(
        jsonEncode({
          'network': 'tcp',
          'address': '127.0.0.1:${server.port}',
          'token': token,
        }),
      ),
    );
    addTearDown(client.close);
    await client.settings();
    client.catalogEpoch = '9007199254740993';
    await client.deleteProfile('1');
    expect(stated, [null, '9007199254740993']);
  });

  test('the node editor routes send and read exact 64-bit IDs and pass '
      'refusals through', () async {
    const big = '9223372036854775801';
    const lib = '9007199254740997';
    daemon.handlers['/v1/nodes/detail'] = (_) => (
      200,
      {
        'id': big,
        'ownerProfileId': lib,
        'name': 'Tokyo',
        'type': 'vless',
        'source': 'user',
        'engine': 'auto',
        'needsReview': true,
        'mihomoSpec': {'type': 'vless', 'server': 'a.invalid'},
        'userPatch': {'port': 8443},
        'usableEngines': ['mihomo', 'xray'],
      },
    );
    final d = await client.nodeDetail(big);
    expect(daemon.requests['/v1/nodes/detail']!.single, {'nodeId': big});
    expect(d.node.id, big);
    expect(d.node.ownerProfileId, lib);
    expect(d.node.needsReview, isTrue);
    expect(d.mihomoSpec, {'type': 'vless', 'server': 'a.invalid'});
    expect(d.userPatch, {'port': 8443});
    expect(d.usableEngines, ['mihomo', 'xray']);

    daemon.handlers['/v1/library/node'] = (_) =>
        (201, {'libraryId': lib, 'nodeId': big, 'engine': 'xray'});
    final created = await client.createLibraryNode(
      {'type': 'trojan', 'server': 't.invalid', 'port': 443},
      engine: 'xray',
      pick: true,
    );
    expect(daemon.requests['/v1/library/node']!.single, {
      'mihomoSpec': {'type': 'trojan', 'server': 't.invalid', 'port': 443},
      'engine': 'xray',
      'pick': true,
    });
    expect(
      (created.libraryId, created.nodeId, created.engine),
      (lib, big, 'xray'),
    );
    // Automatic: no engine field at all.
    await client.createLibraryNode(const {'type': 'ss'}, pick: false);
    expect(daemon.requests['/v1/library/node']!.last, {
      'mihomoSpec': {'type': 'ss'},
      'pick': false,
    });

    daemon.handlers['/v1/nodes/update'] = (_) => (200, <String, Object?>{});
    await client.updateNode(
      big,
      clearRemark: true,
      userPatch: (value: null),
      needsReview: false,
    );
    await client.updateNode(
      big,
      remark: 'Mine',
      userPatch: (value: {'port': 8443, 'x-front-proxy': null}),
      engine: 'mihomo',
    );
    final updates = daemon.requests['/v1/nodes/update']!;
    // Explicit nulls reach the daemon: they clear.
    expect(updates[0], {
      'nodeId': big,
      'remark': null,
      'userPatch': null,
      'needsReview': false,
    });
    expect(updates[0].containsKey('userPatch'), isTrue);
    expect(updates[1], {
      'nodeId': big,
      'remark': 'Mine',
      'userPatch': {'port': 8443, 'x-front-proxy': null},
      'engine': 'mihomo',
    });

    daemon.handlers['/v1/nodes/delete'] = (_) => (200, <String, Object?>{});
    await client.deleteNode(big);
    expect(daemon.requests['/v1/nodes/delete']!.single, {'nodeId': big});

    daemon.handlers['/v1/nodes/export'] = (_) => (
      200,
      {
        'link': 'vless://redacted@a.invalid:443#Tokyo',
        'yaml': 'type: vless\n',
        'lostFields': ['ip-version'],
      },
    );
    final e = await client.exportNode(big);
    expect(daemon.requests['/v1/nodes/export']!.single, {'nodeId': big});
    expect(e.link, 'vless://redacted@a.invalid:443#Tokyo');
    expect(e.yaml, 'type: vless\n');
    expect(e.lostFields, ['ip-version']);

    daemon.handlers['/v1/profiles/refresh'] = (_) => (
      200,
      {
        'matched': 2,
        'inserted': 0,
        'reviewCount': 2,
        'reviewNodeIds': [big, '9007199254740999'],
      },
    );
    final r = await client.refreshProfile(bigProfile);
    expect(daemon.requests['/v1/profiles/refresh']!.single, {
      'profileId': bigProfile,
    });
    expect(r.reviewNodeIds, [big, '9007199254740999']);
    // A number would have lost digits: refused, not rounded.
    daemon.handlers['/v1/profiles/refresh'] = (_) => (
      200,
      {
        'reviewNodeIds': [9007199254740999],
      },
    );
    await expectLater(client.refreshProfile(bigProfile), throwsFormatException);

    Future<void> refused(
      String path,
      int status,
      String code,
      Future<void> Function() call,
    ) async {
      daemon.handlers[path] = (_) => (status, {'code': code, 'message': 'no'});
      await expectLater(
        call(),
        throwsA(
          isA<ApiException>()
              .having((e) => e.status, 'status', status)
              .having((e) => e.code, 'code', code),
        ),
      );
    }

    await refused('/v1/nodes/export', 409, 'NotExportable', () async {
      try {
        await client.exportNode(big);
      } on ApiException catch (e) {
        expect(e.notExportable, isTrue);
        rethrow;
      }
    });
    await refused('/v1/nodes/delete', 409, 'ProfileInUse', () async {
      try {
        await client.deleteNode(big);
      } on ApiException catch (e) {
        expect(e.profileInUse, isTrue);
        rethrow;
      }
    });
    await refused(
      '/v1/nodes/delete',
      409,
      'NotOwnNode',
      () => client.deleteNode(big),
    );
    await refused(
      '/v1/library/node',
      400,
      'InvalidRequest',
      () => client.createLibraryNode(const {'type': 'vless'}, pick: false),
    );
    await refused(
      '/v1/nodes/update',
      400,
      'InvalidRequest',
      () => client.updateNode(big, userPatch: (value: {'type': 'ss'})),
    );
  });
}
