// Read-only projection of mimoxd for the pages, plus the user's
// commands. Every write goes through the daemon; nothing is decided here.

import 'dart:async';

import 'package:flutter/foundation.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../platform/daemon_process.dart' show LaunchException;
import '../platform/host_bridge.dart';
import '../ui/desktop_visibility.dart';
import 'catalog_editor.dart';
import 'lan_follower.dart';
import 'node_locations.dart';
import 'node_probes.dart';
import 'session_telemetry.dart';

/// The session of one daemon and the catalog shown with it. The state that
/// changes on its own terms lives in [probes], [locations] and [telemetry];
/// [editor] changes the catalog.
class AppController extends ChangeNotifier {
  AppController(
    this.api, {
    this.refreshEvery = const Duration(seconds: 3),
    this.telemetryEvery = const Duration(seconds: 2),
    this.hostBridge,
    this.revive,
    this.captureIsVpn = false,
    this.remote = false,
  }) : assert(
         !remote || (hostBridge == null && !captureIsVpn),
         'a remote router never drives the VPN of this device',
       );

  final DaemonApi api;

  late final probes = NodeProbes(this);
  late final locations = NodeLocations(this);
  late final editor = CatalogEditor(this);
  late final telemetry = SessionTelemetry(this, telemetryEvery);
  late final _lan = LanFollower(this);

  /// Optional Android host bridge (`mimox/app`). Null on desktop.
  final HostBridge? hostBridge;

  /// Starts the local control plane again once it is gone; false when it is
  /// not. Null for one this app cannot start.
  final Future<bool> Function()? revive;

  /// When true (Android VPN mode), connect/switch always sends
  /// `systemProxy: true` because capture is the VPN TUN itself.
  final bool captureIsVpn;

  /// Controls a router's remote listener: the UI offers only what [allows].
  final bool remote;

  /// Whether the daemon lets this client use [operation]. Locally every
  /// operation is offered as before; remotely only those the role's hello
  /// lists.
  bool allows(String operation) =>
      !remote || (hello?.operations.contains(operation) ?? false);

  /// Whether the daemon offers [operation] to this client at all: its
  /// platform, version or the client's remote role may lack it.
  bool supports(String operation) =>
      hello?.operations.contains(operation) ?? false;

  /// How often the session is re-inspected; inspection is what notices an
  /// external program changing the system proxy.
  final Duration refreshEvery;

  /// How often live traffic and connections are read while on screen.
  final Duration telemetryEvery;

  DaemonHello? hello;
  List<Profile> profiles = const [];
  String? selectedProfileId;
  ProfileDetail? selectedProfileDetail;

  /// The node library's members and own nodes, while there is a library.
  ProfileDetail? libraryDetail;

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
  final Map<String, ProfileDetail> nodeLists = {};

  /// Takeover chosen while disconnected, sent with the next start; null
  /// until the user picks one (the daemon's default then applies).
  bool? _preCapture;
  String? _prePrivileged;
  void Function(bool)? _onCapturePref;
  void Function(String)? _onPrivilegedPref;

  /// Restores and persists desktop takeover preferences across restarts.
  void configureDesktopTakeover({
    bool? initialCapture,
    String? initialPrivileged,
    void Function(bool)? onCaptureChanged,
    void Function(String)? onPrivilegedChanged,
  }) {
    if (initialCapture != null && _preCapture == null) {
      _preCapture = initialCapture;
    }
    if (initialPrivileged != null && _prePrivileged == null) {
      _prePrivileged = initialPrivileged;
    }
    _onCapturePref = onCaptureChanged;
    _onPrivilegedPref = onPrivilegedChanged;
  }

  CompilePreview? preview;
  SessionSnapshot? sessionSnapshot;
  LiveGroups liveGroups = const LiveGroups([]);
  CompilePreview? _policy;
  CompilePreview? get policy =>
      _policy?.profileId == shownProfileId ? _policy : null;

  /// True when [proxyGroups] comes from a live Mihomo runtime query, rather
  /// than the offline static compilation preview.
  bool get isLiveGroups => serving && liveGroups.groups.isNotEmpty;

  /// Offline static compiled preview groups only.
  List<ProxyGroup> get previewProxyGroups => policy?.policyGroups ?? const [];

  List<ProxyGroup> get proxyGroups =>
      isLiveGroups ? liveGroups.groups : previewProxyGroups;

  /// The profile whose policy is shown: the one running, else the selected.
  String? get shownProfileId =>
      sessionSnapshot?.active?.profileId ?? selectedProfileId;

  Future<void> loadPolicy() async {
    if (!supports('compile.preview')) return;
    final id = shownProfileId;
    if (_policy?.profileId != id) {
      probes.clear();
      _policy = null;
    }
    if (id == null) return;
    try {
      final next = await api.preview(id);
      if (id == shownProfileId) {
        if (_policy?.planId != next.planId && !live) probes.clear();
        _policy = next;
        unawaited(locations.locate());
      }
    } on ApiException {
      // An incomplete profile still has a usable catalog and can be edited.
      if (_policy?.profileId == id) _policy = null;
    }
  }

  /// [policy], compiled now when there is none yet; null when it cannot be.
  Future<CompilePreview?> ensurePolicy() async {
    final id = shownProfileId;
    if (id == null || !supports('compile.preview')) return null;
    if (policy case final shown?) return shown;
    try {
      final compiled = await api.preview(id);
      if (!disposed && id == shownProfileId) _policy = compiled;
      return compiled;
    } catch (_) {
      return null;
    }
  }

  /// When this client first saw the current deployment serving.
  DateTime? servingSince;

  /// The daemon's code for [lastError] from the last guarded action.
  String? lastErrorCode;

  /// Desktop preference: hide to tray on window close button instead of exit.
  bool closeToTray = true;

  ManagedSettings settings = ManagedSettings();

  /// The last failure, ready to show; cleared by the next success.
  String? lastError;
  String? get displayError =>
      lastError == null ? null : describeError(lastError!);

  void dismissError() {
    lastError = null;
    lastErrorCode = null;
    changed();
  }

  /// A command is running; the UI disables other commands meanwhile.
  bool busy = false;

  Timer? _timer;
  bool _disposed = false;
  bool get disposed => _disposed;
  bool _refreshing = false;

  SessionCapabilities get capabilities =>
      sessionSnapshot?.capabilities ??
      hello?.capabilities ??
      const SessionCapabilities();

  PrivilegedCapabilities? get localCapture =>
      remote || hostBridge != null ? null : capabilities.privileged;
  bool get canTun => localCapture?.canTun ?? false;
  bool get canProxify => localCapture?.canProxify ?? false;
  bool get canConfigureProcesses =>
      (canTun || canProxify) && supports('proxifierRule.list');

  bool get serving => sessionSnapshot?.serving ?? false;

  /// A deployment runs (or is being repaired): takeover changes act on it.
  bool get live => sessionSnapshot?.active != null;

  /// The running session shares where it should. The automatic address may
  /// differ while a TUN holds the default route; the running one stays right
  /// as long as the machine still has it.
  bool get lanCurrent {
    final listening = sessionSnapshot?.active?.lanAddress ?? '';
    return listening.isNotEmpty &&
        (settings.lanAddress.isEmpty
            ? settings.lanAddresses.contains(listening)
            : listening == settings.lanNext);
  }

  Profile? get library => profiles.where((p) => p.isLibrary).firstOrNull;

  /// The own node the library runs alone, when [p] is that library.
  CatalogNode? soloNodeOf(Profile p) => !p.isLibrary || p.soloNode == null
      ? null
      : libraryDetail?.ownNodes.where((n) => n.id == p.soloNode).firstOrNull;

  /// How [p] reads where the profile in use is named.
  String nameInUse(Profile p) => soloNodeOf(p)?.label ?? p.name;

  /// Whether [p] has something to run: a library needs a member or a
  /// single own node; an empty library only holds rule choices.
  bool isRunnable(Profile p) =>
      !p.isLibrary || (p.nodeCount ?? 0) > 0 || p.soloNode != null;

  /// Something the power button or the tray could start.
  bool get hasRunnableProfile => profiles.any(isRunnable);

  /// Whether this client may make [p] (with [soloNode] for the library)
  /// the profile in use: it must be runnable then, a live session needs
  /// `session.submit` for the switch, and changing the library's single
  /// node needs `profile.update`.
  bool canActivateProfile(Profile p, {String? soloNode}) {
    if (p.isLibrary && soloNode == null && (p.nodeCount ?? 0) == 0) {
      return false;
    }
    if (live && !allows('session.submit')) return false;
    return !p.isLibrary || p.soloNode == soloNode || allows('profile.update');
  }

  /// The system proxy chosen: what the session requests while live, the
  /// pre-selection otherwise (only when this platform supports system proxy).
  bool get wantCapture => live
      ? sessionSnapshot?.capture.requested ?? false
      : capabilities.captureSupported && (_preCapture ?? false);

  /// The privileged mode chosen while disconnected (`off`, `tun`,
  /// `tun_only` or `proxify`).
  String get preselectedPrivileged {
    if (localCapture == null) return 'off';
    return _prePrivileged ?? 'off';
  }

  /// Chooses the system proxy for the next start.
  void preselectCapture(bool on) {
    if (live) return;
    _preCapture = on;
    _onCapturePref?.call(on);
    changed();
  }

  /// Chooses the privileged takeover for the next start.
  void preselectPrivileged(String mode) {
    if (live) return;
    _prePrivileged = mode;
    _onPrivilegedPref?.call(mode);
    changed();
  }

  String get runMode => settings.mode;

  String get activeProfileName {
    final activeId = sessionSnapshot?.active?.profileId;
    if (activeId == null) return '';
    for (final p in profiles) {
      if (p.id == activeId) return nameInUse(p);
    }
    return activeId;
  }

  void setCloseToTray(bool value) {
    if (closeToTray == value) return;
    closeToTray = value;
    changed();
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
    telemetry.sync();
  }

  bool _paused = false;
  bool get paused => _paused || _disposed;

  /// [start] has loaded once; the periodic refresh runs whenever not [_paused].
  bool _started = false;

  @visibleForTesting
  bool get hasRefreshTimer => _timer != null;

  // Keep the session refresh, tray actions and the running deployment alive.
  // Only display samples can be discarded when the window disappears.
  void _visibilityChanged() {
    if (_disposed) return;
    telemetry.sync();
    if (desktopWindowHidden.value) {
      telemetry.hide();
    } else if (!_paused && _started) {
      unawaited(refreshSession());
      unawaited(telemetry.tick());
    }
  }

  /// Loads everything once and starts the periodic session refresh.
  Future<void> start() async {
    await run(() async {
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
      final primary = liveGroups.primary;
      try {
        await _loadSnapshot();
      } on ApiException catch (e) {
        if (e.code != 'Transport' || !await _revive()) rethrow;
      }
      // Bound, or its mode switched, on another device: what is saved
      // changed too.
      if (primary != null &&
          liveGroups.primary != null &&
          primary != liveGroups.primary) {
        _catalogStale = true;
      }
      // A command begun meanwhile keeps the catalog it was given for.
      if (!busy) await _followCatalog();
      if (lastError != null && lastError == _transportError) lastError = null;
    } on ApiException catch (e) {
      lastError = _transportError = e.toString();
    } finally {
      _refreshing = false;
      changed();
    }
    await _lan.follow();
  }

  String? _transportError;

  /// The control plane can end at any time (Android ends `:core`, mimoxd
  /// crashes), and the session with it: starts it again and reads what is
  /// left. Nothing runs when that fails. False when it had not ended.
  Future<bool> _revive() async {
    final wasLive = live;
    try {
      if (!(await revive?.call() ?? false)) return false;
      await _loadSnapshot();
      return true;
    } on LaunchException catch (e) {
      sessionSnapshot = null;
      liveGroups = const LiveGroups([]);
      servingSince = null;
      telemetry.clear();
      throw ApiException(0, 'Transport', e.message);
    } finally {
      if (wasLive && !live) announce(tr('后台服务意外退出，VPN 已断开，请重新连接。'));
    }
  }

  /// The session before the profiles: the default selection looks at the
  /// deployment in use, so it must not depend on which answer comes first.
  Future<void> _loadAll() async {
    await Future.wait([_loadSnapshot(), loadSettings()]);
    _adoptCatalog();
    await loadProfiles();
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
      probes.clear();
      locations.clear();
    }
    _catalogEpoch = epoch;
    _catalogStale = true;
    api.catalogEpoch = epoch;
    return replaced;
  }

  /// Re-reads everything once a restore elsewhere replaced the catalog; a
  /// read that fails is repeated by the next refresh.
  Future<void> _followCatalog() async {
    if (_catalogEpoch == null) return;
    if (_adoptCatalog()) {
      catalogReplacements++;
      announce(tr('配置资料已在别处恢复，已重新载入。'));
      changed();
    }
    if (!_catalogStale) return;
    await loadSettings();
    await loadProfiles();
  }

  Future<void> loadProfiles() async {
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
    await loadPolicy();
  }

  /// What the power button starts with nothing chosen: the profile in use,
  /// else the last remembered runnable profile, else the library when it was
  /// left running one own node, else the first subscription or file, else a
  /// library that can run.
  Profile? _defaultProfile() {
    final active = sessionSnapshot?.active?.profileId;
    final last = settings.lastProfileId;
    return profiles.where((p) => p.id == active).firstOrNull ??
        profiles.where((p) => p.id == last && isRunnable(p)).firstOrNull ??
        profiles.where((p) => p.isLibrary && p.soloNode != null).firstOrNull ??
        profiles.where((p) => !p.isLibrary).firstOrNull ??
        profiles.where(isRunnable).firstOrNull;
  }

  Future<void> _rememberLastProfile(String profileId) async {
    if (settings.lastProfileId == profileId) return;
    final patch = {'lastProfileId': profileId};
    settings = settings.patched(patch);
    if (!supports('settings.set')) return;
    try {
      settings = await api.updateSettings(patch);
    } on ApiException {
      // Not worth failing a start over: this client still remembers it.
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
        : const LiveGroups([]);
    if (read != _snapshotReads) return;
    final wasServing = serving;
    final moved = snapshot.active?.id != sessionSnapshot?.active?.id;
    if (moved) {
      locations.clear();
      probes.clear();
    }
    if (moved || !snapshot.serving) telemetry.clear();
    if (!snapshot.serving) {
      servingSince = null;
    } else if (moved || servingSince == null) {
      servingSince = DateTime.now();
    }
    sessionSnapshot = snapshot;
    liveGroups = groups;
    if (moved && snapshot.active != null) {
      final activeId = snapshot.active!.profileId;
      if (profiles.isEmpty || profiles.any((p) => p.id == activeId)) {
        selectedProfileId = activeId;
      }
      settings = settings.patched({'lastProfileId': activeId});
    }
    telemetry.sync();
    if (moved && profiles.isNotEmpty && policy == null) await loadPolicy();
    if (wasServing && !moved && snapshot.core.observed == 'unknown') {
      announce(tr('内核意外退出，请断开后重新连接。'));
    }
    if (moved || (!wasServing && snapshot.serving)) {
      unawaited(locations.locate());
    }
  }

  Future<LiveGroups> _groupsOrEmpty() async {
    try {
      return await api.proxies();
    } on ApiException catch (e) {
      // The deployment moved between inspect and the query; the next
      // refresh reads the new one.
      if (e.runtimeChanged || e.sessionInactive) return const LiveGroups([]);
      rethrow;
    }
  }

  Future<void> loadSettings() async {
    settings = await api.settings();
  }

  Future<void> selectProfile(String id) => run(() async {
    selectedProfileId = id;
    preview = null;
    final p = profiles.where((x) => x.id == id).firstOrNull;
    if (!live && p != null && isRunnable(p)) {
      await _rememberLastProfile(id);
    }
    selectedProfileDetail = await api.profileDetail(id);
    await loadPolicy();
  });

  Future<void> _adoptImport(String id) async {
    if (!live) await _rememberLastProfile(id);
    await showNewProfile(id);
  }

  /// Reads the profiles again and selects the new profile [id].
  Future<void> showNewProfile(String id) async {
    selectedProfileId = id;
    selectedProfileDetail = null;
    await _readBack(loadProfiles);
  }

  /// Shows what a finished change left. A [read] that fails does not undo the
  /// change, so it is not the user's to repeat: the next refresh reads again.
  Future<void> _readBack(Future<void> Function() read) async {
    _catalogStale = true;
    try {
      await read();
    } on ApiException {
      // _catalogStale asks the next refresh for it.
    }
  }

  /// Imports the subscription at [url]; null when it failed ([lastError]
  /// says why).
  Future<Profile?> importUrl(
    String url, {
    String? name,
    String? userAgent,
  }) async {
    Profile? out;
    await run(() async {
      final p = await api.importProfile(
        url: url,
        name: name,
        userAgent: userAgent,
      );
      await _adoptImport(p.id);
      out = p;
    });
    return out;
  }

  Future<void> importFile(List<int> content, {String? name}) => run(() async {
    final p = await api.importProfile(content: content, name: name);
    await _adoptImport(p.id);
  });

  /// Null when the refresh failed ([lastError] says why).
  Future<RefreshResult?> refreshProfile(String id) async {
    RefreshResult? result;
    await run(() async {
      result = await api.refreshProfile(id);
      selectedProfileDetail = null;
      await loadProfiles();
      await _loadSnapshot();
    });
    return result;
  }

  /// [ids] of [profileId]'s nodes, as the daemon lists them now.
  Future<List<CatalogNode>> nodesOf(String profileId, List<String> ids) async {
    final d = await api.profileDetail(profileId);
    return [
      for (final n in [...d.nodes, ...d.ownNodes])
        if (ids.contains(n.id)) n,
    ];
  }

  Future<void> deleteProfile(String id) => run(() async {
    await api.deleteProfile(id);
    if (settings.lastProfileId == id) {
      settings = settings.patched({'lastProfileId': null});
    }
    await loadProfiles();
  });

  Future<void> previewSelected([String? profileId]) => run(() async {
    final id = profileId ?? selectedProfileId;
    if (id != null) preview = await api.preview(id);
  });

  /// Starts [profileId], or switches to it when a deployment is live.
  /// On Android ([hostBridge] set), requests VPN consent first and aborts
  /// without submitting when declined; [captureIsVpn] pins `systemProxy`
  /// to `true`.
  Future<void> connect(String profileId, {bool? capture, String? privileged}) =>
      run(() async {
        await activate(profileId, capture: capture, privileged: privileged);
        probes.checkExit();
      });

  /// A start carries the takeover chosen beforehand unless the caller
  /// names one; a switch keeps the running takeover.
  Future<void> activate(
    String profileId, {
    bool? capture,
    String? privileged,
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
      CommandPayload(
        profileId: profileId,
        capture: captureIsVpn
            ? true
            : capture ??
                  (start && capabilities.captureSupported ? _preCapture : null),
        privileged: privileged ?? (canUsePrePriv ? pre : null),
      ),
    );
  }

  /// Tapping a profile card: switches to it while a deployment is live
  /// (also while it is being repaired); otherwise it becomes what the power
  /// button starts. With [soloNode] the library runs that own node alone.
  Future<void> useProfile(String profileId, {String? soloNode}) =>
      run(() async {
        final p = profiles.where((x) => x.id == profileId).firstOrNull;
        if (p != null && !canActivateProfile(p, soloNode: soloNode)) {
          throw ApiException(
            0,
            'Forbidden',
            'this profile cannot be used from this client now',
          );
        }
        if (p != null && p.isLibrary && p.soloNode != soloNode) {
          await api.updateProfile(profileId, {'soloNode': soloNode});
          await loadProfiles();
        }
        if (live) {
          await activate(profileId);
        } else {
          await _rememberLastProfile(profileId);
        }
        selectedProfileId = profileId;
        preview = null;
        selectedProfileDetail = await api.profileDetail(profileId);
        await loadPolicy();
        probes.checkExit();
      });

  /// Makes library node [nodeId] the exit of the whole library, on the
  /// library's rules. Where the library is what runs, its groups change on
  /// the engine only: the caller selects the node once this returns.
  Future<void> useLibraryNode(String nodeId) => run(() async {
    final lib = library;
    if (lib == null) return;
    final running = sessionSnapshot?.active?.profileId == lib.id;
    final alone = lib.soloNode != null;
    if (!running) await api.rememberExit(lib.id, nodeId);
    if (alone) {
      await api.updateProfile(lib.id, {'soloNode': null});
      await loadProfiles();
    }
    if (!live) {
      await _rememberLastProfile(lib.id);
    } else if (!running || alone) {
      await activate(lib.id);
    }
    selectedProfileId = lib.id;
    preview = null;
    selectedProfileDetail = await api.profileDetail(lib.id);
    await loadPolicy();
  });

  Future<void> setOwnNodeRules(String rules) => run(() async {
    settings = await api.updateSettings({'ownNodeRules': rules});
    final lib = library;
    if (lib?.soloNode == null) return;
    if (sessionSnapshot?.active?.profileId == lib!.id) await activate(lib.id);
    await loadPolicy();
  });

  /// Makes the node library if there is none yet and shows it, so its
  /// rule source can be set before it has nodes. It is not selected: an
  /// empty library is not something to start. Only on the user's request:
  /// a fresh install keeps an empty catalog until then (the first pick or
  /// own-node import makes the library on the daemon's side).
  Future<void> ensureLibrary() => run(() async {
    final id = await api.ensureLibrary();
    preview = null;
    selectedProfileDetail = await api.profileDetail(id);
    await loadProfiles();
  });

  /// Shows the nodes of [profileId]'s card, or hides them.
  Future<void> toggleNodeList(String profileId) async {
    if (nodeLists.remove(profileId) != null) {
      changed();
      return;
    }
    await run(() async {
      nodeLists[profileId] = await api.profileDetail(profileId);
    });
  }

  Future<void> addToLibrary(String nodeId) =>
      editCatalog(library: true, () => api.addLibraryPick(nodeId));

  Future<void> removeFromLibrary(String nodeId) =>
      editCatalog(library: true, () => api.removeLibraryPick(nodeId));

  Future<void> reorderLibrary(List<String> nodeIds) =>
      editCatalog(library: true, () => api.reorderLibraryPicks(nodeIds));

  /// What importing each of [texts] would do; null when that could not be
  /// read.
  Future<List<ImportPreview>?> previewLinks(List<String> texts) async {
    List<ImportPreview>? result;
    await run(() async {
      final previews = <ImportPreview>[];
      for (final text in texts) {
        try {
          previews.add(await api.previewOwnNodes(text));
        } on ApiException catch (e) {
          if (e.code != 'SourceRejected') rethrow;
          previews.add(ImportPreview.refused(e.message));
        }
      }
      result = previews;
    });
    return result;
  }

  /// Stores the nodes of [texts] as own nodes and puts them into [target];
  /// a session running that follows with a switch. A refused text does not
  /// stop the others and is reported last; null when all were.
  Future<OwnImport?> importLinks(
    List<String> texts,
    ImportTarget target,
  ) async {
    OwnImport? result;
    await run(() async {
      ApiException? refused;
      for (final text in texts) {
        try {
          final one = await api.importOwnNodes(text, target);
          result = result?.and(one) ?? one;
        } on ApiException catch (e) {
          refused = e;
        }
      }
      if (result != null) {
        await _readBack(loadProfiles);
        if (target.pick) await _followLibrary();
        if (target.groups.isNotEmpty) await reapply(target.profileId!);
      }
      if (refused != null) throw refused;
    });
    return result;
  }

  /// Copies a node of a running provider into the library; null when it
  /// could not.
  Future<({String libraryId, String nodeId})?> copyProviderNode(
    String provider,
    String name,
  ) async {
    ({String libraryId, String nodeId})? copy;
    await run(() async {
      copy = await api.copyProviderNode(provider, name);
      await loadProfiles();
      await _followLibrary();
    });
    return copy;
  }

  /// Applies a change of [profileId] where it is what runs.
  Future<void> reapply(String profileId) async {
    if (sessionSnapshot?.active?.profileId == profileId &&
        allows('session.submit')) {
      await activate(profileId);
    }
  }

  /// Changes the catalog, then reads every list the profiles page shows.
  /// With [library] the change is to the library's members: when the whole
  /// library is what runs, the deployment follows with a switch; a library
  /// left empty is not compiled, and the user is told to add a node or
  /// disconnect.
  Future<void> editCatalog(
    Future<void> Function() edit, {
    bool library = false,
  }) => run(() async {
    await edit();
    await loadProfiles();
    if (library) await _followLibrary();
  });

  Future<void> _followLibrary() async {
    final lib = library;
    if (lib == null || !live || sessionSnapshot?.active?.profileId != lib.id) {
      return;
    }
    if (!isRunnable(lib)) {
      throw ApiException(
        0,
        'LibraryEmpty',
        'the node library is now empty; add a node or disconnect',
      );
    }
    await reapply(lib.id);
  }

  /// Applies a finished subscription refresh to the live deployment.
  Future<void> applyPending() {
    final profile = sessionSnapshot?.active?.profileId;
    if (profile == null) return Future.value();
    final effectiveProxy = captureIsVpn ? true : null;
    return run(() async {
      await _ensureVpnConsent();
      await _submitCommand(
        'switch',
        CommandPayload(profileId: profile, capture: effectiveProxy),
      );
    });
  }

  Future<void> _ensureVpnConsent() async {
    final bridge = hostBridge;
    if (bridge == null) return;
    final granted = await bridge.prepareVpn();
    if (!granted) {
      throw ApiException(0, 'PermissionDenied', 'VPN permission was declined');
    }
  }

  Future<void> disconnect() => _command('stop');

  Future<void> setCapture(bool enabled) => run(() async {
    await _submitCommand('setSystemProxy', CommandPayload(capture: enabled));
    _preCapture = enabled;
    _onCapturePref?.call(enabled);
  });

  Future<void> setPrivilegedMode(String mode) => run(() async {
    await _submitCommand('set_privileged', CommandPayload(privileged: mode));
    _prePrivileged = mode;
    _onPrivilegedPref?.call(mode);
  });

  /// Restores automatic selection on a fixed URLTest / Fallback group. The
  /// daemon unpins, confirms and clears the saved pin in one command.
  Future<void> unpinProxy(String group) => run(() async {
    await _submitCommand('unpin', CommandPayload(group: group));
    await loadPolicy();
  });

  /// Fetch the providers that saved choices wait for, then apply them.
  Future<void> reconcileProviders() => run(() async {
    await _submitCommand('reconcile_providers');
    await loadPolicy();
  });

  /// [restore]: write back the saved original values; otherwise keep the
  /// current values and forget MimoX's receipt.
  Future<void> repairCapture({required bool restore}) => _command(
    'repairSystemProxy',
    CommandPayload(action: restore ? 'restoreOriginal' : 'keepCurrent'),
  );

  Future<void> selectProxy(String group, String member) =>
      selectPath([(group, member)]);

  /// Makes [member], which may sit in a nested group of [group], the exit of
  /// [group] on the running engine: the daemon switches every group on the
  /// shortest path down to it.
  Future<void> selectThrough(String group, String member) => run(() async {
    if (!serving) return;
    await _submitCommand(
      'select',
      CommandPayload(group: group, member: member, path: true),
    );
  });

  Future<void> selectPath(List<(String, String)> steps) => run(() async {
    final deployment = sessionSnapshot?.active?.id;
    var plan = policy;
    if (plan == null) {
      await loadPolicy();
      plan = policy;
    }
    for (final (group, member) in steps) {
      if (_disposed || sessionSnapshot?.active?.id != deployment) return;
      if (deployment != null) {
        if (!serving) return;
        // The daemon saves a confirmed choice itself; never write it twice.
        await _submitCommand(
          'select',
          CommandPayload(group: group, member: member),
        );
        continue;
      }
      if (plan == null || !allows('selection.set')) continue;
      final node = plan.nodeIds[member];
      final key = node != null
          ? 'node'
          : plan.groups.contains(member)
          ? 'group'
          : 'builtin';
      if (key == 'builtin' && !builtinProxies.contains(member)) {
        continue;
      }
      await api.remember(plan.profileId, group, {key: node ?? member});
    }
    if (plan != null) await loadPolicy();
  });

  /// Things MimoX did on its own that the user should hear about.
  Stream<String> get notices => _notices.stream;
  void announce(String notice) {
    if (!_disposed) _notices.add(notice);
  }

  final _notices = StreamController<String>.broadcast();

  Future<void> saveSettings(Map<String, Object?> patch) => run(() async {
    settings = await api.updateSettings(patch);
  });

  /// Switches rule / global / direct. A daemon with `session.mode` applies it
  /// to the running core at once; an older one only saves it for the next
  /// connect.
  Future<void> setRunMode(String mode) => run(() async {
    if (!supports('session.mode')) {
      settings = await api.updateSettings({'mode': mode});
      return;
    }
    try {
      final result = await api.setMode(mode);
      settings = settings.patched({'mode': result.mode});
    } on ApiException {
      // A failed live switch still saved the mode: show what is saved.
      try {
        settings = await api.settings();
      } on ApiException {
        // Keep the original error.
      }
      rethrow;
    }
    // The mode decides which group the home page controls.
    if (serving) await _loadSnapshot();
  });

  Future<Uint8List?> exportBackup({String passphrase = ''}) async {
    Uint8List? data;
    await run(() async {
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
    await run(() async {
      await restore();
      locations.clear();
      selectedProfileId = null;
      await _readBack(_loadAll);
      ok = true;
    });
    return ok;
  }

  /// Re-reads the profile the details show, its entry in the list, and the
  /// live groups with it: an edit may have bound another one.
  Future<void> reloadShown() async {
    final id = selectedProfileDetail?.profile.id ?? selectedProfileId;
    preview = null;
    profiles = await api.profiles();
    selectedProfileDetail = id == null ? null : await api.profileDetail(id);
    final lib = library;
    if (lib != null) {
      libraryDetail = lib.id == id
          ? selectedProfileDetail
          : await api.profileDetail(lib.id);
    }
    if (serving) await _loadSnapshot();
    await loadPolicy();
  }

  Future<void> _command(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) => run(() => _submitCommand(command, payload));

  Future<void> _submitCommand(
    String command, [
    CommandPayload payload = const CommandPayload(),
  ]) async {
    final receipt = await api.submit(command, payload);
    await _loadSnapshot();
    if (!receipt.succeeded) {
      final failure = receipt.failure ?? receipt.recoveryFailure;
      final message = failure?.message ?? '$command ended ${receipt.status}';
      throw ApiException(
        0,
        failure?.code ?? receipt.status,
        receipt.changed.isEmpty
            ? message
            : '$message (${tr('部分完成，已切换：{0}', [receipt.changed.join(' → ')])})',
        reason: failure?.reason ?? '',
      );
    }
  }

  /// Runs one user command at a time: a command while another runs is
  /// dropped, never sent alongside it. Nothing inside an action calls
  /// [run] again.
  Future<void> run(Future<void> Function() action) async {
    if (_disposed || busy) return;
    busy = true;
    changed();
    try {
      await action();
      lastError = null;
      lastErrorCode = null;
    } on ApiException catch (e) {
      report(e);
      lastErrorCode = e.code;
      if (e.staleGeneration || e.code == 'StaleEpoch') {
        // Someone else changed the session; show what it is now.
        try {
          await _loadSnapshot();
          await _followCatalog();
        } on ApiException {
          // Keep the original error.
        }
      }
    } on FormatException catch (e) {
      lastError = 'InvalidResponse: ${e.message}';
      lastErrorCode = null;
    } finally {
      busy = false;
      changed();
    }
  }

  /// Shows [e] as the last failure.
  void report(ApiException e) => lastError = switch (e.code) {
    'StaleGeneration' ||
    'StaleEpoch' => 'StaleGeneration: the session changed elsewhere; refreshed',
    _ => e.toString(),
  };

  /// A failure outside [run].
  void fail(String code, String message) {
    lastError = message;
    lastErrorCode = code;
    changed();
  }

  /// This client may not do [operation].
  void refuse(String operation) => fail('Forbidden', 'Forbidden: $operation');

  /// Tells the listeners; [probes], [locations], [telemetry] and [editor]
  /// have none of their own.
  void changed() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    desktopWindowHidden.removeListener(_visibilityChanged);
    unawaited(_notices.close());
    probes.clear();
    telemetry.dispose();
    _timer?.cancel();
    super.dispose();
  }
}
