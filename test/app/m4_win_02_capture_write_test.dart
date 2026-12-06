// M4-WIN-02: while the session host owns the session, its writes to the
// MimoX service's capture are noted in the receipt of the host write they
// run in (an internal write that made some gets one of its own), each with
// its result and the capture read after it; they are bounded in time; the
// session is not handed back while the capture reads unknown. Off by
// default. The service is a fake that attributes every write to its writer.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/app/session_host.dart';
import 'package:mimox/app/version.dart';
import 'package:mimox/core_bridge/tun_service.dart';

import 'support/m1_fakes.dart';

/// The fake service: every write with the writer it ran under and the
/// budget it was given.
class _Svc extends FakeTun {
  final writes = <({String op, Object? writer, Duration? budget})>[];

  /// The next start answers that the opposite capture is still held.
  bool conflictOnce = false;

  /// A stop is not answered in time.
  bool stopHangs = false;

  /// Reading the status fails (the capture reads unknown).
  bool readFails = false;

  /// A stop answers but the capture keeps running.
  bool stopIgnored = false;

  /// Starts are refused before they reach the service (a denied pipe).
  bool startNotSent = false;

  /// Hold the next start or stop until completed.
  Completer<void>? startGate;
  Completer<void>? stopGate;

  /// The next start runs past its deadline: the caller has a timeout, and
  /// its process lands the start when this completes.
  Completer<void>? startLate;

  void _note(String op, Duration? budget) =>
      writes.add((op: op, writer: Zone.current[sessionWriterKey], budget: budget));

  @override
  Future<TunStatus> status() async {
    if (readFails) throw const ProcessException('mimox-core', ['svc'], 'injected: no answer');
    return current;
  }

  @override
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
  }) async {
    _note(proxify ? 'proxify' : 'start', budget);
    await startGate?.future;
    if (wanted != null && !wanted()) throw SvcNotSent('mimox-core svc start: not sent: no longer wanted');
    if (startNotSent) throw SvcNotSent('mimox-core svc start: not sent: Access is denied.');
    if (startLate case final late?) {
      startLate = null;
      noteLateWrite(
        proxify ? 'proxify' : 'start',
        late.future.then((_) {
          current = TunStatus(installed: true, running: !proxify, proxify: proxify, version: TunStatus.wantVersion);
          return (0, '{"ok":true,"running":${!proxify},"proxify":$proxify}');
        }),
      );
      throw TimeoutException('injected: no answer within ${budget?.inMilliseconds} ms', budget);
    }
    if (conflictOnce) {
      conflictOnce = false;
      // The service still runs the other capture and refuses this one.
      current = TunStatus(installed: true, running: proxify, proxify: !proxify, version: TunStatus.wantVersion);
      return TunStatus(
        installed: true,
        running: proxify,
        proxify: !proxify,
        version: TunStatus.wantVersion,
        error: 'the other capture is running',
      );
    }
    return current = TunStatus(installed: true, running: !proxify, proxify: proxify, version: TunStatus.wantVersion);
  }

  @override
  Future<TunStatus> stop({Duration? budget, bool Function()? wanted}) async {
    _note('stop', budget);
    await stopGate?.future;
    if (stopHangs) throw TimeoutException('injected: no answer', budget);
    if (stopIgnored) return current;
    return super.stop(budget: budget, wanted: wanted);
  }

  @override
  Future<TunStatus> stopProxify({Duration? budget, bool Function()? wanted}) async {
    _note('proxify_stop', budget);
    return super.stop(budget: budget, wanted: wanted);
  }
}

/// One `mimox-core svc` run that prints [text] and exits with [code].
class _Reply implements Process {
  _Reply(this.text, this.code);
  final String text;
  final int code;
  @override
  Stream<List<int>> get stdout => Stream.value(utf8.encode('$text\n'));
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  Future<int> get exitCode => Future.value(code);
  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) => true;
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  int get pid => 1;
}

/// The real client over fake `mimox-core svc` runs ([run] answers each
/// request); the app's unbounded status refresh never starts a process.
class _Wire extends TunService {
  _Wire(
    Future<Process> Function(Map<String, Object?> req) run, {
    Future<SvcEvidence?> Function()? evidence,
    this.settling,
  }) : super(
         startProcess: (exe, args) => run(Map<String, Object?>.from(jsonDecode(args[1]) as Map)),
         evidence: evidence ?? () async => null,
       );

  /// Called as a settle starts waiting.
  final void Function()? settling;

  @override
  Future<String?> settle(Duration within) {
    settling?.call();
    return super.settle(within);
  }

  @override
  Future<TunStatus> status() async => const TunStatus(installed: true, version: TunStatus.wantVersion);
}

/// A `mimox-core svc` run that exits and whose output cannot be read.
class _Unread implements Process {
  @override
  Stream<List<int>> get stdout => Stream.error(const FileSystemException('injected: the pipe read failed'));
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  Future<int> get exitCode => Future.value(0);
  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) => true;
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  int get pid => 1;
}

/// A `mimox-core svc` run that answers when [done] completes.
class _Pending implements Process {
  _Pending(this.done);
  final Future<(int, String)> done;
  @override
  Stream<List<int>> get stdout => Stream.fromFuture(done.then((r) => utf8.encode('${r.$2}\n')));
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  Future<int> get exitCode => done.then((r) => r.$1);
  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) => throw StateError('a write is not killed');
  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  int get pid => 1;
}

/// A v5 service on its pipe, behind the real client: it runs the requests
/// that reach it one at a time, in the order it takes them, and its
/// replies carry no order. [hold] keeps the next request of a command
/// between reaching the pipe and being run.
class _Pipe {
  String mode = 'off';

  /// The commands in the order the service ran them.
  final ran = <String>[];
  String? _held;
  Completer<void>? _run;
  Completer<(int, String)>? _client;

  String get _status => jsonEncode({
    'ok': true,
    'running': mode == 'tun',
    if (mode == 'proxify') 'proxify': true,
    'version': TunStatus.wantVersion,
    'build': appVersion,
  });

  /// Runs [cmd] as v5 does; its reply. A start while the other capture
  /// runs is refused (exit 0, `ok: false`), and nothing changes.
  String _apply(String cmd) {
    ran.add(cmd);
    if ((cmd == 'start' && mode == 'proxify') || (cmd == 'proxify' && mode == 'tun')) {
      return jsonEncode({
        'ok': false,
        'error': cmd == 'start'
            ? 'start: the process proxy is running (stop it first)'
            : 'proxify: the TUN is running (the process proxy is for when it is off)',
        'running': mode == 'tun',
        if (mode == 'proxify') 'proxify': true,
        'version': TunStatus.wantVersion,
      });
    }
    mode = switch (cmd) {
      'start' => 'tun',
      'proxify' => 'proxify',
      'stop' || 'proxify_stop' => 'off',
      _ => mode,
    };
    return _status;
  }

  /// The next status read is answered as it reaches the service, and its
  /// client prints that reply once this completes; [statusWaiting] until.
  Completer<void>? statusGate;
  bool statusWaiting = false;

  /// What a start is answered with instead of the status (null: the status).
  String? startReply;

  /// The next [cmd] reaches the service and waits there until [runHeld].
  void hold(String cmd) {
    _held = cmd;
    _run = Completer<void>();
    _client = Completer<(int, String)>();
  }

  /// Its client gives up: the pipe broke after the request was written, no reply.
  void clientExits() => _client!.complete((1, 'ERROR read pipe: the pipe has been ended'));

  /// The service runs the held request now; a client still waiting prints the reply.
  void runHeld() => _run!.complete();

  /// The held request has reached the service and waits there.
  bool get holding => _held == null && _run != null && !_run!.isCompleted;

  /// Its client's pipe breaks as soon as the held request is written.
  bool breaks = false;

  /// The pipe refuses this user (exit 3, not absent): nothing reaches the service.
  bool denied = false;

  /// The service runs each write, and its client's output cannot be read.
  bool unread = false;

  /// When the service's process was created and Windows last started (the
  /// default: long before any write); [cimFails]: neither can be read.
  DateTime service = DateTime.utc(2000), boot = DateTime.utc(2000);
  bool cimFails = false;

  /// The next start's `mimox-core` starts when this completes (an error:
  /// it never started).
  Completer<Process>? startLate;

  Future<Process> answer(Map<String, Object?> req) async {
    final cmd = '${req['cmd']}';
    if (cmd == 'status' && statusGate != null) {
      final gate = statusGate!.future;
      final sampled = _status;
      statusGate = null;
      statusWaiting = true;
      return _Pending(
        gate.then((_) {
          statusWaiting = false;
          return (0, sampled);
        }),
      );
    }
    if (cmd == 'start' && startLate != null) {
      final late = startLate!.future;
      startLate = null;
      return late;
    }
    if (denied && cmd != 'status') {
      return _Reply('{"ok":false,"error":"open the service pipe: Access is denied."}', 3);
    }
    if (unread && cmd != 'status') {
      _apply(cmd);
      return _Unread();
    }
    if (cmd == _held) {
      _held = null;
      final client = _client!;
      _run!.future.then((_) {
        final reply = _apply(cmd);
        if (!client.isCompleted) {
          client.complete((0, cmd == 'start' ? startReply ?? reply : reply));
        }
      });
      if (breaks) clientExits();
      return _Pending(client.future);
    }
    return _Reply(cmd == 'status' ? _status : _apply(cmd), 0);
  }

  TunService client({void Function()? settling}) =>
      _Wire(answer, settling: settling, evidence: () async => cimFails ? null : (service: service, boot: boot));
}

/// The app with the host on, the service, and the TUN chosen; M4-WIN-02 as
/// [capture] says.
Future<(M1Fixture, _Svc)> _open({required bool capture, String mode = 'tun'}) async {
  final f = await openM1(sessionHostSupported: true);
  await f.state.disableSessionHost();
  final svc = _Svc();
  f.state
    ..tunService = svc
    ..tunSupportedOverride = true
    ..ndisProbe = () async => true;
  f.state.settings
    ..desktopTun = mode == 'tun'
    ..desktopProxify = mode == 'proc';
  f.state.setSessionHostCapture(capture);
  expect(await f.state.enableSessionHost(), isTrue);
  await f.state.setActive(f.ids['A']!);
  return (f, svc);
}

Map<String, Object?> _journal(Directory dir) =>
    jsonDecode(File('${dir.path}/session/host.json').readAsStringSync()) as Map<String, Object?>;

/// The receipts as written to disk.
List<Map<String, Object?>> _receipts(M1Fixture f) {
  final j = jsonDecode(File('${f.state.dataDir.path}/session/host.json').readAsStringSync()) as Map;
  return [for (final r in j['receipts'] as List) Map<String, Object?>.from(r as Map)];
}

Map<String, Object?> _last(M1Fixture f, String command) => _receipts(f).lastWhere((r) => r['command'] == command);

List<Map<String, Object?>> _steps(Map<String, Object?> r) => [
  for (final s in (r['captureWrites'] as List? ?? const [])) Map<String, Object?>.from(s as Map),
];

Future<void> until(bool Function() ok) async {
  for (var i = 0; i < 400 && !ok(); i++) {
    await Future<void>.delayed(const Duration(milliseconds: 5));
  }
}

void main() {
  test('off (the default): the host writes the capture as before, nothing noted, no budget', () async {
    final (f, svc) = await _open(capture: false);
    expect(f.state.settings.sessionHostCapture, isFalse);
    await f.state.connect();
    await f.state.disconnect();
    expect(svc.writes.map((w) => w.op), ['start', 'stop']);
    expect(svc.writes.map((w) => w.budget), everyElement(isNull));
    expect(_receipts(f).where((r) => r.containsKey('captureWrites')), isEmpty);
  });

  test('a connect notes its start: by the host, bounded, read back after it', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    final r = _last(f, 'connect');
    expect(_steps(r), [allOf(containsPair('op', 'start'), containsPair('role', 'apply'), containsPair('read', 'tun'))]);
    expect((r['after']! as Map)['capture'], 'tun');
    expect(svc.writes.single.writer, 'host:${h.instanceId}:connect#${r['generation']}');
    expect(svc.writes.single.budget, f.state.captureWriteBudget);
  });

  test('switching TUN to the process proxy: one host write, the old capture stops before the new one '
      'starts, and the receipt records the gap', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc.writes.clear();
    await f.state.setDesktopCapture('proc');
    expect(svc.writes.map((w) => w.op), ['stop', 'proxify']);
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'succeeded');
    final steps = _steps(r);
    expect(steps.map((s) => (s['op'], s['role'], s['read'])), [
      ('stop', 'switch', 'off'),
      ('proxify', 'apply', 'proxify'),
    ]);
    expect(steps.last['gapMs'], isA<int>().having((g) => g, 'gap', greaterThanOrEqualTo(0)));
    expect(svc.writes.map((w) => w.writer).toSet(), {
      'host:${h.instanceId}:capture#${r['generation']}',
    }, reason: 'both writes by the one host write');
  });

  test('a start refused because the other capture is held: the main error, the compensating stop and '
      'the retry are noted in order', () async {
    final (f, svc) = await _open(capture: true);
    svc.conflictOnce = true;
    await f.state.connect();
    final steps = _steps(_last(f, 'connect'));
    expect(steps.map((s) => (s['op'], s['role'])), [
      ('start', 'apply'),
      ('proxify_stop', 'compensate'),
      ('start', 'retry'),
    ]);
    expect(steps.first['serviceError'], 'the other capture is running');
    expect(steps.first['read'], 'proxify', reason: 'read after the refused start');
    expect(steps[1].containsKey('error'), isFalse);
    expect(steps.last['read'], 'tun');
    expect(steps.last['gapMs'], isA<int>());
  });

  test('the compensating stop fails: its error is noted, and the final read-back says what runs', () async {
    final (f, svc) = await _open(capture: true, mode: 'proc');
    svc.current = const TunStatus(installed: true, running: true, version: TunStatus.wantVersion);
    svc.conflictOnce = true;
    svc.stopFails = true;
    await f.state.connect();
    final r = _last(f, 'connect');
    final steps = _steps(r);
    expect(steps.map((s) => (s['op'], s['role'])), [('proxify', 'apply'), ('stop', 'compensate')]);
    expect(steps.first['serviceError'], 'the other capture is running');
    expect(steps.last['error'], contains('service did not answer'));
    expect((r['after']! as Map)['capture'], 'tun', reason: 'the old capture still runs, as read');
  });

  test('a stop that fails is noted with the capture still read as running', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc.stopFails = true;
    await f.state.disconnect();
    final r = _last(f, 'disconnect');
    expect(
      _steps(r).single,
      allOf(containsPair('op', 'stop'), containsPair('role', 'release'), containsPair('read', 'tun')),
    );
    expect(_steps(r).single['error'], contains('service did not answer'));
    expect((r['after']! as Map)['capture'], 'tun');
  });

  test('a stop not answered in time: noted as such, its outcome left to the read-back', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc.stopHangs = true;
    await f.state.disconnect();
    final step = _steps(_last(f, 'disconnect')).single;
    expect(step['error'], contains('TimeoutException'));
    expect(svc.writes.last.budget, f.state.captureWriteBudget);
    expect(f.state.runtimeFacts.capture.observed.name, 'unknown');
  });

  test('the capture reads unknown: the session is not handed back; with M4-WIN-02 off it is', () async {
    for (final capture in [true, false]) {
      final (f, svc) = await _open(capture: capture);
      await f.state.connect();
      svc.readFails = true;
      final back = await f.state.disableSessionHost();
      if (capture) {
        expect(back, isNull);
        expect(f.state.lastError, contains('capture could not be read back'));
        expect(f.state.sessionHost?.accepting, isTrue, reason: 'the host keeps the session');
        svc.readFails = false;
        expect(await f.state.disableSessionHost(), isNotNull, reason: 'read again, it can');
      } else {
        expect(back, isNotNull);
      }
    }
  });

  test('quitting releases the capture once, by the host', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc.writes.clear();
    await Future.wait([f.state.shutdown(), f.state.shutdown()]);
    expect(svc.writes.map((w) => w.op), ['stop']);
    expect('${svc.writes.single.writer}', startsWith('host:${h.instanceId}:'));
    expect(h.handoffs.last.to, 'exit');
    expect(h.handoffs.last.observed?.capture, 'off');
    final exit = _last(f, 'exit');
    expect(exit['status'], 'succeeded');
    expect(_steps(exit).single, allOf(containsPair('op', 'stop'), containsPair('role', 'release')));
    expect(h.handoffs.last.unsettled, 0, reason: 'the exit receipt is settled before the handoff');
  });

  test('an internal capture write is on disk, pending, before the service is called', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    final gate = svc.stopGate = Completer<void>();
    final change = f.state.setDesktopCapture('proc');
    await until(() => svc.writes.isNotEmpty && svc.writes.last.op == 'stop');
    final pending = _last(f, 'internal:capture');
    expect(pending['status'], 'accepted', reason: 'a crash now leaves it for the next host to mark interrupted');
    expect(
      _steps(pending).single,
      allOf(
        containsPair('op', 'stop'),
        containsPair('role', 'switch'),
        containsPair('want', 'off'),
        containsPair('target', 'proxify'),
        containsPair('pending', true),
      ),
      reason: 'the step in flight and the goal of the switch are on disk before the service is called',
    );
    gate.complete();
    await change;
    expect(_last(f, 'internal:capture')['status'], 'succeeded');
  });

  test('a command\'s capture write is on disk in its receipt, with the goal, before the service is called', () async {
    final (f, svc) = await _open(capture: true);
    final gate = svc.startGate = Completer<void>();
    final c = f.state.connect();
    await until(() => svc.writes.isNotEmpty);
    final r = _last(f, 'connect');
    expect(r['status'], isNot(anyOf('succeeded', 'failed')));
    expect(
      _steps(r).single,
      allOf(
        containsPair('op', 'start'),
        containsPair('want', 'tun'),
        containsPair('target', 'tun'),
        containsPair('pending', true),
      ),
    );
    gate.complete();
    await c;
    final done = _steps(_last(f, 'connect')).single;
    expect(done.containsKey('pending'), isFalse);
    expect(done['sentAt'], isA<int>());
  });

  test('the core exits: the emergency release of the capture has a receipt of its own', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc.writes.clear();
    await f.core.stop(); // the core dies under the app
    await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited' && r['status'] != 'accepted'));
    final r = _last(f, 'emergency:coreExited');
    expect(r['status'], 'succeeded');
    expect(_steps(r).single, allOf(containsPair('op', 'stop'), containsPair('read', 'off')));
    expect('${svc.writes.single.writer}', 'host:${h.instanceId}:emergency:coreExited');
  });

  test('the old capture does not read off after its stop: the new one is not started, the choice stays, '
      'and the receipt fails', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc
      ..writes.clear()
      ..stopIgnored = true;
    await f.state.setDesktopCapture('proc');
    expect(svc.writes.map((w) => w.op), ['stop'], reason: 'no process proxy over a TUN still running');
    expect(f.state.settings.desktopTun, isTrue);
    expect(f.state.settings.desktopProxify, isFalse);
    expect(f.state.lastError, contains('没有确认关闭'));
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'failed');
    expect(r['error'], 'capture to proxify: the old capture was not confirmed off (reads tun, wanted proxify)');
  });

  test('a capture switch whose stop fails is recorded as failed, not succeeded', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc.stopFails = true;
    await f.state.setDesktopCapture('proc');
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'failed');
    expect(r['error'], contains('service did not answer'));
    expect(svc.writes.map((w) => w.op), isNot(contains('proxify')));
  });

  test('the policy is the one the write started with: turning the switch off meanwhile does not drop '
      'its record or its budget', () async {
    final (f, svc) = await _open(capture: true);
    // The start is refused: the compensating stop and the retry come after
    // the switch is turned off, in the same host write.
    svc.conflictOnce = true;
    final gate = svc.startGate = Completer<void>();
    final c = f.state.connect();
    await until(() => svc.writes.isNotEmpty);
    f.state.setSessionHostCapture(false);
    svc.startGate = null;
    gate.complete();
    await c;
    expect(svc.writes.map((w) => w.op), ['start', 'proxify_stop', 'start']);
    expect(svc.writes.map((w) => w.budget), everyElement(f.state.captureWriteBudget));
    expect(_steps(_last(f, 'connect')).map((s) => s['op']), ['start', 'proxify_stop', 'start']);
    await f.state.disconnect();
    expect(svc.writes.last.budget, isNull, reason: 'the next write goes by the switch as it is now');
    expect(_last(f, 'disconnect').containsKey('captureWrites'), isFalse);
  });

  test('a start past its deadline: the caller has the timeout; the session stays with the host while the '
      'late start may land, whatever the switch says, and is handed back after with what it did', () async {
    final (f, svc) = await _open(capture: true);
    final late = svc.startLate = Completer<void>();
    final clock = Stopwatch()..start();
    await f.state.connect();
    expect(clock.elapsed, lessThan(const Duration(seconds: 5)), reason: 'the connect does not wait for the late start');
    final r = _last(f, 'connect');
    expect(r['status'], 'failed');
    expect(
      _steps(r).single,
      allOf(containsPair('op', 'start'), containsPair('sent', 'unknown'), containsPair('read', 'unknown')),
      reason: 'a status read now could be overtaken by the start',
    );
    expect('${_steps(r).single['error']}', contains('TimeoutException'));

    f.state.setSessionHostCapture(false);
    final handoffs = f.state.sessionHost!.handoffs.length;
    expect(await f.state.disableSessionHost(), isNull);
    expect(f.state.sessionHost, isNotNull, reason: 'the late start may still land: the host keeps the session');
    expect(f.state.lastError, contains('not settled'));
    expect(f.state.sessionHost!.handoffs, hasLength(handoffs), reason: 'no handoff recorded');

    late.complete(); // the late process starts the TUN after all, and prints its reply
    await until(() => svc.unsettledWrite == null);
    final back = await f.state.disableSessionHost();
    expect(back, isNotNull);
    expect(back!.observed?.capture, 'tun', reason: 'the handoff says what the late start did');
    expect(back.observed?.captureUnsettled, isNull);
    expect(f.state.sessionHost, isNull);
  });

  test('the old TUN stops, then the process proxy driver is missing: the switch fails with the reason, '
      'the capture reads off, the local proxy stays', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc.writes.clear();
    f.state.ndisProbe = () async => false;
    await f.state.setDesktopCapture('proc');
    expect(svc.writes.map((w) => w.op), ['stop']);
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'failed');
    expect(
      r['error'],
      'capture to proxify: the Windows Packet Filter driver is not installed (reads off, wanted proxify)',
    );
    expect((r['after']! as Map)['capture'], 'off');
    expect(_steps(r).single, allOf(containsPair('op', 'stop'), containsPair('target', 'proxify')));
    expect(f.core.isRunning, isTrue, reason: 'the local proxy keeps running');
    expect(f.state.lastError, contains('Windows Packet Filter'));
  });

  test('the process proxy driver is missing and nothing ran before: the switch still has a failed receipt', () async {
    final (f, svc) = await _open(capture: true, mode: 'none');
    await f.state.connect();
    svc.writes.clear();
    f.state.ndisProbe = () async => false;
    await f.state.setDesktopCapture('proc');
    expect(svc.writes, isEmpty);
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'failed');
    expect(r['error'], contains('driver is not installed'));
    expect((r['after']! as Map)['capture'], 'off');
    expect(f.core.isRunning, isTrue);
  });

  test('the app\'s last reply says off but the old TUN still runs: the service is read first, and the TUN is '
      'stopped before the process proxy starts', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc.writes.clear();
    f.state.tunStatus = const TunStatus(installed: true, version: TunStatus.wantVersion); // stale
    expect(svc.current.running, isTrue);
    await f.state.setDesktopCapture('proc');
    expect(svc.writes.map((w) => w.op), ['stop', 'proxify']);
    final r = _last(f, 'internal:capture');
    expect(r['status'], 'succeeded');
    expect(_steps(r).map((s) => (s['op'], s['read'])), [('stop', 'off'), ('proxify', 'proxify')]);
  });

  for (final (how, answer) in <(String, Future<Process> Function(Map tun))>[
    (
      'an error reply that quotes them',
      (tun) async => _Reply(
        jsonEncode({'ok': false, 'running': false, 'version': TunStatus.wantVersion, 'error': 'refused $tun'}),
        0,
      ),
    ),
    ('a reply that is not JSON', (tun) async => _Reply('{"ok":false,"error":"refused $tun', 0)),
    ('a run that cannot start', (tun) async => throw ProcessException('mimox-core', ['svc', '$tun'], 'denied', 5)),
  ]) {
    test('the credentials given to the service, through $how, reach neither the app\'s error nor host.json', () async {
      final (f, _) = await _open(capture: true);
      final given = <String>[];
      f.state.tunService = _Wire((req) async {
        if (req['cmd'] != 'start') return _Reply('{"ok":true,"running":false,"version":${TunStatus.wantVersion}}', 0);
        final tun = req['tun']! as Map;
        given.addAll(['${tun['user']}', '${tun['pass']}']);
        return answer(tun);
      });
      await f.state.connect();
      expect(given, hasLength(2));
      expect(given, everyElement(isNotEmpty));
      final journal = File('${f.state.dataDir.path}/session/host.json').readAsStringSync();
      expect(_last(f, 'connect')['status'], 'failed');
      expect(f.state.lastError, isNotNull);
      for (final secret in given) {
        expect(f.state.lastError, isNot(contains(secret)));
        expect(journal, isNot(contains(secret)));
      }
    });
  }

  group('over the real client and a v5 pipe, a stop past its deadline', () {
    Future<(M1Fixture, _Pipe)> connected({Duration budget = const Duration(milliseconds: 300)}) async {
      final (f, _) = await _open(capture: true);
      final pipe = _Pipe();
      f.state
        ..tunService = pipe.client()
        ..captureWriteBudget = budget;
      await f.state.connect();
      expect(pipe.mode, 'tun');
      return (f, pipe);
    }

    test('lands late: no switch starts the process proxy before it has its reply, and nothing stops the '
        'process proxy after', () async {
      final (f, pipe) = await connected();
      pipe.hold('stop');
      await f.state.setDesktopCapture('proc');
      expect(f.state.settings.desktopTun, isTrue, reason: 'the stop is not confirmed: the choice stays');
      final first = _steps(_last(f, 'internal:capture'));
      expect(
        first.single,
        allOf(containsPair('op', 'stop'), containsPair('sent', 'unknown'), containsPair('read', 'unknown')),
      );

      final clock = Stopwatch()..start();
      await f.state.setDesktopCapture('proc'); // again, while the stop is still in the pipe
      expect(clock.elapsed, greaterThanOrEqualTo(f.state.captureWriteBudget), reason: 'it waits its budget');
      expect(clock.elapsed, lessThan(const Duration(seconds: 3)), reason: 'then gives up');
      expect(pipe.ran, ['start'], reason: 'no process proxy is asked for');
      expect(f.state.settings.desktopTun, isTrue);
      expect(f.state.lastError, contains('之前的捕获写入尚未确认'));
      final second = _last(f, 'internal:capture');
      expect(second['status'], 'failed');
      expect(second['error'], contains('not confirmed off, no stop sent'));

      pipe.runHeld(); // the old stop runs, and its client prints the reply
      await until(() => f.state.tunService.unsettledWrite == null);
      await f.state.setDesktopCapture('proc');
      expect(pipe.ran, ['start', 'stop', 'proxify']);
      expect(pipe.mode, 'proxify');
      expect(f.state.settings.desktopProxify, isTrue);
      expect(_last(f, 'internal:capture')['status'], 'succeeded');
    });

    test('its client exits without a reply and a status overtakes it: it stays unsettled, the switch and the '
        'hand-back are refused, and the late stop finds nothing new to stop', () async {
      final (f, pipe) = await connected();
      pipe.hold('stop');
      await f.state.setDesktopCapture('proc');
      pipe.clientExits();
      await until(() => !'${f.state.tunService.unsettledWrite}'.contains('still running'));
      expect(f.state.tunService.unsettledWrite, contains('without a reply'));
      expect(pipe.mode, 'tun', reason: 'a status now would answer tun, before the stop runs');

      await f.state.setDesktopCapture('proc');
      expect(pipe.ran, ['start']);
      expect(f.state.settings.desktopTun, isTrue);
      expect(await f.state.disableSessionHost(), isNull);
      expect(f.state.lastError, contains('ended without a reply'));
      expect(f.state.sessionHost, isNotNull);

      pipe.runHeld(); // the service runs the stop only now
      await until(() => pipe.ran.length == 2);
      expect(pipe.ran, ['start', 'stop']);
      expect(f.state.tunService.unsettledWrite, isNotNull, reason: 'only its own reply could have settled it');
    });

    test('its pipe breaks within the budget: judged as past it, the step may have been delivered, and a '
        'status that overtakes it settles nothing', () async {
      final (f, pipe) = await connected(budget: const Duration(seconds: 2));
      pipe
        ..hold('stop')
        ..breaks = true;
      final clock = Stopwatch()..start();
      await f.state.setDesktopCapture('proc');
      expect(clock.elapsed, lessThan(const Duration(seconds: 2)), reason: 'the client ended within its budget');
      expect(f.state.tunService.unsettledWrite, contains('without a reply (exit 1)'));
      final step = _steps(_last(f, 'internal:capture')).single;
      expect(step, allOf(containsPair('op', 'stop'), containsPair('sent', 'unknown'), containsPair('read', 'unknown')));
      expect(f.state.settings.desktopTun, isTrue);
      expect(pipe.mode, 'tun', reason: 'a status now would answer tun');
      await f.state.setDesktopCapture('proc');
      expect(pipe.ran, ['start'], reason: 'no process proxy over a stop that may still run');
      expect(await f.state.disableSessionHost(), isNull);
      pipe.runHeld();
      await until(() => pipe.ran.length == 2);
      expect(f.state.tunService.unsettledWrite, isNotNull);
    });

    /// The app opened again on [dir], over [pipe].
    Future<M1Fixture> reopen(Directory dir, _Pipe pipe) async {
      final g = await openM1(sessionHostSupported: true, dataDir: dir, tun: pipe.client());
      g.state
        ..tunSupportedOverride = true
        ..captureWriteBudget = const Duration(milliseconds: 300)
        ..ndisProbe = () async => true;
      g.state.settings
        ..desktopTun = true
        ..desktopProxify = false;
      g.state.setSessionHostCapture(true);
      if (g.state.sessionHost == null) expect(await g.state.enableSessionHost(), isTrue);
      return g;
    }

    test('the app is opened again on the same data after its client ended: the unsettled stop is carried '
        'from the journal, refuses the switch and the hand-back, stays while the evidence cannot be read, and '
        'is settled by a service process created after the client ended; the journal records that', () async {
      final (f, pipe) = await connected();
      pipe.hold('stop');
      await f.state.setDesktopCapture('proc');
      pipe.clientExits();
      await until(() => !'${f.state.tunService.unsettledWrite}'.contains('still running'));
      await f.state.sessionHost!.refresh();
      final dir = f.state.dataDir;
      expect(_journal(dir)['captureHold'], allOf(containsPair('why', contains('without a reply')), contains('ended')));
      f.state.dispose();
      await f.state.closed;

      final again = _Pipe()..mode = 'tun';
      final g = await reopen(dir, again);
      expect(g.state.tunService.unsettledWrite, allOf(contains('from an earlier run'), contains('without a reply')));
      await g.state.setDesktopCapture('proc');
      expect(again.ran, isEmpty, reason: 'nothing is sent over the carried stop');
      expect(g.state.settings.desktopTun, isTrue);
      expect(await g.state.disableSessionHost(), isNull);
      expect(_journal(dir)['captureHold'], isNotNull);

      again
        ..service = DateTime.now()
            .add(const Duration(minutes: 5)) // the service was restarted since
        ..cimFails = true; // but that cannot be read
      await g.state.sessionHost!.refresh();
      expect(g.state.tunService.unsettledWrite, isNotNull, reason: 'unread evidence is unknown');
      expect(_journal(dir)['captureHold'], isNotNull);

      again.cimFails = false;
      await g.state.sessionHost!.refresh();
      expect(g.state.tunService.unsettledWrite, isNull);
      final j = _journal(dir);
      expect(j.containsKey('captureHold'), isFalse);
      final released = (j['captureReleases']! as List).last as Map;
      expect(released['by'], contains('the service process was created at'));
      expect((released['was']! as Map)['why'], contains('from an earlier run'));
      await g.state.setDesktopCapture('proc');
      expect(again.ran, ['stop'], reason: 'the switch goes ahead (not connected: nothing starts)');
      expect(g.state.settings.desktopProxify, isTrue);
    });

    test('the app is opened again while the old client is still paused in the pipe: no service process '
        'created later settles it, however long after, since that client may still reach it; a Windows start '
        'after the stop was sent does', () async {
      final (f, pipe) = await connected();
      pipe.hold('stop');
      await f.state.setDesktopCapture('proc');
      await f.state.sessionHost!.refresh();
      final dir = f.state.dataDir;
      expect(_journal(dir)['captureHold'], allOf(contains('since'), isNot(contains('ended'))));
      f.state.dispose();
      await f.state.closed;

      final again = _Pipe()..mode = 'tun';
      final g = await reopen(dir, again);
      again.service = DateTime.now().add(const Duration(minutes: 5)); // well past the old 60 s presumption
      await g.state.sessionHost!.refresh();
      expect(g.state.tunService.unsettledWrite, contains('from an earlier run'));
      await g.state.setDesktopCapture('proc');
      expect(again.ran, isEmpty);
      expect(await g.state.disableSessionHost(), isNull);

      pipe.runHeld(); // the old client can indeed still deliver its stop
      again.boot = DateTime.now().add(const Duration(minutes: 5));
      await g.state.sessionHost!.refresh();
      expect(g.state.tunService.unsettledWrite, isNull);
      final released = (_journal(dir)['captureReleases']! as List).last as Map;
      expect(released['by'], contains('Windows started at'));
    });

    test('a reload\'s start in flight when the core exits: the emergency stop goes after it, and the capture '
        'ends off', () async {
      final (f, pipe) = await connected(budget: const Duration(seconds: 3));
      pipe.hold('start');
      final reload = f.state.reapply();
      await until(() => pipe.holding);
      await f.core.stop(); // the core dies under the reload
      await Future<void>.delayed(const Duration(milliseconds: 100));
      expect(pipe.ran, ['start'], reason: 'the emergency stop waits for the start in flight');
      pipe.runHeld();
      await reload;
      await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited' && r['status'] != 'accepted'));
      expect(pipe.ran, ['start', 'start', 'stop']);
      expect(pipe.mode, 'off');
    });

    test('killed with a stop in flight: the next run carries it from the receipt on disk', () async {
      final (f, pipe) = await connected(budget: const Duration(seconds: 3));
      final h = f.state.sessionHost!;
      pipe.hold('stop');
      f.state.setDesktopCapture('proc').ignore();
      await until(() => pipe.holding);
      await h.abandon(); // the process is killed
      await h.lock.drop();
      final again = _Pipe()..mode = 'tun';
      final g = await openM1(sessionHostSupported: true, dataDir: f.state.dataDir, tun: again.client());
      g.state.tunSupportedOverride = true;
      g.state.setSessionHostCapture(true);
      if (g.state.sessionHost == null) expect(await g.state.enableSessionHost(), isTrue);
      expect(g.state.tunService.unsettledWrite, contains('capture stop was in flight when the host'));
      expect(_last(g, 'internal:capture')['status'], 'interrupted');
      expect(_journal(g.state.dataDir)['captureHold'], isNotNull);
      pipe.runHeld();
    });

    test('a disconnect\'s stop held at its write-ahead while the core exits: the emergency release reads off '
        'and ends the hold, a TUN of another writer appears, and once the write-ahead goes on the stop is not '
        'sent; its step says so', () async {
      final (f, pipe) = await connected();
      final h = f.state.sessionHost!;
      final entered = Completer<void>(), resume = Completer<void>();
      h.journalFault = (p) async {
        if (p != 'capture' || entered.isCompleted) return;
        entered.complete();
        await resume.future; // the disconnect's stop is on its way to disk
      };
      final disconnecting = f.state.disconnect();
      await entered.future;
      pipe.mode = 'off'; // the service stopped it meanwhile
      await f.core.stop();
      await until(() => !f.state.captureHeld); // the emergency release read off and ended the hold
      pipe.mode = 'tun'; // another writer's TUN
      resume.complete();
      await disconnecting;
      expect(pipe.ran, ['start'], reason: 'no stop reached the service');
      expect(pipe.mode, 'tun');
      final step = _steps(_last(f, 'disconnect')).single;
      expect(step, allOf(containsPair('op', 'stop'), containsPair('sent', false)));
      expect('${step['error']}', contains('not sent: no longer wanted'));
      expect(f.state.lastError ?? '', isNot(contains('TUN 没有确认停止')), reason: 'nothing of this run was left to stop');
      expect(_receipts(f).where((r) => r['command'] == 'emergency:coreExited'), isEmpty, reason: 'it wrote nothing');
      final r = _last(f, 'disconnect');
      expect(r['status'], 'succeeded', reason: 'the session disconnected; the TUN that runs is not its own');
      expect(r['error'], isNull);
      expect((r['after']! as Map)['core'], 'off');
    });

    for (final sent in [true, false]) {
      test('the core exits while the first start is ${sent ? 'in the pipe' : 'not yet started'}: the app handles '
          'the exit first, then the start\'s outcome decides; ${sent ? 'it went through, so the release stops it '
                    'once, with a receipt' : 'it was never sent, so a TUN another writer runs stays'}', () async {
        final (f, _) = await _open(capture: true);
        var settles = 0;
        final pipe = _Pipe();
        final late = Completer<Process>();
        if (sent) {
          pipe.hold('start');
        } else {
          pipe
            ..mode =
                'tun' // another writer's TUN runs all along
            ..startLate = late;
        }
        f.state
          ..tunService = pipe.client(settling: () => settles++)
          ..captureWriteBudget = const Duration(seconds: 3);
        final connecting = f.state.connect();
        await until(() => sent ? pipe.holding : pipe.startLate == null);
        final before = settles;
        await f.core.stop();
        await until(() => settles > before); // the emergency release waits for the start out
        expect(pipe.ran, isEmpty);
        if (sent) {
          pipe.runHeld();
        } else {
          late.completeError(const ProcessException('mimox-core', [], 'injected: not started', 2));
        }
        await connecting;
        await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited' && r['status'] != 'accepted'));
        final start = _steps(_last(f, 'connect')).first;
        expect(start, allOf(containsPair('op', 'start'), sent ? isNot(contains('sent')) : containsPair('sent', false)));
        if (sent) {
          expect(pipe.ran, ['start', 'stop']);
          expect(pipe.mode, 'off');
          final r = _last(f, 'emergency:coreExited');
          expect(r['status'], 'succeeded');
          expect(
            _steps(r).single,
            allOf(containsPair('op', 'stop'), containsPair('role', 'release'), containsPair('read', 'off')),
          );
        } else {
          expect(pipe.ran, isEmpty);
          expect(pipe.mode, 'tun');
          expect(_receipts(f).where((r) => r['command'] == 'emergency:coreExited'), isEmpty);
        }
      });
    }

    test('an emergency release for the core that exited, paused at its read while the same client reconnects '
        'and starts a new capture: it stops only what that core\'s run held, so [start, start] and the new '
        'capture runs', () async {
      final (f, pipe) = await connected();
      final gate = Completer<void>();
      pipe.statusGate = gate;
      await f.core.stop();
      await until(() => pipe.statusWaiting); // the old release reads what runs before its stop
      await f.state.connect();
      expect(pipe.ran, ['start', 'start']);
      gate.complete();
      await until(() => !pipe.statusWaiting);
      await Future<void>.delayed(const Duration(milliseconds: 200));
      expect(pipe.ran, ['start', 'start'], reason: 'the old release sent nothing');
      expect(pipe.mode, 'tun');
      expect(_receipts(f).where((r) => r['command'] == 'emergency:coreExited'), isEmpty, reason: 'it wrote nothing');
      expect(f.state.captureHeld, isTrue);
    });

    test('the same, with the new start still in the pipe as the old release goes on: its stop waits in the '
        'queue, then is not sent; its step says so and the release has nothing of its own to report', () async {
      final (f, pipe) = await connected(budget: const Duration(seconds: 3));
      final gate = Completer<void>();
      pipe.statusGate = gate;
      await f.core.stop();
      await until(() => pipe.statusWaiting);
      pipe.hold('start');
      final connecting = f.state.connect();
      await until(() => pipe.holding); // the new start reached the service
      gate.complete(); // the old release reads tun, held by the run that ended, and queues its stop
      await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited'));
      pipe.runHeld();
      await connecting;
      await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited' && r['status'] != 'accepted'));
      expect(pipe.ran, ['start', 'start']);
      expect(pipe.mode, 'tun');
      final r = _last(f, 'emergency:coreExited');
      expect(_steps(r).single, allOf(containsPair('op', 'stop'), containsPair('sent', false)));
      expect('${_steps(r).single['error']}', contains('not sent: no longer wanted'));
      expect(r['status'], 'succeeded');
      expect(f.state.captureHeld, isTrue);
    });

    test('the first TUN start reaches the pipe, the core exits, the call times out, then v5 refuses the start '
        'because another writer\'s process proxy runs: the hold it lent is given back, [start] only, and the '
        'process proxy stays', () async {
      final (f, _) = await _open(capture: true);
      final pipe = _Pipe()..mode = 'proxify'; // another writer's process proxy
      pipe.hold('start');
      f.state
        ..tunService = pipe.client()
        ..captureWriteBudget = const Duration(milliseconds: 300);
      final connecting = f.state.connect();
      await until(() => pipe.holding);
      f.state.captureWriteBudget = const Duration(seconds: 3); // the release waits for the start
      await f.core.stop();
      await connecting; // the start ran past its deadline
      expect(_steps(_last(f, 'connect')).first, allOf(containsPair('op', 'start'), containsPair('sent', 'unknown')));
      expect(f.state.captureHeld, isTrue, reason: 'lent until its outcome is known');
      pipe.runHeld(); // v5 replies: the process proxy is running
      await until(() => !f.state.captureHeld);
      await Future<void>.delayed(const Duration(milliseconds: 200));
      expect(pipe.ran, ['start']);
      expect(pipe.mode, 'proxify');
      expect(f.state.tunService.unsettledWrite, isNull, reason: 'its reply settled it');
      expect(_receipts(f).where((r) => r['command'] == 'emergency:coreExited'), isEmpty, reason: 'it wrote nothing');
    });

    test('an old release samples off and its reply is held; the same client reconnects and its new TUN starts; '
        'then the old off arrives: the new hold stays, and a disconnect sends exactly one stop, the service reads '
        'off, and the receipt says so', () async {
      final (f, pipe) = await connected();
      final gate = Completer<void>();
      pipe
        ..mode =
            'off' // the service stopped it
        ..statusGate = gate;
      await f.core.stop();
      await until(() => pipe.statusWaiting); // the old release's read sampled off; its reply is held
      await f.state.connect();
      expect(pipe.ran, ['start', 'start']);
      expect(pipe.mode, 'tun');
      expect(f.state.captureHeld, isTrue);
      gate.complete(); // the old off arrives
      await until(() => !pipe.statusWaiting);
      await Future<void>.delayed(const Duration(milliseconds: 200));
      expect(f.state.captureHeld, isTrue, reason: 'a read sampled before the new start does not speak for it');
      expect(_receipts(f).where((r) => r['command'] == 'emergency:coreExited'), isEmpty, reason: 'it wrote nothing');

      await f.state.disconnect();
      expect(pipe.ran, ['start', 'start', 'stop']);
      expect(pipe.mode, 'off');
      final r = _last(f, 'disconnect');
      expect(r['status'], 'succeeded');
      expect(r['error'], isNull);
      expect((r['after']! as Map)['capture'], 'off');
      expect(
        _steps(r).single,
        allOf(
          containsPair('op', 'stop'),
          containsPair('role', 'release'),
          containsPair('read', 'off'),
          isNot(contains('sent')),
        ),
      );
    });

    for (final (name, reply, why) in [
      ('running of the wrong type', '{"ok":true,"running":"yes","version":"5"}', 'running is text'),
      ('without running', '{"ok":true,"rules":0,"version":"5"}', 'running is missing'),
      ('rules 1e309', '{"ok":true,"running":true,"rules":1e309,"version":"5"}', 'rules is not a count'),
      (
        'stats 1e309',
        '{"ok":true,"running":true,"rules":0,"stats":{"tcp":1e309},"version":"5"}',
        'a stats value is not a count',
      ),
    ]) {
      test('a late start whose reply is not a status ($name): unknown, the hold it lent stays (maybe delivered), '
          'the field and why are kept, and the caller sees no unhandled error', () async {
        final (f, _) = await _open(capture: true);
        final pipe = _Pipe()..startReply = reply;
        pipe.hold('start');
        f.state
          ..tunService = pipe.client()
          ..captureWriteBudget = const Duration(milliseconds: 300);
        final connecting = f.state.connect();
        await until(() => pipe.holding);
        await connecting; // past its deadline
        pipe.runHeld();
        await until(() => '${f.state.tunService.unsettledWrite}'.contains('not a status'));
        await Future<void>.delayed(const Duration(milliseconds: 100));
        expect(f.state.captureHeld, isTrue);
        expect(f.state.tunService.unsettledWrite, contains('not a status: $why)'));
        expect(f.state.tunService.unsettledWrite, isNot(contains('1e309')));
      });
    }

    test('a stop refused at the pipe (access denied) was not sent: the capture stays held, and released once '
        'the pipe lets it through', () async {
      final (f, pipe) = await connected();
      pipe.denied = true;
      await f.state.disconnect();
      expect(pipe.mode, 'tun');
      expect(f.state.tunService.unsettledWrite, isNull, reason: 'a refused pipe reached nothing');
      final step = _steps(_last(f, 'disconnect')).single;
      expect(step, allOf(containsPair('op', 'stop'), containsPair('sent', false)));
      expect('${step['error']}', contains('Access is denied'));
      pipe.denied = false;
      await f.state.shutdown();
      expect(pipe.ran, ['start', 'stop']);
      expect(pipe.mode, 'off');
    });

    test('a start past its deadline whose mimox-core later proves never to have started gives back the hold it '
        'lent: a TUN another writer runs is not stopped at exit', () async {
      final (f, _) = await _open(capture: true);
      final pipe = _Pipe()..mode = 'tun'; // another writer's TUN runs all along
      final late = Completer<Process>();
      pipe.startLate = late;
      f.state
        ..tunService = pipe.client()
        ..captureWriteBudget = const Duration(milliseconds: 300);
      await f.state.connect();
      expect(_steps(_last(f, 'connect')).first, allOf(containsPair('op', 'start'), containsPair('sent', 'unknown')));
      late.completeError(const ProcessException('mimox-core', [], 'injected: not started', 2));
      await until(() => f.state.tunService.unsettledWrite == null);
      expect(f.state.tunService.unsettledWrite, isNull, reason: 'certainly not sent');
      await f.state.shutdown();
      expect(pipe.ran, isEmpty, reason: 'nothing of this run to stop');
      expect(pipe.mode, 'tun');
    });

    test('quitting while a start past its deadline is still out: the exit waits for it, it then proves never '
        'sent, and no stop is sent; a TUN another writer runs stays', () async {
      final (f, _) = await _open(capture: true);
      final waiting = Completer<void>();
      final pipe = _Pipe()..mode = 'tun'; // another writer's TUN runs all along
      final late = Completer<Process>();
      pipe.startLate = late;
      f.state
        ..tunService = pipe.client(settling: () => waiting.isCompleted ? null : waiting.complete())
        ..captureWriteBudget = const Duration(milliseconds: 300);
      await f.state.connect(); // the start runs past its deadline
      expect(f.state.tunService.unsettledWrite, contains('still running'));
      f.state.captureWriteBudget = const Duration(seconds: 3); // the exit waits long enough
      final quitting = f.state.shutdown();
      await waiting.future; // the exit's release waits for the start in flight
      late.completeError(const ProcessException('mimox-core', [], 'injected: not started', 2));
      await quitting;
      expect(pipe.ran, isEmpty, reason: 'nothing this run holds');
      expect(pipe.mode, 'tun');
    });

    test('a start past its deadline that proves never sent, after a start that went through: the hold that '
        'start confirmed stands, and the exit stops the TUN', () async {
      final (f, pipe) = await connected();
      final late = Completer<Process>();
      pipe.startLate = late;
      await f.state.reapply();
      late.completeError(const ProcessException('mimox-core', [], 'injected: not started', 2));
      await until(() => f.state.tunService.unsettledWrite == null);
      await f.state.shutdown();
      expect(pipe.ran, ['start', 'stop']);
      expect(pipe.mode, 'off');
    });

    test('a stop whose output cannot be read once it started: the step may have been delivered, not "not sent", '
        'and it stays unsettled', () async {
      final (f, pipe) = await connected();
      pipe.unread = true;
      await f.state.disconnect();
      final step = _steps(_last(f, 'disconnect')).single;
      expect(step, allOf(containsPair('op', 'stop'), containsPair('sent', 'unknown')));
      expect('${step['error']}', contains('no reply read'));
      expect(f.state.tunService.unsettledWrite, contains('with its output unread'));
    });
  });

  test('the core exits while the app\'s last reply says off but this run holds the TUN: the emergency release '
      'stops it', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    f.state.tunStatus = const TunStatus(installed: true, version: TunStatus.wantVersion); // stale
    svc.writes.clear();
    await f.core.stop();
    await until(() => _receipts(f).any((r) => r['command'] == 'emergency:coreExited' && r['status'] != 'accepted'));
    expect(svc.writes.map((w) => w.op), ['stop']);
    expect(svc.current.running, isFalse);
    expect(_last(f, 'emergency:coreExited')['status'], 'succeeded');
  });

  test('off (the default): a capture this run started, stopped by the service and refreshed off, then a TUN of '
      'unknown origin: the exit sends no stop, as before', () async {
    final (f, svc) = await _open(capture: false);
    await f.state.connect();
    svc.current = const TunStatus(installed: true, version: TunStatus.wantVersion); // the service stopped it
    await f.state.refreshTunStatus();
    expect(f.state.tunStatus.running, isFalse);
    svc
      ..current =
          const TunStatus(installed: true, running: true, version: TunStatus.wantVersion) // whose?
      ..writes.clear();
    await f.state.shutdown();
    expect(svc.writes, isEmpty);
    expect(svc.current.running, isTrue);
  });

  test('off (the default): the same, then the core exits: no emergency stop, as before', () async {
    final (f, svc) = await _open(capture: false);
    await f.state.connect();
    svc.current = const TunStatus(installed: true, version: TunStatus.wantVersion); // the service stopped it
    await f.state.refreshTunStatus();
    svc
      ..current =
          const TunStatus(installed: true, running: true, version: TunStatus.wantVersion) // whose?
      ..writes.clear();
    await f.core.stop();
    await Future<void>.delayed(const Duration(milliseconds: 200));
    expect(svc.writes, isEmpty);
    expect(svc.current.running, isTrue);
  });

  test('upgrading over the host.json 01a85c3 wrote with a stop still in the pipe: the hold stays unconfirmed, a '
      'service process created after its presumed until settles nothing, the switch and the hand-back stay '
      'refused', () async {
    final dir = Directory.systemTemp.createTempSync('m4w02-upgrade');
    addTearDown(() => dir.deleteSync(recursive: true));
    Directory('${dir.path}/session').createSync();
    final old = File('test/app/fixtures/m4_win_02_host_01a85c3.json').readAsStringSync();
    File('${dir.path}/session/host.json').writeAsStringSync(old);
    final hold = (jsonDecode(old) as Map)['captureHold'] as Map;
    expect(hold.keys, unorderedEquals(['why', 'until']));
    expect(
      [
        for (final r in (jsonDecode(old) as Map)['receipts'] as List)
          HostObservation.fromJson((r as Map)['after'])?.captureUnsettled,
      ].nonNulls,
      contains('a capture write past its deadline is still running (1)'),
      reason: 'its older observations still say what was unsettled',
    );

    final pipe = _Pipe()..mode = 'tun';
    pipe.service = DateTime.fromMillisecondsSinceEpoch(hold['until'] as int).add(const Duration(minutes: 5));
    final g = await openM1(sessionHostSupported: true, dataDir: dir, tun: pipe.client());
    g.state
      ..tunSupportedOverride = true
      ..captureWriteBudget = const Duration(milliseconds: 300)
      ..ndisProbe = () async => true;
    g.state.settings
      ..desktopTun = true
      ..desktopProxify = false;
    g.state.setSessionHostCapture(true);
    if (g.state.sessionHost == null) expect(await g.state.enableSessionHost(), isTrue);
    await g.state.sessionHost!.refresh();
    expect(g.state.tunService.unsettledWrite, allOf(contains('from an earlier run'), contains('still running')));
    expect(_journal(dir)['captureHold'], allOf(contains('since'), isNot(contains('ended'))));
    await g.state.setDesktopCapture('proc');
    expect(pipe.ran, isEmpty, reason: 'nothing is sent over the carried stop');
    expect(g.state.settings.desktopTun, isTrue);
    expect(await g.state.disableSessionHost(), isNull);
  });

  test('quitting leaves a TUN this run never started, only read: no stop', () async {
    final (f, svc) = await _open(capture: true, mode: 'none');
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc.current = const TunStatus(installed: true, running: true, version: TunStatus.wantVersion);
    f.state.tunStatus = svc.current;
    svc.writes.clear();
    await f.state.shutdown();
    expect(svc.writes, isEmpty);
    expect(svc.current.running, isTrue);
    expect(h.handoffs.last.to, 'exit');
    expect(h.handoffs.last.observed?.capture, 'tun');
    expect(h.handoffs.last.error, isNull);
  });

  test('a start that certainly was not sent holds nothing: a TUN that runs at exit is left alone', () async {
    final (f, svc) = await _open(capture: true);
    // A TUN another writer started runs all along.
    svc
      ..current = const TunStatus(installed: true, running: true, version: TunStatus.wantVersion)
      ..startNotSent = true;
    await f.state.connect();
    expect(_steps(_last(f, 'connect')).single, allOf(containsPair('sent', false), containsPair('read', 'tun')));
    svc.writes.clear();
    await f.state.shutdown();
    expect(svc.writes, isEmpty);
    expect(svc.current.running, isTrue);
  });

  test('a recorded read that says off ends what this run held: a TUN started elsewhere later stays', () async {
    final (f, svc) = await _open(capture: true);
    await f.state.connect();
    svc
      ..current =
          const TunStatus(installed: true, version: TunStatus.wantVersion) // the service stopped it
      ..writes.clear();
    await f.state.disconnect();
    expect(svc.writes, isEmpty, reason: 'read off: nothing to stop');
    svc.current = const TunStatus(installed: true, running: true, version: TunStatus.wantVersion);
    await f.state.shutdown();
    expect(svc.writes, isEmpty);
    expect(svc.current.running, isTrue);
  });

  test('quitting releases the capture this run started though the app\'s last reply says off', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    f.state.tunStatus = const TunStatus(installed: true, version: TunStatus.wantVersion); // stale
    svc.writes.clear();
    await f.state.shutdown();
    expect(svc.writes.map((w) => w.op), ['stop']);
    expect(svc.current.running, isFalse);
    expect(h.handoffs.last.observed?.capture, 'off');
    expect(_last(f, 'exit')['status'], 'succeeded');
  });

  test('quitting with a capture of this run that cannot be read: the app ends on time without a stop, the '
      'exit receipt and the handoff say why', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc
      ..writes.clear()
      ..readFails = true;
    final clock = Stopwatch()..start();
    await f.state.shutdown();
    expect(clock.elapsed, lessThan(const Duration(seconds: 5)));
    expect(svc.writes, isEmpty, reason: 'no stop is sent on a capture that cannot be read');
    final exit = _last(f, 'exit');
    expect(exit['status'], 'failed');
    expect(exit['error'], allOf(contains('not confirmed off, no stop sent'), contains('injected: no answer')));
    expect(_steps(exit), isEmpty);
    expect(h.handoffs.last.to, 'exit');
    expect(h.handoffs.last.observed?.capture, 'unknown');
    expect(h.handoffs.last.error, 'release not confirmed: ${exit['error']}');
    expect(h.handoffs.last.verified, isFalse);
    expect(h.handoffs.last.unsettled, 0);
  });

  test('quitting with a capture of this run that cannot be read, and its receipt cannot be written: the '
      'handoff still says the release was not confirmed, and why the receipt is missing', () async {
    final (f, svc) = await _open(capture: true);
    final h = f.state.sessionHost!;
    await f.state.connect();
    svc.readFails = true;
    var failed = false;
    // Every receipt the exit would add (its own, the core exit's) fails.
    h.journalFault = (p) async {
      if (p == 'accept') {
        failed = true;
        throw const FileSystemException('injected: disk full');
      }
    };
    await f.state.shutdown();
    expect(failed, isTrue);
    expect(_receipts(f).where((r) => r['command'] == 'exit'), isEmpty, reason: 'the receipt did not reach the disk');
    final last = h.handoffs.last;
    expect(last.to, 'exit');
    expect(
      last.error,
      allOf(
        contains('release not confirmed: capture to off: the capture was not confirmed off, no stop sent'),
        contains('the capture receipt was not written'),
        contains('injected: disk full'),
      ),
    );
    expect(last.verified, isFalse);
    expect(
      _journal(f.state.dataDir)['handoffs'],
      isA<List>().having((l) => (l.last as Map)['error'], 'error', last.error),
    );
  });

  test('receipts keep their capture writes through the journal; older ones have none', () {
    final r = Receipt.fromJson({
      'clientId': 'c',
      'requestId': 'r',
      'catalogEpoch': 'e',
      'digest': 'd',
      'command': 'connect',
      'payload': <String, Object?>{},
      'generation': 3,
      'acceptedBy': 'i',
      'status': 'succeeded',
      'acceptedAt': 1,
      'captureWrites': [
        {'op': 'start', 'role': 'apply', 'at': 2, 'read': 'tun', 'readEvidence': 'status'},
      ],
    });
    expect(Receipt.fromJson(jsonDecode(jsonEncode(r.toJson())) as Map).captureWrites, r.captureWrites);
    final old = Receipt.fromJson({...r.toJson()}..remove('captureWrites'));
    expect(old.captureWrites, isNull);
    expect(old.toJson().containsKey('captureWrites'), isFalse);
  });
}
