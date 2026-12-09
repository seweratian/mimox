// V3 workbench: the app, a thin UI over mimoxd. On desktop it starts
// mimoxd when none is serving; on Android it attaches to the control plane
// the app's :core process serves.

import 'dart:async';
import 'dart:io' show Platform;
import 'dart:ui' show AppExitResponse;

import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_connections_page.dart';
import 'v3_controller.dart';
import 'v3_daemon_process.dart';
import 'v3_deep_link.dart';
import 'v3_desktop_shell.dart';
import 'v3_host_bridge.dart';
import 'v3_overview_page.dart';
import 'v3_profiles_page.dart';
import 'v3_proxies_page.dart';
import 'v3_remote_devices.dart';
import 'v3_remote_ui.dart';
import 'v3_settings_page.dart';
import 'v3_url_scheme.dart';
import 'v3_widgets.dart';

export 'v3_settings_page.dart'
    show V3LegacyCandidate, V3LegacyDetector, detectLegacyCandidates;

/// Connects to (or starts) mimoxd for [dataDir] and shows the workbench.
class V3DesktopApp extends StatefulWidget {
  const V3DesktopApp({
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
  });

  final String dataDir;

  /// Only attach to a control plane another process serves (Android, where
  /// an app cannot start one as a child process).
  final bool attachOnly;

  /// Optional platform bridge override (defaults to `MethodChannelV3HostBridge`
  /// when running in attach-only mode on Android; null on desktop).
  final V3HostBridge? hostBridge;

  /// Start minimized to the system tray (e.g. `--minimized` on Windows).
  final bool startHidden;

  /// Overrides whether [V3DesktopShell] is enabled. Defaults to true on
  /// Windows desktop outside `flutter test`.
  final bool? enableDesktopShell;

  /// Optional custom [V3DesktopShell] builder for testing.
  final V3DesktopShell Function(
    V3Controller controller,
    Future<void> Function() onRelease,
  )?
  desktopShellFactory;

  /// Command line; a `clash://` or `mimox://` argument opens its import
  /// preview (desktop cold start).
  final List<String> args;

  /// Deep links after start. Defaults to the runner's `mimox/app` channel
  /// on Android and Windows.
  final V3LinkSource? linkSource;

  /// The API of a saved router; defaults to its pinned [V3Client]. Tests
  /// supply an in-memory one.
  final V3Api Function(V3RemoteDevice device)? remoteApi;

  /// Checks a router from the pairing dialog; defaults to [testV3Remote].
  final V3RemoteTester? remoteTester;

  /// Attaches to or launches the daemon; defaults by [attachOnly]. Tests
  /// supply a fake process.
  final Future<V3DaemonProcess> Function(String dataDir)? daemonLauncher;

  @override
  State<V3DesktopApp> createState() => _V3DesktopAppState();
}

class _V3DesktopAppState extends State<V3DesktopApp> {
  static const _closeToTrayPrefKey = 'v3.closeToTray';

  V3DaemonProcess? _daemon;
  V3Controller? _controller;
  V3DesktopShell? _desktopShell;
  Object? _error;
  late final AppLifecycleListener _exit;
  final _links = V3LinkQueue();

  /// Saved routers; null until read (or when the file is unreadable, which
  /// then stays untouched).
  V3RemoteDevices? _devices;

  /// The router being controlled, with its own controller; null while this
  /// device is shown. It never has a host bridge or forced system proxy,
  /// and releasing it never sends the router a command.
  V3RemoteDevice? _remoteDevice;
  V3Controller? _remoteController;

  bool get _shouldUseDesktopShell =>
      widget.enableDesktopShell ??
      (V3DesktopShell.supported &&
          !widget.attachOnly &&
          !Platform.environment.containsKey('FLUTTER_TEST'));

  @override
  void initState() {
    super.initState();
    final locale = WidgetsBinding.instance.platformDispatcher.locale;
    L10n.english = locale.languageCode != 'zh';
    _exit = AppLifecycleListener(
      onExitRequested: () async {
        await _release();
        return AppExitResponse.exit;
      },
    );
    widget.args.forEach(_links.add);
    final links =
        widget.linkSource ??
        (MethodChannelV3LinkSource.supported
            ? const MethodChannelV3LinkSource()
            : null);
    unawaited(
      links
          ?.listen(
            onLink: _onLink,
            onActivate: () => unawaited(_desktopShell?.show()),
          )
          .then((initial) {
            if (initial != null) _onLink(initial);
          }),
    );
    if (!widget.attachOnly && V3UrlSchemes.supported) {
      unawaited(
        const V3UrlSchemes().ensureRegistered(Platform.resolvedExecutable),
      );
    }
    unawaited(_connect());
    unawaited(_loadDevices());
  }

  Future<void> _loadDevices() async {
    try {
      final devices = await V3RemoteDevices.load(widget.dataDir);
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
    V3Controller? next;
    if (device != null) {
      next = V3Controller(
        widget.remoteApi?.call(device) ?? V3Client(device.endpoint),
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
  static void _closeRemote(V3Controller controller) {
    controller.dispose();
    controller.api.close();
  }

  Future<void> _addRemote(V3RemoteDevice device) async {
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

  V3HostBridge? get _hostBridge =>
      widget.hostBridge ??
      (widget.attachOnly && Platform.isAndroid
          ? const MethodChannelV3HostBridge()
          : null);

  Future<void> _connect() async {
    setState(() => _error = null);
    try {
      final bridge = _hostBridge;
      if (widget.attachOnly) {
        await bridge?.ensureControlPlane();
      }
      final daemon =
          await (widget.daemonLauncher?.call(widget.dataDir) ??
              (widget.attachOnly
                  ? V3DaemonProcess.attach(widget.dataDir)
                  : V3DaemonProcess.attachOrLaunch(widget.dataDir)));
      final controller = V3Controller(
        daemon.client,
        hostBridge: bridge,
        forceSystemProxy: widget.attachOnly && bridge != null,
      );
      try {
        final prefs = await SharedPreferences.getInstance();
        controller.setCloseToTray(prefs.getBool(_closeToTrayPrefKey) ?? true);
      } catch (_) {}
      if (!mounted) {
        controller.dispose();
        await daemon.shutdown();
        return;
      }
      V3DesktopShell? shell;
      if (_shouldUseDesktopShell) {
        shell = widget.desktopShellFactory != null
            ? widget.desktopShellFactory!(controller, _release)
            : V3DesktopShell(controller: controller, onRelease: _release);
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
      await controller.start();
    } on Object catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _onCloseToTrayChanged(bool value) async {
    _controller?.setCloseToTray(value);
    try {
      final prefs = await SharedPreferences.getInstance();
      await prefs.setBool(_closeToTrayPrefKey, value);
    } catch (_) {}
  }

  Future<void> _release() async {
    // A router is only let go of: no stop or shutdown is ever sent to it.
    final remote = _remoteController;
    _remoteController = null;
    _remoteDevice = null;
    if (remote != null) _closeRemote(remote);
    _desktopShell?.dispose();
    _desktopShell = null;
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
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final controller = _controller;
    final devices = _devices;
    final targets = devices == null
        ? null
        : V3RemoteTargets(
            devices: devices.devices,
            current: _remoteDevice,
            onSelect: (id) => unawaited(_selectTarget(id)),
            onAdd: _addRemote,
            onRemove: _removeRemote,
            tester: widget.remoteTester ?? testV3Remote,
          );
    return MaterialApp(
      title: 'MimoX',
      debugShowCheckedModeBanner: false,
      theme: buildMimoTheme(Brightness.light),
      darkTheme: buildMimoTheme(Brightness.dark),
      home: controller != null
          ? V3LinkImporter(
              controller: controller,
              links: _links,
              onPair: targets == null
                  ? null
                  : (context, device) => pairV3Remote(context, device, targets),
              child: V3Workbench(
                controller: _remoteController ?? controller,
                showCloseToTray: !widget.attachOnly && V3DesktopShell.supported,
                onCloseToTrayChanged: _onCloseToTrayChanged,
                remoteTargets: targets,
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
                            widget.attachOnly
                                ? tr('正在连接 MimoX 控制面...')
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

/// The workbench pages around one [V3Controller].
class V3Workbench extends StatefulWidget {
  const V3Workbench({
    super.key,
    required this.controller,
    this.legacyDetector = detectLegacyCandidates,
    this.showCloseToTray = false,
    this.onCloseToTrayChanged,
    this.remoteTargets,
  });

  /// This device's controller, or a router's ([V3Controller.remote]).
  final V3Controller controller;
  final V3LegacyDetector legacyDetector;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  /// Saved routers. The target switcher appears only while there is one.
  final V3RemoteTargets? remoteTargets;

  @override
  State<V3Workbench> createState() => _V3WorkbenchState();
}

class _V3WorkbenchState extends State<V3Workbench> {
  static const _settingsPage = 4;

  var _page = 0;

  /// Probed once and shared by the overview banner and the settings card.
  late final Future<List<V3LegacyCandidate>> _legacy = _probeLegacy();
  var _legacyFound = false;
  var _legacyBannerDismissed = false;
  var _focusMigration = false;

  @override
  void initState() {
    super.initState();
    _syncTelemetry();
    unawaited(
      _legacy.then((found) {
        if (mounted && found.isNotEmpty) setState(() => _legacyFound = true);
      }),
    );
  }

  Future<List<V3LegacyCandidate>> _probeLegacy() async {
    try {
      return await widget.legacyDetector();
    } on Object {
      return const [];
    }
  }

  void _openMigration() {
    _selectPage(_settingsPage);
    _focusMigration = true;
  }

  @override
  void didUpdateWidget(covariant V3Workbench oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (!identical(oldWidget.controller, widget.controller)) {
      oldWidget.controller.setLiveTelemetry(traffic: false, connections: false);
      _syncTelemetry();
    }
  }

  @override
  void dispose() {
    widget.controller.setLiveTelemetry(traffic: false, connections: false);
    super.dispose();
  }

  void _syncTelemetry() {
    widget.controller.setLiveTelemetry(
      traffic: _page == 0,
      connections: _page == 0 || _page == 3,
    );
  }

  void _selectPage(int index) {
    if (_page == index) return;
    _focusMigration = false;
    setState(() => _page = index);
    _syncTelemetry();
  }

  @override
  Widget build(BuildContext context) {
    final destinations = [
      (Icons.dashboard_outlined, tr('总览'), const Key('v3-nav-overview')),
      (Icons.description_outlined, tr('配置'), const Key('v3-nav-profiles')),
      (Icons.hub_outlined, tr('策略组'), const Key('v3-nav-proxies')),
      (Icons.swap_vert, tr('连接'), const Key('v3-nav-connections')),
      (Icons.settings_outlined, tr('设置'), const Key('v3-nav-settings')),
    ];
    return ListenableBuilder(
      listenable: widget.controller,
      builder: (context, _) {
        final c = widget.controller;
        final targets = widget.remoteTargets;
        final switcher = targets != null && targets.devices.isNotEmpty
            ? V3TargetSwitcher(targets)
            : null;
        final remoteDevice = c.remote ? targets?.current : null;
        final page = switch (_page) {
          0 => V3OverviewPage(
            c,
            showLegacyBanner:
                !c.remote &&
                _legacyFound &&
                !_legacyBannerDismissed &&
                c.profiles.isEmpty,
            onMigrateLegacy: _openMigration,
            onDismissLegacy: () =>
                setState(() => _legacyBannerDismissed = true),
          ),
          1 => V3ProfilesPage(c),
          2 => V3ProxiesPage(c),
          3 => V3ConnectionsPage(c),
          _ => V3SettingsPage(
            c,
            legacyDetector: () => _legacy,
            showCloseToTray: widget.showCloseToTray,
            onCloseToTrayChanged: widget.onCloseToTrayChanged,
            focusMigration: _focusMigration,
            remoteTargets: targets,
          ),
        };
        final body = Column(
          children: [
            if (switcher != null)
              Align(
                alignment: Alignment.centerLeft,
                child: Padding(
                  padding: const EdgeInsets.symmetric(horizontal: 16),
                  child: switcher,
                ),
              ),
            if (remoteDevice != null)
              V3RemoteBanner(
                device: remoteDevice,
                role: c.hello?.role,
                onBack: () => targets!.onSelect(null),
              ),
            if (c.busy) const LinearProgressIndicator(minHeight: 2),
            if (c.lastError != null) V3ErrorBanner(c),
            Expanded(child: page),
          ],
        );
        return LayoutBuilder(
          builder: (context, box) {
            if (box.maxWidth >= 720) {
              return Scaffold(
                body: Row(
                  children: [
                    NavigationRail(
                      selectedIndex: _page,
                      labelType: NavigationRailLabelType.all,
                      onDestinationSelected: _selectPage,
                      destinations: [
                        for (final (icon, label, key) in destinations)
                          NavigationRailDestination(
                            icon: Icon(icon, key: key),
                            label: Text(label),
                          ),
                      ],
                    ),
                    const VerticalDivider(width: 1),
                    Expanded(child: body),
                  ],
                ),
              );
            }
            return Scaffold(
              body: SafeArea(child: body),
              bottomNavigationBar: NavigationBar(
                selectedIndex: _page,
                onDestinationSelected: _selectPage,
                destinations: [
                  for (final (icon, label, key) in destinations)
                    NavigationDestination(
                      key: key,
                      icon: Icon(icon),
                      label: label,
                    ),
                ],
              ),
            );
          },
        );
      },
    );
  }
}
