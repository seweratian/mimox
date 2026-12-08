// Read-only projection of mimoxd for the V3 workbench, plus the user's
// commands. Every write goes through the daemon; nothing is decided here.

import 'dart:async';

import 'package:flutter/foundation.dart';

import 'v3_client.dart';
import 'v3_host_bridge.dart';

class V3Controller extends ChangeNotifier {
  V3Controller(
    this.api, {
    this.refreshEvery = const Duration(seconds: 3),
    this.hostBridge,
    this.forceSystemProxy = false,
  });

  final V3Api api;

  /// Optional Android V3 host bridge (`mimox/v3`). Null on desktop.
  final V3HostBridge? hostBridge;

  /// When true (Android VPN mode), connect/switch always sends
  /// `systemProxy: true` because capture is the VPN TUN itself.
  final bool forceSystemProxy;

  /// How often the session is re-inspected; inspection is what notices an
  /// external program changing the system proxy.
  final Duration refreshEvery;

  V3Hello? hello;
  List<V3Profile> profiles = const [];
  String? selectedProfileId;
  V3ProfileDetail? selectedProfileDetail;
  V3Preview? preview;
  V3Snapshot? sessionSnapshot;
  List<V3ProxyGroup> proxyGroups = const [];

  /// Last delay per proxy name in ms; null means the probe failed.
  final Map<String, int?> delays = {};
  final Set<String> testing = {};
  Map<String, dynamic> managedSettings = const {};

  /// The last failure, ready to show; cleared by the next success.
  String? lastError;

  /// A command is running; the UI disables other commands meanwhile.
  bool busy = false;

  Timer? _timer;
  bool _disposed = false;
  bool _refreshing = false;

  V3Capabilities get capabilities =>
      sessionSnapshot?.capabilities ??
      hello?.capabilities ??
      const V3Capabilities();

  /// Loads everything once and starts the periodic session refresh.
  Future<void> start() async {
    await _guard(() async {
      hello = await api.hello();
      await Future.wait([_loadProfiles(), _loadSnapshot(), _loadSettings()]);
    });
    _timer ??= Timer.periodic(refreshEvery, (_) => refreshSession());
  }

  /// Re-reads the session and, while serving, its live proxy groups. A tick
  /// that overlaps a running command or refresh is skipped.
  Future<void> refreshSession() async {
    if (busy || _refreshing || _disposed) return;
    _refreshing = true;
    try {
      await _loadSnapshot();
      if (lastError != null && lastError == _transportError) lastError = null;
    } on V3ApiException catch (e) {
      lastError = _transportError = e.toString();
    } finally {
      _refreshing = false;
      _notify();
    }
  }

  String? _transportError;

  Future<void> _loadProfiles() async {
    profiles = await api.profiles();
    final selected = selectedProfileId;
    if (selected == null || !profiles.any((p) => p.id == selected)) {
      selectedProfileId = profiles.isEmpty ? null : profiles.first.id;
      selectedProfileDetail = null;
      preview = null;
    }
    if (selectedProfileId != null && selectedProfileDetail == null) {
      selectedProfileDetail = await api.profileDetail(selectedProfileId!);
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
    if (snapshot.active?.id != sessionSnapshot?.active?.id) delays.clear();
    sessionSnapshot = snapshot;
    proxyGroups = groups;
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
    selectedProfileDetail = await api.profileDetail(id);
  });

  Future<void> importUrl(String url, {String? name}) => _guard(() async {
    final p = await api.importProfile(url: url, name: name);
    selectedProfileId = p.id;
    selectedProfileDetail = null;
    await _loadProfiles();
  });

  Future<void> importFile(List<int> content, {String? name}) =>
      _guard(() async {
        final p = await api.importProfile(content: content, name: name);
        selectedProfileId = p.id;
        selectedProfileDetail = null;
        await _loadProfiles();
      });

  Future<void> refreshProfile(String id) => _guard(() async {
    await api.refreshProfile(id);
    if (id == selectedProfileId) selectedProfileDetail = null;
    await _loadProfiles();
    await _loadSnapshot();
  });

  Future<void> deleteProfile(String id) => _guard(() async {
    await api.deleteProfile(id);
    await _loadProfiles();
  });

  Future<void> previewSelected() => _guard(() async {
    final id = selectedProfileId;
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
  }) {
    final live = sessionSnapshot?.active != null;
    final effectiveProxy = forceSystemProxy ? true : systemProxy;
    return _guard(() async {
      await _ensureVpnConsent();
      await _submitCommand(
        live ? 'switch' : 'start',
        V3Payload(
          profileId: profileId,
          systemProxy: effectiveProxy,
          privileged: privileged,
        ),
      );
    });
  }

  /// Applies a finished subscription refresh to the live deployment.
  Future<void> applyPending() {
    final profile = sessionSnapshot?.active?.profileId;
    if (profile == null) return Future.value();
    final effectiveProxy = forceSystemProxy ? true : null;
    return _guard(() async {
      await _ensureVpnConsent();
      await _submitCommand(
        'switch',
        V3Payload(profileId: profile, systemProxy: effectiveProxy),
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

  Future<void> setSystemProxy(bool enabled) =>
      _command('setSystemProxy', V3Payload(systemProxy: enabled));

  Future<void> setPrivilegedMode(
    String mode, {
    String? stack,
    int? mtu,
    bool? ipv6,
    List<V3PrivilegedRule>? rules,
  }) => _command(
    'set_privileged',
    V3Payload(
      privileged: V3PrivilegedIntent(
        mode: mode,
        stack: stack,
        mtu: mtu,
        ipv6: ipv6,
        rules: rules,
      ),
    ),
  );

  /// [restore]: write back the saved original values; otherwise keep the
  /// current values and forget MimoX's receipt.
  Future<void> repairSystemProxy({required bool restore}) => _command(
    'repairSystemProxy',
    V3Payload(action: restore ? 'restoreOriginal' : 'keepCurrent'),
  );

  Future<void> selectProxy(String group, String member) =>
      _command('select', V3Payload(group: group, member: member));

  Future<void> testDelay(String name) async {
    testing.add(name);
    _notify();
    try {
      delays[name] = await api.delay(name);
    } on V3ApiException catch (e) {
      delays[name] = null;
      if (!e.code.startsWith('Probe') && e.code != 'RuntimeQueryFailed') {
        lastError = _describe(e);
      }
    } finally {
      testing.remove(name);
      _notify();
    }
  }

  /// Probes every member of [group] at once.
  Future<void> testGroup(V3ProxyGroup group) =>
      Future.wait(group.options.map(testDelay));

  Future<void> saveSettings(Map<String, Object?> patch) => _guard(() async {
    managedSettings = await api.updateSettings(patch);
  });

  Future<Uint8List?> exportBackup({String passphrase = ''}) async {
    Uint8List? data;
    await _guard(() async {
      data = await api.exportBackup(passphrase: passphrase);
    });
    return data;
  }

  Future<bool> importBackup(List<int> data, {String passphrase = ''}) async {
    var ok = false;
    await _guard(() async {
      await api.importBackup(data, passphrase: passphrase);
      selectedProfileId = null;
      await Future.wait([_loadProfiles(), _loadSnapshot(), _loadSettings()]);
      ok = true;
    });
    return ok;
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
      throw V3ApiException(
        0,
        failure?.code ?? receipt.status,
        failure?.message ?? '$command ended ${receipt.status}',
      );
    }
  }

  Future<void> _guard(Future<void> Function() action) async {
    if (_disposed) return;
    busy = true;
    _notify();
    try {
      await action();
      lastError = null;
    } on V3ApiException catch (e) {
      lastError = _describe(e);
      if (e.staleGeneration || e.code == 'StaleEpoch') {
        // Someone else changed the session; show what it is now.
        try {
          await _loadSnapshot();
        } on V3ApiException {
          // Keep the original error.
        }
      }
    } on FormatException catch (e) {
      lastError = 'InvalidResponse: ${e.message}';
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
    _timer?.cancel();
    super.dispose();
  }
}
