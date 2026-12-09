// Routers this app may control remotely (OpenWrt remote control): each is
// a pinned HTTPS endpoint with a role token, saved in
// <dataDir>/remote_devices.json and never in shared preferences or logs.

import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/foundation.dart';

import 'v3_client.dart';

/// One saved router.
@immutable
class V3RemoteDevice {
  const V3RemoteDevice({
    required this.id,
    required this.name,
    required this.address,
    required this.certSha256,
    required this.token,
    this.role,
  });

  /// Checks every field as [V3Endpoint.remote] does; throws
  /// [FormatException] otherwise.
  factory V3RemoteDevice.create({
    required String name,
    required String address,
    required String certSha256,
    required String token,
  }) {
    final cleanName = name.trim().isEmpty ? address : name.trim();
    if (cleanName.length > 64 || _control.hasMatch(cleanName)) {
      throw const FormatException('device name is invalid');
    }
    V3Endpoint.remote(address: address, token: token, certSha256: certSha256);
    return V3RemoteDevice(
      id: _randomId(),
      name: cleanName,
      address: address,
      certSha256: certSha256,
      token: token,
    );
  }

  factory V3RemoteDevice.fromJson(Map<String, dynamic> j) {
    final id = j['id'], name = j['name'], address = j['address'];
    final fp = j['certSha256'], token = j['token'], role = j['role'];
    if (id is! String || name is! String || address is! String) {
      throw const FormatException('invalid remote device');
    }
    if (fp is! String || token is! String) {
      throw const FormatException('invalid remote device');
    }
    V3Endpoint.remote(address: address, token: token, certSha256: fp);
    return V3RemoteDevice(
      id: id,
      name: name,
      address: address,
      certSha256: fp,
      token: token,
      role: role is String ? role : null,
    );
  }

  static final _control = RegExp(r'[\x00-\x1f\x7f]');

  static String _randomId() {
    final r = Random.secure();
    return List.generate(
      8,
      (_) => r.nextInt(256).toRadixString(16).padLeft(2, '0'),
    ).join();
  }

  final String id;
  final String name;
  final String address;
  final String certSha256;
  final String token;

  /// The role the router reported in its last hello, when known.
  final String? role;

  V3Endpoint get endpoint =>
      V3Endpoint.remote(address: address, token: token, certSha256: certSha256);

  /// The first 16 hex digits, enough for a person to compare.
  String get shortFingerprint => certSha256.substring(0, 16);

  V3RemoteDevice withRole(String? role) => V3RemoteDevice(
    id: id,
    name: name,
    address: address,
    certSha256: certSha256,
    token: token,
    role: role,
  );

  Map<String, Object?> toJson() => {
    'id': id,
    'name': name,
    'address': address,
    'certSha256': certSha256,
    'token': token,
    'role': ?role,
  };

  /// Never shows the token.
  @override
  String toString() => 'V3RemoteDevice($name, $address)';
}

/// Parses `mimox://remote?addr=<host:port>&fp=<64 hex>&token=<token>&name=…`.
/// Returns null for any other link or an invalid one.
V3RemoteDevice? parseV3RemoteLink(String raw) {
  final text = raw.trim();
  if (text.length > 2048 || RegExp(r'[\x00-\x1f\x7f]').hasMatch(text)) {
    return null;
  }
  final uri = Uri.tryParse(text);
  if (uri == null ||
      uri.scheme.toLowerCase() != 'mimox' ||
      uri.host.toLowerCase() != 'remote') {
    return null;
  }
  try {
    final q = uri.queryParameters;
    return V3RemoteDevice.create(
      name: q['name'] ?? '',
      address: q['addr'] ?? '',
      certSha256: q['fp'] ?? '',
      token: q['token'] ?? '',
    );
  } on FormatException {
    return null;
  }
}

/// The saved routers, in the order they were added.
class V3RemoteDevices extends ChangeNotifier {
  V3RemoteDevices._(this._file, this._devices);

  static const fileName = 'remote_devices.json';

  final File _file;
  List<V3RemoteDevice> _devices;

  List<V3RemoteDevice> get devices => List.unmodifiable(_devices);

  V3RemoteDevice? byId(String? id) {
    for (final d in _devices) {
      if (d.id == id) return d;
    }
    return null;
  }

  /// Reads [dataDir]/remote_devices.json; a missing file is an empty list.
  static Future<V3RemoteDevices> load(String dataDir) async {
    final file = File('$dataDir${Platform.pathSeparator}$fileName');
    if (!await file.exists()) return V3RemoteDevices._(file, []);
    final text = await file.readAsString();
    final j = jsonDecode(text);
    if (j is! Map || j['version'] != 1 || j['devices'] is! List) {
      throw const FormatException('remote_devices.json is not version 1');
    }
    return V3RemoteDevices._(file, [
      for (final d in j['devices'] as List)
        V3RemoteDevice.fromJson((d as Map).cast<String, dynamic>()),
    ]);
  }

  /// Adds [device]; one already saved for the same address is replaced,
  /// keeping its id. Returns the saved device.
  Future<V3RemoteDevice> add(V3RemoteDevice device) async {
    late V3RemoteDevice saved;
    await _update((current) {
      final i = current.indexWhere((d) => d.address == device.address);
      saved = i < 0
          ? device
          : V3RemoteDevice(
              id: current[i].id,
              name: device.name,
              address: device.address,
              certSha256: device.certSha256,
              token: device.token,
            );
      return i < 0 ? [...current, saved] : ([...current]..[i] = saved);
    });
    return saved;
  }

  Future<void> remove(String id) =>
      _update((current) => current.where((d) => d.id != id).toList());

  /// Remembers the role a router reported; a no-op when unchanged.
  Future<void> updateRole(String id, String? role) => _update((current) {
    final i = current.indexWhere((d) => d.id == id);
    if (i < 0 || current[i].role == role) return null;
    return [...current]..[i] = current[i].withRole(role);
  });

  /// Changes run one after another, each on the list the previous one saved,
  /// so two writes never share the temporary file. [change] returns null
  /// when there is nothing to write.
  Future<void> _update(
    List<V3RemoteDevice>? Function(List<V3RemoteDevice> current) change,
  ) {
    final run = _queue.then((_) async {
      final next = change(_devices);
      if (next != null) await _save(next);
    });
    _queue = run.then((_) {}, onError: (_) {});
    return run;
  }

  Future<void> _queue = Future.value();

  Future<void> _save(List<V3RemoteDevice> next) async {
    await _file.parent.create(recursive: true);
    final temp = File('${_file.path}.tmp');
    await temp.writeAsString(
      jsonEncode({
        'version': 1,
        'devices': [for (final d in next) d.toJson()],
      }),
      flush: true,
    );
    // The tokens are secrets: owner only, before the file takes its name.
    // Windows keeps the per-user ACL of the app data directory.
    if (!Platform.isWindows && !restrictV3PrivateFile(temp.path)) {
      await temp.delete();
      throw const FileSystemException('cannot restrict remote_devices.json');
    }
    await temp.rename(_file.path);
    _devices = next;
    notifyListeners();
  }
}

/// Makes [path] readable by its owner only (mode 0600) and reports whether
/// it is. Runs synchronously: a rare, millisecond step, and an awaited child
/// process never completes inside a widget test's fake-async zone.
///
/// A non-zero exit always fails. Android alone tolerates a ROM that cannot
/// start `chmod` at all: the app's files directory is already private to
/// its UID sandbox. Elsewhere that is a failure too.
@visibleForTesting
bool restrictV3PrivateFile(
  String path, {
  bool? android,
  ProcessResult Function(String path)? chmod,
}) {
  try {
    final result = (chmod ?? (p) => Process.runSync('chmod', ['600', p]))(path);
    return result.exitCode == 0;
  } on ProcessException {
    return android ?? Platform.isAndroid;
  }
}
