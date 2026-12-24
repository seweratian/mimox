// Read-only projection of mimoxd for the V3 workbench, plus the user's
// commands. Every write goes through the daemon; nothing is decided here.

import 'dart:async';
import 'dart:collection';
import 'dart:convert';
import 'dart:math' show min;

import 'package:flutter/foundation.dart';

import '../l10n/l10n.dart';
import '../ui/desktop_visibility.dart';
import '../ui/earth/geo_region.dart';
import 'v3_client.dart';
import 'v3_home_model.dart';
import 'v3_host_bridge.dart';

/// Translate at render time so switching language also updates a visible error.
String v3ErrorText(String error) {
  if (error.contains('reality-opts.public-key')) {
    return tr('Reality 公钥格式无效，请检查 reality-opts.public-key。');
  }
  if (error.contains('mihomo configuration check') &&
      error.contains('deadline exceeded')) {
    return tr('配置检查超时，请检查地理数据库和远程规则集能否下载。');
  }
  if (error.startsWith('DeployFailed:')) {
    if (error.contains('restore captured selection') ||
        error.contains('selection for group')) {
      return tr('无法恢复节点选择，请检查策略组中是否仍有该节点。');
    }
    if (error.contains('usable plan') || error.contains('unable to compile')) {
      return tr('配置编译失败，请在配置页预览编译结果。');
    }
    if (RegExp(r'listener \d+ (unavailable|is occupied)').hasMatch(error)) {
      return tr('监听端口已占用，请修改端口或退出其他代理。');
    }
    if (error.contains('readiness') || error.contains('exited before')) {
      return tr('内核未能启动，请检查端口占用和安全软件拦截记录。');
    }
  }
  if (error.contains('stock mihomo unavailable') ||
      error.contains('stock Xray unavailable')) {
    return tr('找不到可用的内核文件，请检查安装是否完整。');
  }
  if (error.contains('configuration check:')) {
    final index = RegExp(r'configuration check: (proxy|group|rule)\[(\d+)\]')
        .firstMatch(error);
    if (index != null) {
      final kind = switch (index[1]) {
        'proxy' => tr('节点'),
        'group' => tr('策略组'),
        _ => tr('规则'),
      };
      return tr('Mihomo 校验失败，请检查第 {0} 项{1}。', [int.parse(index[2]!) + 1, kind]);
    }
    if (error.contains('check: relay-unsupported:')) {
      return tr('配置含已移除的 relay 策略组，请在配置菜单中迁移 Relay 并另存为新配置。');
    }
    if (error.contains('check: dns-config:')) {
      return tr('DNS 配置无效，请检查订阅或覆写中的 dns 设置。');
    }
    if (error.contains('check: geodata:')) return tr('地理数据库异常，请在设置中更新地理数据。');
    if (error.contains('check: rule-provider:')) {
      return tr('规则集加载失败，请检查规则来源及网络。');
    }
    if (error.contains('check: group:')) return tr('策略组校验失败，请检查组成员和借用映射。');
    if (error.contains('check: port-in-use:')) {
      return tr('监听端口已占用，请修改端口或退出其他代理。');
    }
    return error.contains('Xray configuration check')
        ? tr('Xray 校验失败，请检查节点的协议与传输参数。')
        : tr('Mihomo 校验失败，请检查节点、策略组和规则。');
  }
  final code = error.split(':').first;
  return switch (code) {
    'ModeApplyFailed' || 'ModeApplyTimeout' => tr('模式已保存，但当前连接未切换。请重新连接。'),
    'NothingToMigrate' => tr('这个配置的源文件中没有 relay 策略组。'),
    'RelayNotMigratable' => tr('有 relay 策略组无法等价迁移，请查看预览中的原因。'),
    'UnsupportedProcessRule' => tr('请先修改或停用指定策略组、单协议的进程规则。'),
    'ProfileInUse' => tr('连接仍在运行或切换中，请先断开再删除。'),
    'Transport' || 'RefreshFailed' => tr('暂时无法连接后台服务，请稍后重试。'),
    'PermissionDenied' => tr('未获得 VPN 授权，请允许后重试。'),
    'Forbidden' || 'Unauthorized' => tr('当前账号没有此操作权限。'),
    'LibraryEmpty' => tr('节点库已空，请添加节点或断开连接。'),
    'RuntimeChanged' ||
    'StaleGeneration' ||
    'StaleEpoch' ||
    'Conflict' => tr('连接状态已变化，请刷新后重试。'),
    'SessionBusy' || 'Busy' => tr('正在切换连接，请稍后重试。'),
    'InvalidRequest' || 'invalidEdit' => tr('输入参数有误，请检查后重试。'),
    'InvalidResponse' => tr('后台返回的数据异常，请刷新重试。'),
    'FetchFailed' => tr('无法下载订阅，请检查网址和网络。'),
    'DeployFailed' => tr('内核部署失败，请检查内核文件、端口和目录权限。'),
    'CompileFailed' || 'PrepareFailed' => tr('配置校验失败，请检查节点和规则。'),
    'StartFailed' || 'ActivateFailed' => tr('启动失败，请检查配置和 VPN 权限。'),
    'StopFailed' ||
    'StartupCleanupFailed' ||
    'CleanupFailed' ||
    'CleanupRequired' => tr('上次连接尚未完全释放。请再点一次开关尝试断开，仍失败请重启设备。'),
    'NotFound' => tr('找不到指定的项目，请刷新后重试。'),
    _ =>
      L10n.english
          ? error
          : RegExp(r'[一-龥]').hasMatch(error)
          ? error.split(': ').last
          : tr('操作失败，请重试（{0}）', [
              RegExp(r'^[A-Za-z0-9_]{1,48}$').hasMatch(code) ? code : '—',
            ]),
  };
}

class V3Controller extends ChangeNotifier {
  V3Controller(
    this.api, {
    this.refreshEvery = const Duration(seconds: 3),
    this.telemetryEvery = const Duration(seconds: 2),
    this.hostBridge,
    this.forceSystemProxy = false,
    this.remote = false,
  }) : assert(
         !remote || (hostBridge == null && !forceSystemProxy),
         'a remote router never drives the VPN of this device',
       );

  final V3Api api;

  /// Optional Android V3 host bridge (`mimox/v3`). Null on desktop.
  final V3HostBridge? hostBridge;

  /// When true (Android VPN mode), connect/switch always sends
  /// `systemProxy: true` because capture is the VPN TUN itself.
  final bool forceSystemProxy;

  /// Controls a router's remote listener: the UI offers only what [allows].
  final bool remote;

  /// Whether the daemon lets this client use [operation]. Locally every
  /// operation is offered as before; remotely only those the role's hello
  /// lists.
  bool allows(String operation) =>
      !remote || (hello?.operations.contains(operation) ?? false);

  /// Whether the daemon offers [operation] to this client at all: a newer
  /// operation that an older daemon or a lesser remote role lacks.
  bool supports(String operation) =>
      hello?.operations.contains(operation) ?? false;

  /// How often the session is re-inspected; inspection is what notices an
  /// external program changing the system proxy.
  final Duration refreshEvery;

  /// How often live traffic / connections are polled while active & visible.
  final Duration telemetryEvery;

  V3Hello? hello;
  List<V3Profile> profiles = const [];
  String? selectedProfileId;
  V3ProfileDetail? selectedProfileDetail;

  /// The node library's members and own nodes, while there is a library.
  V3ProfileDetail? libraryDetail;

  /// The catalog the profiles and nodes shown come from: what [api] states
  /// with every request. Taken before they are read, so it is never newer
  /// than they are.
  String? _catalogEpoch;

  /// The catalog changed and has not been read completely since.
  bool _catalogStale = false;

  /// How often another client's restore replaced the catalog. Whatever is
  /// open over the old one holds IDs that may name something else now.
  int catalogReplacements = 0;

  /// Nodes of the profiles whose cards are open, by profile ID.
  final Map<String, V3ProfileDetail> nodeLists = {};

  /// Takeover chosen while disconnected, sent with the next start; null
  /// until the user picks one (the daemon's default then applies).
  bool? _preSystemProxy;
  String? _prePrivileged;
  void Function(bool)? _onSystemProxyPref;
  void Function(String)? _onPrivilegedPref;

  /// Restores and persists desktop takeover preferences across restarts.
  void configureDesktopTakeover({
    bool? initialSystemProxy,
    String? initialPrivileged,
    void Function(bool)? onSystemProxyChanged,
    void Function(String)? onPrivilegedChanged,
  }) {
    if (initialSystemProxy != null && _preSystemProxy == null) {
      _preSystemProxy = initialSystemProxy;
    }
    if (initialPrivileged != null && _prePrivileged == null) {
      _prePrivileged = initialPrivileged;
    }
    _onSystemProxyPref = onSystemProxyChanged;
    _onPrivilegedPref = onPrivilegedChanged;
  }

  V3Preview? preview;
  V3Snapshot? sessionSnapshot;
  List<V3ProxyGroup> _liveGroups = const [];
  V3Preview? _policy;
  V3Preview? get policy =>
      _policy?.profileId ==
          (sessionSnapshot?.active?.profileId ?? selectedProfileId)
      ? _policy
      : null;

  /// True when [proxyGroups] comes from a live Mihomo runtime query, rather
  /// than the offline static compilation preview.
  bool get isLiveGroups => serving && _liveGroups.isNotEmpty;

  /// Live Mihomo runtime policy groups only (empty while offline).
  List<V3ProxyGroup> get liveProxyGroups => _liveGroups;

  /// Offline static compiled preview groups only.
  List<V3ProxyGroup> get previewProxyGroups => policy?.policyGroups ?? const [];

  List<V3ProxyGroup> get proxyGroups =>
      isLiveGroups ? _liveGroups : previewProxyGroups;
  set proxyGroups(List<V3ProxyGroup> value) => _liveGroups = value;
  bool get canProbe =>
      allows('session.delay') &&
      (serving ||
          (!live && policy != null && supports('session.offlineDelay')));

  Future<void> _loadPolicy() async {
    if (api is! V3PolicyApi || !supports('compile.preview')) return;
    final id = sessionSnapshot?.active?.profileId ?? selectedProfileId;
    if (_policy?.profileId != id) {
      _cancelProbes();
      delays.clear();
      _policy = null;
    }
    if (id == null) return;
    try {
      final next = await api.preview(id);
      if (id == (sessionSnapshot?.active?.profileId ?? selectedProfileId)) {
        if (_policy?.planId != next.planId && !live) {
          _cancelProbes();
          delays.clear();
        }
        _policy = next;
        unawaited(_hydrateAndAutoLocate());
      }
    } on V3ApiException {
      // An incomplete profile still has a usable catalog and can be edited.
      if (_policy?.profileId == id) _policy = null;
    }
  }

  V3ConnectionsSnapshot? connectionsSnapshot;
  V3TrafficSnapshot? trafficSnapshot;

  /// The last minute of [trafficSnapshot]s, oldest first, for rate charts.
  /// Only what this client sampled; cleared with the deployment.
  List<({int up, int down})> trafficHistory = const [];

  /// When this client first saw the current deployment serving.
  DateTime? servingSince;

  /// The daemon's code for [lastError] from the last guarded action.
  String? lastErrorCode;

  /// Desktop preference: hide to tray on window close button instead of exit.
  bool closeToTray = true;

  /// Last delay per proxy name in ms; null means the probe failed.
  final Map<String, int?> delays = {};
  final Set<String> testing = {};
  Map<String, dynamic> managedSettings = const {};

  /// The last failure, ready to show; cleared by the next success.
  String? lastError;
  String? get displayError =>
      lastError == null ? null : v3ErrorText(lastError!);

  void dismissError() {
    lastError = null;
    lastErrorCode = null;
    _notify();
  }

  /// A command is running; the UI disables other commands meanwhile.
  bool busy = false;

  Timer? _timer;
  Timer? _telemetryTimer;
  bool _pollTraffic = false;
  bool _pollConnections = false;
  int _connectionWatchers = 0;
  bool _telemetryInFlight = false;
  bool _disposed = false;
  bool _refreshing = false;

  V3Capabilities get capabilities =>
      sessionSnapshot?.capabilities ??
      hello?.capabilities ??
      const V3Capabilities();

  V3PrivilegedCapabilities? get localCapture =>
      remote || hostBridge != null ? null : capabilities.privileged;
  bool get canTun => localCapture?.canTun ?? false;
  bool get canProxify => localCapture?.canProxify ?? false;
  bool get canConfigureProcesses =>
      (canTun || canProxify) && supports('proxifierRule.list');

  bool get serving => sessionSnapshot?.serving ?? false;

  /// A deployment runs (or is being repaired): takeover changes act on it.
  bool get live => sessionSnapshot?.active != null;

  V3Profile? get library => profiles.where((p) => p.isLibrary).firstOrNull;

  /// The own node the library runs alone, when [p] is that library.
  V3Node? soloNodeOf(V3Profile p) => !p.isLibrary || p.soloNode == null
      ? null
      : libraryDetail?.ownNodes.where((n) => n.id == p.soloNode).firstOrNull;

  /// How [p] reads where the profile in use is named.
  String nameInUse(V3Profile p) => soloNodeOf(p)?.label ?? p.name;

  /// Whether [p] has something to run: a library needs a member or a
  /// single own node; an empty library only holds rule choices.
  bool isRunnable(V3Profile p) =>
      !p.isLibrary || (p.nodeCount ?? 0) > 0 || p.soloNode != null;

  /// Something the power button or the tray could start.
  bool get hasRunnableProfile => profiles.any(isRunnable);

  /// Whether this client may make [p] (with [soloNode] for the library)
  /// the profile in use: it must be runnable then, a live session needs
  /// `session.submit` for the switch, and changing the library's single
  /// node needs `profile.update`.
  bool canActivateProfile(V3Profile p, {String? soloNode}) {
    if (p.isLibrary && soloNode == null && (p.nodeCount ?? 0) == 0) {
      return false;
    }
    if (live && !allows('session.submit')) return false;
    return !p.isLibrary || p.soloNode == soloNode || allows('profile.update');
  }

  /// The system proxy chosen: what the session requests while live, the
  /// pre-selection otherwise (only when this platform supports system proxy).
  bool get wantSystemProxy => live
      ? sessionSnapshot?.systemProxy.requested ?? false
      : capabilities.systemProxySupported && (_preSystemProxy ?? false);

  /// The privileged mode chosen while disconnected (`off`, `tun`,
  /// `tun_only` or `proxify`).
  String get preselectedPrivileged {
    if (localCapture == null) return 'off';
    return _prePrivileged ?? 'off';
  }

  /// Chooses the system proxy for the next start.
  void preselectSystemProxy(bool on) {
    if (live) return;
    _preSystemProxy = on;
    _onSystemProxyPref?.call(on);
    _notify();
  }

  /// Chooses the privileged takeover for the next start.
  void preselectPrivileged(String mode) {
    if (live) return;
    _prePrivileged = mode;
    _onPrivilegedPref?.call(mode);
    _notify();
  }

  String get runMode => managedSettings['mode'] is String
      ? managedSettings['mode'] as String
      : 'rule';

  String get activeProfileName {
    final activeId = sessionSnapshot?.active?.profileId;
    if (activeId == null) return '';
    for (final p in profiles) {
      if (p.id == activeId) return nameInUse(p);
    }
    return activeId;
  }

  @visibleForTesting
  bool get hasActiveTelemetryTimer => _telemetryTimer != null;

  bool get _supportsTraffic =>
      hello?.operations.contains('session.traffic') ?? false;

  bool get _supportsConnections =>
      hello?.operations.contains('session.connections') ?? false;

  bool get _wantsConnections =>
      (_pollConnections || _connectionWatchers > 0) && _supportsConnections;

  /// Polls connections while something other than the current page shows
  /// them, whatever [setLiveTelemetry] says. Pair with [unwatchConnections].
  void watchConnections() {
    _connectionWatchers++;
    _syncTelemetryTimer();
    if (_connectionWatchers == 1 && serving) unawaited(_tickTelemetry());
  }

  void unwatchConnections() {
    _connectionWatchers--;
    _syncTelemetryTimer();
  }

  void setCloseToTray(bool value) {
    if (closeToTray == value) return;
    closeToTray = value;
    _notify();
  }

  /// Controls throttled live polling for traffic and/or connections.
  /// Polling only runs while the session is actively serving and stops
  /// immediately when leaving the view, disconnecting, or disposing.
  void setLiveTelemetry({bool? traffic, bool? connections}) {
    final nextTraffic = traffic ?? _pollTraffic;
    final nextConnections = connections ?? _pollConnections;
    final turnedOn =
        (nextTraffic && !_pollTraffic) ||
        (nextConnections && !_pollConnections);
    _pollTraffic = nextTraffic;
    _pollConnections = nextConnections;
    _syncTelemetryTimer();
    if (turnedOn && serving) {
      unawaited(_tickTelemetry());
    }
  }

  /// The app is in the background (Android): no periodic refresh or live
  /// telemetry until it is back, then one refresh at once.
  void setPaused(bool paused) {
    if (_paused == paused || _disposed) return;
    _paused = paused;
    _timer?.cancel();
    _timer = null;
    // Only a started controller refreshes on its own.
    if (!paused && _started) {
      _timer = Timer.periodic(refreshEvery, (_) => refreshSession());
      unawaited(refreshSession());
    }
    _syncTelemetryTimer();
  }

  bool _paused = false;

  /// [start] has loaded once; the periodic refresh runs whenever not [_paused].
  bool _started = false;

  @visibleForTesting
  bool get hasRefreshTimer => _timer != null;

  // Keep the session refresh, tray actions and the running deployment alive.
  // Only display samples can be discarded when the window disappears.
  void _visibilityChanged() {
    if (_disposed) return;
    _syncTelemetryTimer();
    if (desktopWindowHidden.value) {
      _connectionRead++;
      _trafficRead++;
      connectionsSnapshot = null;
    } else if (!_paused && _started) {
      unawaited(refreshSession());
      unawaited(_tickTelemetry());
    }
  }

  void _syncTelemetryTimer() {
    final want =
        !_disposed &&
        !_paused &&
        !desktopWindowHidden.value &&
        serving &&
        ((_pollTraffic && _supportsTraffic) || _wantsConnections);
    if (want) {
      _telemetryTimer ??= Timer.periodic(
        telemetryEvery,
        (_) => unawaited(_tickTelemetry()),
      );
    } else {
      _telemetryTimer?.cancel();
      _telemetryTimer = null;
    }
  }

  Future<void> _tickTelemetry() async {
    if (_disposed ||
        _paused ||
        desktopWindowHidden.value ||
        _telemetryInFlight ||
        busy ||
        !serving) {
      return;
    }
    final wantTraffic = _pollTraffic && _supportsTraffic;
    final wantConnections = _wantsConnections;
    if (!wantTraffic && !wantConnections) return;
    _telemetryInFlight = true;
    try {
      if (wantTraffic) await refreshTraffic();
      if (_wantsConnections && !_paused && !desktopWindowHidden.value) {
        await refreshConnections(silent: true);
      }
    } finally {
      _telemetryInFlight = false;
    }
  }

  /// Loads everything once and starts the periodic session refresh.
  Future<void> start() async {
    await _guard(() async {
      hello = await api.hello();
      await _loadAll();
    });
    // Disposed meanwhile: nothing more. Paused: the refresh starts on resume.
    if (_disposed) return;
    if (!_started) desktopWindowHidden.addListener(_visibilityChanged);
    _started = true;
    if (!_paused) {
      _timer ??= Timer.periodic(refreshEvery, (_) => refreshSession());
    }
  }

  /// Re-reads the session and, while serving, its live proxy groups. A tick
  /// that overlaps a running command or refresh is skipped.
  Future<void> refreshSession() async {
    if (busy || _refreshing || _disposed) return;
    _refreshing = true;
    try {
      await _loadSnapshot();
      // A command begun meanwhile keeps the catalog it was given for.
      if (!busy) await _followCatalog();
      if (lastError != null && lastError == _transportError) lastError = null;
    } on V3ApiException catch (e) {
      lastError = _transportError = e.toString();
    } finally {
      _refreshing = false;
      _notify();
    }
    await _followLan();
  }

  String? _transportError;

  /// Where LAN sharing listens after a connect; empty when it cannot.
  String get lanNext {
    final chosen = managedSettings['lanAddress'] as String? ?? '';
    if (chosen.isEmpty) {
      return managedSettings['lanAutoAddress'] as String? ?? '';
    }
    final all = lanAddresses;
    return all.isEmpty || all.contains(chosen) ? chosen : '';
  }

  List<String> get lanAddresses =>
      (managedSettings['lanAddresses'] as List? ?? const [])
          .whereType<String>()
          .toList();

  /// The running session shares where it should. The automatic address may
  /// differ while a TUN holds the default route; the running one stays right
  /// as long as this machine still has it.
  bool get lanCurrent {
    final listening = sessionSnapshot?.active?.lanAddress ?? '';
    final chosen = managedSettings['lanAddress'] as String? ?? '';
    return listening.isNotEmpty &&
        (chosen.isEmpty
            ? lanAddresses.contains(listening)
            : listening == lanNext);
  }

  /// The address the last look wanted to move to, and the move last tried.
  String? _lanWanted;
  (String, String)? _lanTried;

  /// Moves LAN sharing to the address of the network this machine is on
  /// now. It restarts the engine, so only for an address two looks in a row
  /// agree on, and once per deployment and address. Never while [_paused]:
  /// Android may refuse to bring the VPN back from the background.
  Future<void> _followLan() async {
    if (remote || managedSettings['allowLan'] != true) return;
    await _refreshLanAddresses();
    final active = sessionSnapshot?.active;
    final next = lanNext;
    if (_disposed ||
        _paused ||
        busy ||
        active == null ||
        sessionSnapshot?.status != 'Active' ||
        !allows('session.submit') ||
        next.isEmpty ||
        lanCurrent) {
      _lanWanted = null;
      return;
    }
    final move = (active.id, next);
    if (_lanWanted != next) {
      _lanWanted = next;
    } else if (_lanTried != move) {
      _lanTried = move;
      await applyPending();
    }
  }

  /// Reads this machine's addresses again, leaving every other setting as
  /// it is shown.
  Future<void> _refreshLanAddresses() async {
    try {
      final now = await api.settings();
      if (_disposed || busy) return;
      final before = managedSettings;
      managedSettings = {
        ...before,
        for (final key in ['lanAddresses', 'lanAutoAddress']) key: now[key],
      };
      if (jsonEncode(before) != jsonEncode(managedSettings)) _notify();
    } on V3ApiException {
      return;
    }
  }

  /// The session before the profiles: the default selection looks at the
  /// deployment in use, so it must not depend on which answer comes first.
  Future<void> _loadAll() async {
    await Future.wait([_loadSnapshot(), _loadSettings()]);
    _adoptCatalog();
    await _loadProfiles();
  }

  /// Makes the session's catalog the one shown, dropping what came from
  /// another. True when it dropped something.
  bool _adoptCatalog() {
    final epoch = sessionSnapshot?.catalogEpoch;
    if (epoch == null || epoch == _catalogEpoch) return false;
    final replaced = _catalogEpoch != null;
    if (replaced) {
      profiles = const [];
      selectedProfileId = null;
      selectedProfileDetail = null;
      libraryDetail = null;
      nodeLists.clear();
      preview = null;
      _policy = null;
      _cancelProbes();
      delays.clear();
      resetLocations();
    }
    _catalogEpoch = epoch;
    _catalogStale = true;
    if (api case final V3CatalogEpochApi stating) stating.catalogEpoch = epoch;
    return replaced;
  }

  /// Re-reads everything once a restore elsewhere replaced the catalog; a
  /// read that fails is repeated by the next refresh.
  Future<void> _followCatalog() async {
    if (_catalogEpoch == null) return;
    if (_adoptCatalog()) {
      catalogReplacements++;
      _notices.add(tr('配置资料已在别处恢复，已重新载入。'));
      _notify();
    }
    if (!_catalogStale) return;
    await _loadSettings();
    await _loadProfiles();
  }

  Future<void> _loadProfiles() async {
    // The detail shown may be the library's without it being selected.
    final shown = selectedProfileDetail?.profile.id;
    profiles = await api.profiles();
    final selected = selectedProfileId;
    if (selected == null || !profiles.any((p) => p.id == selected)) {
      selectedProfileId = _defaultProfile()?.id;
      preview = null;
    }
    final show = profiles.any((p) => p.id == shown) ? shown : selectedProfileId;
    selectedProfileDetail = show == null ? null : await api.profileDetail(show);
    final lib = library;
    libraryDetail = lib == null
        ? null
        : show == lib.id
        ? selectedProfileDetail
        : await api.profileDetail(lib.id);
    nodeLists.removeWhere((id, _) => !profiles.any((p) => p.id == id));
    for (final id in nodeLists.keys.toList()) {
      nodeLists[id] = await api.profileDetail(id);
    }
    _catalogStale = false;
    await _loadPolicy();
  }

  /// What the power button starts with nothing chosen: the profile in use,
  /// else the last remembered runnable profile, else the library when it was
  /// left running one own node, else the first subscription or file, else a
  /// library that can run.
  V3Profile? _defaultProfile() {
    final active = sessionSnapshot?.active?.profileId;
    final last = managedSettings['lastProfileId'] as String?;
    return profiles.where((p) => p.id == active).firstOrNull ??
        profiles.where((p) => p.id == last && isRunnable(p)).firstOrNull ??
        profiles.where((p) => p.isLibrary && p.soloNode != null).firstOrNull ??
        profiles.where((p) => !p.isLibrary).firstOrNull ??
        profiles.where(isRunnable).firstOrNull;
  }

  Future<void> _rememberLastProfile(String profileId) async {
    if (managedSettings['lastProfileId'] == profileId) return;
    managedSettings = {...managedSettings, 'lastProfileId': profileId};
    if (!supports('settings.set') || !allows('settings.set')) return;
    try {
      managedSettings = await api.updateSettings({'lastProfileId': profileId});
    } on V3ApiException {
      // Keep local selection when talking to an older daemon without lastProfileId.
    }
  }

  /// A refresh tick and a command can read the session at once; only the
  /// latest read may land, so a slow tick never undoes a command's result.
  int _snapshotReads = 0;

  Future<void> _loadSnapshot() async {
    final read = ++_snapshotReads;
    final snapshot = await api.inspect();
    final groups = snapshot.serving
        ? await _groupsOrEmpty()
        : const <V3ProxyGroup>[];
    if (read != _snapshotReads) return;
    final wasServing = serving;
    final moved = snapshot.active?.id != sessionSnapshot?.active?.id;
    if (moved) {
      _lookups++;
      _locations.clear();
      _autoGeoTried.clear();
      _autoExitTried.clear();
      _cancelProbes();
      delays.clear();
      connectionsSnapshot = null;
      _setTraffic(null);
    }
    if (!snapshot.serving) {
      servingSince = null;
    } else if (moved || servingSince == null) {
      servingSince = DateTime.now();
    }
    sessionSnapshot = snapshot;
    proxyGroups = groups;
    if (moved && snapshot.active != null) {
      final activeId = snapshot.active!.profileId;
      if (profiles.isEmpty || profiles.any((p) => p.id == activeId)) {
        selectedProfileId = activeId;
      }
      if (managedSettings['lastProfileId'] != activeId) {
        managedSettings = {...managedSettings, 'lastProfileId': activeId};
      }
    }
    if (!snapshot.serving) {
      connectionsSnapshot = null;
      _setTraffic(null);
    }
    _syncTelemetryTimer();
    if (moved && profiles.isNotEmpty && policy == null) await _loadPolicy();
    if (moved || (!wasServing && snapshot.serving)) {
      unawaited(_hydrateAndAutoLocate());
    }
  }

  Future<List<V3ProxyGroup>> _groupsOrEmpty() async {
    try {
      return await api.proxies();
    } on V3ApiException catch (e) {
      // The deployment moved between inspect and the query; the next
      // refresh reads the new one.
      if (e.runtimeChanged || e.sessionInactive) return const [];
      rethrow;
    }
  }

  Future<void> _loadSettings() async {
    managedSettings = await api.settings();
  }

  Future<void> selectProfile(String id) => _guard(() async {
    selectedProfileId = id;
    preview = null;
    final p = profiles.where((x) => x.id == id).firstOrNull;
    if (!live && p != null && isRunnable(p)) {
      await _rememberLastProfile(id);
    }
    selectedProfileDetail = await api.profileDetail(id);
    await _loadPolicy();
  });

  /// Imports the subscription at [url]; null when it failed ([lastError]
  /// says why).
  Future<V3Profile?> importUrl(
    String url, {
    String? name,
    String? userAgent,
  }) async {
    V3Profile? out;
    await _guard(() async {
      final p = await api.importProfile(
        url: url,
        name: name,
        userAgent: userAgent,
      );
      selectedProfileId = p.id;
      selectedProfileDetail = null;
      if (!live) await _rememberLastProfile(p.id);
      await _loadProfiles();
      out = p;
    });
    return out;
  }

  Future<void> importFile(List<int> content, {String? name}) =>
      _guard(() async {
        final p = await api.importProfile(content: content, name: name);
        selectedProfileId = p.id;
        selectedProfileDetail = null;
        if (!live) await _rememberLastProfile(p.id);
        await _loadProfiles();
      });

  /// Whether this daemon and client can migrate a profile's relay groups.
  bool get canMigrateRelay =>
      api is V3RelayMigrationApi &&
      supports('profile.migrateRelay') &&
      allows('profile.migrateRelay');

  /// What migrating [id]'s relay groups would do; null when the preview
  /// failed ([lastError] says why).
  Future<V3RelayMigration?> previewRelayMigration(String id) async {
    V3RelayMigration? result;
    await _guard(() async {
      result = await (api as V3RelayMigrationApi).previewRelayMigration(id);
    });
    return result;
  }

  /// Saves [id]'s migrated relay groups as a new profile named [name] and
  /// selects it; [id] itself is not changed. Null when the daemon refused
  /// it, the engine's check included ([lastError] says why).
  Future<V3Profile?> saveRelayMigration(String id, String name) async {
    V3Profile? saved;
    await _guard(() async {
      saved = await (api as V3RelayMigrationApi).saveRelayMigration(
        id,
        name: name,
      );
      selectedProfileId = saved!.id;
      selectedProfileDetail = null;
      await _loadProfiles();
    });
    return saved;
  }

  /// Null when the refresh failed ([lastError] says why).
  Future<V3RefreshResult?> refreshProfile(String id) async {
    V3RefreshResult? result;
    await _guard(() async {
      result = await api.refreshProfile(id);
      selectedProfileDetail = null;
      await _loadProfiles();
      await _loadSnapshot();
    });
    return result;
  }

  /// [ids] of [profileId]'s nodes, as the daemon lists them now.
  Future<List<V3Node>> nodesOf(String profileId, List<String> ids) async {
    final d = await api.profileDetail(profileId);
    return [
      for (final n in [...d.nodes, ...d.ownNodes])
        if (ids.contains(n.id)) n,
    ];
  }

  /// Available policy groups and nodes that can serve as a `dialer-proxy`
  /// front hop. Excludes [excludeNodeId], hidden/stale/review nodes, and
  /// HTTP-only nodes when [requireUdp] is true (matching 1.0.15).
  Future<
    ({
      List<String> groups,
      List<({String name, String type, String source})> nodes,
    })
  >
  availableDialerTargets({
    String? excludeNodeId,
    String? ownerProfileId,
    bool requireUdp = false,
  }) async {
    final groups = <String>[];
    final seenGroups = <String>{};
    void addGroup(String name) {
      final t = name.trim();
      if (t.isEmpty || t == 'GLOBAL' || !seenGroups.add(t)) return;
      groups.add(t);
    }

    for (final g in proxyGroups) {
      addGroup(g.name);
    }

    // Order profiles: owner profile first, then library, then selected, then rest.
    final ordered = <V3Profile>[];
    final seenProfile = <String>{};
    void addProfile(String? id) {
      if (id == null || !seenProfile.add(id)) return;
      final p = profiles.where((x) => x.id == id).firstOrNull;
      if (p != null) ordered.add(p);
    }

    addProfile(ownerProfileId);
    addProfile(library?.id);
    addProfile(selectedProfileId);
    for (final p in profiles) {
      addProfile(p.id);
    }

    final nodes = <({String name, String type, String source})>[];
    final seenNodes = <String>{};
    for (final p in ordered) {
      V3ProfileDetail? detail;
      if (selectedProfileDetail?.profile.id == p.id) {
        detail = selectedProfileDetail;
      } else if (libraryDetail?.profile.id == p.id) {
        detail = libraryDetail;
      } else if (nodeLists.containsKey(p.id)) {
        detail = nodeLists[p.id];
      } else if (allows('profile.detail')) {
        try {
          detail = await api.profileDetail(p.id);
        } catch (_) {
          detail = null;
        }
      }
      if (detail == null) continue;
      if (p.id == ownerProfileId ||
          (ownerProfileId == null && p.id == selectedProfileId)) {
        for (final g in detail.groups) {
          addGroup(g);
        }
      }
      for (final n in [...detail.ownNodes, ...detail.nodes]) {
        if (excludeNodeId != null && n.id == excludeNodeId) continue;
        if (n.hidden || n.stale || n.needsReview) continue;
        if (requireUdp && n.type.toLowerCase() == 'http') continue;
        final label = n.label.trim();
        if (label.isEmpty || !seenNodes.add(label)) continue;
        nodes.add((name: label, type: n.type, source: p.name));
      }
    }
    return (groups: groups, nodes: nodes);
  }

  Future<void> deleteProfile(String id) => _guard(() async {
    await api.deleteProfile(id);
    if (managedSettings['lastProfileId'] == id) {
      managedSettings = {...managedSettings, 'lastProfileId': null};
    }
    await _loadProfiles();
  });

  Future<void> previewSelected([String? profileId]) => _guard(() async {
    final id = profileId ?? selectedProfileId;
    if (id != null) preview = await api.preview(id);
  });

  /// Starts [profileId], or switches to it when a deployment is live.
  /// On Android V3 ([hostBridge] set), requests VPN consent first and aborts
  /// without submitting when declined; [forceSystemProxy] pins `systemProxy`
  /// to `true`.
  Future<void> connect(
    String profileId, {
    bool? systemProxy,
    V3PrivilegedIntent? privileged,
  }) => _guard(() async {
    await _connect(profileId, systemProxy: systemProxy, privileged: privileged);
    _checkExit();
  });

  /// A start carries the takeover chosen beforehand unless the caller
  /// names one; a switch keeps the running takeover.
  Future<void> _connect(
    String profileId, {
    bool? systemProxy,
    V3PrivilegedIntent? privileged,
  }) async {
    final start = !live;
    final pre = _prePrivileged;
    final canUsePrePriv =
        start &&
        localCapture != null &&
        pre != null &&
        ((pre == 'proxify' && canProxify) ||
            ((pre == 'tun' || pre == 'tun_only') && canTun));
    await _ensureVpnConsent();
    await _submitCommand(
      start ? 'start' : 'switch',
      V3Payload(
        profileId: profileId,
        systemProxy: forceSystemProxy
            ? true
            : systemProxy ??
                  (start && capabilities.systemProxySupported
                      ? _preSystemProxy
                      : null),
        privileged:
            privileged ?? (canUsePrePriv ? await _captureIntent(pre) : null),
      ),
    );
  }

  /// Tapping a profile card: switches to it while a deployment is live
  /// (also while it is being repaired); otherwise it becomes what the power
  /// button starts. With [soloNode] the library runs that own node alone.
  Future<void> useProfile(String profileId, {String? soloNode}) =>
      _guard(() async {
        final p = profiles.where((x) => x.id == profileId).firstOrNull;
        if (p != null && !canActivateProfile(p, soloNode: soloNode)) {
          throw V3ApiException(
            0,
            'Forbidden',
            'this profile cannot be used from this client now',
          );
        }
        if (p != null && p.isLibrary && p.soloNode != soloNode) {
          await api.updateProfile(profileId, {'soloNode': soloNode});
          await _loadProfiles();
        }
        if (live) {
          await _connect(profileId);
        } else {
          await _rememberLastProfile(profileId);
        }
        selectedProfileId = profileId;
        preview = null;
        selectedProfileDetail = await api.profileDetail(profileId);
        await _loadPolicy();
        _checkExit();
      });

  /// Makes library node [nodeId] the exit of the whole library, on the
  /// library's rules. Where the library is what runs, its groups change on
  /// the engine only: the caller selects the node once this returns.
  Future<void> useLibraryNode(String nodeId) => _guard(() async {
    final lib = library;
    if (lib == null) return;
    final running = sessionSnapshot?.active?.profileId == lib.id;
    final alone = lib.soloNode != null;
    if (!running) await (api as V3PolicyApi).rememberExit(lib.id, nodeId);
    if (alone) {
      await api.updateProfile(lib.id, {'soloNode': null});
      await _loadProfiles();
    }
    if (!live) {
      await _rememberLastProfile(lib.id);
    } else if (!running || alone) {
      await _connect(lib.id);
    }
    selectedProfileId = lib.id;
    preview = null;
    selectedProfileDetail = await api.profileDetail(lib.id);
    await _loadPolicy();
  });

  /// The rules an own node run alone uses: a built-in template, or `library`
  /// for the library's. Null when the daemon has no such setting.
  String? get ownNodeRules => managedSettings['ownNodeRules'] as String?;

  Future<void> setOwnNodeRules(String rules) => _guard(() async {
    managedSettings = await api.updateSettings({'ownNodeRules': rules});
    final lib = library;
    if (lib?.soloNode == null) return;
    if (sessionSnapshot?.active?.profileId == lib!.id) await _connect(lib.id);
    await _loadPolicy();
  });

  /// Makes the node library if there is none yet and shows it, so its
  /// rule source can be set before it has nodes. It is not selected: an
  /// empty library is not something to start. Only on the user's request:
  /// a fresh install keeps an empty catalog until then (the first pick or
  /// own-node import makes the library on the daemon's side).
  Future<void> ensureLibrary() => _guard(() async {
    final id = await api.ensureLibrary();
    preview = null;
    selectedProfileDetail = await api.profileDetail(id);
    await _loadProfiles();
  });

  /// Shows the nodes of [profileId]'s card, or hides them.
  Future<void> toggleNodeList(String profileId) async {
    if (nodeLists.remove(profileId) != null) {
      _notify();
      return;
    }
    await _guard(() async {
      nodeLists[profileId] = await api.profileDetail(profileId);
    });
  }

  Future<void> addToLibrary(String nodeId) =>
      _libraryEdit(() => api.addLibraryPick(nodeId));

  Future<void> removeFromLibrary(String nodeId) =>
      _libraryEdit(() => api.removeLibraryPick(nodeId));

  Future<void> reorderLibrary(List<String> nodeIds) =>
      _libraryEdit(() => api.reorderLibraryPicks(nodeIds));

  /// Stores share links as own nodes ([pick]: also in the library). Null
  /// when the daemon refused them all.
  Future<V3OwnImport?> importLinks(String text, {required bool pick}) async {
    V3OwnImport? result;
    Future<void> edit() async {
      result = await api.importOwnNodes(text, pick: pick);
    }

    await (pick ? _libraryEdit(edit) : _catalogEdit(edit));
    return result;
  }

  /// A catalog change, then every list the profiles page shows.
  Future<void> _catalogEdit(Future<void> Function() edit) => _guard(() async {
    await edit();
    await _loadProfiles();
  });

  /// A change to the library's members. When the whole library is what
  /// runs, the running deployment follows it with a switch; a library left
  /// empty is not compiled, and the user is told to add a node or
  /// disconnect.
  Future<void> _libraryEdit(Future<void> Function() edit) => _guard(() async {
    await edit();
    await _loadProfiles();
    final lib = library;
    if (lib == null || !live || sessionSnapshot?.active?.profileId != lib.id) {
      return;
    }
    if ((lib.nodeCount ?? 0) == 0 && lib.soloNode == null) {
      throw V3ApiException(
        0,
        'LibraryEmpty',
        'the node library is now empty; add a node or disconnect',
      );
    }
    if (allows('session.submit')) await _connect(lib.id);
  });

  /// Applies a finished subscription refresh to the live deployment.
  Future<void> applyPending() {
    final profile = sessionSnapshot?.active?.profileId;
    if (profile == null) return Future.value();
    final effectiveProxy = forceSystemProxy ? true : null;
    return _guard(() async {
      await _ensureVpnConsent();
      final capture = sessionSnapshot?.privileged;
      final mode = capture?.target.split(':').first;
      final refreshCapture =
          canConfigureProcesses &&
          capture?.requested == true &&
          const {'tun', 'tun_only', 'proxify'}.contains(mode);
      await _submitCommand(
        'switch',
        V3Payload(
          profileId: profile,
          systemProxy: effectiveProxy,
          privileged: refreshCapture ? await _captureIntent(mode!) : null,
        ),
      );
    });
  }

  Future<void> _ensureVpnConsent() async {
    final bridge = hostBridge;
    if (bridge == null) return;
    final granted = await bridge.prepareVpn();
    if (!granted) {
      throw V3ApiException(
        0,
        'PermissionDenied',
        'VPN permission was declined',
      );
    }
  }

  Future<void> disconnect() => _command('stop');

  Future<void> setSystemProxy(bool enabled) => _guard(() async {
    await _submitCommand('setSystemProxy', V3Payload(systemProxy: enabled));
    _preSystemProxy = enabled;
    _onSystemProxyPref?.call(enabled);
  });

  Future<V3PrivilegedIntent> _captureIntent(
    String mode, {
    String? stack,
    int? mtu,
    bool? ipv6,
    List<V3PrivilegedRule>? rules,
  }) async {
    if (mode != 'off' && rules == null && canConfigureProcesses) {
      rules = [
        for (final r in await api.rules(RuleSet.process))
          if (r.enabled) r.toCaptureRule(),
      ];
    }
    final tun = mode == 'tun' || mode == 'tun_only';
    return V3PrivilegedIntent(
      mode: mode,
      stack: stack ?? (tun ? managedSettings['tunStack'] as String? : null),
      mtu: mtu ?? (tun ? managedSettings['tunMtu'] as int? : null),
      ipv6: ipv6 ?? (tun ? managedSettings['ipv6'] as bool? : null),
      rules: rules,
    );
  }

  Future<void> setPrivilegedMode(
    String mode, {
    String? stack,
    int? mtu,
    bool? ipv6,
    List<V3PrivilegedRule>? rules,
  }) => _guard(() async {
    await _submitCommand(
      'set_privileged',
      V3Payload(
        privileged: await _captureIntent(
          mode,
          stack: stack,
          mtu: mtu,
          ipv6: ipv6,
          rules: rules,
        ),
      ),
    );
    _prePrivileged = mode;
    _onPrivilegedPref?.call(mode);
  });

  /// Restores automatic selection on a fixed URLTest / Fallback group. The
  /// daemon unpins, confirms and clears the saved pin in one command.
  Future<void> unpinProxy(String group) => _guard(() async {
    await _submitCommand('unpin', V3Payload(group: group));
    await _loadPolicy();
  });

  /// Fetch the providers that saved choices wait for, then apply them.
  Future<void> reconcileProviders() => _guard(() async {
    await _submitCommand('reconcile_providers');
    await _loadPolicy();
  });

  /// [restore]: write back the saved original values; otherwise keep the
  /// current values and forget MimoX's receipt.
  Future<void> repairSystemProxy({required bool restore}) => _command(
    'repairSystemProxy',
    V3Payload(action: restore ? 'restoreOriginal' : 'keepCurrent'),
  );

  Future<void> selectProxy(String group, String member) =>
      selectPath([(group, member)]);

  /// Makes [member], which may sit in a nested group of [group], the exit of
  /// [group] on the running engine: the daemon switches every group on the
  /// shortest path down to it, as the 1.0.15 globe did.
  Future<void> selectThrough(String group, String member) => _guard(() async {
    if (!serving) return;
    await _submitCommand(
      'select',
      V3Payload(group: group, member: member, path: true),
    );
  });

  Future<void> selectPath(List<(String, String)> steps) => _guard(() async {
    final deployment = sessionSnapshot?.active?.id;
    var plan = policy;
    if (plan == null && api is V3PolicyApi && supports('compile.preview')) {
      await _loadPolicy();
      plan = policy;
    }
    for (final (group, member) in steps) {
      if (_disposed || sessionSnapshot?.active?.id != deployment) return;
      if (deployment != null) {
        if (!serving) return;
        // The daemon saves a confirmed choice itself; never write it twice.
        await _submitCommand('select', V3Payload(group: group, member: member));
        continue;
      }
      if (plan == null || !allows('selection.set')) continue;
      final node = plan.nodeIds[member];
      final key = node != null
          ? 'node'
          : plan.groups.contains(member)
          ? 'group'
          : 'builtin';
      if (key == 'builtin' &&
          !const {
            'DIRECT',
            'REJECT',
            'REJECT-DROP',
            'PASS',
            'COMPATIBLE',
          }.contains(member)) {
        continue;
      }
      await (api as V3PolicyApi).remember(plan.profileId, group, {
        key: node ?? member,
      });
    }
    if (plan != null) await _loadPolicy();
  });

  int get _probeLimit =>
      ((managedSettings['delayConcurrency'] as int?) ?? 8).clamp(1, 64);
  String? get _probeTarget =>
      sessionSnapshot?.active?.id ??
      (policy == null ? null : 'idle:${policy!.profileId}:${policy!.planId}');
  final _pendingProbes =
      Queue<({String name, String? deployment, Completer<void> done})>();
  int _inFlight = 0;
  bool get paused => _paused || _disposed;

  Future<void> testDelay(String name) {
    if (_disposed || !allows('session.delay') || !testing.add(name)) {
      return Future.value();
    }
    final done = Completer<void>();
    _pendingProbes.add((name: name, deployment: _probeTarget, done: done));
    _notify();
    _pumpProbes();
    return done.future;
  }

  void _cancelProbes() {
    testing.clear();
    _failed.clear();
    while (_pendingProbes.isNotEmpty) {
      _pendingProbes.removeFirst().done.complete();
    }
  }

  void _pumpProbes() {
    while (_pendingProbes.isNotEmpty && _inFlight < _probeLimit) {
      final job = _pendingProbes.removeFirst();
      if (_disposed || job.deployment != _probeTarget) {
        job.done.complete();
        continue;
      }
      _inFlight++;
      unawaited(
        _probe(job.name, job.deployment).whenComplete(() {
          if (job.deployment == _probeTarget) {
            testing.remove(job.name);
          }
          _inFlight--;
          job.done.complete();
          _pumpProbes();
          _notify();
          if (_inFlight == 0) unawaited(_tryFailedOnXray());
        }),
      );
    }
  }

  Future<void> _probe(String name, String? deployment) async {
    for (var i = 0; i < 3 && !_disposed && deployment == _probeTarget; i++) {
      try {
        final ms = !live && policy != null && canProbe
            ? await (api as V3PolicyApi).offlineDelay(policy!.profileId, name)
            : await api.delay(
                name,
                url:
                    managedSettings['delayTestUrl'] as String? ??
                    V3Client.delayUrl,
                timeoutMs: managedSettings['delayTimeoutMs'] as int? ?? 5000,
              );
        if (!_disposed && deployment == _probeTarget) {
          delays[name] = ms;
        }
        return;
      } on V3ApiException catch (e) {
        if (e.code == 'ProbeBusy' && i < 2) {
          await Future<void>.delayed(Duration(milliseconds: 150 * (i + 1)));
          continue;
        }
        if (_disposed || deployment != _probeTarget) return;
        delays[name] = null;
        _failed.add(name);
        if (!e.code.startsWith('Probe') && e.code != 'RuntimeQueryFailed') {
          lastError = _describe(e);
        }
        return;
      } on FormatException {
        if (!_disposed && deployment == _probeTarget) {
          delays[name] = null;
        }
        return;
      }
    }
  }

  /// Things MimoX did on its own that the user should hear about.
  Stream<String> get notices => _notices.stream;
  final _notices = StreamController<String>.broadcast();

  /// Tests the node in use right after a connect, so that one mihomo cannot
  /// reach is noticed, and tried on Xray, without the user testing it.
  void _checkExit() {
    final name = serving && supports('node.tryXray') ? exitNode : null;
    if (name != null && (policy?.nodeIds.containsKey(name) ?? false)) {
      unawaited(testDelay(name));
    }
  }

  /// Nodes that failed since the last trial.
  final _failed = <String>{};
  bool _tryingXray = false;

  /// Has the daemon try the nodes that just failed on Xray. Where the node
  /// in use moved, the session restarts on it: nothing works through it
  /// anyway. Any other waits for the next connect.
  Future<void> _tryFailedOnXray() async {
    final plan = policy;
    if (_tryingXray || _failed.isEmpty || plan == null) return;
    final target = _probeTarget;
    final left = Queue.of([
      for (final name in _failed)
        if (plan.nodeIds[name] case final id?) (name, id),
    ]);
    _failed.clear();
    if (!supports('node.tryXray') || left.isEmpty) return;
    final moved = <String, int>{};
    Future<void> worker() async {
      while (left.isNotEmpty && target == _probeTarget && !_disposed) {
        final (name, id) = left.removeFirst();
        try {
          final ms = await (api as V3PolicyApi).tryXray(plan.profileId, id);
          if (ms != null) moved[name] = ms;
        } on V3ApiException {
          // Not tried: the next failed test asks again.
        }
      }
    }

    _tryingXray = true;
    try {
      await Future.wait([
        for (var i = 0; i < min(4, _probeLimit); i++) worker(),
      ]);
    } finally {
      _tryingXray = false;
    }
    if (moved.isEmpty || _disposed) return;
    if (live) {
      final exit = exitNode;
      final restart =
          target == _probeTarget && !busy && moved.containsKey(exit);
      if (restart) {
        await _guard(() async {
          await _connect(plan.profileId);
          await _loadPolicy();
        });
        unawaited(testDelay(exit!));
      }
      for (final name in moved.keys) {
        _notices.add(
          restart && name == exit
              ? tr('「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行', [name])
              : tr('「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行', [name]),
        );
      }
      return;
    }
    for (final name in moved.keys) {
      _notices.add(tr('「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行', [name]));
    }
    if (target != _probeTarget) return;
    // The plan is new only in who runs these nodes: the other results hold.
    final results = {...delays, ...moved};
    await _loadPolicy();
    if (policy?.profileId == plan.profileId) delays.addAll(results);
    _notify();
  }

  Future<void> testBatch(Iterable<String> names) =>
      Future.wait(names.toSet().map(testDelay));
  Future<void> testGroup(V3ProxyGroup group) {
    if (live || policy == null) return testBatch(group.options);
    final groups = {for (final g in proxyGroups) g.name: g};
    final names = <String>{};
    final seen = <String>{};
    void visit(String name) {
      if (!seen.add(name)) return;
      if (policy!.nodeIds.containsKey(name)) names.add(name);
      groups[name]?.options.forEach(visit);
    }

    visit(group.name);
    return testBatch(names);
  }

  /// By node ID: two profiles can use one name for different nodes.
  final _locations = <String, V3NodeLocation>{};
  final _locating = <String>{};
  final _autoGeoTried = <String>{};
  final _autoExitTried = <String>{};
  bool _autoLocating = false, _autoLocateAgain = false;

  String? countryOf(String name) => locationOf(name)?.country;
  V3NodeLocation? locationOf(String name) => _locations[policy?.nodeIds[name]];

  /// Whether an exit probe of [name] is running.
  bool isLocating(String name) => _locating.contains(policy?.nodeIds[name]);

  /// Where the user put [name] on the map; null leaves it to MimoX.
  V3NodePlace? placeSetOf(String name) {
    final places = managedSettings['nodePlaces'];
    final place = places is Map ? places[policy?.nodeIds[name]] : null;
    return place is Map<String, dynamic> ? V3NodePlace.fromJson(place) : null;
  }

  Future<void> setNodePlace(String name, V3NodePlace? place) =>
      _guard(() async {
        final id = policy?.nodeIds[name];
        if (id == null) return;
        await api.setNodePlace(id, place);
        await _loadSettings();
      });

  /// Resolved region code for [name]: the user's word wins over a verified
  /// real-exit probe, that over the node name, which in turn wins over an
  /// offline entry-IP GeoIP fallback.
  Region? resolvedRegionOf(String name) {
    final set = regionByCode[placeSetOf(name)?.country];
    if (set != null) return set;
    final loc = locationOf(name);
    if (loc != null && loc.isExit) {
      final exitRegion = regionByCode[loc.country];
      if (exitRegion != null) return exitRegion;
    }
    final byName = regionOf(name);
    if (byName != null) return byName;
    if (loc != null) return regionByCode[loc.country];
    return null;
  }

  int _lookups = 0;
  void resetLocations() {
    _lookups++;
    _locations.clear();
    _autoGeoTried.clear();
    _autoExitTried.clear();
    _notify();
  }

  Future<V3Preview?> _ensurePlanForLocations() async {
    final profileId = sessionSnapshot?.active?.profileId ?? selectedProfileId;
    if (profileId == null || !supports('compile.preview')) return null;
    final currentPlan = policy;
    if (currentPlan != null && currentPlan.profileId == profileId) {
      return currentPlan;
    }
    try {
      final plan = await api.preview(profileId);
      if (!_disposed &&
          profileId ==
              (sessionSnapshot?.active?.profileId ?? selectedProfileId)) {
        _policy = plan;
      }
      return plan;
    } catch (_) {
      return null;
    }
  }

  /// Two-stage automatic region recognition for unrecognized nodes:
  /// 1. Hydrates cached locations from the daemon and runs offline local MMDB
  ///    lookup (no DNS/network) for unrecognized nodes with no cached country.
  /// 2. Once connected (`serving == true`), automatically calibrates
  ///    unrecognized nodes via real exit-location probes (bounded batch) so
  ///    self-hosted relays and airport transits resolve to their true exit.
  Future<void> _hydrateAndAutoLocate() async {
    if (_disposed || !supports('node.location')) return;
    if (_autoLocating) {
      // The running pass may be for another profile: look again after it.
      _autoLocateAgain = true;
      return;
    }
    _autoLocating = true;
    try {
      final plan = await _ensurePlanForLocations();
      if (_disposed || plan == null || plan.nodeIds.isEmpty) return;
      final seq = _lookups;
      final profileId = plan.profileId;
      bool valid() =>
          !_disposed &&
          seq == _lookups &&
          (sessionSnapshot?.active?.profileId ?? selectedProfileId) ==
              profileId;
      // 0. Hydrate persisted backend cache for this profile's nodes.
      try {
        final before = Map.of(_locations);
        final cached = await api.nodeLocations();
        if (valid()) {
          var changed = false;
          for (final id in plan.nodeIds.values) {
            final loc = cached[id];
            if (loc != null && loc.country.isNotEmpty) {
              final prev = _locations[id];
              if (prev == null ||
                  (!prev.isExit && loc.isExit) ||
                  prev.country != loc.country ||
                  prev.exitIp != loc.exitIp ||
                  prev.checkedAt != loc.checkedAt ||
                  prev.stale != loc.stale) {
                _locations[id] = loc;
                changed = true;
              }
            } else if (before[id] != null &&
                identical(before[id], _locations[id])) {
              // The daemon dropped it: the node is another server by now.
              _locations.remove(id);
              _autoGeoTried.remove(id);
              _autoExitTried.remove(id);
              changed = true;
            }
          }
          if (changed) _notify();
        }
      } catch (_) {
        // Older daemon or test stub without GET /v1/nodes/location.
      }
      if (!valid()) return;

      // Only auto-locate nodes whose name does not specify a region.
      final unrecognized = [
        for (final name in plan.nodeIds.keys)
          if (regionOf(name) == null && placeSetOf(name) == null) name,
      ];
      if (unrecognized.isEmpty) return;

      // Stage 1: Offline local MMDB lookup for unrecognized nodes with no
      // location yet, or an old GeoIP one (pure local IP lookup, zero
      // DNS/network).
      bool needsGeo(String id) {
        final loc = _locations[id];
        return loc == null || (!loc.isExit && loc.stale);
      }

      final stage1 = [
        for (final name in unrecognized)
          if (needsGeo(plan.nodeIds[name]!) &&
              !_autoGeoTried.contains(plan.nodeIds[name]!))
            plan.nodeIds[name]!,
      ];
      if (stage1.isNotEmpty) {
        final q1 = stage1.iterator;
        Future<void> geoWorker() async {
          while (valid() && q1.moveNext()) {
            final id = q1.current;
            _autoGeoTried.add(id);
            try {
              final loc = await api.locateNode(id, allowDoh: false);
              if (valid() && loc.country.isNotEmpty && needsGeo(id)) {
                _locations[id] = loc;
                _notify();
              }
            } catch (_) {
              // GeoIP unavailable or stubbed: skip quietly.
            }
          }
        }

        await Future.wait([geoWorker(), geoWorker()]);
      }
      if (!valid() || !serving) return;

      // Stage 2: Once connected, calibrate unrecognized nodes via real exit
      // probes (capped at 12 automatically; the rest remain one tap away in
      // the secondary sheet).
      final stage2 = [
        for (final name in unrecognized)
          if ((_locations[plan.nodeIds[name]]?.isExit != true ||
                  _locations[plan.nodeIds[name]]!.stale) &&
              _autoExitTried.add(plan.nodeIds[name]!))
            name,
      ].take(12).toList();
      if (stage2.isEmpty) return;

      final q2 = stage2.iterator;
      Future<void> exitWorker() async {
        while (valid() && serving && q2.moveNext()) {
          final n = q2.current;
          final id = plan.nodeIds[n];
          if (id == null) continue;
          try {
            final loc = await api.locateNode(
              id,
              exitProbe: true,
              profileId: profileId,
              proxyName: n,
            );
            if (valid() && loc.country.isNotEmpty) {
              _locations[id] = loc;
              _notify();
            }
          } catch (_) {
            // Unreachable node or unsupported host: keep Stage 1 fallback.
          }
        }
      }

      await Future.wait([exitWorker(), exitWorker()]);
    } finally {
      _autoLocating = false;
      if (_autoLocateAgain) {
        _autoLocateAgain = false;
        unawaited(_hydrateAndAutoLocate());
      }
    }
  }

  /// Explicitly probes the real exit country & IP through [name].
  Future<V3NodeLocation?> probeExitLocation(
    String name, {
    bool refresh = true,
  }) async {
    if (_disposed ||
        !supports('node.location') ||
        !supports('compile.preview')) {
      return null;
    }
    final plan = await _ensurePlanForLocations();
    final nodeId = plan?.nodeIds[name];
    if (_disposed || plan == null || nodeId == null) return null;
    if (!_locating.add(nodeId)) return null;
    _notify();
    try {
      final loc = await api.locateNode(
        nodeId,
        exitProbe: true,
        profileId: plan.profileId,
        proxyName: name,
        refresh: refresh,
      );
      if (!_disposed && loc.country.isNotEmpty) {
        _locations[nodeId] = loc;
      }
      return loc;
    } finally {
      _locating.remove(nodeId);
      _notify();
    }
  }

  /// The running batch exit probe; one at a time.
  V3ExitBatch? exitBatch;

  /// Probes the real exit of nodes [names] of the shown profile, two at a
  /// time; see [probeExitOf].
  Future<V3ExitBatch?> probeExitLocations(
    Iterable<String> names, {
    bool refresh = true,
  }) async {
    if (exitBatch != null) return null;
    final plan = await _ensurePlanForLocations();
    if (plan == null) return null;
    return probeExitOf(plan.profileId, [
      for (final n in names.toSet()) ?plan.nodeIds[n],
    ], refresh: refresh);
  }

  /// Probes the real exit of nodes [nodeIds] through profile [profileId],
  /// two at a time; [stopExitBatch] starts no new probe (running ones
  /// finish). Results update the nodes' locations as they arrive. Null when another batch runs or probing is unavailable.
  Future<V3ExitBatch?> probeExitOf(
    String profileId,
    List<String> nodeIds, {
    bool refresh = false,
  }) async {
    if (_disposed ||
        exitBatch != null ||
        !supports('node.location') ||
        !supports('compile.preview')) {
      return null;
    }
    final batch = exitBatch = V3ExitBatch(nodeIds.length);
    _notify();
    final queue = nodeIds.iterator;
    Future<void> worker() async {
      while (!_disposed && !batch.stopped && queue.moveNext()) {
        final id = queue.current;
        if (_locating.add(id)) _notify();
        try {
          final loc = await api.locateNode(
            id,
            exitProbe: true,
            profileId: profileId,
            refresh: refresh,
          );
          if (loc.country.isNotEmpty) {
            batch.found++;
            if (!_disposed) _locations[id] = loc;
          }
        } catch (_) {
          // A node that cannot be probed keeps what it had.
        } finally {
          _locating.remove(id);
        }
        batch.done++;
        _notify();
      }
    }

    try {
      await Future.wait([worker(), worker()]);
      return batch;
    } finally {
      exitBatch = null;
      _notify();
    }
  }

  /// Stops the running batch probe after the probes already started.
  void stopExitBatch() {
    final batch = exitBatch;
    if (batch == null || batch.stopped) return;
    batch.stopped = true;
    _notify();
  }

  // Only an explicit request may send a domain to a resolver. Associate
  // IDs using the compiled display names, including renamed/cross-source nodes.
  Future<int> locateNodes(
    Iterable<String> names, {
    bool allowDoh = false,
  }) async {
    final active = sessionSnapshot?.active;
    if (active == null ||
        !supports('node.location') ||
        !supports('compile.preview')) {
      return 0;
    }
    final seq = ++_lookups;
    final plan = await api.preview(active.profileId);
    bool current() =>
        !_disposed &&
        seq == _lookups &&
        sessionSnapshot?.active?.id == active.id;
    if (!current() || active.planId != plan.planId) return 0;
    _policy = plan;
    final queue = names.toSet().where(plan.nodeIds.containsKey).iterator;
    final result = <String, V3NodeLocation>{};
    Future<void> worker() async {
      while (current() && queue.moveNext()) {
        final id = plan.nodeIds[queue.current]!;
        final country = await api.country(id, allowDoh: allowDoh);
        if (country.isNotEmpty) {
          result[id] = V3NodeLocation(country: country, source: 'geoip');
        }
      }
    }

    await Future.wait([worker(), worker(), worker()]);
    if (!current()) return 0;
    _locations.addAll(result);
    _notify();
    return result.length;
  }

  Future<void> saveSettings(Map<String, Object?> patch) => _guard(() async {
    managedSettings = await api.updateSettings(patch);
  });

  /// Switches rule / global / direct. A daemon with `session.mode` applies it
  /// to the running core at once; an older one only saves it for the next
  /// connect.
  Future<void> setRunMode(String mode) => _guard(() async {
    if (!(hello?.operations.contains('session.mode') ?? false)) {
      managedSettings = await api.updateSettings({'mode': mode});
      return;
    }
    try {
      final result = await api.setMode(mode);
      managedSettings = {...managedSettings, 'mode': result.mode};
    } on V3ApiException {
      // A failed live switch still saved the mode: show what is saved.
      try {
        managedSettings = await api.settings();
      } on V3ApiException {
        // Keep the original error.
      }
      rethrow;
    }
  });

  Future<Uint8List?> exportBackup({String passphrase = ''}) async {
    Uint8List? data;
    await _guard(() async {
      data = await api.exportBackup(passphrase: passphrase);
    });
    return data;
  }

  Future<bool> importBackup(List<int> data, {String passphrase = ''}) async {
    return _restore(() => api.importBackup(data, passphrase: passphrase));
  }

  Future<bool> restoreCloud(
    DavAccount account,
    String name,
    String passphrase,
  ) =>
      _restore(() => api.davTransfer(account, name, passphrase, restore: true));

  Future<bool> _restore(Future<void> Function() restore) async {
    var ok = false;
    await _guard(() async {
      await restore();
      resetLocations();
      selectedProfileId = null;
      await _loadAll();
      ok = true;
    });
    return ok;
  }

  int _connectionRead = 0, _trafficRead = 0;
  Future<void> refreshConnections({bool silent = false}) async {
    final read = ++_connectionRead;
    final deployment = sessionSnapshot?.active?.id;
    bool current() =>
        !_disposed &&
        serving &&
        read == _connectionRead &&
        deployment == sessionSnapshot?.active?.id;
    if (_disposed || !serving) return;
    try {
      final sample = await api.connections();
      if (!current()) return;
      connectionsSnapshot = sample;
      if (!silent) lastError = null;
    } on V3ApiException catch (e) {
      if (!current()) return;
      if (e.sessionInactive || e.runtimeChanged) {
        connectionsSnapshot = null;
      } else if (!silent) {
        lastError = _describe(e);
      }
    }
    _notify();
  }

  Future<void> refreshTraffic() async {
    if (_disposed || !serving) return;
    final read = ++_trafficRead;
    final deployment = sessionSnapshot?.active?.id;
    bool current() =>
        !_disposed &&
        serving &&
        read == _trafficRead &&
        deployment == sessionSnapshot?.active?.id;
    try {
      final sample = await api.traffic();
      if (!current()) return;
      _setTraffic(sample);
    } on V3ApiException catch (e) {
      if (!current()) return;
      if (e.sessionInactive || e.runtimeChanged) {
        _setTraffic(null);
      }
    }
    _notify();
  }

  /// A new sample joins [trafficHistory]; null clears both.
  void _setTraffic(V3TrafficSnapshot? sample) {
    trafficSnapshot = sample;
    trafficHistory = sample == null
        ? const []
        : [
            ...trafficHistory.skip(trafficHistory.length >= 60 ? 1 : 0),
            (up: sample.upBytes, down: sample.downBytes),
          ];
  }

  Future<void> closeConnection(String id) => _guard(() async {
    await api.closeConnection(id);
    if (serving) {
      connectionsSnapshot = await api.connections();
    }
  });

  Future<void> closeAllConnections() => _guard(() async {
    await api.closeAllConnections();
    if (serving) {
      connectionsSnapshot = await api.connections();
    }
  });

  Future<bool> upsertOverride({
    String? id,
    String? profileId,
    required String name,
    required String kind,
    String? content,
    bool enabled = true,
    int priority = 0,
  }) async {
    var ok = false;
    await _guard(() async {
      await api.upsertOverride(
        id: id,
        profileId: profileId,
        name: name,
        kind: kind,
        content: content,
        enabled: enabled,
        priority: priority,
      );
      await _reloadShown();
      ok = true;
    });
    return ok;
  }

  Future<bool> deleteOverride(String id) async {
    var ok = false;
    await _guard(() async {
      await api.deleteOverride(id);
      await _reloadShown();
      ok = true;
    });
    return ok;
  }

  bool get canScanPrograms => !remote && supports('apps.scan');
  Future<List<V3Program>> scanPrograms(String kind) {
    if (!canScanPrograms) throw V3ApiException(403, 'Forbidden', 'Local only');
    return api.scanApps(kind, icons: true);
  }

  // A batch consists of individual daemon transactions. Return the committed
  // count so the UI can reload and report partial success without retrying.
  Future<int> _ruleWrites(
    String operation,
    Iterable<Future<void> Function()> changes,
  ) async {
    if (!supports(operation)) {
      _refuseOperation(operation);
      return 0;
    }
    var count = 0;
    await _guard(() async {
      for (final change in changes) {
        if (_disposed) break;
        await change();
        count++;
        preview = null;
      }
    });
    return count;
  }

  Future<int> saveRules(RuleSet set, List<V3Rule> rows, {bool? active}) =>
      _ruleWrites(
        '${set.operation}.upsert',
        rows.map(
          (r) => () async {
            await api.saveRule(set, r, active: active);
          },
        ),
      );
  Future<int> deleteRule(RuleSet set, String id) =>
      _ruleWrites('${set.operation}.delete', [() => api.deleteRule(set, id)]);
  Future<int> reorderRules(RuleSet set, List<V3Rule> rows) =>
      _ruleWrites('${set.operation}.reorder', [
        () => api.orderRules(
          set,
          rows.map((r) => r.id!).toList(),
          profileId: rows.first.profileId,
          position: rows.first.position,
        ),
      ]);
  Future<int> addMembers(
    String profile,
    String group,
    String kind,
    List<String> values,
    String position,
  ) => _ruleWrites(
    'addition.add',
    values.map(
      (value) => () async {
        await api.addMember(profile, group, kind, value, position);
      },
    ),
  );
  Future<int> removeMember(String id) =>
      _ruleWrites('addition.delete', [() => api.removeMember(id)]);

  /// Saves [fields] of a profile just imported; false when that failed,
  /// which leaves the profile as imported and shows no error.
  Future<bool> saveImportedSettings(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    try {
      await api.updateProfile(profileId, fields);
    } catch (_) {
      return false;
    }
    await _guard(_reloadShown);
    return true;
  }

  Future<bool> updateProfileSettings(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    var ok = false;
    await _guard(() async {
      await api.updateProfile(profileId, fields);
      await _reloadShown();
      await _loadPolicy();
      ok = true;
    });
    return ok;
  }

  /// Persists the user-chosen home primary selector group (or null to clear)
  /// without disrupting an active engine deployment.
  Future<bool> setPrimaryGroup(String profileId, String? groupName) =>
      updateProfileSettings(profileId, {'primaryGroup': groupName});

  Future<bool> setProfileRuleSource(
    String profileId,
    String? ruleSource,
  ) async {
    var ok = false;
    await _guard(() async {
      await api.updateProfile(profileId, {'ruleSource': ruleSource});
      await _reloadShown();
      if (sessionSnapshot?.active?.profileId == profileId &&
          allows('session.submit')) {
        await _connect(profileId);
      }
      ok = true;
    });
    return ok;
  }

  Future<bool> setBorrow({
    required String profileId,
    String? sourceProfileId,
    required String group,
    String? mode,
    List<String>? nodeIds,
    bool? userSet,
    bool remove = false,
  }) async {
    var ok = false;
    await _guard(() async {
      await api.setBorrow(
        profileId: profileId,
        sourceProfileId: sourceProfileId,
        group: group,
        mode: mode,
        nodeIds: nodeIds,
        userSet: userSet,
        remove: remove,
      );
      await _reloadShown();
      if (sessionSnapshot?.active?.profileId == profileId &&
          allows('session.submit')) {
        await _connect(profileId);
      }
      ok = true;
    });
    return ok;
  }

  Future<bool> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    bool? favorite,
    bool? hidden,
    ({Map<String, Object?>? value})? userPatch,
    String? engine,
    bool? needsReview,
  }) async {
    if (!canEditNodes) {
      _refuseOperation('node.update');
      return false;
    }
    var ok = false;
    Object? reloadError;
    await _guard(() async {
      await api.updateNode(
        nodeId,
        remark: remark,
        clearRemark: clearRemark,
        favorite: favorite,
        hidden: hidden,
        userPatch: userPatch,
        engine: engine,
        needsReview: needsReview,
      );
      ok = true;
      // A failed cache read must not report a committed write as failed:
      // the caller must not retry an update that the daemon already saved.
      try {
        await _loadProfiles();
      } catch (e) {
        reloadError = e;
      }
    });
    if (ok && reloadError != null && !_disposed) {
      lastError = reloadError.toString();
      lastErrorCode = 'RefreshFailed';
      _notify();
    }
    return ok;
  }

  /// Whether this client may open, edit, create, delete or export nodes:
  /// a remote viewer or operator is not offered what it would be refused.
  bool get canEditNodes => supports('node.detail') && supports('node.update');
  bool get canCreateNodes => supports('library.node');
  bool get canDeleteNodes => supports('node.delete');
  bool get canExportNodes => supports('node.export');

  void _refuseOperation(String operation) {
    lastError = 'Forbidden: $operation';
    lastErrorCode = 'Forbidden';
    _notify();
  }

  /// A read for the node editor; failures reach the caller.
  Future<V3NodeDetail> nodeDetail(String nodeId) async {
    if (!canEditNodes) {
      _refuseOperation('node.detail');
      throw V3ApiException(403, 'Forbidden', 'node.detail is not permitted');
    }
    return api.nodeDetail(nodeId);
  }

  /// A read; `409 NotExportable` reaches the caller for an Xray-only node.
  Future<V3NodeExport> exportNode(String nodeId) async {
    if (!canExportNodes) {
      _refuseOperation('node.export');
      throw V3ApiException(403, 'Forbidden', 'node.export is not permitted');
    }
    return api.exportNode(nodeId);
  }

  /// Stores a node filled in by hand; null on failure.
  Future<V3CreatedNode?> createNode(
    Map<String, Object?> spec, {
    String? engine,
    required bool pick,
  }) async {
    if (!canCreateNodes) {
      _refuseOperation('library.node');
      return null;
    }
    V3CreatedNode? created;
    Future<void> edit() async {
      created = await api.createLibraryNode(spec, engine: engine, pick: pick);
    }

    await (pick ? _libraryEdit(edit) : _catalogEdit(edit));
    return created;
  }

  Future<void> archiveNode(String nodeId) =>
      _libraryEdit(() => api.archiveNode(nodeId));

  /// Deletes an own or stale node; false on failure (`ProfileInUse` while a session
  /// holds it).
  Future<bool> deleteNode(String nodeId) async {
    if (!canDeleteNodes) {
      _refuseOperation('node.delete');
      return false;
    }
    var ok = false;
    await _catalogEdit(() async {
      await api.deleteNode(nodeId);
      ok = true;
    });
    return ok;
  }

  /// Re-reads the profile the details show.
  Future<void> _reloadShown() async {
    final id = selectedProfileDetail?.profile.id ?? selectedProfileId;
    preview = null;
    selectedProfileDetail = id == null ? null : await api.profileDetail(id);
    final lib = library;
    if (lib != null) {
      libraryDetail = lib.id == id
          ? selectedProfileDetail
          : await api.profileDetail(lib.id);
    }
    await _loadPolicy();
  }

  Future<void> _command(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) => _guard(() => _submitCommand(command, payload));

  Future<void> _submitCommand(
    String command, [
    V3Payload payload = const V3Payload(),
  ]) async {
    final receipt = await api.submit(command, payload);
    await _loadSnapshot();
    if (!receipt.succeeded) {
      final failure = receipt.failure ?? receipt.recoveryFailure;
      final message = failure?.message ?? '$command ended ${receipt.status}';
      throw V3ApiException(
        0,
        failure?.code ?? receipt.status,
        receipt.changed.isEmpty
            ? message
            : '$message (${tr('部分完成，已切换：{0}', [receipt.changed.join(' → ')])})',
      );
    }
  }

  /// Runs one user command at a time: a command while another runs is
  /// dropped, never sent alongside it. Nothing inside an action calls
  /// [_guard] again.
  Future<void> _guard(Future<void> Function() action) async {
    if (_disposed || busy) return;
    busy = true;
    _notify();
    try {
      await action();
      lastError = null;
      lastErrorCode = null;
    } on V3ApiException catch (e) {
      lastError = _describe(e);
      lastErrorCode = e.code;
      if (e.staleGeneration || e.code == 'StaleEpoch') {
        // Someone else changed the session; show what it is now.
        try {
          await _loadSnapshot();
          await _followCatalog();
        } on V3ApiException {
          // Keep the original error.
        }
      }
    } on FormatException catch (e) {
      lastError = 'InvalidResponse: ${e.message}';
      lastErrorCode = null;
    } finally {
      busy = false;
      _notify();
    }
  }

  static String _describe(V3ApiException e) => switch (e.code) {
    'StaleGeneration' ||
    'StaleEpoch' => 'StaleGeneration: the session changed elsewhere; refreshed',
    _ => e.toString(),
  };

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    desktopWindowHidden.removeListener(_visibilityChanged);
    unawaited(_notices.close());
    _cancelProbes();
    _timer?.cancel();
    _telemetryTimer?.cancel();
    super.dispose();
  }
}

/// A batch exit probe: how many nodes, how many finished and found a
/// country, and whether it was stopped.
class V3ExitBatch {
  V3ExitBatch(this.total);

  final int total;
  int done = 0;
  int found = 0;
  bool stopped = false;
}
