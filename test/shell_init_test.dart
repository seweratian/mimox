// A desktop shell that fails to set up must not leave the daemon this
// attempt started behind, and Retry must not pile up daemons.

import 'dart:async';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/app.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/platform/daemon_process.dart';
import 'package:mimox/platform/desktop_shell.dart';
import 'package:mimox/ui/desktop_visibility.dart';
import 'package:mimox/ui/widgets.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'client_test.dart' show FakeDaemon;

class _Daemon implements DaemonProcess {
  _Daemon(this.client);

  @override
  final DaemonClient client;
  var shutdowns = 0;

  @override
  Future<void> shutdown() async {
    shutdowns++;
    client.close();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

class _Shell implements DesktopShell {
  _Shell(this.fail);

  final bool fail;
  var disposed = false;

  @override
  Future<void> init({bool startHidden = false}) async {
    if (fail) throw StateError('tray icon unavailable');
  }

  @override
  void dispose() => disposed = true;

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  setUp(() {
    L10n.english = false;
    SharedPreferences.setMockInitialValues({});
  });

  testWidgets(
    'Linux stops reporting a pending handshake before the heavy frame',
    (tester) async {
      final hello = Completer<DaemonProcess>();
      final endpoint = DaemonEndpoint.parse(
        '{"network":"unix","address":"/tmp/test.sock"}',
      );
      final daemon = _Daemon(DaemonClient(endpoint));
      await tester.pumpWidget(
        MimoApp(
          dataDir: '/tmp/test',
          daemonLauncher: (_) => hello.future,
          enableDesktopShell: true,
          desktopShellFactory: (_, _) => _Shell(true),
        ),
      );
      expect(find.text(tr('正在启动 MimoX…')), findsOneWidget);
      hello.complete(daemon);
      await tester.pump();
      expect(find.text(tr('正在启动 MimoX…')), findsNothing);
      expect(find.text(tr('已连接守护进程，正在加载界面…')), findsOneWidget);
      await tester.pump();
      await tester.pump();
      expect(find.textContaining('tray icon unavailable'), findsOneWidget);
      expect(daemon.shutdowns, 1);
    },
    variant: TargetPlatformVariant.only(TargetPlatform.linux),
  );

  testWidgets(
    'decoration keeps moving while another desktop window is in use',
    (tester) async {
      final lifecycle = tester.binding.handleAppLifecycleStateChanged;
      addTearDown(() {
        lifecycle(AppLifecycleState.resumed);
        ambientMotionEnabled.value = true;
        desktopWindowHidden.value = false;
      });
      lifecycle(AppLifecycleState.resumed);
      await tester.pumpWidget(
        MimoApp(
          dataDir: '/tmp/test',
          daemonLauncher: (_) => Completer<DaemonProcess>().future,
          enableDesktopShell: true,
          desktopShellFactory: (_, _) => _Shell(true),
        ),
      );
      lifecycle(AppLifecycleState.inactive);
      expect(ambientMotionEnabled.value, isTrue);
      expect(desktopWindowHidden.value, isFalse, reason: 'it is still visible');
      lifecycle(AppLifecycleState.hidden);
      expect(desktopWindowHidden.value, isTrue);
    },
  );

  testWidgets('a failed shell init shuts down its daemon; Retry keeps one', (
    tester,
  ) async {
    final overrides = HttpOverrides.current;
    HttpOverrides.global = null;
    addTearDown(() => HttpOverrides.global = overrides);
    late FakeDaemon local;
    await tester.runAsync(() async {
      local = await FakeDaemon.start();
      local.handlers['/v1/hello'] = (_) => (
        200,
        {
          'version': 'v1',
          'operations': <String>[],
          'capabilities': <String, Object>{},
        },
      );
      local.handlers['/v1/profiles'] = (_) => (200, <Object>[]);
      local.handlers['/v1/settings'] = (_) => (200, {'mode': 'rule'});
    });
    addTearDown(() => tester.runAsync(local.close));

    final daemons = <_Daemon>[];
    final shells = <_Shell>[];
    Future<void> settle() async {
      // Submit both launch frames before waiting for shell initialization.
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 100)),
      );
      await tester.pump();
      await tester.pump();
      await tester.runAsync(
        () => Future<void>.delayed(const Duration(milliseconds: 200)),
      );
      await tester.pump();
    }

    await tester.runAsync(
      () => tester.pumpWidget(
        MimoApp(
          dataDir: local.dir.path,
          enableDesktopShell: true,
          daemonLauncher: (dir) async {
            final client = await DaemonClient.discover(dir);
            final daemon = _Daemon(client!);
            daemons.add(daemon);
            return daemon;
          },
          desktopShellFactory: (AppController c, _) {
            final shell = _Shell(shells.isEmpty);
            shells.add(shell);
            return shell;
          },
        ),
      ),
    );
    await settle();

    expect(daemons, hasLength(1));
    expect(daemons.single.shutdowns, 1);
    expect(shells.single.disposed, isTrue);
    expect(find.textContaining('tray icon unavailable'), findsOneWidget);

    await tester.runAsync(
      () => tester.tap(find.widgetWithText(FilledButton, tr('重试'))),
    );
    await settle();
    expect(daemons, hasLength(2));
    expect(daemons.first.shutdowns, 1);
    expect(daemons.last.shutdowns, 0, reason: 'the retry keeps its daemon');
    expect(shells.last.disposed, isFalse);
    expect(find.textContaining('tray icon unavailable'), findsNothing);

    // Closing the app releases the daemon it kept, once.
    await tester.runAsync(() => tester.pumpWidget(const SizedBox()));
    await settle();
    expect(daemons.last.shutdowns, 1);
    expect(daemons.first.shutdowns, 1);
  });
}
