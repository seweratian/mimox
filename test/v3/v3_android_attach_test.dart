// V3-D3a: on Android the workbench only attaches to the control plane the
// app's :core process serves; it never looks for or starts a mimoxd binary.
// No testWidgets here: they would replace HttpClient for the whole file.

import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_daemon_process.dart';

void main() {
  late Directory dataDir;

  setUp(() async {
    dataDir = await Directory.systemTemp.createTemp('mimox-v3-attach-');
  });
  tearDown(() => dataDir.delete(recursive: true));

  test('attach reports a control plane that is not serving yet', () async {
    await expectLater(
      V3DaemonProcess.attach(dataDir.path),
      throwsA(
        isA<V3LaunchException>()
            .having((e) => e.message, 'message', contains('not serving yet'))
            .having((e) => '$e', 'text', isNot(contains('mimoxd'))),
      ),
    );
    expect(
      dataDir.listSync(),
      isEmpty,
      reason: 'attaching must not create or launch anything',
    );
  });

  test('attach uses the published endpoint and never owns it', () async {
    final token = 'ab' * 32;
    final server = await HttpServer.bind(InternetAddress.loopbackIPv4, 0);
    addTearDown(() => server.close(force: true));
    server.listen((request) {
      final authorized =
          request.headers.value('authorization') == 'Bearer $token';
      request.response
        ..statusCode = authorized && request.uri.path == '/v1/hello'
            ? HttpStatus.ok
            : HttpStatus.unauthorized
        ..headers.contentType = ContentType.json
        ..write(jsonEncode({'version': 'v1', 'operations': <String>[]}));
      request.response.close();
    });
    File('${dataDir.path}${Platform.pathSeparator}daemon.json')
        .writeAsStringSync(
          jsonEncode({
            'network': 'tcp',
            'address': '127.0.0.1:${server.port}',
            'token': token,
          }),
        );

    final daemon = await V3DaemonProcess.attach(dataDir.path);
    expect(daemon.owned, isFalse);
    expect((await daemon.client.hello()).version, 'v1');
    await daemon
        .shutdown(); // closes the client; the :core process keeps serving
  });
}
