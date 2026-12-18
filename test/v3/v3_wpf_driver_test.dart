import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_wpf_driver.dart';

/// A PC without the driver: the tools answer from memory, nothing runs.
class _Pc {
  bool driver = false;
  String signature = 'Valid';
  int installCode = 0, uninstallCode = 0;
  bool listed = true;
  final ran = <String>[];

  Future<({int exitCode, String stdout})> run(
    String tool,
    List<String> args,
  ) async {
    if (tool == 'sc.exe') return (exitCode: driver ? 0 : 1060, stdout: '');
    if (tool.endsWith('powershell.exe')) {
      return (
        exitCode: 0,
        stdout: args.last.contains('Authenticode')
            ? '$signature\r\n'
            : listed && driver
            ? '{0A1B2C3D-0000-4000-8000-0123456789AB}\r\nOther App\r\n'
            : '',
      );
    }
    ran.add('$tool ${args.first}');
    final install = args.first == '/i';
    if (install) expect(File(args[1]).readAsStringSync(), 'installer');
    final code = install ? installCode : uninstallCode;
    if (code == 0) driver = install;
    return (exitCode: code, stdout: '');
  }
}

/// Serves what GitHub would, by path.
class _Http implements HttpClient {
  _Http(this.log, this.answers, {this.proxyFails = false});
  final List<String> log;
  final Map<String, (int, String)> answers;
  final bool proxyFails;
  String Function(Uri)? _proxy;

  @override
  set findProxy(String Function(Uri url)? f) => _proxy = f;
  @override
  set connectionTimeout(Duration? _) {}
  @override
  set userAgent(String? _) {}
  @override
  void close({bool force = false}) {}

  @override
  Future<HttpClientRequest> getUrl(Uri url) async {
    final via = _proxy!(url);
    log.add('$via ${url.pathSegments.last}');
    if (proxyFails && via != 'DIRECT') throw const HttpException('407');
    return _Request(answers[url.pathSegments.last]!);
  }

  @override
  dynamic noSuchMethod(Invocation i) => throw UnimplementedError();
}

class _Request implements HttpClientRequest {
  _Request(this.answer);
  final (int, String) answer;
  @override
  Future<HttpClientResponse> close() async => _Response(answer);
  @override
  dynamic noSuchMethod(Invocation i) => throw UnimplementedError();
}

class _Response extends Stream<List<int>> implements HttpClientResponse {
  _Response(this.answer);
  final (int, String) answer;
  @override
  int get statusCode => answer.$1;
  @override
  int get contentLength => answer.$2.length;
  @override
  StreamSubscription<List<int>> listen(
    void Function(List<int>)? onData, {
    Function? onError,
    void Function()? onDone,
    bool? cancelOnError,
  }) => Stream.value(utf8.encode(answer.$2)).listen(
    onData,
    onError: onError,
    onDone: onDone,
    cancelOnError: cancelOnError,
  );
  @override
  dynamic noSuchMethod(Invocation i) => throw UnimplementedError();
}

String _release({
  String? digest,
  String host = 'github.com/wiresock/ndisapi',
}) => jsonEncode({
  'assets': [
    for (final arch in ['x86', 'x64', 'ARM64'])
      {
        'name': 'Windows.Packet.Filter.9.$arch.msi',
        'browser_download_url': 'https://$host/releases/download/v9/wpf.msi',
        'digest': digest,
      },
  ],
});

void main() {
  late _Pc pc;
  late List<String> log;
  var wanted = true;
  setUp(() {
    pc = _Pc();
    log = [];
    wanted = true;
  });

  V3WpfDriver driver({
    String? release,
    int status = 200,
    bool proxyFails = false,
  }) => V3WpfDriver(
    run: pc.run,
    open: () => _Http(log, {
      'latest': (200, release ?? _release()),
      'wpf.msi': (status, 'installer'),
    }, proxyFails: proxyFails),
  );
  Future<bool> install(V3WpfDriver d, {int? port}) =>
      d.install(proxyPort: port, wanted: () => wanted, onProgress: (_) {});
  Matcher fails(String message) => throwsA(
    isA<V3WpfError>().having((e) => e.message, 'message', tr(message)),
  );

  test('the official installer is fetched, checked and opened', () async {
    final sum = sha256.convert(utf8.encode('installer'));
    expect(
      await install(driver(release: _release(digest: 'sha256:$sum'))),
      isTrue,
    );
    expect(pc.ran, ['msiexec.exe /i']);
    expect(log, ['DIRECT latest', 'DIRECT wpf.msi']);
  });

  test('through MimoX first, then directly', () async {
    expect(await install(driver(), port: 7001), isTrue);
    expect(log, everyElement(startsWith('PROXY 127.0.0.1:7001')));
    log.clear();
    pc.driver = false;
    expect(await install(driver(proxyFails: true), port: 7001), isTrue);
    expect(log, [
      'PROXY 127.0.0.1:7001 latest',
      'DIRECT latest',
      'DIRECT wpf.msi',
    ]);
  });

  test('nothing is opened that is not the signed official file', () async {
    await expectLater(
      install(driver(release: _release(digest: 'sha256:00'))),
      fails('下载的安装程序和官方发布的不一致，没有运行'),
    );
    await expectLater(
      install(driver(release: _release(host: 'github.com/other/ndisapi'))),
      fails('官方发布页里没有适合这台电脑的安装程序'),
    );
    await expectLater(install(driver(status: 404)), throwsA(isA<V3WpfError>()));
    pc.signature = 'NotSigned';
    await expectLater(install(driver()), throwsA(isA<V3WpfError>()));
    pc.signature = 'Valid';
    wanted = false;
    await install(driver());
    expect(pc.ran, isEmpty);
  });

  test('cancelled, failed and restart-needed runs are told apart', () async {
    pc.installCode = 1602;
    await expectLater(install(driver()), fails('安装被取消'));
    pc.installCode = 1603;
    await expectLater(install(driver()), throwsA(isA<V3WpfError>()));
    pc.installCode = 3010;
    expect(await install(driver()), isFalse);

    pc.driver = true;
    pc.uninstallCode = 1602;
    await expectLater(driver().uninstall(), fails('卸载被取消'));
    pc.uninstallCode = 3010;
    expect(await driver().uninstall(), isFalse);
    pc.uninstallCode = 0;
    expect(await driver().uninstall(), isTrue);
    expect(pc.driver, isFalse);
    expect(await driver().uninstall(), isTrue);
    pc
      ..driver = true
      ..listed = false;
    await expectLater(driver().uninstall(), throwsA(isA<V3WpfError>()));
  });

  testWidgets('the tile offers the one action that applies', (tester) async {
    pc.driver = true;
    var changed = 0;
    Widget tile({required bool canUninstall}) => MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: Scaffold(
        body: V3WpfDriverTile(
          driver: driver(),
          canUninstall: canUninstall,
          onChanged: () async => changed++,
        ),
      ),
    );
    await tester.pumpWidget(tile(canUninstall: false));
    await tester.pumpAndSettle();
    final remove = find.byKey(const Key('v3-wpf-uninstall'));
    expect(tester.widget<OutlinedButton>(remove).onPressed, isNull);

    await tester.pumpWidget(tile(canUninstall: true));
    pc.uninstallCode = 1602;
    await tester.tap(remove);
    await tester.pumpAndSettle();
    expect(find.text(tr('卸载被取消')), findsOneWidget);
    pc.uninstallCode = 0;
    await tester.tap(remove);
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('v3-wpf-install')), findsOneWidget);
    expect(find.byKey(const Key('v3-wpf-note')), findsNothing);
    expect(changed, 2);
  });
}
