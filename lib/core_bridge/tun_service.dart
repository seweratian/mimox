import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';
import 'dart:typed_data';


import 'package:flutter/foundation.dart' show visibleForTesting;

import '../app/updater.dart' show compareVersions;
import '../app/version.dart';
import '../l10n/l10n.dart';
import 'desktop_core.dart';

/// The service's device capture as the session host read it back
/// (M4-WIN-01): `off`, `tun`, `proxify` or `unknown`, and what that was
/// decided on (the decoded reply, or why there was none).
class CaptureRead {
  const CaptureRead(this.state, this.evidence);
  const CaptureRead.unknown(this.evidence) : state = 'unknown';
  final String state;
  final String evidence;
}

/// What `mimox-svc` reports (core/svc Response).
class TunStatus {
  const TunStatus({
    required this.installed,
    this.running = false,
    this.proxify = false,
    this.only = false,
    this.version = 0,
    this.build,
    this.stats = const {},
    this.rules = 0,
    this.error,
    this.stopped,
    this.engine,
    this.ndis = false,
  });
  final bool installed;
  final bool running;

  /// The process proxy without TUN (M6a) is running, with its counters.
  final bool proxify;

  /// The TUN runs as the process proxy: programs without a rule go direct.
  final bool only;

  /// The service's protocol version (2: [only]; 3: rules with children;
  /// 4: the Windows Packet Filter engine; 5: process proxy connections,
  /// new adapters taken over, a full NAT drops instead of passing).
  final int version;

  /// The MimoX build version embedded in the installed service binary
  /// (null/empty on services built before 0.7.8).
  final String? build;

  /// Engine of the running process proxy ('ndis').
  final String? engine;

  /// The Windows Packet Filter driver answers the service (version 4).
  final bool ndis;

  /// This app needs at least this service protocol version; older protocols
  /// or older service builds are reinstalled from the app's folder.
  static const wantVersion = 5;

  /// True when the installed service has an older protocol version or was
  /// built from an older MimoX release than [expectedBuild].
  bool isOutdated({String expectedBuild = appVersion}) {
    if (!installed) return false;
    if (version < wantVersion) return true;
    final b = build?.trim();
    if (b == null || b.isEmpty) return true;
    return compareVersions(b, expectedBuild) < 0;
  }

  bool get outdated => isOutdated();
  final Map<String, int> stats;
  final int rules;
  final String? error;

  /// Why the service stopped the TUN by itself (the core stopped answering).
  final String? stopped;

  static const notInstalled = TunStatus(installed: false);
}

/// One connection through the service's TUN (core/svc Conn).
class SvcConn {
  SvcConn.fromJson(Map j)
      : process = '${j['process'] ?? ''}',
        path = '${j['path'] ?? ''}',
        host = '${j['host'] ?? ''}',
        network = '${j['network'] ?? ''}',
        rule = '${j['rule'] ?? ''}',
        payload = '${j['payload'] ?? ''}',
        target = '${j['target'] ?? ''}',
        up = (j['up'] as num?)?.toInt() ?? 0,
        down = (j['down'] as num?)?.toInt() ?? 0;
  final String process, path, host, network, rule, payload, target;
  final int up, down;
}

/// An installed program or game (`mimox-core apps`): a rule for it covers
/// every program in its folder.
class InstalledProgram {
  const InstalledProgram({
    required this.name,
    required this.dir,
    this.publisher,
    this.exe,
    this.icon,
    this.game = false,
    this.source = 'installed',
  });
  final String name, dir;
  final String? publisher, exe;
  final Uint8List? icon;
  final bool game;
  final String source;
}

/// A running program (`mimox-core procs -icons`).
class RunningProgram {
  const RunningProgram({required this.name, this.path, this.icon});
  final String name;
  final String? path;
  final Uint8List? icon;
}

Uint8List? _png(Object? b64) {
  if (b64 is! String || b64.isEmpty) return null;
  try {
    return base64Decode(b64);
  } catch (_) {
    return null;
  }
}

/// One per-program rule as the service takes it (core/svc Rule).
class TunRule {
  const TunRule(this.kind, this.pattern, this.action, {this.port, this.children = false});
  final String kind, pattern, action;
  final int? port;

  /// Programs it starts follow the same rule (service version 3).
  final bool children;
  Map<String, Object?> toJson() => {'kind': kind, 'pattern': pattern, 'action': action, 'port': ?port, if (children) 'children': true};
}

/// The desktop TUN (SPEC §6.5.6, M5): a restricted Windows service
/// (`mimox-svc`) runs the TUN in front of the user's own core. The app talks
/// to it through `mimox-core svc` (named pipe, allowed for this user only);
/// installing it needs one administrator approval (UAC), which the user
/// gives in Windows' own prompt.
class TunService {
  TunService({this.startProcess = Process.start, this.evidence = _evidence});

  /// Starts `mimox-core` for [captureState]; replaced in tests.
  final Future<Process> Function(String exe, List<String> args) startProcess;

  /// When the service's process was created (a service that is not running
  /// counts as created now; null when it cannot be told) and when Windows
  /// last started; null when neither can be read. Replaced in tests.
  final Future<SvcEvidence?> Function() evidence;

  /// Every capture write with a budget so far has ended, its process too:
  /// the next one is sent after it ([_write]).
  Future<void> _ended = Future<void>.value();

  /// Writes past their deadline whose process still runs.
  final _late = <Future<void>>{};

  /// Why a write may have reached the service and has no reply that says
  /// what it did ([_judge]); when the last such write was sent ([_since],
  /// ms since the epoch) and when the last of their clients was seen to end
  /// ([_until]), unless one of them was not ([_open]: it ran past this run
  /// of the app). A v5 reply carries no order and a client's end is not
  /// presumed from its deadlines: a status read, a broken pipe or a restart
  /// of the app does not settle it; a Windows start after [_since], or a
  /// service process created after [_until], does ([_release]).
  String? _unanswered;
  var _since = 0;
  var _until = 0;
  var _open = false;

  /// How the last unanswered write was settled.
  String? settledBy;

  static int get _nowMs => DateTime.now().millisecondsSinceEpoch;

  /// Why an earlier write may still act on the service (its process still
  /// runs, or it ended without a reply); null when every one is settled.
  /// The one judgment for a switch, a compensating retry, a release and the
  /// hand-back ([settle]; M4-WIN-02).
  String? get unsettledWrite =>
      _late.isNotEmpty ? 'a capture write past its deadline is still running (${_late.length})' : _unanswered;

  /// What the session host keeps of [unsettledWrite] in its journal, so a
  /// new run of the app carries it ([carry]): `since`, and `ended` ([_until])
  /// only when every client was seen to end.
  Map<String, Object?>? get hold => unsettledWrite == null
      ? null
      : {'why': unsettledWrite, 'since': _since, if (_late.isEmpty && !_open) 'ended': _until};

  /// An unsettled write the last run of the app left ([hold]). Only `ended`
  /// says its clients ended; without it (an older journal's `until` was a
  /// presumed deadline, not seen) one may still reach the service. Without
  /// `since` it was sent before now.
  void carry(Map<String, Object?> hold) {
    _unanswered ??= 'from an earlier run: ${hold['why']}';
    _since = max(_since, (hold['since'] as int?) ?? _nowMs);
    if (hold['ended'] case final int ended) {
      _until = max(_until, ended);
    } else {
      _open = true;
    }
  }

  /// Waits at most [within] for the capture writes sent so far to end, and
  /// for the evidence that settles them; then [unsettledWrite], or why they
  /// did not end.
  Future<String?> settle(Duration within) => _settleAfter(_ended, within);

  Future<String?> _settleAfter(Future<void> before, Duration within) async {
    final clock = Stopwatch()..start();
    var ended = true;
    await before.then<void>((_) {}).timeout(within, onTimeout: () => ended = false);
    await _release(within - clock.elapsed);
    return unsettledWrite ?? (ended ? null : 'an earlier capture write has not ended within ${within.inMilliseconds} ms');
  }

  /// Settles an unanswered write, within [within], on evidence that it can
  /// no longer act: Windows started after it was sent, or every client of
  /// it was seen to end and the service's process was created after that
  /// (the request ran in a process that ended, or never). Evidence that
  /// cannot be read in time leaves it unsettled.
  Future<void> _release(Duration within) async {
    if (_late.isNotEmpty || _unanswered == null || within <= Duration.zero) return;
    final SvcEvidence? e;
    try {
      e = await evidence().timeout(within);
    } catch (_) {
      return;
    }
    String at(DateTime t) => t.toUtc().toIso8601String();
    if (e?.boot case final boot? when boot.millisecondsSinceEpoch > _since) {
      settledBy = 'Windows started at ${at(boot)}, after the write was sent: $_unanswered';
    } else if (e?.service case final service? when !_open && service.millisecondsSinceEpoch > _until) {
      settledBy = 'the service process was created at ${at(service)}, after the client of the write ended: $_unanswered';
    } else {
      return;
    }
    _unanswered = null;
    _since = _until = 0;
    _open = false;
  }

  /// The one judgment of a capture write's own outcome, in its deadline or
  /// after it ([ended]: its exit code and output; null: it did not start),
  /// sent at [sentAt]. It did not start, or did not reach the pipe (exit 3):
  /// not sent. Exit 0 with a reply [decode] reads as a status (one the
  /// caller in time reads the same way, [_call]): the original request's
  /// receipt, a refusal too. Anything else (no reply, one that is not a
  /// status) may have been delivered: unanswered, with why. Its outcome,
  /// once it ended; it never fails.
  Future<SvcOutcome> _judge(
    String cmd,
    Future<(int, String)?> ended,
    Completer<void> own,
    int sentAt,
    TunStatus Function(String out) decode,
  ) {
    SvcOutcome unanswered(String how) {
      _unanswered ??= 'mimox-core svc $cmd ended $how: whether the service ran it is not known';
      _since = max(_since, sentAt);
      _until = max(_until, _nowMs);
      return (reached: true, reply: null);
    }

    return ended.then<SvcOutcome>((r) {
      if (r == null) return (reached: false, reply: null);
      final (code, out) = r;
      if (code == 3) return (reached: false, reply: null);
      if (code != 0 || out.trim().isEmpty) return unanswered('without a reply (exit $code)');
      try {
        return (reached: true, reply: decode(out));
      } on StateError catch (e) {
        return unanswered('with a reply that is not a status (${_short(e.message)})');
      }
    }, onError: (Object _) => unanswered('with its output unread')).whenComplete(() {
      // No longer running, before whatever waits for it goes on.
      _late.remove(own.future);
      own.complete();
    });
  }

  /// [own] ran past its deadline, sent at [sentAt].
  void _overdue(Completer<void> own, int sentAt) {
    if (own.isCompleted) return;
    _since = max(_since, sentAt);
    _late.add(own.future);
  }

  /// A write ([cmd]) past its deadline whose process [ended] as given.
  @visibleForTesting
  void noteLateWrite(String cmd, Future<(int, String)?> ended) {
    final own = Completer<void>();
    final before = _ended;
    _ended = Future.wait([before, own.future]);
    final sentAt = _nowMs;
    _judge(cmd, ended, own, sentAt, (out) => _status(_decode(cmd, out, const {}), cmd: cmd)).ignore();
    _overdue(own, sentAt);
  }

  static Future<SvcEvidence?> _evidence() async {
    try {
      final r = await Process.run('powershell', [
        '-NoProfile',
        '-NonInteractive',
        '-Command',
        r"$ErrorActionPreference = 'Stop'; "
            r"$b = (Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToUniversalTime().ToString('o'); "
            r"$s = Get-CimInstance Win32_Service -Filter 'Name=''MimoXSvc'''; "
            r"if (-not $s -or $s.ProcessId -eq 0) { 'none ' + $b } "
            r"else { $p = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $s.ProcessId); "
            r"if ($p) { $p.CreationDate.ToUniversalTime().ToString('o') + ' ' + $b } else { 'unknown ' + $b } }",
      ]).timeout(const Duration(seconds: 15));
      final out = '${r.stdout}'.trim().split(RegExp(r'\s+'));
      if (r.exitCode != 0 || out.length != 2) return null;
      return (service: out[0] == 'none' ? DateTime.now() : DateTime.tryParse(out[0]), boot: DateTime.tryParse(out[1]));
    } catch (_) {
      return null;
    }
  }

  static bool get supported => Platform.isWindows;

  static String _svcExe() {
    final dir = File(DesktopCore.coreExe()).parent.path;
    return '$dir${Platform.pathSeparator}mimox-svc.exe';
  }

  /// One `mimox-core svc` call. With [budget] (the host's capture writes,
  /// M4-WIN-02) the whole call has that deadline; past it the call throws
  /// [TimeoutException], and whether the service acted is not known. Such
  /// a write goes after every earlier one has ended ([_write]); one that
  /// cannot is not sent ([SvcNotSent]), nor one [wanted] no longer wants
  /// when its turn comes. What it throws never carries the request's
  /// credentials ([_redact]).
  Future<Map<String, Object?>?> _call(Map<String, Object?> req, {Duration? budget, bool Function()? wanted}) async {
    final cmd = '${req['cmd']}';
    final args = ['svc', jsonEncode(req)];
    StateError failed(String what) => StateError(_redact('mimox-core svc $cmd: $what', req));
    final writes = cmd != 'status' && cmd != 'conns';
    if (writes && budget == null && unsettledWrite != null) {
      if (await settle(_settleWait) case final why?) throw SvcNotSent('mimox-core svc $cmd: not sent: $why');
    }
    final int code;
    final String text;
    try {
      if (budget == null) {
        final r = await Process.run(DesktopCore.coreExe(), args, stdoutEncoding: utf8);
        (code, text) = (r.exitCode, '${r.stdout}');
      } else if (writes) {
        (code, text) = await _write(cmd, args, budget, wanted, (out) => _status(_decode(cmd, out, req), cmd: cmd));
      } else {
        (code, text) = await _runWithin(args, budget);
      }
    } on TimeoutException {
      rethrow;
    } on SvcNotSent {
      rethrow;
    } catch (e) {
      // A ProcessException prints the command line, the request with it.
      String what(Object e) => e is ProcessException ? e.message : '$e';
      if (e is _NotStarted) throw SvcNotSent(failed('not started: ${what(e.cause)}').message);
      if (budget == null && e is ProcessException) throw SvcNotSent(failed('not started: ${what(e)}').message);
      // Started: it may have been delivered, its output is not read.
      throw failed('no reply read: ${what(e)}');
    }
    if (code == 3) {
      // Not installed / not running. A pipe that is there but refused (a
      // denied access, busy) says nothing of the capture: a write with a
      // budget was then not sent.
      final out = text.trim().split('\n').last.trim();
      if (budget != null && writes && !_absent(out)) throw SvcNotSent(failed('not sent: $out').message);
      return null;
    }
    return _decode(cmd, text, req);
  }

  /// The one decoding of what `mimox-core svc` printed for [req] (not exit
  /// 3), in a write's deadline or after it ([_judge]): the service's JSON
  /// reply, every string in it without [req]'s credentials; or a
  /// [StateError] that says why it is not one, without them either.
  static Map<String, Object?> _decode(String cmd, String text, Map<String, Object?> req) {
    StateError failed(String what) => StateError(_redact('mimox-core svc $cmd: $what', req));
    final out = text.trim().split('\n').last.trim();
    if (!out.startsWith('{')) throw StateError(_redact(out.replaceFirst(RegExp(r'^ERROR '), ''), req));
    final Object? j;
    try {
      j = jsonDecode(out);
    } on FormatException {
      // Its message quotes the text.
      throw failed('not a reply: $out');
    }
    if (j is! Map) throw failed('not a reply: $out');
    // The service may quote what it was given in its errors.
    return {for (final e in j.entries) '${e.key}': _redactValue(e.value, req)};
  }

  static bool _absent(String line) {
    try {
      final j = jsonDecode(line);
      return j is Map && j['absent'] == true;
    } catch (_) {
      return false;
    }
  }

  /// [text] without the credentials of [req] (the core's proxy user and
  /// password the service is given), as given or as JSON quotes them.
  static String _redact(String text, Map<String, Object?> req) {
    final tun = req['tun'];
    if (tun is! Map) return text;
    for (final k in ['pass', 'user']) {
      final v = tun[k];
      if (v is! String || v.isEmpty) continue;
      final quoted = jsonEncode(v);
      text = text.replaceAll(v, '***').replaceAll(quoted.substring(1, quoted.length - 1), '***');
    }
    return text;
  }

  static Object? _redactValue(Object? v, Map<String, Object?> req) => switch (v) {
        String s => _redact(s, req),
        List l => [for (final e in l) _redactValue(e, req)],
        Map m => {for (final e in m.entries) '${e.key}': _redactValue(e.value, req)},
        _ => v,
      };

  /// How long a write without a budget waits for earlier late writes.
  static const _settleWait = Duration(seconds: 20);

  static Future<(int, String)> _output(Process p) {
    unawaited(p.stderr.drain<void>().catchError((_) {}));
    return (p.exitCode, p.stdout.transform(const Utf8Decoder(allowMalformed: true)).join()).wait;
  }

  /// One capture write with a [budget]: sent once every earlier one has
  /// ended (waiting within the budget) and none is unsettled, while
  /// [wanted] still wants it; then `mimox-core svc` runs with the rest of
  /// the budget. Its process is not killed: it may already have reached
  /// the service, and its own outcome, in time or after, is judged once
  /// ([_judge]); the client ends by itself (its pipe has a deadline).
  /// Past the budget it throws [SvcLate]; started, with its output unread,
  /// a [StateError] (it may have been delivered).
  Future<(int, String)> _write(
    String cmd,
    List<String> args,
    Duration budget,
    bool Function()? wanted,
    TunStatus Function(String out) decode,
  ) async {
    final clock = Stopwatch()..start();
    final before = _ended;
    final own = Completer<void>();
    _ended = Future.wait([before, own.future]);
    var sent = false;
    try {
      if (await _settleAfter(before, budget) case final why?) throw SvcNotSent('mimox-core svc $cmd: not sent: $why');
      if (wanted != null && !wanted()) throw SvcNotSent('mimox-core svc $cmd: not sent: no longer wanted');
      final left = budget - clock.elapsed;
      if (left <= Duration.zero) throw SvcNotSent('mimox-core svc $cmd: not sent: no time left');
      final sentAt = _nowMs;
      final starting = startProcess(DesktopCore.coreExe(), args);
      final ended = starting.then<(int, String)?>(_output, onError: (Object _) => null);
      sent = true;
      final outcome = _judge(cmd, ended, own, sentAt, decode);
      try {
        await starting.timeout(left);
      } on TimeoutException {
        _overdue(own, sentAt);
        throw SvcLate('not started within ${budget.inMilliseconds} ms', outcome);
      } catch (e) {
        throw _NotStarted(e);
      }
      final rest = budget - clock.elapsed;
      final (int, String)? r;
      try {
        r = await ended.timeout(rest > Duration.zero ? rest : Duration.zero);
      } on TimeoutException {
        _overdue(own, sentAt);
        throw SvcLate('no answer within ${budget.inMilliseconds} ms', outcome);
      } catch (e) {
        throw StateError('output not read: $e');
      }
      // Started, so its output was read or failed ([_output]).
      return r ?? (throw StateError('output not read'));
    } finally {
      if (!sent) own.complete();
    }
  }

  /// Runs `mimox-core` with [args] (a read) under one deadline: starting
  /// it, its exit and reading its output share [budget]; past it, it throws
  /// [TimeoutException], and a start that fails throws [_NotStarted]. A
  /// process still running at four fifths of the budget is killed and
  /// reaped within the rest, one that starts after that when it does.
  Future<(int, String)> _runWithin(List<String> args, Duration budget) async {
    final clock = Stopwatch()..start();
    final end = budget - budget ~/ 5;
    Duration until(Duration end) => end - clock.elapsed > Duration.zero ? end - clock.elapsed : Duration.zero;

    final starting = startProcess(DesktopCore.coreExe(), args);
    final Process p;
    try {
      p = await starting.timeout(until(end));
    } on TimeoutException {
      starting.then<void>((late) async {
        late.kill();
        await late.exitCode;
      }, onError: (_) {}).ignore();
      throw TimeoutException('not started within ${budget.inMilliseconds} ms');
    } catch (e) {
      throw _NotStarted(e);
    }
    final ended = _output(p);
    try {
      return await ended.timeout(until(end));
    } on TimeoutException {
      p.kill();
      final reaped = await p.exitCode.then((_) => true).timeout(until(budget), onTimeout: () => false);
      throw TimeoutException('no answer within ${budget.inMilliseconds} ms${reaped ? '' : '; not reaped'}');
    }
  }

  /// The service's reply [j] to [cmd] as a status (null: not installed); a
  /// field of the wrong type is a [StateError] that names it (the reply is
  /// not one, [_decode]), not a value read as its default.
  static TunStatus _status(Map<String, Object?>? j, {String cmd = 'status'}) {
    if (j == null) return TunStatus.notInstalled;
    T? field<T>(String k) => switch (j[k]) {
      null => null,
      final T v => v,
      final v => throw StateError(_short('mimox-core svc $cmd: not a status: $k is ${jsonEncode(v)}')),
    };
    final stats = <String, int>{};
    for (final e in (field<Map>('stats') ?? const {}).entries) {
      if (e.value is! num) throw StateError(_short('mimox-core svc $cmd: not a status: stats.${e.key} is ${jsonEncode(e.value)}'));
      stats['${e.key}'] = (e.value as num).toInt();
    }
    return TunStatus(
      installed: true,
      running: field<bool>('running') ?? false,
      proxify: field<bool>('proxify') ?? false,
      only: field<bool>('only') ?? false,
      version: int.tryParse('${j['version'] ?? 0}') ?? 0,
      build: field<String>('build'),
      stats: stats,
      rules: field<num>('rules')?.toInt() ?? 0,
      error: field<bool>('ok') ?? false ? null : field<String>('error'),
      stopped: field<String>('stopped'),
      engine: field<String>('engine'),
      ndis: field<bool>('ndis') ?? false,
    );
  }

  Future<TunStatus> status() async => _status(await _call({'cmd': 'status'}));

  /// The device capture as the service reports it, for the session host's
  /// read-back (M4-WIN-01), with the evidence it was decided on. Only a
  /// status reply, or a reply that the service's pipe does not exist, says
  /// off; anything else that is not a status (a timeout, a refused pipe, a
  /// core too old to tell those apart, an error, a reply that is not a
  /// status) is unknown. Never written anywhere else: whether the app stops
  /// a capture still goes by [TunStatus] of its own writes.
  ///
  /// Starting `mimox-core svc`, its exit and reading its output share
  /// [budget]; a process still running at four fifths of it is killed and
  /// reaped within the rest. A start that ends after the budget kills the
  /// process it started.
  ///
  /// While an earlier write is not settled ([unsettledWrite]) the service
  /// is not asked: what it answers may be overtaken by that write, so the
  /// capture is unknown.
  Future<CaptureRead> captureState({Duration budget = const Duration(seconds: 5)}) async {
    if (unsettledWrite == null) return readCapture(budget: budget);
    // The evidence and the read share the budget.
    final clock = Stopwatch()..start();
    await _release(budget);
    if (unsettledWrite case final why?) return CaptureRead.unknown('not read: $why');
    final left = budget - clock.elapsed;
    if (left <= Duration.zero) return CaptureRead.unknown('not read: no time left within ${budget.inMilliseconds} ms');
    return readCapture(budget: left);
  }

  /// One status read for [captureState]; replaced in tests.
  @visibleForTesting
  Future<CaptureRead> readCapture({required Duration budget}) async {
    try {
      final (code, out) = await _runWithin(['svc', jsonEncode({'cmd': 'status'})], budget);
      return decodeCapture(code, out);
    } on TimeoutException catch (e) {
      return CaptureRead.unknown(e.message ?? 'no answer within ${budget.inMilliseconds} ms');
    } catch (e) {
      return CaptureRead.unknown(_short('$e'));
    }
  }

  /// The decoding boundary of `mimox-core svc` status: the exit [code] and
  /// the last line it printed, as a capture and its evidence.
  @visibleForTesting
  static CaptureRead decodeCapture(int code, String output) {
    final line = output.trim().split('\n').last.trim();
    final Object? j;
    try {
      j = jsonDecode(line);
    } catch (_) {
      return CaptureRead.unknown(_short('exit $code, not a reply: $line'));
    }
    if (j is! Map) return CaptureRead.unknown(_short('exit $code, not a reply: $line'));
    if (code == 3) {
      return j['absent'] == true
          ? const CaptureRead('off', 'exit 3: the service pipe does not exist')
          : CaptureRead.unknown(_short('exit 3: ${j['error'] ?? 'unreachable, reason not given'}'));
    }
    if (code != 0) return CaptureRead.unknown(_short('exit $code: ${j['error'] ?? line}'));
    final running = j['running'];
    // The service leaves proxify out when it is off (older ones never send
    // it); sent, it must be a bool like running.
    final proxify = j.containsKey('proxify') ? j['proxify'] : false;
    if (running is! bool || proxify is! bool) return CaptureRead.unknown(_short('exit 0, not a status: $line'));
    final state = proxify ? 'proxify' : (running ? 'tun' : 'off');
    return CaptureRead(state, 'status: running=$running proxify=$proxify version=${j['version']}');
  }

  static String _short(String s) {
    final one = s.replaceAll(RegExp(r'\s+'), ' ');
    return one.length <= 160 ? one : '${one.substring(0, 157)}...';
  }

  /// Connections through the TUN with the program that made each (service
  /// version 3; older ones return none).
  Future<List<SvcConn>> conns() async {
    final j = await _call({'cmd': 'conns'});
    return [
      for (final c in (j?['conns'] as List?) ?? const [])
        if (c is Map) SvcConn.fromJson(c),
    ];
  }

  Future<TunStatus> start({
    required int corePort,
    required String user,
    required String pass,
    required List<TunRule> rules,
    String stack = 'mixed',
    bool ipv6 = false,
    bool proxify = false,
    bool only = false,
    Duration? budget,
    bool Function()? wanted,
  }) async =>
      _status(cmd: proxify ? 'proxify' : 'start', await _call(budget: budget, wanted: wanted, {
        // M6a: the same parameters run the process proxy without TUN.
        'cmd': proxify ? 'proxify' : 'start',
        'tun': {
          'core_port': corePort,
          'user': user,
          'pass': pass,
          'rules': [for (final r in rules) r.toJson()],
          'stack': stack,
          'ipv6': ipv6,
          if (only) 'only': true,
          if (proxify) 'engine': 'ndis',
        },
      }));

  Future<TunStatus> stop({Duration? budget, bool Function()? wanted}) async =>
      _status(await _call({'cmd': 'stop'}, budget: budget, wanted: wanted), cmd: 'stop');

  Future<TunStatus> stopProxify({Duration? budget, bool Function()? wanted}) async =>
      _status(await _call({'cmd': 'proxify_stop'}, budget: budget, wanted: wanted), cmd: 'proxify_stop');

  /// Runs `mimox-svc install` elevated: Windows shows its UAC prompt and the
  /// user approves it. Returns an error text, or null when installed.
  Future<String?> install() async {
    final sid = (await Process.run(DesktopCore.coreExe(), ['whoami'])).stdout.toString().trim();
    if (!sid.startsWith('S-1-5-21-')) return tr('无法读取当前用户：{0}', [sid]);
    return _elevated(['install', '-user', sid]);
  }

  /// Windows Packet Filter (the NDIS driver the process proxy runs on;
  /// ProxiFyre uses it too) is installed: its service "ndisrd" exists.
  /// MimoX does not ship the driver (its licence does not allow that): it
  /// downloads the vendor's own installer for the user and runs it.
  static Future<bool> ndisInstalled() async {
    try {
      final r = await Process.run('sc', ['query', 'ndisrd']);
      return r.exitCode == 0;
    } catch (_) {
      return false;
    }
  }

  /// Removes Windows Packet Filter with its own uninstaller (msiexec asks
  /// for administrator approval). Returns an error text, or null when gone.
  Future<String?> uninstallNdis() async {
    final q = await Process.run('powershell', [
      '-NoProfile',
      '-NonInteractive',
      '-Command',
      r"Get-ItemProperty HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\* -ErrorAction SilentlyContinue | "
          r"Where-Object { $_.DisplayName -like 'Windows Packet Filter*' } | ForEach-Object { $_.PSChildName }",
    ]);
    final codes = [
      for (final l in '${q.stdout}'.split(RegExp(r'\s+')))
        if (RegExp(r'^\{[0-9A-Fa-f-]{36}\}$').hasMatch(l.trim())) l.trim(),
    ];
    if (codes.isEmpty) return await ndisInstalled() ? tr('没有找到 Windows Packet Filter 的卸载信息') : null;
    for (final c in codes) {
      final r = await Process.run('msiexec', ['/x', c, '/passive', '/norestart']);
      if (r.exitCode == 1602) return tr('卸载被取消');
      if (r.exitCode != 0 && r.exitCode != 3010 && r.exitCode != 1641) return tr('卸载没有完成（代码 {0}）', [r.exitCode]);
    }
    return await ndisInstalled() ? tr('卸载需要重启电脑后才能完成') : null;
  }

  /// The driver's official releases, for the user.
  static const ndisUrl = 'https://github.com/wiresock/ndisapi/releases';
  static const _ndisApi = 'https://api.github.com/repos/wiresock/ndisapi/releases/latest';

  /// Known-good installer when the release list cannot be read.
  static const _ndisFallback = 'https://github.com/wiresock/ndisapi/releases/download/v3.6.2/Windows.Packet.Filter.3.6.2.1.x64.msi';

  static String get _arch {
    final a = (Platform.environment['PROCESSOR_ARCHITEW6432'] ?? Platform.environment['PROCESSOR_ARCHITECTURE'] ?? '').toUpperCase();
    return a == 'ARM64' ? 'ARM64' : 'x64';
  }

  /// Downloads the latest official installer (through MimoX's own port when
  /// it is connected: GitHub may not be reachable directly), checks its
  /// signature and runs it; the installer asks for administrator rights
  /// itself. Returns an error text, or null when the driver is installed.
  Future<String?> downloadAndInstallNdis({int? proxyPort, void Function(double)? onProgress}) async {
    final c = HttpClient()
      ..connectionTimeout = const Duration(seconds: 15)
      ..userAgent = 'MimoX';
    if (proxyPort != null) c.findProxy = (_) => 'PROXY 127.0.0.1:$proxyPort; DIRECT';
    final dir = await Directory.systemTemp.createTemp('mimox-ndis');
    try {
      var url = _ndisFallback;
      try {
        final res = await (await c.getUrl(Uri.parse(_ndisApi))).close().timeout(const Duration(seconds: 20));
        if (res.statusCode == 200) {
          final j = jsonDecode(await res.transform(utf8.decoder).join()) as Map;
          for (final a in (j['assets'] as List? ?? const [])) {
            final n = '${(a as Map)['name']}';
            if (n.toLowerCase().endsWith('.${_arch.toLowerCase()}.msi')) {
              url = '${a['browser_download_url']}';
              break;
            }
          }
        }
      } catch (_) {}
      final uri = Uri.parse(url);
      if (uri.scheme != 'https' ||
          !(uri.host == 'github.com' || uri.host.endsWith('.githubusercontent.com'))) {
        return tr('下载失败：意外的下载地址');
      }
      final rawName = uri.pathSegments.isNotEmpty ? uri.pathSegments.last : 'ndis.msi';
      final safeName = rawName.replaceAll(RegExp(r'[^A-Za-z0-9._-]'), '_');
      final msi = File('${dir.path}${Platform.pathSeparator}${safeName.endsWith('.msi') ? safeName : '$safeName.msi'}');
      final res = await (await c.getUrl(uri)).close().timeout(const Duration(seconds: 30));
      if (res.statusCode != 200) return tr('下载失败：HTTP {0}', [res.statusCode]);
      final sink = msi.openWrite();
      var got = 0;
      try {
        await for (final b in res.timeout(const Duration(seconds: 60))) {
          sink.add(b);
          got += b.length;
          if (res.contentLength > 0) onProgress?.call(got / res.contentLength);
        }
        await sink.flush();
      } finally {
        await sink.close();
      }
      onProgress?.call(1);
      // Only a correctly signed installer is run.
      final path = msi.path.replaceAll("'", "''");
      final sig = await Process.run('powershell', [
        '-NoProfile',
        '-NonInteractive',
        '-Command',
        "(Get-AuthenticodeSignature -LiteralPath '$path').Status",
      ]);
      final status = '${sig.stdout}'.trim();
      if (status != 'Valid') return tr('安装包的数字签名无效（{0}），没有运行', [status]);
      // The vendor's own installer, with its own window (licence, UAC).
      final r = await Process.run('msiexec', ['/i', msi.path]);
      if (r.exitCode == 1602) return tr('安装被取消');
      if (r.exitCode == 3010 || r.exitCode == 1641) {
        return await ndisInstalled() ? null : tr('驱动已安装，需要重启电脑后才能使用');
      }
      if (r.exitCode != 0) return tr('安装程序没有完成（代码 {0}）', [r.exitCode]);
      return await ndisInstalled() ? null : tr('安装程序结束了，但没有找到驱动');
    } catch (e) {
      return tr('下载失败：{0}', ['$e']);
    } finally {
      c.close(force: true);
      try {
        await dir.delete(recursive: true);
      } catch (_) {}
    }
  }

  /// Installed programs and games for the app picker.
  Future<List<InstalledProgram>> apps() async {
    final r = await Process.run(DesktopCore.coreExe(), ['apps'], stdoutEncoding: utf8);
    final j = jsonDecode('${r.stdout}'.trim()) as List;
    return [
      for (final a in j)
        if (a is Map)
          InstalledProgram(
            name: '${a['name']}',
            dir: '${a['dir']}',
            publisher: a['publisher'] as String?,
            exe: a['exe'] as String?,
            icon: _png(a['icon']),
            game: a['game'] == true,
            source: '${a['source'] ?? 'installed'}',
          ),
    ];
  }

  /// Running programs with their icons, for the app picker.
  Future<List<RunningProgram>> running() async {
    final r = await Process.run(DesktopCore.coreExe(), ['procs', '-icons'], stdoutEncoding: utf8);
    final j = jsonDecode('${r.stdout}'.trim()) as List;
    return [
      for (final p in j)
        if (p is Map)
          RunningProgram(
            name: '${p['name']}',
            path: (p['path'] as String?)?.isEmpty ?? true ? null : p['path'] as String,
            icon: _png(p['icon']),
          ),
    ];
  }

  Future<String?> uninstall() => _elevated(['uninstall']);

  Future<String?> _elevated(List<String> args) async {
    final exe = _svcExe();
    if (!File(exe).existsSync()) return tr('找不到 {0}', [exe]);
    String q(String s) => "'${s.replaceAll("'", "''")}'";
    final r = await Process.run('powershell', [
      '-NoProfile',
      '-NonInteractive',
      '-Command',
      // -Wait: return after the elevated process ends. A declined UAC prompt
      // throws, which ends up in stderr.
      'try { \$p = Start-Process -FilePath ${q(exe)} -ArgumentList ${args.map(q).join(',')} -Verb RunAs -Wait -PassThru -WindowStyle Hidden; exit \$p.ExitCode } catch { Write-Error \$_; exit 5 }',
    ]);
    if (r.exitCode == 0) return null;
    if (r.exitCode == 5) return tr('没有获得管理员授权');
    return '${r.stderr}'.trim().isEmpty ? tr('退出码 {0}', [r.exitCode]) : '${r.stderr}'.trim();
  }

  /// Running programs for the process picker.
  Future<List<({String name, String? path})>> processes() async {
    final r = await Process.run(DesktopCore.coreExe(), ['procs'], stdoutEncoding: utf8);
    final j = jsonDecode('${r.stdout}'.trim()) as List;
    return [
      for (final p in j)
        if (p is Map) (name: '${p['name']}', path: (p['path'] as String?)?.isEmpty ?? true ? null : p['path'] as String),
    ];
  }
}

/// A service call that certainly did not reach the service: `mimox-core`
/// did not start, or an earlier write past its deadline is not settled
/// ([TunService.settle]).
class SvcNotSent extends StateError {
  SvcNotSent(super.message);
}

/// A capture write's own outcome ([TunService._judge]): whether it reached
/// the service's pipe (false: it never started, or its dial failed), and
/// the service's reply to it as a status (null: none, or one that is not
/// a status: unknown).
typedef SvcOutcome = ({bool reached, TunStatus? reply});

/// A capture write past its budget ([TunService._write]): its [outcome],
/// once its process ended; it never fails.
class SvcLate extends TimeoutException {
  SvcLate(String super.message, this.outcome);
  final Future<SvcOutcome> outcome;
}

/// What settles a write that may have reached the service without a reply
/// ([TunService.evidence]).
typedef SvcEvidence = ({DateTime? service, DateTime? boot});

/// `mimox-core` did not start ([TunService._runWithin]).
class _NotStarted implements Exception {
  _NotStarted(this.cause);
  final Object cause;

  @override
  String toString() => 'not started: $cause';
}
