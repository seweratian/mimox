// Unit tests for DesktopShell using fake window and tray backends.

import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/widgets.dart' show AppLifecycleState;
import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/desktop_visibility.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/platform/desktop_shell.dart';

class _FakeWindowBackend implements DesktopWindowBackend {
  bool initialized = false;
  int initCalls = 0;
  bool preventClose = false;
  int showCalls = 0;
  int focusCalls = 0;
  int hideCalls = 0;
  int destroyCalls = 0;
  VoidCallback? closeHandler;

  /// Thrown once by the next hide.
  Object? hideError;

  @override
  Future<void> ensureInitialized() async {
    initCalls++;
    initialized = true;
  }

  @override
  Future<void> setPreventClose(bool prevent) async => preventClose = prevent;

  @override
  Future<void> show() async => showCalls++;

  @override
  Future<void> focus() async => focusCalls++;

  @override
  Future<void> hide() async {
    hideCalls++;
    final error = hideError;
    hideError = null;
    if (error != null) throw error;
  }

  @override
  Future<void> destroy() async => destroyCalls++;

  @override
  void setCloseHandler(VoidCallback? onClose) => closeHandler = onClose;
}

class _FakeTrayBackend implements DesktopTrayBackend {
  String? iconPath;
  String? toolTip;
  List<TrayMenuEntry> menu = const [];
  int popUpCalls = 0;
  int destroyCalls = 0;
  VoidCallback? onLeftClick;
  VoidCallback? onRightClick;
  void Function(String key)? onMenuItemClick;

  /// Thrown once by the next setIcon.
  Object? iconError;

  @override
  Future<void> setIcon(String iconPath) async {
    final error = iconError;
    iconError = null;
    if (error != null) throw error;
    this.iconPath = iconPath;
  }

  @override
  Future<void> setToolTip(String toolTip) async => this.toolTip = toolTip;

  @override
  Future<void> setMenu(List<TrayMenuEntry> items) async => menu = items;

  @override
  Future<void> popUpContextMenu() async => popUpCalls++;

  @override
  Future<void> destroy() async => destroyCalls++;

  @override
  void setHandlers({
    VoidCallback? onLeftClick,
    VoidCallback? onRightClick,
    void Function(String key)? onMenuItemClick,
  }) {
    this.onLeftClick = onLeftClick;
    this.onRightClick = onRightClick;
    this.onMenuItemClick = onMenuItemClick;
  }
}

class _TrayFakeApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  bool active = false;

  /// Active, but its core is down: live, not serving.
  bool degraded = false;
  String mode = 'rule';
  final submitted = <(String, Map<String, dynamic>)>[];
  final settingsPatches = <Map<String, Object?>>[];
  var operations = <String>[];
  final modeCalls = <String>[];
  var failLiveMode = false;

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': operations,
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<ModeResult> setMode(String next) async {
    modeCalls.add(next);
    mode = next; // the daemon saves the mode before the live switch
    if (failLiveMode) {
      throw ApiException(502, 'ModeApplyFailed', 'not applied live');
    }
    return ModeResult(mode: next, appliedLive: active);
  }

  var profileList = const [
    Profile(id: '7', name: 'Office', kind: 'subscription'),
  ];

  @override
  Future<List<Profile>> profiles() async => profileList;

  @override
  Future<ProfileDetail> profileDetail(String profileId) async =>
      ProfileDetail.fromJson({
        'profile': {'id': profileId, 'name': 'Office', 'kind': 'subscription'},
        'nodes': <Object>[],
        'groups': <Object>[],
      });

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': !active
        ? 'Idle'
        : degraded
        ? 'Degraded'
        : 'Active',
    if (active)
      'active': {
        'deploymentId': 'd1',
        'planId': 'p1',
        'profileId': '7',
        'mixedPort': 7891,
        'selections': <String, String>{},
      },
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {
        'requested': active,
        'observed': active && !degraded ? 'on' : 'off',
        'owner': active ? 'mimox' : 'none',
        'target': '',
      },
      'systemProxy': {
        'requested': false,
        'observed': 'off',
        'owner': 'none',
        'target': '',
      },
    },
  });

  @override
  Future<LiveGroups> proxies() async => const LiveGroups([]);

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': mode});

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    settingsPatches.add(patch);
    if (patch['mode'] is String) mode = patch['mode'] as String;
    return ManagedSettings({'mode': mode});
  }

  @override
  Future<CommandReceipt> submit(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    submitted.add((command, payload.toJson()));
    if (command == 'start') active = true;
    if (command == 'stop') active = false;
    return CommandReceipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'command': command,
      'status': 'Succeeded',
      'generation': '2',
      'catalogEpoch': '1',
    });
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

void main() {
  setUp(() => L10n.english = false);

  testWidgets('Windows minimize submits one frame with scheduling paused', (
    tester,
  ) async {
    final window = PluginV3DesktopWindowBackend();
    final binding = tester.binding;
    addTearDown(() {
      window.onWindowRestore();
      binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    });
    binding.handleAppLifecycleStateChanged(AppLifecycleState.paused);
    await tester.pump();
    expect(binding.hasScheduledFrame, isFalse);
    window.onWindowMinimize();
    expect(desktopWindowHidden.value, isTrue);
    expect(binding.hasScheduledFrame, isTrue);
    await tester.pump();
    expect(binding.hasScheduledFrame, isFalse);
    window.onWindowRestore();
    expect(desktopWindowHidden.value, isFalse);
  }, skip: !Platform.isWindows);

  test('initializes tray, syncs state/mode, handles toggle/mode clicks, and supports startHidden', () async {
    final api = _TrayFakeApi();
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();

    final window = _FakeWindowBackend();
    final tray = _FakeTrayBackend();
    var released = 0;
    final shell = DesktopShell(
      controller: controller,
      onRelease: () async => released++,
      window: window,
      tray: tray,
    );
    addTearDown(shell.dispose);

    await shell.init(startHidden: true);
    expect(window.initialized, isTrue);
    expect(window.preventClose, isTrue);
    expect(window.hideCalls, 1);
    expect(tray.iconPath, DesktopShell.trayIconPath);
    expect(tray.toolTip, 'MimoX · 未连接');
    expect(tray.menu.firstWhere((e) => e.key == 'toggle').label, '连接');
    expect(tray.menu.firstWhere((e) => e.key == 'mode:rule').checked, isTrue);

    // Left click shows & focuses window; right click pops menu.
    tray.onLeftClick?.call();
    tray.onRightClick?.call();
    await Future<void>.delayed(Duration.zero);
    expect(window.showCalls, 1);
    expect(window.focusCalls, 1);
    expect(tray.popUpCalls, 1);

    // Click toggle -> connects selected/first profile and updates tooltip/menu.
    tray.onMenuItemClick?.call('toggle');
    await Future<void>.delayed(const Duration(milliseconds: 20));
    expect(api.submitted.last.$1, 'start');
    expect(api.submitted.last.$2['profileId'], '7');
    expect(tray.toolTip, 'MimoX · 已连接 · Office');
    expect(tray.menu.firstWhere((e) => e.key == 'toggle').label, '断开');

    // Switch run mode via tray menu.
    tray.onMenuItemClick?.call('mode:global');
    await Future<void>.delayed(const Duration(milliseconds: 20));
    expect(api.settingsPatches.last, {'mode': 'global'});
    expect(tray.menu.firstWhere((e) => e.key == 'mode:global').checked, isTrue);
    expect(tray.menu.firstWhere((e) => e.key == 'mode:rule').checked, isFalse);

    // Click toggle again -> disconnects cleanly.
    tray.onMenuItemClick?.call('toggle');
    await Future<void>.delayed(const Duration(milliseconds: 20));
    expect(api.submitted.last.$1, 'stop');
    expect(tray.toolTip, 'MimoX · 未连接');
    expect(released, 0);
  });

  test('an empty node library is never started from the tray', () async {
    final api = _TrayFakeApi()
      ..profileList = const [
        Profile(id: '900', name: '节点库', kind: 'library', nodeCount: 0),
      ];
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();
    final tray = _FakeTrayBackend();
    final shell = DesktopShell(
      controller: controller,
      onRelease: () async {},
      window: _FakeWindowBackend(),
      tray: tray,
    );
    addTearDown(shell.dispose);
    await shell.init();
    expect(tray.menu.firstWhere((e) => e.key == 'toggle').disabled, isTrue);
    tray.onMenuItemClick?.call('toggle');
    await Future<void>.delayed(const Duration(milliseconds: 20));
    expect(api.submitted, isEmpty);
  });

  test('a degraded session with an empty library can still be stopped '
      'from the tray', () async {
    final api = _TrayFakeApi()
      ..active = true
      ..degraded = true
      ..profileList = const [
        Profile(id: '900', name: '节点库', kind: 'library', nodeCount: 0),
      ];
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();
    expect(controller.serving, isFalse);
    expect(controller.live, isTrue);
    expect(controller.hasRunnableProfile, isFalse);
    final tray = _FakeTrayBackend();
    final shell = DesktopShell(
      controller: controller,
      onRelease: () async {},
      window: _FakeWindowBackend(),
      tray: tray,
    );
    addTearDown(shell.dispose);
    await shell.init();
    final toggle = tray.menu.firstWhere((e) => e.key == 'toggle');
    expect(toggle.label, '断开');
    expect(toggle.disabled, isFalse);
    tray.onMenuItemClick?.call('toggle');
    await Future<void>.delayed(const Duration(milliseconds: 20));
    expect(api.submitted.single.$1, 'stop');
  });

  test('window close hides when closeToTray is true, and quits cleanly when false or via tray quit', () async {
    final api = _TrayFakeApi();
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();

    final window = _FakeWindowBackend();
    final tray = _FakeTrayBackend();
    var released = 0;
    final shell = DesktopShell(
      controller: controller,
      onRelease: () async => released++,
      window: window,
      tray: tray,
    );
    addTearDown(shell.dispose);

    await shell.init(startHidden: false);
    expect(window.hideCalls, 0);

    // Default closeToTray = true -> hides to tray without quitting.
    window.closeHandler?.call();
    await Future<void>.delayed(Duration.zero);
    expect(window.hideCalls, 1);
    expect(released, 0);
    expect(window.destroyCalls, 0);

    // Turn off closeToTray -> window close runs full clean quit.
    controller.setCloseToTray(false);
    window.closeHandler?.call();
    // Trigger a second quit concurrently to verify idempotency.
    await shell.quit();

    expect(released, 1);
    expect(tray.destroyCalls, 1);
    expect(window.preventClose, isFalse);
    expect(window.destroyCalls, 1);
  });

  test(
    'tray mode switches the running session live through session.mode',
    () async {
      final api = _TrayFakeApi()..operations = ['session.mode'];
      final controller = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(controller.dispose);
      await controller.start();
      final tray = _FakeTrayBackend();
      final shell = DesktopShell(
        controller: controller,
        onRelease: () async {},
        window: _FakeWindowBackend(),
        tray: tray,
      );
      addTearDown(shell.dispose);
      await shell.init(startHidden: true);

      tray.onMenuItemClick?.call('toggle');
      await Future<void>.delayed(const Duration(milliseconds: 20));
      expect(api.active, isTrue);

      tray.onMenuItemClick?.call('mode:global');
      await Future<void>.delayed(const Duration(milliseconds: 20));
      expect(api.modeCalls, ['global']);
      expect(api.settingsPatches, isEmpty);
      expect(api.submitted.where((s) => s.$1 == 'start'), hasLength(1));
      expect(controller.runMode, 'global');
      expect(
        tray.menu.firstWhere((e) => e.key == 'mode:global').checked,
        isTrue,
      );

      // A failed live switch is reported, and the menu shows the saved mode.
      api.failLiveMode = true;
      tray.onMenuItemClick?.call('mode:direct');
      await Future<void>.delayed(const Duration(milliseconds: 20));
      expect(controller.lastError, startsWith('ModeApplyFailed'));
      expect(controller.runMode, 'direct');
      expect(
        tray.menu.firstWhere((e) => e.key == 'mode:direct').checked,
        isTrue,
      );
    },
  );

  test('a failed init is undone and can be retried; concurrent calls share one attempt', () async {
    final api = _TrayFakeApi();
    final controller = AppController(
      api,
      refreshEvery: const Duration(hours: 1),
    );
    addTearDown(controller.dispose);
    await controller.start();
    final window = _FakeWindowBackend();
    final tray = _FakeTrayBackend()..iconError = StateError('no tray');
    final shell = DesktopShell(
      controller: controller,
      onRelease: () async {},
      window: window,
      tray: tray,
    );
    addTearDown(shell.dispose);

    await expectLater(shell.init(), throwsStateError);
    expect(window.closeHandler, isNull);
    expect(tray.onMenuItemClick, isNull);
    expect(
      window.preventClose,
      isFalse,
      reason: 'the window must close normally without a shell',
    );

    await Future.wait([shell.init(), shell.init()]);
    expect(
      window.initCalls,
      2,
      reason: 'one failed attempt and one shared retry',
    );
    expect(tray.iconPath, DesktopShell.trayIconPath);
    expect(window.closeHandler, isNotNull);
    expect(window.preventClose, isTrue);
    await shell.init();
    expect(window.initCalls, 2);

    // Only one controller listener is left: a change syncs the tray once.
    tray.menu = const [];
    await controller.setRunMode('global');
    await Future<void>.delayed(Duration.zero);
    expect(tray.menu, isNotEmpty);
  });

  test(
    'quit destroys the tray and window even when the release fails',
    () async {
      final api = _TrayFakeApi();
      final controller = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(controller.dispose);
      await controller.start();
      final window = _FakeWindowBackend();
      final tray = _FakeTrayBackend();
      var releases = 0;
      final shell = DesktopShell(
        controller: controller,
        onRelease: () async {
          releases++;
          throw StateError('daemon did not stop');
        },
        window: window,
        tray: tray,
      );
      addTearDown(shell.dispose);
      await shell.init();

      await shell.quit();
      expect(releases, 1);
      expect(tray.destroyCalls, 1);
      expect(tray.onMenuItemClick, isNull);
      expect(window.closeHandler, isNull);
      expect(window.preventClose, isFalse);
      expect(window.destroyCalls, 1);
      await shell.quit();
      expect(releases, 1);
    },
  );

  test(
    'an init that fails after the tray icon exists destroys the tray',
    () async {
      final api = _TrayFakeApi();
      final controller = AppController(
        api,
        refreshEvery: const Duration(hours: 1),
      );
      addTearDown(controller.dispose);
      await controller.start();
      final window = _FakeWindowBackend()..hideError = StateError('hide');
      final tray = _FakeTrayBackend();
      final shell = DesktopShell(
        controller: controller,
        onRelease: () async {},
        window: window,
        tray: tray,
      );
      addTearDown(shell.dispose);

      await expectLater(shell.init(startHidden: true), throwsStateError);
      expect(tray.iconPath, DesktopShell.trayIconPath);
      expect(tray.destroyCalls, 1, reason: 'no orphan tray icon');
      expect(tray.onMenuItemClick, isNull);
      expect(tray.onLeftClick, isNull);
      expect(window.closeHandler, isNull);
      expect(window.preventClose, isFalse);

      await shell.init(startHidden: true);
      expect(tray.destroyCalls, 1);
      expect(window.closeHandler, isNotNull);
      expect(tray.onMenuItemClick, isNotNull);
      expect(window.preventClose, isTrue);
    },
  );
}
