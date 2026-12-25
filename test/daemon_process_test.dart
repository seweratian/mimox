// DaemonProcess releases an owned daemon gracefully before killing it.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/platform/daemon_process.dart';

final _token = 'cd' * 32;

/// A process that exits only when told to, recording the signals it got.
class _FakeProcess implements Process {
  final _exit = Completer<int>();
  final signals = <ProcessSignal>[];

  void exitWith(int code) {
    if (!_exit.isCompleted) _exit.complete(code);
  }

  @override
  Future<int> get exitCode => _exit.future;

  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    signals.add(signal);
    if (signal == ProcessSignal.sigkill) exitWith(-9);
    return true;
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  late HttpServer server;
  late Directory dir;
  final calls = <String>[];
  late _FakeProcess process;
  var exitOnShutdown = true;

  setUp(() async {
    calls.clear();
    exitOnShutdown = true;
    process = _FakeProcess();
    server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    dir = await Directory.systemTemp.createTemp('mimox-v3-daemon');
    await File('${dir.path}/daemon.json').writeAsString(
      jsonEncode({
        'network': 'tcp',
        'address': '127.0.0.1:${server.port}',
        'token': _token,
      }),
    );
    server.listen((r) async {
      await utf8.decoder.bind(r).join();
      calls.add(r.uri.path);
      final (int status, Object body) = switch (r.uri.path) {
        '/v1/session/inspect' => (
          200,
          {
            'instanceId': 'i',
            'eventSeq': '1',
            'generation': '3',
            'catalogEpoch': '1',
            'status': 'Active',
            'capabilities': {'systemProxySupported': true},
          },
        ),
        // The stop itself fails: the session could not be released.
        '/v1/session/submit' => (
          500,
          {'code': 'Internal', 'message': 'stop failed'},
        ),
        '/v1/daemon/shutdown' => (202, {'accepted': true}),
        _ => (404, {'code': 'NotFound', 'message': r.uri.path}),
      };
      r.response.statusCode = status;
      r.response.headers.contentType = ContentType.json;
      r.response.write(jsonEncode(body));
      await r.response.close();
      if (r.uri.path == '/v1/daemon/shutdown' && exitOnShutdown) {
        // The daemon releases everything, then exits by itself.
        Timer(const Duration(milliseconds: 50), () => process.exitWith(0));
      }
    });
  });

  tearDown(() async {
    await server.close(force: true);
    await dir.delete(recursive: true);
  });

  test(
    'a failed stop still asks the daemon to shut down and waits for it',
    () async {
      final client = (await DaemonClient.discover(dir.path))!;
      final daemon = DaemonProcess.owning(client, process);
      await daemon.shutdown();

      expect(calls, contains('/v1/session/submit'));
      expect(calls.last, '/v1/daemon/shutdown');
      expect(await process.exitCode, 0);
      expect(
        process.signals,
        isNot(contains(ProcessSignal.sigkill)),
        reason: 'a daemon that exits by itself must not be killed',
      );
      if (Platform.isWindows) expect(process.signals, isEmpty);
    },
  );

  // A script stands in for mimoxd: it publishes next.json and serves until
  // told to die.
  test('a daemon that ended is started again on its new port', () async {
    final script = File(
      '${dir.path}/mimoxd${Platform.isWindows ? '.bat' : ''}',
    );
    await script.writeAsString(
      Platform.isWindows
          ? '@echo off\r\n'
                'copy /y "%~dp0next.json" "%~2\\daemon.json" >nul\r\n'
                ':serve\r\n'
                'if exist "%~dp0die" (del "%~dp0die" & echo panic: boom 1>&2 & exit 3)\r\n'
                'ping -n 2 127.0.0.1 >nul\r\n'
                'goto serve\r\n'
          : '#!/bin/sh\n'
                'd=\$(dirname "\$0"); cp "\$d/next.json" "\$2/daemon.json"\n'
                'while [ ! -e "\$d/die" ]; do sleep 0.2; done\n'
                'rm "\$d/die"; echo "panic: boom" >&2; exit 3\n',
    );
    if (!Platform.isWindows) await Process.run('chmod', ['+x', script.path]);
    final tokens = <String?>[];
    Future<HttpServer> serve(String token) async {
      final s = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
      s.listen((r) async {
        tokens.add(r.headers.value('authorization'));
        r.response.headers.contentType = ContentType.json;
        r.response.write(
          jsonEncode({
            'version': 'v1',
            'operations': <String>[],
            'capabilities': <String, Object>{},
          }),
        );
        await r.response.close();
      });
      await File('${dir.path}/next.json').writeAsString(
        jsonEncode({
          'network': 'tcp',
          'address': '127.0.0.1:${s.port}',
          'token': token,
        }),
      );
      return s;
    }

    final data = await Directory('${dir.path}/data').create();
    final first = await serve('ab' * 32);
    final daemon = await DaemonProcess.attachOrLaunch(
      data.path,
      binaries: DaemonBinaries(daemon: script.path),
    );
    expect(daemon.owned, isTrue);
    expect(await daemon.revive(), isFalse, reason: 'it runs');

    await first.close(force: true);
    final second = await serve('ef' * 32);
    addTearDown(() => second.close(force: true));
    await File('${dir.path}/die').create();
    final deadline = DateTime.now().add(const Duration(seconds: 10));
    while (!await daemon.revive()) {
      expect(DateTime.now().isBefore(deadline), isTrue);
      await Future<void>.delayed(const Duration(milliseconds: 100));
    }
    await daemon.client.hello();
    expect(tokens.last, 'Bearer ${'ef' * 32}');
    expect(
      jsonDecode(await File('${data.path}/last-exit.json').readAsString()),
      containsPair('exitCode', 3),
    );
    expect(
      await File('${data.path}/last-exit.log').readAsString(),
      contains('panic: boom'),
    );

    // One that cannot start again is reported, and not tried at every read.
    await script.writeAsString(
      Platform.isWindows ? '@exit 1\r\n' : '#!/bin/sh\nexit 1\n',
    );
    await File('${data.path}/daemon.json').delete();
    await File('${dir.path}/die').create();
    Object? failure;
    while (failure == null) {
      expect(DateTime.now().isBefore(deadline), isTrue);
      await Future<void>.delayed(const Duration(milliseconds: 100));
      try {
        await daemon.revive();
      } on LaunchException catch (e) {
        failure = e;
      }
    }
    await expectLater(daemon.revive(), throwsA(same(failure)));
    await daemon.shutdown();
    expect(await daemon.revive(), isFalse, reason: 'the app is quitting');
  });

  test('a daemon the system refuses to run is a launch failure', () async {
    await expectLater(
      DaemonProcess.attachOrLaunch(
        '${dir.path}/none',
        binaries: DaemonBinaries(daemon: '${dir.path}/missing'),
      ),
      throwsA(isA<LaunchException>()),
    );
  });

  test('a daemon that never exits is killed after the grace period', () async {
    exitOnShutdown = false;
    final grace = DaemonProcess.exitGrace;
    DaemonProcess.exitGrace = const Duration(milliseconds: 200);
    addTearDown(() => DaemonProcess.exitGrace = grace);
    final client = (await DaemonClient.discover(dir.path))!;
    final daemon = DaemonProcess.owning(client, process);
    await daemon.shutdown();
    expect(calls.last, '/v1/daemon/shutdown');
    expect(process.signals.last, ProcessSignal.sigkill);
  });
}
