// Desktop tray and window lifecycle (Windows, macOS, Linux) for the V3
// workbench.
// Standalone V3 shell with no dependency on the legacy app layer.
// ignore_for_file: deprecated_member_use

import 'dart:async';
import 'dart:io';

import 'package:flutter/foundation.dart';
import 'package:flutter/widgets.dart' show WidgetsBinding;
import 'package:tray_manager/legacy.dart';
import 'package:window_manager/legacy.dart';

import '../l10n/l10n.dart';
import '../ui/desktop_visibility.dart';
import 'v3_controller.dart';

/// One item in the V3 tray context menu.
class V3TrayMenuEntry {
  const V3TrayMenuEntry({
    this.key,
    this.label,
    this.isSeparator = false,
    this.checked,
    this.disabled = false,
  });

  const V3TrayMenuEntry.separator()
    : key = null,
      label = null,
      isSeparator = true,
      checked = null,
      disabled = false;

  const V3TrayMenuEntry.checkbox({
    required String this.key,
    required String this.label,
    required bool this.checked,
    this.disabled = false,
  }) : isSeparator = false;

  final String? key;
  final String? label;
  final bool isSeparator;
  final bool? checked;
  final bool disabled;
}

/// Thin window abstraction so [V3DesktopShell] can be unit tested without a
/// live desktop window.
abstract interface class V3DesktopWindowBackend {
  Future<void> ensureInitialized();
  Future<void> setPreventClose(bool prevent);
  Future<void> show();
  Future<void> focus();
  Future<void> hide();
  Future<void> destroy();
  void setCloseHandler(VoidCallback? onClose);
}

/// Thin tray abstraction so [V3DesktopShell] can be unit tested without a
/// native system tray.
abstract interface class V3DesktopTrayBackend {
  Future<void> setIcon(String iconPath);
  Future<void> setToolTip(String toolTip);
  Future<void> setMenu(List<V3TrayMenuEntry> items);
  Future<void> popUpContextMenu();
  Future<void> destroy();
  void setHandlers({
    VoidCallback? onLeftClick,
    VoidCallback? onRightClick,
    void Function(String key)? onMenuItemClick,
  });
}

/// Real window_manager adapter.
class PluginV3DesktopWindowBackend
    with WindowListener
    implements V3DesktopWindowBackend {
  VoidCallback? _onClose;
  var _listening = false;

  /// Also hides the system title bar: MimoX draws its own (DesktopFrame),
  /// whose close button still ends in [onWindowClose].
  @override
  Future<void> ensureInitialized() async {
    await windowManager.ensureInitialized();
    // macOS would keep its own three buttons over the page.
    await windowManager.setTitleBarStyle(
      TitleBarStyle.hidden,
      windowButtonVisibility: !Platform.isMacOS,
    );
  }

  @override
  Future<void> setPreventClose(bool prevent) =>
      windowManager.setPreventClose(prevent);

  @override
  Future<void> show() async {
    await windowManager.show();
    desktopWindowHidden.value = false;
  }

  @override
  Future<void> focus() => windowManager.focus();

  @override
  Future<void> hide() async {
    await windowManager.hide();
    _markHidden();
  }

  void _markHidden() {
    desktopWindowHidden.value = true;
    // Windows can stop scheduling frames before the hidden globe rebuilds.
    // Submit one last frame to retire the previous scene and its textures.
    if (Platform.isWindows) WidgetsBinding.instance.scheduleForcedFrame();
  }

  @override
  void onWindowMinimize() => _markHidden();

  @override
  void onWindowRestore() => desktopWindowHidden.value = false;

  @override
  void onWindowFocus() => desktopWindowHidden.value = false;

  @override
  Future<void> destroy() => windowManager.destroy();

  @override
  void setCloseHandler(VoidCallback? onClose) {
    _onClose = onClose;
    if (onClose != null && !_listening) {
      windowManager.addListener(this);
      _listening = true;
    } else if (onClose == null && _listening) {
      windowManager.removeListener(this);
      _listening = false;
    }
  }

  @override
  void onWindowClose() => _onClose?.call();
}

/// Real tray_manager adapter.
class PluginV3DesktopTrayBackend
    with TrayListener
    implements V3DesktopTrayBackend {
  VoidCallback? _onLeftClick;
  VoidCallback? _onRightClick;
  void Function(String key)? _onMenuItemClick;
  var _listening = false;

  @override
  Future<void> setIcon(String iconPath) => trayManager.setIcon(iconPath);

  @override
  Future<void> setToolTip(String toolTip) => trayManager.setToolTip(toolTip);

  @override
  Future<void> setMenu(List<V3TrayMenuEntry> items) =>
      trayManager.setContextMenu(
        Menu(
          items: [
            for (final item in items)
              if (item.isSeparator)
                MenuItem.separator()
              else if (item.checked != null)
                MenuItem.checkbox(
                  key: item.key,
                  label: item.label,
                  checked: item.checked,
                  disabled: item.disabled,
                )
              else
                MenuItem(
                  key: item.key,
                  label: item.label,
                  disabled: item.disabled,
                ),
          ],
        ),
      );

  @override
  Future<void> popUpContextMenu() => trayManager.popUpContextMenu();

  @override
  Future<void> destroy() => trayManager.destroy();

  @override
  void setHandlers({
    VoidCallback? onLeftClick,
    VoidCallback? onRightClick,
    void Function(String key)? onMenuItemClick,
  }) {
    _onLeftClick = onLeftClick;
    _onRightClick = onRightClick;
    _onMenuItemClick = onMenuItemClick;
    final hasAny =
        onLeftClick != null || onRightClick != null || onMenuItemClick != null;
    if (hasAny && !_listening) {
      trayManager.addListener(this);
      _listening = true;
    } else if (!hasAny && _listening) {
      trayManager.removeListener(this);
      _listening = false;
    }
  }

  @override
  void onTrayIconMouseDown() => _onLeftClick?.call();

  @override
  void onTrayIconRightMouseDown() => _onRightClick?.call();

  @override
  void onTrayMenuItemClick(MenuItem menuItem) {
    final key = menuItem.key;
    if (key != null && key.isNotEmpty) {
      _onMenuItemClick?.call(key);
    }
  }
}

/// Manages the V3 desktop system tray icon, menu, close-to-tray behavior, and
/// clean daemon shutdown on exit.
class V3DesktopShell {
  V3DesktopShell({
    required this.controller,
    required this.onRelease,
    V3DesktopWindowBackend? window,
    V3DesktopTrayBackend? tray,
  }) : window = window ?? PluginV3DesktopWindowBackend(),
       tray = tray ?? PluginV3DesktopTrayBackend();

  final V3Controller controller;
  final Future<void> Function() onRelease;
  final V3DesktopWindowBackend window;
  final V3DesktopTrayBackend tray;

  static bool get supported =>
      Platform.isWindows || Platform.isMacOS || Platform.isLinux;

  /// The app itself rather than a test: it may write links and the sign-in
  /// start to the desktop, and resize the real window.
  static bool get integrated =>
      supported && !Platform.environment.containsKey('FLUTTER_TEST');
  static const minimizedFlag = '--minimized';
  static final trayIconPath =
      'assets/icon/tray.${Platform.isWindows ? 'ico' : 'png'}';

  bool _initialized = false;
  bool _disposed = false;
  Future<void>? _initializing;
  Future<void>? _quitting;

  bool? _lastServing;
  String? _lastProfileName;
  String? _lastMode;
  bool? _lastHasProfiles;
  bool? _lastLive;
  bool? _lastBusy;

  /// Sets up the window and tray once. Concurrent calls share one attempt;
  /// a failed attempt is undone and may be retried.
  Future<void> init({bool startHidden = false}) {
    if (_initialized || _disposed) return Future.value();
    final attempt = _initializing ??= _init(startHidden);
    return attempt.whenComplete(() {
      if (identical(_initializing, attempt)) _initializing = null;
    });
  }

  Future<void> _init(bool startHidden) async {
    var trayCreated = false;
    try {
      await window.ensureInitialized();
      window.setCloseHandler(_onWindowClose);
      await window.setPreventClose(true);
      tray.setHandlers(
        onLeftClick: () => unawaited(show()),
        onRightClick: () => unawaited(tray.popUpContextMenu()),
        onMenuItemClick: _onMenuItemClick,
      );
      await tray.setIcon(trayIconPath);
      trayCreated = true;
      await syncTray();
      controller.addListener(_onControllerChanged);
      if (startHidden) {
        await window.hide();
      }
      _initialized = true;
    } catch (_) {
      controller.removeListener(_onControllerChanged);
      window.setCloseHandler(null);
      tray.setHandlers();
      // Leave no icon that nothing listens to.
      if (trayCreated) await _tryNative(tray.destroy);
      // Without the shell the window must close normally again.
      await _tryNative(() => window.setPreventClose(false));
      rethrow;
    }
  }

  void _onControllerChanged() {
    if (_quitting != null || _disposed) return;
    final serving = controller.serving;
    final profileName = controller.activeProfileName;
    final mode = controller.runMode;
    final hasProfiles = controller.hasRunnableProfile;
    if (serving != _lastServing ||
        profileName != _lastProfileName ||
        mode != _lastMode ||
        hasProfiles != _lastHasProfiles ||
        controller.live != _lastLive ||
        controller.busy != _lastBusy) {
      unawaited(syncTray());
    }
  }

  Future<void> syncTray() async {
    if (_quitting != null || _disposed) return;
    final serving = controller.serving;
    final profileName = controller.activeProfileName;
    final mode = controller.runMode;
    final hasProfiles = controller.hasRunnableProfile;
    // A deployment that runs, also one being repaired, can be stopped
    // whatever the catalog holds; only an idle session starts one.
    final live = controller.live;
    final busy = controller.busy;
    _lastServing = serving;
    _lastProfileName = profileName;
    _lastMode = mode;
    _lastHasProfiles = hasProfiles;
    _lastLive = live;
    _lastBusy = busy;

    final tooltip = serving
        ? tr('MimoX · 已连接 · {0}', [
            profileName.isEmpty ? tr('已连接') : profileName,
          ])
        : tr('MimoX · 未连接');
    await _tryNative(() => tray.setToolTip(tooltip));
    await _tryNative(
      () => tray.setMenu([
        V3TrayMenuEntry(key: 'show', label: tr('显示 MimoX')),
        const V3TrayMenuEntry.separator(),
        V3TrayMenuEntry(
          key: 'toggle',
          label: live ? tr('断开') : tr('连接'),
          disabled: live
              ? busy || !controller.allows('session.submit')
              : busy || !hasProfiles,
        ),
        const V3TrayMenuEntry.separator(),
        V3TrayMenuEntry.checkbox(
          key: 'mode:rule',
          label: tr('规则'),
          checked: mode == 'rule',
        ),
        V3TrayMenuEntry.checkbox(
          key: 'mode:global',
          label: tr('全局'),
          checked: mode == 'global',
        ),
        V3TrayMenuEntry.checkbox(
          key: 'mode:direct',
          label: tr('直连'),
          checked: mode == 'direct',
        ),
        const V3TrayMenuEntry.separator(),
        V3TrayMenuEntry(key: 'quit', label: tr('退出')),
      ]),
    );
  }

  Future<void> show() async {
    if (_quitting != null || _disposed) return;
    await window.show();
    await window.focus();
  }

  /// MimoX's own title bar close button (DesktopFrame): the same as the
  /// system's, hidden to the tray or quit by [V3Controller.closeToTray].
  void requestClose() => _onWindowClose();

  void _onWindowClose() {
    if (_quitting != null || _disposed) return;
    if (controller.closeToTray) {
      unawaited(window.hide());
    } else {
      unawaited(quit());
    }
  }

  void _onMenuItemClick(String key) {
    if (_quitting != null || _disposed) return;
    if (key == 'show') {
      unawaited(show());
      return;
    }
    if (key == 'toggle') {
      if (controller.live) {
        unawaited(controller.disconnect());
      } else {
        // An empty library is never started from the tray.
        final runnable = controller.profiles.where(controller.isRunnable);
        final target =
            runnable
                .where((p) => p.id == controller.selectedProfileId)
                .firstOrNull ??
            runnable.firstOrNull;
        if (target != null) {
          unawaited(controller.connect(target.id));
        }
      }
      return;
    }
    if (key.startsWith('mode:')) {
      final nextMode = key.substring(5);
      if (const ['rule', 'global', 'direct'].contains(nextMode)) {
        unawaited(controller.setRunMode(nextMode));
      }
      return;
    }
    if (key == 'quit') {
      unawaited(quit());
    }
  }

  /// Cleanly stops the V3 session, releases an owned mimoxd process, removes
  /// the tray icon, and destroys the desktop window. Idempotent.
  Future<void> quit() => _quitting ??= _quit();

  Future<void> _quit() async {
    controller.removeListener(_onControllerChanged);
    try {
      await _tryNative(window.hide);
      await _tryNative(() => tray.setToolTip(tr('MimoX · 正在退出')));
      await _tryNative(
        () => tray.setMenu([
          V3TrayMenuEntry(key: 'quitting', label: tr('正在退出…'), disabled: true),
        ]),
      );
      await onRelease();
    } catch (e) {
      // The window is already hidden: exit anyway rather than leave an
      // invisible process behind.
      stderr.writeln('v3-desktop-shell: release on quit failed: $e');
    } finally {
      window.setCloseHandler(null);
      tray.setHandlers();
      await _tryNative(tray.destroy);
      await _tryNative(() => window.setPreventClose(false));
      await _tryNative(window.destroy);
    }
  }

  void dispose() {
    _disposed = true;
    controller.removeListener(_onControllerChanged);
    window.setCloseHandler(null);
    tray.setHandlers();
  }

  Future<void> _tryNative(Future<void> Function() call) async {
    try {
      await call();
    } catch (e) {
      stderr.writeln('v3-desktop-shell: $e');
    }
  }
}
