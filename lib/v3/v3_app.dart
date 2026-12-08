// V3 workbench: a thin UI over mimoxd, enabled with
// --dart-define=MIMOX_V3_DAEMON=true. It shares no state with the old path.
// On desktop it starts mimoxd when none is serving; on Android it attaches to
// the control plane the app's :core process serves.

import 'dart:async';
import 'dart:io' show Directory, File, Platform;
import 'dart:ui' show AppExitResponse;

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_daemon_process.dart';
import 'v3_desktop_shell.dart';
import 'v3_host_bridge.dart';

/// A detected legacy MimoX SQLite database candidate.
class V3LegacyCandidate {
  const V3LegacyCandidate({required this.dbPath, required this.legacyDataDir});

  final String dbPath;
  final String legacyDataDir;
}

typedef V3LegacyDetector = Future<List<V3LegacyCandidate>> Function();

/// Probes standard legacy SQLite locations without touching any files.
Future<List<V3LegacyCandidate>> detectLegacyCandidates() async {
  final found = <V3LegacyCandidate>[];
  final seen = <String>{};
  Directory? docs;
  Directory? support;
  try {
    docs = await getApplicationDocumentsDirectory();
  } catch (_) {}
  try {
    support = await getApplicationSupportDirectory();
  } catch (_) {}
  final dataDir = support?.path ?? docs?.path ?? '';
  final sep = Platform.pathSeparator;
  final paths = <String>[
    if (docs != null) '${docs.path}${sep}mimox.sqlite',
    if (support != null) '${support.path}${sep}mimox.sqlite',
    if (support != null) '${support.path}${sep}mimox.db',
  ];
  for (final p in paths) {
    if (!seen.add(p.toLowerCase())) continue;
    try {
      if (await File(p).exists()) {
        found.add(V3LegacyCandidate(dbPath: p, legacyDataDir: dataDir));
      }
    } catch (_) {}
  }
  return found;
}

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
    unawaited(_connect());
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
      final daemon = widget.attachOnly
          ? await V3DaemonProcess.attach(widget.dataDir)
          : await V3DaemonProcess.attachOrLaunch(widget.dataDir);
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
        await shell.init(startHidden: widget.startHidden);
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
    unawaited(_release());
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final controller = _controller;
    return MaterialApp(
      title: 'MimoX',
      debugShowCheckedModeBanner: false,
      theme: buildMimoTheme(Brightness.light),
      darkTheme: buildMimoTheme(Brightness.dark),
      home: controller != null
          ? V3Workbench(
              controller: controller,
              showCloseToTray: !widget.attachOnly && V3DesktopShell.supported,
              onCloseToTrayChanged: _onCloseToTrayChanged,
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
  });

  final V3Controller controller;
  final V3LegacyDetector legacyDetector;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  @override
  State<V3Workbench> createState() => _V3WorkbenchState();
}

class _V3WorkbenchState extends State<V3Workbench> {
  var _page = 0;

  @override
  void initState() {
    super.initState();
    _syncTelemetry();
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
        final page = switch (_page) {
          0 => _OverviewPage(c),
          1 => _ProfilesPage(c),
          2 => _ProxiesPage(c),
          3 => _ConnectionsPage(c),
          _ => _SettingsPage(
            c,
            legacyDetector: widget.legacyDetector,
            showCloseToTray: widget.showCloseToTray,
            onCloseToTrayChanged: widget.onCloseToTrayChanged,
          ),
        };
        final body = Column(
          children: [
            if (c.busy) const LinearProgressIndicator(minHeight: 2),
            if (c.lastError != null) _ErrorBanner(c),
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

class _ErrorBanner extends StatelessWidget {
  const _ErrorBanner(this.c);

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      color: scheme.errorContainer,
      child: ListTile(
        dense: true,
        leading: Icon(Icons.warning_amber, color: scheme.onErrorContainer),
        title: Text(
          c.lastError!,
          style: TextStyle(color: scheme.onErrorContainer),
          maxLines: 3,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: IconButton(
          tooltip: tr('刷新'),
          icon: const Icon(Icons.refresh),
          onPressed: c.refreshSession,
        ),
      ),
    );
  }
}

String _statusLabel(String status) => switch (status) {
  'Active' => tr('已连接'),
  'Degraded' => tr('部分可用'),
  'Recovering' => tr('处理中'),
  'Idle' => tr('未连接'),
  _ => status,
};

String _observedLabel(String observed) => switch (observed) {
  'on' => tr('开启'),
  'off' => tr('关闭'),
  'starting' => tr('启动中'),
  'stopping' => tr('停止中'),
  'unavailable' => tr('不支持'),
  _ => tr('未知'),
};

String _ownerLabel(String owner) => switch (owner) {
  'mimox' => 'MimoX',
  'external' => tr('其他程序'),
  'mixed' => tr('混合（冲突）'),
  'none' => tr('无'),
  _ => tr('无法确认'),
};

String _formatBytes(int bytes) {
  if (bytes < 0) bytes = 0;
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }
  return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GB';
}

String _formatRate(int bytesPerSec) => '${_formatBytes(bytesPerSec)}/s';

class _Section extends StatelessWidget {
  const _Section({required this.title, required this.children});

  final String title;
  final List<Widget> children;

  @override
  Widget build(BuildContext context) => Card(
    margin: const EdgeInsets.only(bottom: 12),
    child: Padding(
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(title, style: Theme.of(context).textTheme.titleMedium),
          const SizedBox(height: 8),
          ...children,
        ],
      ),
    ),
  );
}

// ---------------------------------------------------------------- overview

class _OverviewPage extends StatelessWidget {
  const _OverviewPage(this.c);

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final s = c.sessionSnapshot;
    if (s == null) return Center(child: Text(tr('正在读取会话...')));
    final active = s.active;
    final proxy = s.systemProxy;
    final privileged = s.privileged;
    final privCaps = c.capabilities.privileged;
    final supported = c.capabilities.systemProxySupported;
    final profile = c.profiles.where((p) => p.id == active?.profileId);
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        _Section(
          title: tr('连接'),
          children: [
            Text(
              _statusLabel(s.status),
              key: const Key('v3-status'),
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            if (active != null) ...[
              const SizedBox(height: 4),
              Text(
                tr('配置：{0}', [
                  profile.isEmpty ? active.profileId : profile.first.name,
                ]),
              ),
              Text(tr('本机代理：127.0.0.1:{0}', [active.mixedPort])),
              if (c.trafficSnapshot != null || c.connectionsSnapshot != null)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Wrap(
                    key: const Key('v3-overview-traffic'),
                    spacing: 16,
                    runSpacing: 4,
                    children: [
                      Text(
                        tr('速率：↑ {0}  ↓ {1}', [
                          _formatRate(c.trafficSnapshot?.upBytes ?? 0),
                          _formatRate(c.trafficSnapshot?.downBytes ?? 0),
                        ]),
                      ),
                      Text(
                        tr('累计流量：↑ {0}  ↓ {1}', [
                          _formatBytes(
                            c.connectionsSnapshot?.uploadTotalBytes ?? 0,
                          ),
                          _formatBytes(
                            c.connectionsSnapshot?.downloadTotalBytes ?? 0,
                          ),
                        ]),
                      ),
                    ],
                  ),
                ),
            ],
            if (s.fault != null) ...[
              const SizedBox(height: 4),
              Text(
                '${s.fault!.code}: ${s.fault!.message}',
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ],
            const SizedBox(height: 12),
            _ConnectControls(c),
          ],
        ),
        if (s.pendingApply)
          Card(
            margin: const EdgeInsets.only(bottom: 12),
            child: ListTile(
              leading: const Icon(Icons.system_update_alt),
              title: Text(tr('订阅已更新，应用后生效')),
              trailing: FilledButton.tonal(
                onPressed: c.busy ? null : c.applyPending,
                child: Text(tr('立即应用')),
              ),
            ),
          ),
        Wrap(
          spacing: 12,
          runSpacing: 12,
          children: [
            _ResourceCard(title: tr('内核'), resource: s.core),
            _ResourceCard(
              key: const Key('v3-sysproxy-card'),
              title: tr('系统代理'),
              resource: proxy,
            ),
            if (privileged != null)
              _ResourceCard(
                key: const Key('v3-privileged-card'),
                title: tr('特权流量接管'),
                resource: privileged,
              ),
          ],
        ),
        const SizedBox(height: 12),
        if (privCaps != null)
          _PrivilegedSection(
            key: const Key('v3-privileged-section'),
            controller: c,
            caps: privCaps,
            resource: privileged,
            active: active != null,
          ),
        _Section(
          title: tr('系统代理'),
          children: [
            SwitchListTile(
              key: const Key('v3-sysproxy-switch'),
              contentPadding: EdgeInsets.zero,
              title: Text(tr('设置为系统代理')),
              subtitle: Text(
                c.forceSystemProxy
                    ? tr('Android VPN 模式下自动接管系统流量')
                    : supported
                    ? tr('连接后让浏览器等程序经由 MimoX')
                    : tr('这个平台暂不支持由 MimoX 设置系统代理'),
              ),
              value: proxy.requested,
              onChanged:
                  c.forceSystemProxy || !supported || active == null || c.busy
                  ? null
                  : c.setSystemProxy,
            ),
            if (proxy.needsRepair || s.fault?.code == 'ExternalConflict') ...[
              const SizedBox(height: 8),
              Text(tr('另一个程序修改了系统代理，MimoX 没有覆盖它。请选择如何处理：')),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  FilledButton(
                    key: const Key('v3-repair-restore'),
                    onPressed: c.busy
                        ? null
                        : () => c.repairSystemProxy(restore: true),
                    child: Text(tr('恢复原代理')),
                  ),
                  OutlinedButton(
                    key: const Key('v3-repair-keep'),
                    onPressed: c.busy
                        ? null
                        : () => c.repairSystemProxy(restore: false),
                    child: Text(tr('保留当前')),
                  ),
                ],
              ),
            ],
          ],
        ),
      ],
    );
  }
}

class _PrivilegedSection extends StatelessWidget {
  const _PrivilegedSection({
    super.key,
    required this.controller,
    required this.caps,
    required this.resource,
    required this.active,
  });

  final V3Controller controller;
  final V3PrivilegedCapabilities caps;
  final V3Resource? resource;
  final bool active;

  String _currentMode() {
    final r = resource;
    if (r == null || r.observed != 'on') return 'off';
    final target = r.target;
    if (target.startsWith('tun_only:') || target == 'tun_only') {
      return 'tun_only';
    }
    if (target.startsWith('tun:') || target == 'tun') return 'tun';
    if (target.startsWith('proxify:') || target == 'proxify') return 'proxify';
    return 'off';
  }

  String _reasonHint(String code) => switch (code) {
    'ServiceNotInstalled' => tr('未安装或未运行 mimox-svc 特权服务'),
    'AccessDenied' => tr('无权访问 mimox-svc 管道（请以安装服务的账户运行）'),
    'ProtocolMismatch' => tr('mimox-svc 协议版本不兼容，请更新服务'),
    'DriverUnavailable' => tr('未检测到 Windows Packet Filter (NDIS) 驱动'),
    _ => code,
  };

  @override
  Widget build(BuildContext context) {
    final current = _currentMode();
    final scheme = Theme.of(context).colorScheme;
    final canTun = caps.serviceAvailable && caps.tunSupported && active;
    final canProxify =
        caps.serviceAvailable &&
        caps.proxifierSupported &&
        caps.ndisAvailable &&
        active;
    final canOff = active || current != 'off';
    final modes = [
      ('off', tr('关闭'), canOff),
      ('tun', tr('全局 TUN'), canTun),
      ('tun_only', tr('仅规则进程 TUN'), canTun),
      ('proxify', tr('进程代理 (NDIS)'), canProxify),
    ];
    return _Section(
      title: tr('特权流量接管（TUN / 进程代理）'),
      children: [
        Text(
          caps.serviceAvailable
              ? tr('服务状态：已连接（协议 v{0}）', [
                  caps.serviceVersion.isEmpty ? '?' : caps.serviceVersion,
                ])
              : tr('服务状态：不可用（{0}）', [_reasonHint(caps.reason)]),
        ),
        if (caps.serviceAvailable)
          Text(
            caps.ndisAvailable
                ? tr('NDIS 驱动：已就绪')
                : tr('NDIS 驱动：未检测到（进程代理不可用）'),
          ),
        if (caps.reason.isNotEmpty && caps.serviceAvailable)
          Text(_reasonHint(caps.reason), style: TextStyle(color: scheme.error)),
        if (resource?.reason != null &&
            resource!.reason!.code != caps.reason) ...[
          const SizedBox(height: 4),
          Text(
            '${resource!.reason!.code}: ${resource!.reason!.message}',
            style: TextStyle(color: scheme.error),
          ),
        ],
        const SizedBox(height: 8),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            for (final (mode, label, enabled) in modes)
              ChoiceChip(
                key: Key('v3-priv-$mode'),
                label: Text(label),
                selected: current == mode,
                onSelected: enabled && !controller.busy && mode != current
                    ? (_) => controller.setPrivilegedMode(mode)
                    : null,
              ),
          ],
        ),
        if (!active && caps.serviceAvailable) ...[
          const SizedBox(height: 6),
          Text(tr('连接后再切换特权模式'), style: Theme.of(context).textTheme.bodySmall),
        ],
      ],
    );
  }
}

class _ConnectControls extends StatefulWidget {
  const _ConnectControls(this.c);

  final V3Controller c;

  @override
  State<_ConnectControls> createState() => _ConnectControlsState();
}

class _ConnectControlsState extends State<_ConnectControls> {
  bool _withProxy = false;

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.sessionSnapshot!;
    final live = s.active != null;
    final target = c.selectedProfileId;
    final supported = c.capabilities.systemProxySupported;
    return Wrap(
      spacing: 12,
      runSpacing: 8,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: [
        if (c.profiles.isEmpty)
          Text(tr('先在“配置”页导入订阅或文件'))
        else
          DropdownButton<String>(
            value: target,
            onChanged: c.busy ? null : (id) => c.selectProfile(id!),
            items: [
              for (final p in c.profiles)
                DropdownMenuItem(value: p.id, child: Text(p.name)),
            ],
          ),
        if (!live && supported && !c.forceSystemProxy)
          FilterChip(
            label: Text(tr('同时设为系统代理')),
            selected: _withProxy,
            onSelected: (v) => setState(() => _withProxy = v),
          ),
        FilledButton.icon(
          key: const Key('v3-connect'),
          icon: Icon(live ? Icons.swap_horiz : Icons.power_settings_new),
          label: Text(live ? tr('切换') : tr('连接')),
          onPressed: target == null || c.busy
              ? null
              : () => c.connect(
                  target,
                  systemProxy: c.forceSystemProxy
                      ? true
                      : (!live && _withProxy ? true : null),
                ),
        ),
        if (live || s.status != 'Idle')
          OutlinedButton.icon(
            key: const Key('v3-disconnect'),
            icon: const Icon(Icons.stop_circle_outlined),
            label: Text(tr('断开')),
            onPressed: c.busy ? null : c.disconnect,
          ),
      ],
    );
  }
}

class _ResourceCard extends StatelessWidget {
  const _ResourceCard({super.key, required this.title, required this.resource});

  final String title;
  final V3Resource resource;

  @override
  Widget build(BuildContext context) {
    final r = resource;
    final scheme = Theme.of(context).colorScheme;
    final ok = r.observed == 'on' && r.owner == 'mimox' && r.reason == null;
    return ConstrainedBox(
      constraints: const BoxConstraints(minWidth: 240, maxWidth: 360),
      child: Card(
        margin: EdgeInsets.zero,
        child: Padding(
          padding: const EdgeInsets.all(16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Icon(
                    ok ? Icons.check_circle : Icons.circle_outlined,
                    size: 18,
                    color: ok ? scheme.primary : scheme.onSurfaceVariant,
                  ),
                  const SizedBox(width: 8),
                  Text(title, style: Theme.of(context).textTheme.titleSmall),
                ],
              ),
              const SizedBox(height: 8),
              Text(tr('状态：{0}', [_observedLabel(r.observed)])),
              Text(tr('归属：{0}', [_ownerLabel(r.owner)])),
              if (r.target.isNotEmpty) Text(tr('指向：{0}', [r.target])),
              if (r.reason != null)
                Text(
                  '${r.reason!.code}: ${r.reason!.message}',
                  style: TextStyle(color: scheme.error),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

// ---------------------------------------------------------------- profiles

class _ProfilesPage extends StatefulWidget {
  const _ProfilesPage(this.c);

  final V3Controller c;

  @override
  State<_ProfilesPage> createState() => _ProfilesPageState();
}

class _ProfilesPageState extends State<_ProfilesPage> {
  final _url = TextEditingController();

  @override
  void dispose() {
    _url.dispose();
    super.dispose();
  }

  Future<void> _importUrl() async {
    final url = _url.text.trim();
    if (url.isEmpty) return;
    await widget.c.importUrl(url);
    if (mounted && widget.c.lastError == null) _url.clear();
  }

  Future<void> _importFile() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择 Clash YAML 文件'));
    if (file == null) return;
    final bytes = await file.readAsBytes();
    if (!mounted) return;
    await widget.c.importFile(bytes, name: file.name);
  }

  Future<void> _delete(V3Profile p) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('删除配置')),
        content: Text(tr('删除“{0}”？', [p.name])),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('删除')),
          ),
        ],
      ),
    );
    if (ok == true && mounted) await widget.c.deleteProfile(p.id);
  }

  Future<void> _editOverride({
    required String profileId,
    V3Override? existing,
  }) async {
    final result = await showDialog<_OverrideDraft>(
      context: context,
      builder: (_) => _OverrideEditorDialog(existing: existing),
    );
    if (result == null || !mounted || result.name.isEmpty) return;
    await widget.c.upsertOverride(
      id: existing?.id,
      profileId: existing == null ? profileId : existing.profileId,
      name: result.name,
      kind: result.kind,
      content: existing != null && result.content.isEmpty
          ? null
          : result.content,
      enabled: result.enabled,
      priority: result.priority,
    );
  }

  List<DropdownMenuItem<String?>> _ruleSourceItems(
    V3Controller c,
    V3ProfileDetail detail,
  ) {
    final items = <DropdownMenuItem<String?>>[
      DropdownMenuItem(value: null, child: Text(tr('使用配置自身规则'))),
      DropdownMenuItem(
        value: 'template:bypass_cn',
        child: Text(tr('内置模板：绕过中国大陆')),
      ),
      DropdownMenuItem(value: 'template:global', child: Text(tr('内置模板：全局代理'))),
      for (final other in c.profiles)
        if (other.id != detail.profile.id)
          DropdownMenuItem(
            value: 'borrow:${other.id}',
            child: Text(tr('借用：{0}', [other.name])),
          ),
    ];
    final current = detail.ruleSource;
    if (current != null && !items.any((e) => e.value == current)) {
      items.add(DropdownMenuItem(value: current, child: Text(current)));
    }
    return items;
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final detail = c.selectedProfileDetail;
    final preview = c.preview;
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        _Section(
          title: tr('导入'),
          children: [
            TextField(
              controller: _url,
              decoration: InputDecoration(
                labelText: tr('订阅链接'),
                hintText: 'https://',
              ),
              onSubmitted: (_) => _importUrl(),
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                FilledButton(
                  onPressed: c.busy ? null : _importUrl,
                  child: Text(tr('导入订阅')),
                ),
                OutlinedButton(
                  onPressed: c.busy ? null : _importFile,
                  child: Text(tr('导入本地文件')),
                ),
              ],
            ),
          ],
        ),
        _Section(
          title: tr('配置列表'),
          children: [
            if (c.profiles.isEmpty) Text(tr('还没有配置')),
            for (final p in c.profiles)
              ListTile(
                contentPadding: EdgeInsets.zero,
                selected: p.id == c.selectedProfileId,
                title: Text(p.name),
                subtitle: Text(
                  p.kind == 'subscription' ? tr('订阅') : tr('本地文件'),
                ),
                onTap: c.busy ? null : () => c.selectProfile(p.id),
                trailing: Wrap(
                  children: [
                    if (p.kind == 'subscription')
                      IconButton(
                        tooltip: tr('更新订阅'),
                        icon: const Icon(Icons.refresh),
                        onPressed: c.busy ? null : () => c.refreshProfile(p.id),
                      ),
                    IconButton(
                      tooltip: tr('删除'),
                      icon: const Icon(Icons.delete_outline),
                      onPressed: c.busy ? null : () => _delete(p),
                    ),
                  ],
                ),
              ),
          ],
        ),
        if (detail != null)
          _Section(
            title: detail.profile.name,
            children: [
              if (detail.urlOrigin.isNotEmpty)
                Text(tr('来源：{0}', [detail.urlOrigin])),
              Text(
                tr('节点 {0} 个，策略组 {1} 个', [
                  detail.nodes.length,
                  detail.groups.length,
                ]),
              ),
              if (detail.lastError.isNotEmpty)
                Text(
                  tr('上次更新失败：{0}', [detail.lastError]),
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              const SizedBox(height: 8),
              OutlinedButton(
                onPressed: c.busy ? null : c.previewSelected,
                child: Text(tr('预览编译')),
              ),
              if (preview != null &&
                  preview.profileId == detail.profile.id) ...[
                const SizedBox(height: 8),
                SelectableText(tr('计划：{0}', [preview.planId])),
                Text(
                  tr('{0} 个节点，{1} 个策略组，{2} 条规则', [
                    preview.nodeCount,
                    preview.groups.length,
                    preview.ruleCount,
                  ]),
                ),
                if (preview.xrayRequired) Text(tr('需要 Xray 引擎')),
              ],
              const Divider(height: 24),
              Row(
                children: [
                  Text(tr('规则来源')),
                  const SizedBox(width: 12),
                  Expanded(
                    child: DropdownButton<String?>(
                      key: const Key('v3-rule-source-dropdown'),
                      isExpanded: true,
                      value: detail.ruleSource,
                      onChanged: c.busy
                          ? null
                          : (v) => c.setProfileRuleSource(detail.profile.id, v),
                      items: _ruleSourceItems(c, detail),
                    ),
                  ),
                ],
              ),
              if (detail.borrow.isNotEmpty) ...[
                const SizedBox(height: 8),
                Text(
                  tr('借用组映射'),
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                for (final b in detail.borrow)
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: Text('${b.group} · ${b.mode}'),
                    trailing: IconButton(
                      tooltip: tr('重置借用映射'),
                      icon: const Icon(Icons.undo),
                      onPressed: c.busy
                          ? null
                          : () => c.setBorrow(
                              profileId: detail.profile.id,
                              group: b.group,
                              remove: true,
                            ),
                    ),
                  ),
              ],
              const Divider(height: 24),
              Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('覆写（{0}）', [detail.overrides.length]),
                      style: Theme.of(context).textTheme.titleSmall,
                    ),
                  ),
                  FilledButton.tonalIcon(
                    key: const Key('v3-override-add'),
                    icon: const Icon(Icons.add, size: 18),
                    label: Text(tr('新增覆写')),
                    onPressed: c.busy
                        ? null
                        : () => _editOverride(profileId: detail.profile.id),
                  ),
                ],
              ),
              if (detail.overrides.isEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    tr('暂无覆写'),
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ),
              for (final o in detail.overrides)
                ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  title: Text(o.name),
                  subtitle: Text('${o.kind} · ${o.scope} · #${o.priority}'),
                  trailing: Wrap(
                    crossAxisAlignment: WrapCrossAlignment.center,
                    children: [
                      Switch(
                        key: Key('v3-override-toggle-${o.id}'),
                        value: o.enabled,
                        onChanged: c.busy
                            ? null
                            : (v) => c.upsertOverride(
                                id: o.id,
                                profileId: o.profileId,
                                name: o.name,
                                kind: o.kind,
                                enabled: v,
                                priority: o.priority,
                              ),
                      ),
                      IconButton(
                        key: Key('v3-override-edit-${o.id}'),
                        tooltip: tr('编辑覆写'),
                        icon: const Icon(Icons.edit_outlined),
                        onPressed: c.busy
                            ? null
                            : () => _editOverride(
                                profileId: detail.profile.id,
                                existing: o,
                              ),
                      ),
                      IconButton(
                        key: Key('v3-override-delete-${o.id}'),
                        tooltip: tr('删除覆写'),
                        icon: const Icon(Icons.delete_outline),
                        onPressed: c.busy ? null : () => c.deleteOverride(o.id),
                      ),
                    ],
                  ),
                ),
              if (detail.nodes.isNotEmpty) ...[
                const Divider(height: 24),
                Text(
                  tr('节点列表（{0}）', [detail.nodes.length]),
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                for (final n in detail.nodes)
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: Text(
                      n.name,
                      style: n.hidden
                          ? TextStyle(
                              color: Theme.of(context)
                                  .colorScheme
                                  .onSurfaceVariant,
                              decoration: TextDecoration.lineThrough,
                            )
                          : null,
                    ),
                    subtitle: Text(
                      '${n.type} · ${n.engine}${n.remark != null && n.remark!.isNotEmpty ? ' · ${n.remark}' : ''}',
                    ),
                    trailing: Wrap(
                      children: [
                        IconButton(
                          key: Key('v3-node-fav-${n.id}'),
                          tooltip: n.favorite ? tr('取消收藏') : tr('收藏节点'),
                          icon: Icon(
                            n.favorite ? Icons.star : Icons.star_border,
                          ),
                          onPressed: c.busy
                              ? null
                              : () => c.updateNode(n.id, favorite: !n.favorite),
                        ),
                        IconButton(
                          key: Key('v3-node-hide-${n.id}'),
                          tooltip: n.hidden ? tr('显示节点') : tr('隐藏节点'),
                          icon: Icon(
                            n.hidden
                                ? Icons.visibility_off_outlined
                                : Icons.visibility_outlined,
                          ),
                          onPressed: c.busy
                              ? null
                              : () => c.updateNode(n.id, hidden: !n.hidden),
                        ),
                      ],
                    ),
                  ),
              ],
            ],
          ),
      ],
    );
  }
}

// ---------------------------------------------------------------- proxies

class _OverrideDraft {
  const _OverrideDraft({
    required this.name,
    required this.kind,
    required this.content,
    required this.enabled,
    required this.priority,
  });

  final String name;
  final String kind;
  final String content;
  final bool enabled;
  final int priority;
}

class _OverrideEditorDialog extends StatefulWidget {
  const _OverrideEditorDialog({this.existing});

  final V3Override? existing;

  @override
  State<_OverrideEditorDialog> createState() => _OverrideEditorDialogState();
}

class _OverrideEditorDialogState extends State<_OverrideEditorDialog> {
  late final TextEditingController _name;
  late final TextEditingController _content;
  late final TextEditingController _priority;
  late String _kind;
  late bool _enabled;

  @override
  void initState() {
    super.initState();
    _name = TextEditingController(text: widget.existing?.name ?? '');
    _content = TextEditingController();
    _priority = TextEditingController(
      text: '${widget.existing?.priority ?? 0}',
    );
    _kind = widget.existing?.kind ?? 'yaml_merge';
    _enabled = widget.existing?.enabled ?? true;
  }

  @override
  void dispose() {
    _name.dispose();
    _content.dispose();
    _priority.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final existing = widget.existing;
    return AlertDialog(
      title: Text(existing == null ? tr('新增覆写') : tr('编辑覆写')),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('v3-override-name-field'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('名称')),
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Text(tr('类型')),
                  const SizedBox(width: 12),
                  DropdownButton<String>(
                    value:
                        const ['yaml_merge', 'script', 'visual'].contains(_kind)
                        ? _kind
                        : 'yaml_merge',
                    onChanged: (v) => setState(() => _kind = v ?? 'yaml_merge'),
                    items: [
                      DropdownMenuItem(
                        value: 'yaml_merge',
                        child: Text(tr('YAML 合并')),
                      ),
                      DropdownMenuItem(value: 'script', child: Text(tr('脚本'))),
                      DropdownMenuItem(value: 'visual', child: Text(tr('可视化'))),
                    ],
                  ),
                  const SizedBox(width: 16),
                  Expanded(
                    child: TextField(
                      controller: _priority,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: tr('优先级')),
                    ),
                  ),
                ],
              ),
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text(tr('启用')),
                value: _enabled,
                onChanged: (v) => setState(() => _enabled = v),
              ),
              TextField(
                key: const Key('v3-override-content-field'),
                controller: _content,
                maxLines: 6,
                decoration: InputDecoration(
                  labelText: existing == null
                      ? tr('覆写内容（YAML / 脚本）')
                      : tr('新内容（留空则保留原内容）'),
                  alignLabelWithHint: true,
                ),
              ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-override-save'),
          onPressed: () => Navigator.pop(
            context,
            _OverrideDraft(
              name: _name.text.trim(),
              kind: _kind,
              content: _content.text,
              enabled: _enabled,
              priority: int.tryParse(_priority.text.trim()) ?? 0,
            ),
          ),
          child: Text(tr('保存')),
        ),
      ],
    );
  }
}

class _ProxiesPage extends StatelessWidget {
  const _ProxiesPage(this.c);

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    if (!(c.sessionSnapshot?.serving ?? false)) {
      return Center(child: Text(tr('连接后才能查看策略组')));
    }
    if (c.proxyGroups.isEmpty) return Center(child: Text(tr('没有策略组')));
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        for (final g in c.proxyGroups)
          _Section(
            title: g.name,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('{0} · 当前：{1}', [g.type, g.current]),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                  TextButton.icon(
                    icon: const Icon(Icons.speed, size: 18),
                    label: Text(tr('测速')),
                    onPressed: () => c.testGroup(g),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final name in g.options)
                    ChoiceChip(
                      key: Key('v3-proxy-${g.name}-$name'),
                      selected: name == g.current,
                      label: Text(_optionLabel(name)),
                      onSelected: g.selectable && !c.busy && name != g.current
                          ? (_) => c.selectProxy(g.name, name)
                          : null,
                    ),
                ],
              ),
            ],
          ),
      ],
    );
  }

  String _optionLabel(String name) {
    if (c.testing.contains(name)) return '$name · …';
    if (!c.delays.containsKey(name)) return name;
    final ms = c.delays[name];
    return ms == null ? '$name · ${tr('超时')}' : '$name · $ms ms';
  }
}

// ---------------------------------------------------------------- connections

class _ConnectionsPage extends StatefulWidget {
  const _ConnectionsPage(this.c);

  final V3Controller c;

  @override
  State<_ConnectionsPage> createState() => _ConnectionsPageState();
}

class _ConnectionsPageState extends State<_ConnectionsPage> {
  final _search = TextEditingController();
  var _query = '';

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    if (!c.serving) {
      return Center(child: Text(tr('连接后才能查看实时连接')));
    }
    final snap = c.connectionsSnapshot;
    final all = snap?.connections ?? const <V3Connection>[];
    final q = _query.trim().toLowerCase();
    final filtered = q.isEmpty
        ? all
        : all.where((conn) {
            return conn.host.toLowerCase().contains(q) ||
                conn.destinationIP.toLowerCase().contains(q) ||
                conn.rule.toLowerCase().contains(q) ||
                conn.rulePayload.toLowerCase().contains(q) ||
                conn.chains.any((ch) => ch.toLowerCase().contains(q)) ||
                conn.processPath.toLowerCase().contains(q);
          }).toList();
    return Column(
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 16, 16, 8),
          child: Wrap(
            spacing: 8,
            runSpacing: 8,
            crossAxisAlignment: WrapCrossAlignment.center,
            children: [
              ConstrainedBox(
                constraints: const BoxConstraints(minWidth: 200, maxWidth: 360),
                child: TextField(
                  key: const Key('v3-conn-search'),
                  controller: _search,
                  decoration: InputDecoration(
                    prefixIcon: const Icon(Icons.search),
                    hintText: tr('按域名、规则或链路搜索'),
                    isDense: true,
                  ),
                  onChanged: (v) => setState(() => _query = v),
                ),
              ),
              IconButton(
                key: const Key('v3-conn-refresh'),
                tooltip: tr('刷新'),
                icon: const Icon(Icons.refresh),
                onPressed: c.busy ? null : c.refreshConnections,
              ),
              OutlinedButton.icon(
                key: const Key('v3-conn-close-all'),
                icon: const Icon(Icons.close_fullscreen, size: 18),
                label: Text(tr('全部断开')),
                onPressed: c.busy || all.isEmpty ? null : c.closeAllConnections,
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          child: Align(
            alignment: Alignment.centerLeft,
            child: Text(
              tr('活跃连接 {0} · 累计 ↑ {1} · ↓ {2}', [
                filtered.length,
                _formatBytes(snap?.uploadTotalBytes ?? 0),
                _formatBytes(snap?.downloadTotalBytes ?? 0),
              ]),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ),
        ),
        Expanded(
          child: filtered.isEmpty
              ? Center(child: Text(tr('暂无匹配连接')))
              : ListView.separated(
                  padding: const EdgeInsets.all(16),
                  itemCount: filtered.length,
                  separatorBuilder: (_, _) => const Divider(height: 1),
                  itemBuilder: (context, index) {
                    final conn = filtered[index];
                    final ruleText = conn.rulePayload.isEmpty
                        ? conn.rule
                        : '${conn.rule}(${conn.rulePayload})';
                    final chainText = conn.chains.join(' → ');
                    return ListTile(
                      contentPadding: EdgeInsets.zero,
                      title: Text(
                        conn.targetLabel.isEmpty ? conn.id : conn.targetLabel,
                        overflow: TextOverflow.ellipsis,
                      ),
                      subtitle: Text(
                        '${conn.network.toUpperCase()} · $ruleText · $chainText\n↑ ${_formatBytes(conn.uploadBytes)}  ↓ ${_formatBytes(conn.downloadBytes)}',
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                      ),
                      trailing: IconButton(
                        key: Key('v3-conn-close-${conn.id}'),
                        tooltip: tr('断开连接'),
                        icon: const Icon(Icons.close),
                        onPressed: c.busy
                            ? null
                            : () => c.closeConnection(conn.id),
                      ),
                    );
                  },
                ),
        ),
      ],
    );
  }
}

// ---------------------------------------------------------------- settings

class _SettingsPage extends StatefulWidget {
  const _SettingsPage(
    this.c, {
    required this.legacyDetector,
    required this.showCloseToTray,
    this.onCloseToTrayChanged,
  });

  final V3Controller c;
  final V3LegacyDetector legacyDetector;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  @override
  State<_SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<_SettingsPage> {
  final _port = TextEditingController();
  final _pass = TextEditingController();
  final _legacyPath = TextEditingController();
  String? _legacyDataDir;
  List<V3LegacyCandidate> _legacyCandidates = const [];
  var _detectingLegacy = false;
  Map<String, dynamic>? _shown;

  @override
  void initState() {
    super.initState();
    unawaited(_detectLegacy());
  }

  @override
  void dispose() {
    _port.dispose();
    _pass.dispose();
    _legacyPath.dispose();
    super.dispose();
  }

  Future<void> _detectLegacy() async {
    setState(() => _detectingLegacy = true);
    try {
      final found = await widget.legacyDetector();
      if (!mounted) return;
      setState(() {
        _legacyCandidates = found;
        if (_legacyPath.text.isEmpty && found.isNotEmpty) {
          _legacyPath.text = found.first.dbPath;
          _legacyDataDir = found.first.legacyDataDir;
        }
      });
    } finally {
      if (mounted) setState(() => _detectingLegacy = false);
    }
  }

  Future<void> _pickLegacyFile() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择旧版数据库文件'));
    if (file == null || file.path == null || !mounted) return;
    setState(() {
      _legacyPath.text = file.path!;
      _legacyDataDir = null;
    });
  }

  Future<void> _migrateLegacy() async {
    final dbPath = _legacyPath.text.trim();
    if (dbPath.isEmpty) {
      _show(tr('请先选择或填写旧版数据库路径'));
      return;
    }
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('从旧版 MimoX 迁移')),
        content: Text(tr('将只读导入旧版配置、节点、规则与覆写到 V3（不会修改或删除旧版文件）。继续？')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            key: const Key('v3-legacy-confirm'),
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('开始只读迁移')),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    final res = await widget.c.migrateLegacy(
      dbPath: dbPath,
      legacyDataDir: _legacyDataDir,
    );
    if (res != null && mounted) {
      _show(
        tr('已迁移 {0} 个配置、{1} 个节点、{2} 条覆写、{3} 条规则', [
          res.profiles,
          res.nodes,
          res.overrides,
          res.rules,
        ]),
      );
    }
  }

  void _show(String message) {
    if (mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(message)));
    }
  }

  Future<void> _savePort() async {
    final port = int.tryParse(_port.text.trim());
    if (port == null || port < 1 || port > 65535) {
      _show(tr('端口应为 1 到 65535'));
      return;
    }
    await widget.c.saveSettings({'mixedPort': port});
    if (widget.c.lastError == null) _show(tr('已保存，重新连接后生效'));
  }

  Future<void> _export() async {
    final pass = _pass.text;
    final data = await widget.c.exportBackup(passphrase: pass);
    if (data == null || !mounted) return;
    final stamp = DateTime.now().toIso8601String().substring(0, 10);
    final saved = await FilePicker.saveFile(
      dialogTitle: tr('保存备份'),
      fileName: 'MimoX-v3-$stamp.${pass.isEmpty ? 'zip' : 'mimoxbak'}',
      bytes: data,
    );
    _show(saved == null ? tr('已取消') : tr('备份已保存'));
  }

  Future<void> _import() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择备份'));
    if (file == null) return;
    final bytes = await file.readAsBytes();
    if (!mounted) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('恢复备份')),
        content: Text(tr('恢复会先断开连接，并替换全部配置和设置。继续？')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('恢复')),
          ),
        ],
      ),
    );
    if (ok != true) return;
    if (await widget.c.importBackup(bytes, passphrase: _pass.text)) {
      _show(tr('已恢复'));
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.managedSettings;
    if (!identical(_shown, s)) {
      _shown = s;
      _port.text = '${s['mixedPort'] ?? ''}';
    }
    final mode = s['mode'] is String ? s['mode'] as String : 'rule';
    Widget toggle(String key, String title) => SwitchListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      value: s[key] == true,
      onChanged: c.busy ? null : (v) => c.saveSettings({key: v}),
    );
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        _Section(
          title: tr('网络'),
          children: [
            Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _port,
                    keyboardType: TextInputType.number,
                    decoration: InputDecoration(labelText: tr('混合端口')),
                    onSubmitted: (_) => _savePort(),
                  ),
                ),
                const SizedBox(width: 8),
                FilledButton.tonal(
                  onPressed: c.busy ? null : _savePort,
                  child: Text(tr('保存')),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Row(
              children: [
                Text(tr('代理模式')),
                const SizedBox(width: 16),
                DropdownButton<String>(
                  value: const ['rule', 'global', 'direct'].contains(mode)
                      ? mode
                      : 'rule',
                  onChanged: c.busy ? null : (v) => c.saveSettings({'mode': v}),
                  items: [
                    DropdownMenuItem(value: 'rule', child: Text(tr('规则'))),
                    DropdownMenuItem(value: 'global', child: Text(tr('全局'))),
                    DropdownMenuItem(value: 'direct', child: Text(tr('直连'))),
                  ],
                ),
              ],
            ),
            toggle('allowLan', tr('允许局域网连接')),
            toggle('ipv6', 'IPv6'),
            toggle('sniffer', tr('域名嗅探')),
            Text(
              tr('设置在下次连接或切换时生效'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ],
        ),
        if (widget.showCloseToTray)
          _Section(
            title: tr('桌面行为'),
            children: [
              SwitchListTile(
                key: const Key('v3-close-to-tray-switch'),
                contentPadding: EdgeInsets.zero,
                title: Text(tr('关闭窗口时最小化到托盘')),
                subtitle: Text(tr('开启后点击窗口关闭按钮会隐藏到系统托盘；可在托盘菜单中选择退出')),
                value: c.closeToTray,
                onChanged: (v) {
                  c.setCloseToTray(v);
                  final cb = widget.onCloseToTrayChanged;
                  if (cb != null) unawaited(Future.value(cb(v)));
                },
              ),
            ],
          ),
        _Section(
          title: tr('备份'),
          children: [
            TextField(
              controller: _pass,
              obscureText: true,
              decoration: InputDecoration(
                labelText: tr('口令（可选，加密为 .mimoxbak）'),
              ),
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                FilledButton(
                  onPressed: c.busy ? null : _export,
                  child: Text(tr('导出备份')),
                ),
                OutlinedButton(
                  onPressed: c.busy ? null : _import,
                  child: Text(tr('恢复备份')),
                ),
              ],
            ),
          ],
        ),
        _Section(
          title: tr('从旧版 MimoX 迁移'),
          children: [
            Text(
              tr('只读导入，不会修改或删除旧版数据；如当前已连接请先断开'),
              key: const Key('v3-legacy-notice'),
              style: Theme.of(context).textTheme.bodySmall,
            ),
            const SizedBox(height: 8),
            if (_detectingLegacy)
              Text(tr('正在探测旧版数据库...'))
            else if (_legacyCandidates.isNotEmpty)
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final cand in _legacyCandidates)
                    ActionChip(
                      label: Text(cand.dbPath),
                      onPressed: c.busy
                          ? null
                          : () => setState(() {
                              _legacyPath.text = cand.dbPath;
                              _legacyDataDir = cand.legacyDataDir;
                            }),
                    ),
                ],
              ),
            const SizedBox(height: 8),
            TextField(
              key: const Key('v3-legacy-db-path'),
              controller: _legacyPath,
              decoration: InputDecoration(
                labelText: tr('旧版数据库路径（mimox.sqlite / mimox.db）'),
              ),
            ),
            const SizedBox(height: 8),
            Wrap(
              spacing: 8,
              runSpacing: 8,
              children: [
                OutlinedButton(
                  key: const Key('v3-legacy-pick'),
                  onPressed: c.busy ? null : _pickLegacyFile,
                  child: Text(tr('选择旧版数据库文件')),
                ),
                FilledButton(
                  key: const Key('v3-legacy-migrate'),
                  onPressed: c.busy ? null : _migrateLegacy,
                  child: Text(tr('开始只读迁移')),
                ),
              ],
            ),
            if (c.lastMigrationResult != null) ...[
              const SizedBox(height: 8),
              Text(
                tr('已迁移 {0} 个配置、{1} 个节点、{2} 条覆写、{3} 条规则', [
                  c.lastMigrationResult!.profiles,
                  c.lastMigrationResult!.nodes,
                  c.lastMigrationResult!.overrides,
                  c.lastMigrationResult!.rules,
                ]),
                key: const Key('v3-legacy-result'),
              ),
            ],
          ],
        ),
        _Section(
          title: tr('关于'),
          children: [
            Text(
              tr('守护进程协议 {0}', [c.hello?.version ?? '?']),
              style: Theme.of(context).textTheme.bodySmall,
            ),
          ],
        ),
      ],
    );
  }
}
