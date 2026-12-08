// V3 workbench: a thin UI over mimoxd, enabled with
// --dart-define=MIMOX_V3_DAEMON=true. It shares no state with the old path.
// On desktop it starts mimoxd when none is serving; on Android it attaches to
// the control plane the app's :core process serves.

import 'dart:async';
import 'dart:io' show Platform;
import 'dart:ui' show AppExitResponse;

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_daemon_process.dart';
import 'v3_host_bridge.dart';

/// Connects to (or starts) mimoxd for [dataDir] and shows the workbench.
class V3DesktopApp extends StatefulWidget {
  const V3DesktopApp({
    super.key,
    required this.dataDir,
    this.attachOnly = false,
    this.hostBridge,
  });

  final String dataDir;

  /// Only attach to a control plane another process serves (Android, where
  /// an app cannot start one as a child process).
  final bool attachOnly;

  /// Optional platform bridge override (defaults to `MethodChannelV3HostBridge`
  /// when running in attach-only mode on Android; null on desktop).
  final V3HostBridge? hostBridge;

  @override
  State<V3DesktopApp> createState() => _V3DesktopAppState();
}

class _V3DesktopAppState extends State<V3DesktopApp> {
  V3DaemonProcess? _daemon;
  V3Controller? _controller;
  Object? _error;
  late final AppLifecycleListener _exit;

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
      if (!mounted) {
        controller.dispose();
        await daemon.shutdown();
        return;
      }
      setState(() {
        _daemon = daemon;
        _controller = controller;
      });
      await controller.start();
    } on Object catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  Future<void> _release() async {
    _controller?.dispose();
    _controller = null;
    await _daemon?.shutdown();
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
          ? V3Workbench(controller: controller)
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

/// The four workbench pages around one [V3Controller].
class V3Workbench extends StatefulWidget {
  const V3Workbench({super.key, required this.controller});

  final V3Controller controller;

  @override
  State<V3Workbench> createState() => _V3WorkbenchState();
}

class _V3WorkbenchState extends State<V3Workbench> {
  var _page = 0;

  @override
  Widget build(BuildContext context) {
    final destinations = [
      (Icons.dashboard_outlined, tr('总览')),
      (Icons.description_outlined, tr('配置')),
      (Icons.hub_outlined, tr('策略组')),
      (Icons.settings_outlined, tr('设置')),
    ];
    return ListenableBuilder(
      listenable: widget.controller,
      builder: (context, _) {
        final c = widget.controller;
        final page = switch (_page) {
          0 => _OverviewPage(c),
          1 => _ProfilesPage(c),
          2 => _ProxiesPage(c),
          _ => _SettingsPage(c),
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
                      onDestinationSelected: (i) => setState(() => _page = i),
                      destinations: [
                        for (final (icon, label) in destinations)
                          NavigationRailDestination(
                            icon: Icon(icon),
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
                onDestinationSelected: (i) => setState(() => _page = i),
                destinations: [
                  for (final (icon, label) in destinations)
                    NavigationDestination(icon: Icon(icon), label: label),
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
            ],
          ),
      ],
    );
  }
}

// ---------------------------------------------------------------- proxies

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

// ---------------------------------------------------------------- settings

class _SettingsPage extends StatefulWidget {
  const _SettingsPage(this.c);

  final V3Controller c;

  @override
  State<_SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<_SettingsPage> {
  final _port = TextEditingController();
  final _pass = TextEditingController();
  Map<String, dynamic>? _shown;

  @override
  void dispose() {
    _port.dispose();
    _pass.dispose();
    super.dispose();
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
