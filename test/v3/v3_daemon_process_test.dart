// V3DaemonProcess releases an owned daemon gracefully before killing it.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_daemon_process.dart';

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
      final client = (await V3Client.discover(dir.path))!;
      final daemon = V3DaemonProcess.owning(dir.path, client, process);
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

  test('a daemon that never exits is killed after the grace period', () async {
    exitOnShutdown = false;
    final grace = V3DaemonProcess.exitGrace;
    V3DaemonProcess.exitGrace = const Duration(milliseconds: 200);
    addTearDown(() => V3DaemonProcess.exitGrace = grace);
    final client = (await V3Client.discover(dir.path))!;
    final daemon = V3DaemonProcess.owning(dir.path, client, process);
    await daemon.shutdown();
    expect(calls.last, '/v1/daemon/shutdown');
    expect(process.signals.last, ProcessSignal.sigkill);
  });
}
