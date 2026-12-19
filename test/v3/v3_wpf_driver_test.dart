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
  bool connected = false;

  /// Another client connects while the signature or the registry is read.
  bool connectsMeanwhile = false;
  int installCode = 0;

  /// One for each product listed.
  List<int> uninstallCodes = [0];

  /// Whether the service changes at once although a restart is needed.
  bool early = false;
  bool listed = true;
  final ran = <String>[];

  Future<({int exitCode, String stdout})> run(
    String tool,
    List<String> args,
  ) async {
    if (tool == 'sc.exe') return (exitCode: driver ? 0 : 1060, stdout: '');
    if (tool.endsWith('powershell.exe')) {
      if (connectsMeanwhile) connected = true;
      return (
        exitCode: 0,
        stdout: args.last.contains('Authenticode')
            ? '$signature\r\n'
            : listed && driver
            ? [
                for (final i in uninstallCodes.indexed)
                  '{0A1B2C3D-0000-4000-8000-0123456789A${i.$1}}\r\n',
                'Other App\r\n',
              ].join()
            : '',
      );
    }
    ran.add('$tool ${args.first}');
    final install = args.first == '/i';
    if (install) expect(File(args[1]).readAsStringSync(), 'installer');
    final code = install
        ? installCode
        : uninstallCodes[int.parse(args[1][args[1].length - 2])];
    if (code == 0 || code == 3010 && early) driver = install;
    return (exitCode: code, stdout: '');
  }
}

/// Serves the installer as GitHub would.
class _Http implements HttpClient {
  _Http(this.log, this.answer, {this.proxyFails = false});
  final List<String> log;
  final (int, String) answer;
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
    return _Request(answer);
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

void main() {
  late _Pc pc;
  late List<String> log;
  setUp(() {
    pc = _Pc();
    log = [];
  });

  V3WpfDriver driver({
    String body = 'installer',
    int status = 200,
    bool proxyFails = false,
  }) => V3WpfDriver(
    connected: () => pc.connected,
    run: pc.run,
    http: () => _Http(log, (status, body), proxyFails: proxyFails),
    sha256s: {V3WpfDriver.arch: '${sha256.convert(utf8.encode('installer'))}'},
  );
  Future<bool> install(V3WpfDriver d, {int? port}) async =>
      d.open(await d.download(proxyPort: port, onProgress: (_) {}));
  Matcher fails(String message) => throwsA(
    isA<V3WpfError>().having((e) => e.message, 'message', tr(message)),
  );

  test('the installer is fetched, checked, opened and deleted', () async {
    final d = driver();
    final msi = await d.download(onProgress: (_) {});
    expect(pc.ran, isEmpty);
    expect(await d.open(msi), isTrue);
    expect(pc.ran, ['msiexec.exe /i']);
    expect(msi.parent.existsSync(), isFalse);
    expect(log.single, startsWith('DIRECT Windows.Packet.Filter.'));
  });

  test('through MimoX first, then directly', () async {
    expect(await install(driver(), port: 7001), isTrue);
    expect(log.single, startsWith('PROXY 127.0.0.1:7001'));
    log.clear();
    pc.driver = false;
    expect(await install(driver(proxyFails: true), port: 7001), isTrue);
    expect([for (final l in log) l.split(' ').first], ['PROXY', 'DIRECT']);
  });

  test('a connection made during the checks stops either', () async {
    pc.connectsMeanwhile = true;
    await expectLater(install(driver()), fails('没有断开，驱动没有安装'));
    pc
      ..connected = false
      ..driver = true;
    await expectLater(driver().uninstall(), fails('断开连接后才能卸载驱动'));
    expect(pc.ran, isEmpty);
  });

  test('nothing is opened that is not the known, signed file', () async {
    await expectLater(
      install(driver(body: 'another')),
      fails('下载的安装程序和官方发布的不一致，没有运行'),
    );
    await expectLater(install(driver(status: 404)), throwsA(isA<V3WpfError>()));
    pc.signature = 'NotSigned';
    await expectLater(install(driver()), throwsA(isA<V3WpfError>()));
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
    pc.uninstallCodes = [1602];
    await expectLater(driver().uninstall(), fails('卸载被取消'));
    pc.uninstallCodes = [3010];
    expect(await driver().uninstall(), isFalse);
    pc.uninstallCodes = [0];
    expect(await driver().uninstall(), isTrue);
    expect(pc.driver, isFalse);
    expect(await driver().uninstall(), isTrue);
    pc
      ..driver = true
      ..listed = false;
    await expectLater(driver().uninstall(), throwsA(isA<V3WpfError>()));
  });

  test(
    'a needed restart counts although the service changed already',
    () async {
      pc
        ..early = true
        ..installCode = 3010;
      expect(await install(driver()), isFalse);
      expect(pc.driver, isTrue);
      // Also where only the first of two products asks for it.
      pc.uninstallCodes = [3010, 0];
      expect(await driver().uninstall(), isFalse);
      expect(pc.driver, isFalse);
      expect(pc.ran.where((r) => r.endsWith('/x')), hasLength(2));
    },
  );

  group('the tile', () {
    late ValueNotifier<bool> state; // connected
    setUp(() {
      final now = pc;
      state = ValueNotifier(false);
      state.addListener(() => now.connected = state.value);
    });
    const remove = Key('v3-wpf-uninstall'), add = Key('v3-wpf-install');
    Widget tile({bool stops = true, VoidCallback? onChanged}) => MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: Scaffold(
        body: V3WpfDriverTile(
          driver: driver(),
          state: state,
          proxyPort: () => state.value ? 7001 : null,
          disconnect: () async {
            if (stops) state.value = false;
          },
          onChanged: () async => onChanged?.call(),
        ),
      ),
    );
    // Files are real, so the work needs real time.
    Future<void> tap(WidgetTester t, Finder f, bool Function() done) async {
      await t.runAsync(() async {
        await t.tap(f);
        for (var i = 0; i < 500 && !done(); i++) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
          await t.pump();
        }
      });
      expect(done(), isTrue);
      await t.pumpAndSettle();
    }

    testWidgets('removes the driver only when asked twice and idle', (t) async {
      pc.driver = true;
      state.value = true;
      var changed = 0;
      await t.pumpWidget(tile(onChanged: () => changed++));
      await t.pumpAndSettle();
      expect(t.widget<OutlinedButton>(find.byKey(remove)).onPressed, isNull);
      state.value = false;
      await t.pump();

      Future<void> uninstall(String button) async {
        await t.tap(find.byKey(remove));
        await t.pumpAndSettle();
        await t.tap(find.text(tr(button)));
        await t.pumpAndSettle();
      }

      await uninstall('取消');
      expect(pc.ran, isEmpty);

      // Connected from the tray while the question was open.
      await t.tap(find.byKey(remove));
      await t.pumpAndSettle();
      state.value = true;
      await t.tap(find.text(tr('卸载')));
      await t.pumpAndSettle();
      expect(pc.ran, isEmpty);
      state.value = false;
      await t.pump();

      pc.uninstallCodes = [1602];
      await uninstall('卸载');
      expect(find.text(tr('卸载被取消')), findsOneWidget);
      pc.uninstallCodes = [0];
      await uninstall('卸载');
      expect(find.byKey(add), findsOneWidget);
      expect(find.byKey(const Key('v3-wpf-note')), findsNothing);
      expect(changed, 3);
    });

    testWidgets('downloads while connected, installs once not', (t) async {
      state.value = true;
      await t.pumpWidget(tile(stops: false));
      await t.pumpAndSettle();
      final ask = find.text(tr('断开并安装'));
      await tap(t, find.byKey(add), () => ask.evaluate().isNotEmpty);
      expect(log.single, startsWith('PROXY'));
      expect(pc.ran, isEmpty);

      // It did not disconnect: still nothing opens.
      await t.tap(ask);
      await t.pumpAndSettle();
      expect(find.text(tr('没有断开，驱动没有安装')), findsOneWidget);
      expect(pc.ran, isEmpty);

      await t.pumpWidget(tile());
      await tap(
        t,
        find.byKey(add),
        () => find.byKey(remove).evaluate().isNotEmpty,
      );
      expect(pc.ran, ['msiexec.exe /i']);
      expect(log, hasLength(1), reason: 'downloaded twice');
    });

    testWidgets('opens nothing after the user left', (t) async {
      state.value = false;
      await t.pumpWidget(tile());
      await t.pumpAndSettle();
      await t.runAsync(() async {
        await t.tap(find.byKey(add));
        await t.pumpWidget(const SizedBox());
        while (log.isEmpty) {
          await Future<void>.delayed(const Duration(milliseconds: 10));
        }
        await Future<void>.delayed(const Duration(milliseconds: 200));
      });
      expect(pc.ran, isEmpty);
    });
  });
}
