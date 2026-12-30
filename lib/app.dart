// The app, a thin UI over mimoxd. On desktop it starts
// mimoxd when none is serving; on Android it attaches to the control plane
// the app's :core process serves.

import 'dart:async';
import 'dart:io' show Platform;
import 'dart:ui' show AppExitResponse;

import 'package:flutter/foundation.dart'
    show defaultTargetPlatform, TargetPlatform;
import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';

import 'api/client.dart';
import 'home/compact_window.dart';
import 'home/home_page.dart';
import 'home/home_shell.dart';
import 'importing/deep_link.dart';
import 'importing/incoming_import.dart';
import 'l10n/l10n.dart';
import 'platform/android_platform.dart';
import 'platform/android_ui_host.dart';
import 'platform/daemon_process.dart';
import 'platform/desktop_shell.dart';
import 'platform/host_bridge.dart';
import 'platform/linux_desktop.dart';
import 'platform/url_scheme.dart';
import 'session/controller.dart';
import 'session/remote_devices.dart';
import 'session/ui_prefs.dart';
import 'settings/remote_ui.dart';
import 'settings/update_ui.dart';
import 'ui/desktop_frame.dart';
import 'ui/desktop_visibility.dart';
import 'ui/theme.dart';
import 'ui/widgets.dart' show ambientMotionEnabled;

export 'home/home_shell.dart' show HomeShell;

/// Connects to (or starts) mimoxd for [dataDir] and shows the workbench.
class MimoApp extends StatefulWidget {
  const MimoApp({
    super.key,
    required this.dataDir,
    this.attachOnly = false,
    this.hostBridge,
    this.startHidden = false,
    this.enableDesktopShell,
    this.desktopShellFactory,
    this.args = const [],
    this.linkSource,
    this.remoteApi,
    this.remoteTester,
    this.daemonLauncher,
    this.androidPlatform,
  });

  final String dataDir;

  /// Only attach to a control plane another process serves (Android, where
  /// an app cannot start one as a child process).
  final bool attachOnly;

  /// Optional platform bridge override (defaults to `MethodChannelHostBridge`
  /// when running in attach-only mode on Android; null on desktop).
  final HostBridge? hostBridge;

  /// Start minimized to the system tray (e.g. `--minimized` on Windows).
  final bool startHidden;

  /// Overrides whether [DesktopShell] is enabled. Defaults to true on
  /// Windows desktop outside `flutter test`.
  final bool? enableDesktopShell;

  /// Optional custom [DesktopShell] builder for testing.
  final DesktopShell Function(
    AppController controller,
    Future<void> Function() onRelease,
  )?
  desktopShellFactory;

  /// Command line; a `clash://` or `mimox://` argument opens its import
  /// preview (desktop cold start).
  final List<String> args;

  /// Deep links after start. Defaults to the runner's `mimox/app` channel
  /// on Android and Windows.
  final LinkSource? linkSource;

  /// The API of a saved router; defaults to its pinned [DaemonClient]. Tests
  /// supply an in-memory one.
  final DaemonApi Function(RemoteDevice device)? remoteApi;

  /// Checks a router from the pairing dialog; defaults to [testRemote].
  final RemoteTester? remoteTester;

  /// Attaches to or launches the daemon; defaults by [attachOnly]. Tests
  /// supply a fake process.
  final Future<DaemonProcess> Function(String dataDir)? daemonLauncher;

  /// The Android native features; defaults to [AndroidPlatform.current]
  /// when attached on Android. Tests supply a fake.
  final AndroidPlatform? androidPlatform;

  @override
  State<MimoApp> createState() => _MimoAppState();
}

class _MimoAppState extends State<MimoApp> {
  static const _closeToTrayPrefKey = 'v3.closeToTray';
  static const _desktopSysProxyPrefKey = 'v3.desktop.sysproxy';
  static const _desktopPrivilegedPrefKey = 'v3.desktop.privileged';

  DaemonProcess? _daemon;
  AppController? _controller;
  DesktopShell? _desktopShell;
  Object? _error;
  bool _daemonReady = false;
  late final AppLifecycleListener _exit;
  final _links = LinkQueue();

  /// Saved routers; null until read (or when the file is unreadable, which
  /// then stays untouched).
  RemoteDevices? _devices;

  /// The router being controlled, with its own controller; null while this
  /// device is shown. It never has a host bridge or forced system proxy,
  /// and releasing it never sends the router a command.
  RemoteDevice? _remoteDevice;
  AppController? _remoteController;

  /// Theme, palette and home view; the defaults until read.
  UiPrefs _prefs = UiPrefs();

  /// Android: lifecycle, background sleep and the tiles' profile; null elsewhere.
  AndroidUiHost? _android;

  /// Android 12+: the wallpaper's accent, for [UiPrefs.dynamicColor].
  ({Color light, Color dark})? _accent;

  bool get _shouldUseDesktopShell =>
      widget.enableDesktopShell ??
      (DesktopShell.integrated && !widget.attachOnly);

  @override
  void initState() {
    super.initState();
    _applyLanguage();
    final android =
        widget.androidPlatform ??
        (widget.attachOnly ? AndroidPlatform.current : null);
    if (android != null) {
      _android = AndroidUiHost(android, _prefs);
      unawaited(_loadAccent(android));
    }
    _exit = AppLifecycleListener(
      onExitRequested: () async {
        await _release();
        return AppExitResponse.exit;
      },
      onStateChange: (state) {
        _android?.onLifecycle(state);
        if (_shouldUseDesktopShell) {
          if (state == AppLifecycleState.hidden) {
            desktopWindowHidden.value = true;
          } else if (state == AppLifecycleState.resumed ||
              state == AppLifecycleState.inactive) {
            desktopWindowHidden.value = false;
          }
          // Decoration rests while another window is in use; the pages and
          // their data stay live.
          ambientMotionEnabled.value = state == AppLifecycleState.resumed;
        }
      },
    );
    widget.args.forEach(_links.add);
    final links =
        widget.linkSource ??
        (MethodChannelLinkSource.supported
            ? const MethodChannelLinkSource()
            : null);
    unawaited(
      links
          ?.listen(
            onLink: _onLink,
            onActivate: () => unawaited(_desktopShell?.show()),
            onImport: _onIncomingImport,
          )
          .then((initial) {
            if (initial != null) _onLink(initial);
          }),
    );
    if (!widget.attachOnly && DesktopShell.integrated) {
      // macOS reads mimox:// from the app's Info.plist. Declaring clash://
      // there could take it from another client, so it is left out.
      final exe = Platform.resolvedExecutable;
      if (Platform.isWindows) {
        unawaited(const UrlSchemes().ensureRegistered(exe));
      } else if (Platform.isLinux) {
        unawaited(LinuxUrlSchemes().ensureRegistered(exe));
      }
    }
    unawaited(_connect());
    unawaited(_loadDevices());
    unawaited(_loadPrefs());
  }

  Future<void> _loadPrefs() async {
    final prefs = await UiPrefs.load();
    if (!mounted) {
      prefs.dispose();
      return;
    }
    final old = _prefs;
    setState(() => _prefs = prefs);
    _android?.prefs = prefs;
    _applyLanguage();
    WidgetsBinding.instance.addPostFrameCallback((_) => old.dispose());
  }

  Future<void> _loadAccent(AndroidPlatform android) async {
    try {
      final accent = await android.systemAccent();
      if (mounted && accent != null) setState(() => _accent = accent);
    } on Object {
      // No accent: the palette's own colours.
    }
  }

  Future<void> _loadDevices() async {
    try {
      final devices = await RemoteDevices.load(widget.dataDir);
      if (!mounted) return;
      devices.addListener(_onDevicesChanged);
      setState(() => _devices = devices);
    } on Object {
      // Remote control stays unavailable rather than overwrite the file.
    }
  }

  void _onDevicesChanged() {
    if (mounted) setState(() {});
  }

  /// Shows router [id], or this device for null. Selecting the current
  /// router again reconnects it (after it was paired anew).
  Future<void> _selectTarget(String? id, {bool reconnect = false}) async {
    final device = _devices?.byId(id);
    if (!reconnect && device?.id == _remoteDevice?.id) return;
    final previous = _remoteController;
    AppController? next;
    if (device != null) {
      next = AppController(
        widget.remoteApi?.call(device) ?? DaemonClient(device.endpoint),
        remote: true,
      );
    }
    setState(() {
      _remoteDevice = device;
      _remoteController = next;
    });
    // Disposed after the workbench let go of it.
    if (previous != null) {
      WidgetsBinding.instance.addPostFrameCallback(
        (_) => _closeRemote(previous),
      );
    }
    if (next == null || device == null) return;
    await next.start();
    final role = next.hello?.role;
    if (identical(_remoteController, next) && role != null) {
      try {
        await _devices?.updateRole(device.id, role);
      } on Object {
        // Only a label; the router enforces the role anyway.
      }
    }
  }

  /// Stops polling the router and closes the connection; the router keeps
  /// running whatever it was running.
  static void _closeRemote(AppController controller) {
    controller.dispose();
    controller.api.close();
  }

  Future<void> _addRemote(RemoteDevice device) async {
    final devices = _devices;
    if (devices == null) return;
    final saved = await devices.add(device);
    if (mounted) await _selectTarget(saved.id, reconnect: true);
  }

  Future<void> _removeRemote(String id) async {
    if (_remoteDevice?.id == id) await _selectTarget(null);
    await _devices?.remove(id);
  }

  /// The runner's channel outlives this state; drop links after dispose.
  void _onLink(String raw) {
    if (mounted) _links.add(raw);
  }

  void _onIncomingImport(IncomingImport payload) {
    if (mounted) _links.addImport(payload);
  }

  HostBridge? get _hostBridge =>
      widget.hostBridge ??
      (widget.attachOnly && Platform.isAndroid
          ? const MethodChannelHostBridge()
          : null);

  Future<void> _showDaemonReady() async {
    setState(() => _daemonReady = true);
    // A frame already in flight may still contain the launch message.
    // Give the updated frame a chance to reach the compositor as well.
    await WidgetsBinding.instance.endOfFrame;
    if (mounted) await WidgetsBinding.instance.endOfFrame;
  }

  Future<void> _connect() async {
    setState(() {
      _error = null;
      _daemonReady = false;
    });
    try {
      final bridge = _hostBridge;
      if (widget.attachOnly) {
        await bridge?.ensureControlPlane();
      }
      final daemon =
          await (widget.daemonLauncher?.call(widget.dataDir) ??
              (widget.attachOnly
                  ? DaemonProcess.attach(widget.dataDir)
                  : DaemonProcess.attachOrLaunch(widget.dataDir)));
      if (!mounted) {
        await daemon.shutdown();
        return;
      }
      if (defaultTargetPlatform == TargetPlatform.linux &&
          !widget.attachOnly &&
          !widget.startHidden) {
        // On software GL the first workbench frame can take much longer
        // than hello. Submit a light frame before queuing that work.
        await _showDaemonReady().timeout(
          const Duration(seconds: 1),
          onTimeout: () {}, // Minimized windows may receive no frames.
        );
      }
      final controller = AppController(
        daemon.client,
        hostBridge: bridge,
        revive: switch (bridge) {
          final bridge? => () async {
            await bridge.ensureControlPlane();
            return true;
          },
          null => widget.attachOnly ? null : daemon.revive,
        },
        captureIsVpn: widget.attachOnly && bridge != null,
      );
      try {
        final prefs = await SharedPreferences.getInstance();
        controller.setCloseToTray(prefs.getBool(_closeToTrayPrefKey) ?? true);
        if (!widget.attachOnly && bridge == null) {
          final savedSys = prefs.getBool(_desktopSysProxyPrefKey) ?? true;
          final savedPriv = prefs.getString(_desktopPrivilegedPrefKey) ?? 'off';
          controller.configureDesktopTakeover(
            initialCapture: savedSys,
            initialPrivileged: savedPriv,
            onCaptureChanged: (v) =>
                unawaited(prefs.setBool(_desktopSysProxyPrefKey, v)),
            onPrivilegedChanged: (v) =>
                unawaited(prefs.setString(_desktopPrivilegedPrefKey, v)),
          );
        }
      } catch (_) {}
      if (!mounted) {
        controller.dispose();
        await daemon.shutdown();
        return;
      }
      DesktopShell? shell;
      if (_shouldUseDesktopShell) {
        shell = widget.desktopShellFactory != null
            ? widget.desktopShellFactory!(controller, _release)
            : DesktopShell(controller: controller, onRelease: _release);
        try {
          await shell.init(startHidden: widget.startHidden);
        } on Object {
          // Release what this attempt started; otherwise Retry would only
          // attach to the daemon and never shut it down on exit.
          shell.dispose();
          controller.dispose();
          await daemon.shutdown();
          rethrow;
        }
      }
      if (!mounted) {
        shell?.dispose();
        controller.dispose();
        await daemon.shutdown();
        return;
      }
      setState(() {
        _daemon = daemon;
        _controller = controller;
        _desktopShell = shell;
      });
      _android?.controller = controller;
      await controller.start();
    } on Object catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _saveCloseToTray(bool value) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setBool(_closeToTrayPrefKey, value);
  }

  Future<void> _release() async {
    // A router is only let go of: no stop or shutdown is ever sent to it.
    final remote = _remoteController;
    _remoteController = null;
    _remoteDevice = null;
    if (remote != null) _closeRemote(remote);
    _desktopShell?.dispose();
    _desktopShell = null;
    _android?.controller = null;
    _controller?.dispose();
    _controller = null;
    await _daemon?.shutdown();
    _daemon = null;
  }

  @override
  void dispose() {
    _exit.dispose();
    _links.dispose();
    _devices?.removeListener(_onDevicesChanged);
    unawaited(_release());
    _android?.dispose();
    _prefs.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final controller = _controller;
    final devices = _devices;
    final targets = devices == null
        ? null
        : RemoteTargets(
            devices: devices.devices,
            current: _remoteDevice,
            onSelect: (id) => unawaited(_selectTarget(id)),
            onAdd: _addRemote,
            onRemove: _removeRemote,
            tester: widget.remoteTester ?? testRemote,
          );
    return ListenableBuilder(
      listenable: _prefs,
      builder: (context, _) => _app(controller, targets),
    );
  }

  /// The chosen language, else the system's.
  void _applyLanguage() {
    L10n.english = _prefs.englishFor(
      WidgetsBinding.instance.platformDispatcher.locale,
    );
  }

  Widget _app(AppController? controller, RemoteTargets? targets) {
    final prefs = _prefs;
    final shell = _desktopShell;
    _applyLanguage();
    return MaterialApp(
      // Every text is translated when built: a new language builds afresh.
      key: ValueKey('lang:${L10n.english}'),
      title: 'MimoX',
      debugShowCheckedModeBanner: false,
      // Earth: every page in the globe's space colours, so the pages behind
      // it match; the other homes follow the chosen theme.
      themeMode: prefs.space ? ThemeMode.dark : prefs.themeMode,
      // Dynamic colour swaps only the accent; without one (before Android
      // 12, or off) the palette's own stays.
      theme: buildMimoTheme(
        Brightness.light,
        palette: prefs.palette,
        accent: prefs.dynamicColor ? _accent?.light : null,
      ),
      darkTheme: buildMimoTheme(
        Brightness.dark,
        palette: prefs.palette,
        space: prefs.space,
        accent: prefs.dynamicColor ? _accent?.dark : null,
      ),
      // Desktop: MimoX's own title bar over the pages, while the shell has
      // hidden the system's.
      builder: (context, child) => ValueListenableBuilder<bool>(
        valueListenable: desktopWindowHidden,
        builder: (_, hidden, frame) =>
            TickerMode(enabled: !hidden, child: frame!),
        child: DesktopFrame(
          enabled: shell != null,
          onClose: () => shell?.requestClose(),
          child: shell != null && controller != null && DesktopShell.integrated
              ? CompactSwitch(
                  key: ObjectKey(_remoteController ?? controller),
                  compact: (_) =>
                      miniHome(_remoteController ?? controller, prefs),
                  child: child ?? const SizedBox.shrink(),
                )
              : child ?? const SizedBox.shrink(),
        ),
      ),
      home: controller != null
          ? LinkImporter(
              controller: controller,
              links: _links,
              onPair: targets == null
                  ? null
                  : (context, device) => pairRemote(context, device, targets),
              child: UpdateHost(
                key: ObjectKey(_remoteController ?? controller),
                controller: _remoteController ?? controller,
                quit: shell?.quit,
                child: HomeShell(
                  controller: _remoteController ?? controller,
                  showCloseToTray: !widget.attachOnly && DesktopShell.supported,
                  onCloseToTrayChanged: _saveCloseToTray,
                  remoteTargets: targets,
                  prefs: prefs,
                ),
              ),
            )
          : Scaffold(
              body: Center(
                child: _error == null
                    ? Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          const CircularProgressIndicator(),
                          const SizedBox(height: 16),
                          Text(
                            _daemonReady
                                ? tr('已连接守护进程，正在加载界面…')
                                : widget.attachOnly
                                ? tr('正在连接 MimoX 控制面...')
                                : defaultTargetPlatform == TargetPlatform.linux
                                ? tr('正在启动 MimoX…')
                                : tr('正在连接 MimoX 守护进程...'),
                          ),
                        ],
                      )
                    : _LaunchError(
                        title: widget.attachOnly
                            ? tr('MimoX 控制面尚未就绪')
                            : tr('无法启动 MimoX 守护进程'),
                        error: _error!,
                        onRetry: _connect,
                      ),
              ),
            ),
    );
  }
}

class _LaunchError extends StatelessWidget {
  const _LaunchError({
    required this.title,
    required this.error,
    required this.onRetry,
  });

  final String title;
  final Object error;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.all(24),
    child: Column(
      mainAxisSize: MainAxisSize.min,
      children: [
        Icon(Icons.error_outline, color: Theme.of(context).colorScheme.error),
        const SizedBox(height: 12),
        Text(title),
        const SizedBox(height: 8),
        SelectableText('$error', textAlign: TextAlign.center),
        const SizedBox(height: 16),
        FilledButton(onPressed: onRetry, child: Text(tr('重试'))),
      ],
    ),
  );
}
