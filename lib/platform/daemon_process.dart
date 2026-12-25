// Finds, launches and releases the local mimoxd for the desktop app.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

import '../api/client.dart';

/// mimoxd could not be reached or started. [detail] carries the daemon's
/// last stderr lines when it exited early.
class LaunchException implements Exception {
  LaunchException(this.message, {this.detail = ''});

  final String message;
  final String detail;

  @override
  String toString() => detail.isEmpty ? message : '$message\n$detail';
}

/// The executables mimoxd needs. Each is looked up, in order, from its
/// environment variable, next to the running app, then in `build/daemon/` under
/// the working directory.
class DaemonBinaries {
  const DaemonBinaries({required this.daemon, this.mihomo, this.xray});

  final String daemon;
  final String? mihomo;
  final String? xray;

  static String _exe(String name) => Platform.isWindows ? '$name.exe' : name;

  static List<String> searchDirs({String? appDir, String? workDir}) {
    final sep = Platform.pathSeparator;
    final app = appDir ?? File(Platform.resolvedExecutable).parent.path;
    final work = workDir ?? Directory.current.path;
    return [app, '$work${sep}build${sep}daemon'];
  }

  static String? _find(
    String name,
    String variable,
    Map<String, String> env,
    List<String> dirs,
  ) {
    final named = env[variable];
    if (named != null && named.isNotEmpty) return named;
    for (final dir in dirs) {
      final path = '$dir${Platform.pathSeparator}${_exe(name)}';
      if (File(path).existsSync()) return path;
    }
    return null;
  }

  /// Returns null when no mimoxd executable is found.
  static DaemonBinaries? locate({
    Map<String, String>? environment,
    String? appDir,
    String? workDir,
  }) {
    final env = environment ?? Platform.environment;
    final dirs = searchDirs(appDir: appDir, workDir: workDir);
    final daemon = _find('mimoxd', 'MIMOX_DAEMON_BIN', env, dirs);
    if (daemon == null) return null;
    // The engines default to mimoxd's own directory.
    final engines = [File(daemon).parent.path, ...dirs];
    return DaemonBinaries(
      daemon: daemon,
      mihomo: _find('mihomo', 'MIMOX_MIHOMO_BIN', env, engines),
      xray: _find('xray', 'MIMOX_XRAY_BIN', env, engines),
    );
  }

  List<String> arguments(String dataDir) => [
    '--data-dir',
    dataDir,
    if (mihomo != null) ...['--mihomo-bin', mihomo!],
    if (xray != null) ...['--xray-bin', xray!],
  ];
}

/// One connection to mimoxd, plus the process when this app started it.
class DaemonProcess {
  DaemonProcess._(this.client, this._dataDir, this._binaries);

  /// An owned daemon around a stand-in process, for tests.
  @visibleForTesting
  DaemonProcess.owning(this.client, Process process)
    : _dataDir = '',
      _binaries = null {
    _own(process, null);
  }

  final DaemonClient client;
  final String _dataDir;
  final DaemonBinaries? _binaries;
  Process? _process;
  _StderrTail? _stderr;

  /// When [_process] ended, and its exit code.
  (DateTime, int)? _exit;
  Future<void>? _revival;

  /// Why the last [revive] failed, and when.
  (DateTime, LaunchException)? _failure;
  Future<void>? _shutdown;

  void _own(Process process, _StderrTail? stderr) {
    _process = process;
    _stderr = stderr;
    _exit = null;
    unawaited(
      process.exitCode.then((code) {
        if (process == _process) _exit = (DateTime.now(), code);
      }),
    );
  }

  /// True when this app launched the daemon and so must release it.
  @visibleForTesting
  bool get owned => _process != null;

  /// Attaches to a daemon already serving [dataDir], or launches one.
  static Future<DaemonProcess> attachOrLaunch(
    String dataDir, {
    DaemonBinaries? binaries,
    Duration timeout = const Duration(seconds: 20),
  }) async {
    final existing = await _reachable(dataDir);
    if (existing != null) {
      return DaemonProcess._(existing, dataDir, binaries);
    }

    final bins = binaries ?? DaemonBinaries.locate();
    if (bins == null) {
      throw LaunchException(
        'mimoxd not found; set MIMOX_DAEMON_BIN or run tools/build_desktop.ps1',
        detail: DaemonBinaries.searchDirs().join('\n'),
      );
    }
    await Directory(dataDir).parent.create(recursive: true);
    final Process process;
    try {
      process = await Process.start(bins.daemon, bins.arguments(dataDir));
    } on ProcessException catch (e) {
      throw LaunchException('mimoxd could not be started', detail: e.message);
    }
    final stderr = _StderrTail(process);
    final exited = process.exitCode;
    final deadline = DateTime.now().add(timeout);
    var finished = false;
    unawaited(exited.then((_) => finished = true));
    while (DateTime.now().isBefore(deadline)) {
      await Future<void>.delayed(const Duration(milliseconds: 100));
      if (finished) {
        throw LaunchException(
          'mimoxd exited with code ${await exited}',
          detail: stderr.text,
        );
      }
      final client = await _reachable(dataDir);
      if (client != null) {
        return DaemonProcess._(client, dataDir, binaries)
          .._own(process, stderr);
      }
    }
    process.kill(ProcessSignal.sigkill);
    throw LaunchException(
      'mimoxd did not answer within ${timeout.inSeconds} s',
      detail: stderr.text,
    );
  }

  /// Attaches to the control plane another process serves for [dataDir]:
  /// on Android, the app's own :core process. It never launches anything.
  static Future<DaemonProcess> attach(String dataDir) async {
    final client = await _reachable(dataDir);
    if (client == null) {
      throw LaunchException(
        'the MimoX control plane is not serving yet',
        detail: dataDir,
      );
    }
    return DaemonProcess._(client, dataDir, null);
  }

  static const _retryAfter = Duration(seconds: 30);

  /// Starts the daemon again when it is gone; [client] then talks to the new
  /// one. False when it still runs, or is being shut down. A failed start is
  /// not repeated for [_retryAfter].
  Future<bool> revive() async {
    if (_shutdown != null || _process != null && _exit == null) return false;
    if (_failure case (final at, final reason)
        when DateTime.now().difference(at) < _retryAfter) {
      throw reason;
    }
    try {
      await (_revival = _relaunch());
    } on LaunchException catch (e) {
      _failure = (DateTime.now(), e);
      rethrow;
    }
    return true;
  }

  Future<void> _relaunch() async {
    if (_exit case (final at, final code)) {
      await _recordExit(at, code);
    }
    final next = await attachOrLaunch(_dataDir, binaries: _binaries);
    client.endpoint = next.client.endpoint;
    next.client.close();
    if (next._process case final process?) _own(process, next._stderr);
  }

  /// Leaves why the daemon ended in its data directory: the diagnostics
  /// carry the first file, never what the daemon printed.
  Future<void> _recordExit(DateTime at, int code) async {
    try {
      await File('$_dataDir/last-exit.json').writeAsString(
        jsonEncode({'at': at.toUtc().toIso8601String(), 'exitCode': code}),
      );
      await File('$_dataDir/last-exit.log').writeAsString(_stderr?.text ?? '');
    } on FileSystemException catch (e) {
      stderr.writeln('daemon: its exit was not recorded: $e');
    }
  }

  /// A client for the published daemon if it answers hello; a stale
  /// discovery file from a daemon that is gone does not count.
  static Future<DaemonClient?> _reachable(String dataDir) async {
    DaemonClient? client;
    try {
      client = await DaemonClient.discover(dataDir);
      await client?.hello().timeout(const Duration(seconds: 3));
      return client;
    } on Object {
      client?.close();
      return null;
    }
  }

  /// Releases the daemon this app started: stop the session (system proxy,
  /// then engines), then have the daemon exit on its own. An attached daemon
  /// keeps running.
  Future<void> shutdown() => _shutdown ??= _release();

  /// How long the daemon gets to release and exit before it is killed.
  @visibleForTesting
  static var exitGrace = const Duration(seconds: 25);

  Future<void> _release() async {
    try {
      await _revival; // a daemon being started is released too
    } on LaunchException {
      // None runs.
    }
    final process = _process;
    if (process == null) {
      client.close();
      return;
    }
    try {
      final snapshot = await client.inspect();
      if (snapshot.status != 'Idle' || snapshot.operation != null) {
        final receipt = await client
            .submit('stop')
            .timeout(const Duration(seconds: 30));
        if (receipt.status != 'Succeeded') {
          stderr.writeln('daemon: stop ended ${receipt.status}');
        }
      }
    } on Object catch (e) {
      stderr.writeln('daemon: stop failed: $e');
    }
    // Whatever stop left (or if it failed), the daemon's own shutdown
    // releases the privileged service, the system proxy and the engines,
    // and removes its discovery file. Windows cannot signal a console-less
    // child gracefully, so this request is the only clean way out there.
    try {
      await client.shutdownDaemon().timeout(const Duration(seconds: 5));
    } on Object catch (e) {
      stderr.writeln('daemon: shutdown request failed: $e');
    } finally {
      client.close();
    }
    if (!Platform.isWindows) process.kill(ProcessSignal.sigterm);
    try {
      await process.exitCode.timeout(exitGrace);
    } on TimeoutException {
      process.kill(ProcessSignal.sigkill);
      await process.exitCode;
    }
    await _stderr?.done;
  }
}

/// Drains the daemon's output so its pipes never fill, keeping the end of
/// stderr for diagnostics.
class _StderrTail {
  _StderrTail(Process process) {
    process.stdout.drain<void>().ignore();
    done = process.stderr
        .transform(const Utf8Decoder(allowMalformed: true))
        .forEach((chunk) {
          _text += chunk;
          if (_text.length > _limit) {
            _text = _text.substring(_text.length - _limit);
          }
        })
        .catchError((Object _) {});
  }

  // A Go crash names its cause first and its stacks after.
  static const _limit = 64 << 10;
  var _text = '';
  late final Future<void> done;

  String get text => _text.trim();
}
