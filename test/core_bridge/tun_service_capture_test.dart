// M4-WIN-01: the session host's read of the service's capture. The decoding
// boundary keeps what each state was decided on; starting `mimox-core svc`,
// its exit, reading its output and reaping it share one budget. The process
// is a fake; nothing talks to a real service.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/core_bridge/tun_service.dart';

/// A `mimox-core svc` that prints [out] and exits with [code] after
/// [exitAfter], or never by itself when [code] is null ([endsOnKill]: not
/// even when killed). [closeOut] false keeps its output open after exit (a
/// child holding it).
class _Proc implements Process {
  _Proc(String out, int? code, {Duration exitAfter = Duration.zero, this.endsOnKill = true, bool closeOut = true}) {
    _out.add(utf8.encode(out));
    if (code != null) Timer(exitAfter, () => _end(code, closeOut: closeOut));
  }

  final bool endsOnKill;
  final _out = StreamController<List<int>>();
  final _exit = Completer<int>();
  var killed = 0;
  var reaped = false;

  void _end(int code, {bool closeOut = true}) {
    if (_exit.isCompleted) return;
    if (closeOut) _out.close();
    _exit.complete(code);
  }

  @override
  Stream<List<int>> get stdout => _out.stream;
  @override
  Stream<List<int>> get stderr => const Stream.empty();
  @override
  Future<int> get exitCode => _exit.future.then((c) {
    reaped = true;
    return c;
  });
  @override
  bool kill([ProcessSignal signal = ProcessSignal.sigterm]) {
    killed++;
    if (endsOnKill) {
      if (!_out.isClosed) _out.close();
      _end(1);
    }
    return true;
  }

  @override
  IOSink get stdin => throw UnimplementedError();
  @override
  int get pid => 1;
}

TunService _svc(_Proc p, {Duration startAfter = Duration.zero}) =>
    TunService(startProcess: (exe, args) => Future.delayed(startAfter, () => p));

const _short = Duration(milliseconds: 100);

void main() {
  group('the decoding boundary', () {
    for (final (name, code, out, state, evidence) in [
      (
        'nothing captured',
        0,
        '{"ok":true,"running":false,"version":5}',
        'off',
        'status: running=false proxify=false version=5',
      ),
      ('TUN', 0, '{"ok":true,"running":true,"version":5}', 'tun', 'status: running=true proxify=false version=5'),
      (
        'process proxy',
        0,
        '{"ok":true,"running":false,"proxify":true,"version":5}',
        'proxify',
        'status: running=false proxify=true version=5',
      ),
      (
        'an error with the state',
        0,
        '{"ok":false,"running":true,"error":"x"}',
        'tun',
        'status: running=true proxify=false version=null',
      ),
      (
        'the pipe does not exist',
        3,
        '{"ok":false,"error":"service not running","absent":true}',
        'off',
        'exit 3: the service pipe does not exist',
      ),
      (
        'the pipe refused',
        3,
        '{"ok":false,"error":"open pipe: Access is denied."}',
        'unknown',
        'exit 3: open pipe: Access is denied.',
      ),
      ('an older core', 3, '{"ok":false,"error":"service not running"}', 'unknown', 'exit 3: service not running'),
      ('the command failed', 1, 'ERROR access is denied', 'unknown', 'exit 1, not a reply: ERROR access is denied'),
      ('not JSON', 0, 'garbage', 'unknown', 'exit 0, not a reply: garbage'),
      ('not a status', 0, '{"ok":true}', 'unknown', 'exit 0, not a status: {"ok":true}'),
      (
        'a status of the wrong type',
        0,
        '{"ok":true,"running":"yes"}',
        'unknown',
        'exit 0, not a status: {"ok":true,"running":"yes"}',
      ),
      (
        'the last line counts',
        0,
        'warming up\n{"ok":true,"running":true}\n',
        'tun',
        'status: running=true proxify=false version=null',
      ),
    ]) {
      test('$name: $state', () {
        final r = TunService.decodeCapture(code, out);
        expect(r.state, state);
        expect(r.evidence, evidence);
      });
    }

    test('a long reply is cut in the evidence', () {
      final r = TunService.decodeCapture(0, 'x' * 1000);
      expect(r.state, 'unknown');
      expect(r.evidence.length, 160);
    });
  });

  // The replies of core/svc/testdata/status_replies.json as `mimox-core svc`
  // prints them: CallRaw passes them through the pipe unchanged
  // (core/svc/reply_test.go), so a field the service left out reaches the
  // read-back missing and it says unknown, never off.
  group('service replies through the pipe, as printed', () {
    final cases = jsonDecode(File('core/svc/testdata/status_replies.json').readAsStringSync()) as List;
    for (final c in cases.cast<Map<String, Object?>>()) {
      test('${c['name']}: ${c['capture']}', () async {
        final r = await _svc(_Proc('${c['reply']}\n', 0)).captureState(budget: const Duration(seconds: 5));
        expect(r.state, c['capture']);
        if (r.state == 'unknown') expect(r.evidence, startsWith('exit 0, not a'));
      });
      test('${c['name']}, as the reply to a write in its deadline: '
          '${c['capture'] == 'unknown' ? 'not a status, unsettled' : 'a status'}', () async {
        final svc = _svc(_Proc('${c['reply']}\n', 0));
        final t = await svc.stop(budget: _short).then<Object?>((t) => t, onError: (Object e) => e);
        if (c['capture'] == 'unknown') {
          expect(t, allOf(isA<StateError>(), isNot(isA<SvcNotSent>())));
          // A line that is not an object is quoted as the client's error.
          if ('${c['reply']}'.startsWith('{')) {
            expect((t! as StateError).message, startsWith('mimox-core svc stop: not a'));
          }
          await until(() => svc.unsettledWrite != null);
        } else {
          expect(t, isA<TunStatus>().having((t) => t.running, 'running', c['capture'] == 'tun'));
          expect(svc.unsettledWrite, isNull);
        }
      });
    }
  });

  group('one budget for start, exit, output and reaping', () {
    test('an answer within the budget', () async {
      final p = _Proc('{"ok":true,"running":true,"version":5}\n', 0);
      final r = await _svc(p).captureState(budget: const Duration(seconds: 5));
      expect(r.state, 'tun');
      expect(p.killed, 0);
    });

    test('mimox-core cannot be started: unknown, with the reason', () async {
      final s = TunService(
        startProcess: (exe, args) async => throw const ProcessException('mimox-core', [], 'not found'),
      );
      final r = await s.captureState(budget: _short);
      expect(r.state, 'unknown');
      expect(r.evidence, contains('not started'));
    });

    test('a start slower than the budget: unknown, and the late process is killed', () async {
      final p = _Proc('', null);
      final r = await _svc(p, startAfter: const Duration(milliseconds: 150)).captureState(budget: _short);
      expect(r.state, 'unknown');
      expect(r.evidence, contains('not started within'));
      await until(() => p.reaped);
      expect(p.killed, 1);
      expect(p.reaped, isTrue);
    });

    test('start and exit each within the budget but not together: killed, reaped, unknown', () async {
      late _Proc p;
      final s = TunService(
        startProcess: (exe, args) => Future.delayed(
          const Duration(milliseconds: 500),
          () => p = _Proc('{"ok":true,"running":true}\n', 0, exitAfter: const Duration(milliseconds: 500)),
        ),
      );
      final r = await s.captureState(budget: const Duration(seconds: 1));
      expect(r.state, 'unknown');
      expect(r.evidence, startsWith('no answer within 1000 ms'));
      expect(p.killed, 1);
      expect(p.reaped, isTrue);
    });

    test('no exit within the budget: killed and reaped within it', () async {
      final p = _Proc('', null);
      final clock = Stopwatch()..start();
      final r = await _svc(p).captureState(budget: _short);
      expect(r.state, 'unknown');
      expect(r.evidence, 'no answer within 100 ms');
      expect(p.killed, 1);
      expect(p.reaped, isTrue);
      expect(clock.elapsed, lessThan(const Duration(seconds: 1)));
    });

    test('exited but its output held open: killed, unknown', () async {
      final p = _Proc('{"ok":true,"running":true}\n', 0, closeOut: false);
      final r = await _svc(p).captureState(budget: _short);
      expect(r.state, 'unknown');
      expect(p.killed, 1);
    });

    test('a process that does not end even when killed: the read still ends with the budget', () async {
      final p = _Proc('', null, endsOnKill: false);
      final clock = Stopwatch()..start();
      final r = await _svc(p).captureState(budget: _short);
      expect(r.state, 'unknown');
      expect(r.evidence, 'no answer within 100 ms; not reaped');
      expect(clock.elapsed, lessThan(const Duration(seconds: 1)));
    });
  });

  group('capture writes with a budget (M4-WIN-02)', () {
    test('answered in time: the reply, as without a budget', () async {
      final p = _Proc('{"ok":true,"running":false,"version":"7"}\n', 0);
      final t = await _svc(p).stop(budget: _short);
      expect(t.running, isFalse);
      expect(p.killed, 0);
    });

    test('not answered in time: the call throws; the process is left to its own reply, not killed', () async {
      final p = _Proc('', null);
      final svc = _svc(p);
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      expect(p.killed, 0, reason: 'it may already have reached the service');
      expect(svc.unsettledWrite, contains('still running'));
    });

    test('one deadline for the whole call: a slow start and a slow exit together run out', () async {
      final p = _Proc('{"ok":true}', 0, exitAfter: const Duration(milliseconds: 120));
      final clock = Stopwatch()..start();
      await expectLater(
        _svc(p, startAfter: const Duration(milliseconds: 50)).stop(budget: _short),
        throwsA(isA<TimeoutException>()),
      );
      expect(clock.elapsed, lessThan(const Duration(milliseconds: 300)));
    });

    test('a write that starts after the deadline runs to its reply, which settles it', () async {
      final p = _Proc('{"ok":true,"running":false}\n', 0);
      final svc = _svc(p, startAfter: const Duration(milliseconds: 150));
      await expectLater(
        svc.stop(budget: _short),
        throwsA(isA<TimeoutException>().having((e) => e.message, 'message', 'not started within 100 ms')),
      );
      await until(() => svc.unsettledWrite == null);
      expect(p.killed, 0);
      expect(p.reaped, isTrue);
      expect(svc.unsettledWrite, isNull);
    });

    const secret = 's3cr3t-pass';
    Future<Object?> startError(TunService svc) async {
      try {
        await svc.start(corePort: 1, user: 'mimox-u1', pass: secret, rules: const [], budget: _short);
      } catch (e) {
        return e;
      }
      return null;
    }

    test('a start that cannot run: the error names the command, not the credentials', () async {
      final svc = TunService(startProcess: (exe, args) async => throw ProcessException(exe, args, 'access denied', 5));
      final e = '${await startError(svc)}';
      expect(e, contains('mimox-core svc start: not started: access denied'));
      expect(e, isNot(contains(secret)));
      expect(e, isNot(contains('mimox-u1')));
    });

    test('a service error that echoes the request: the credentials are removed', () async {
      final p = _Proc('ERROR bad request user=mimox-u1 pass=$secret', 1);
      final e = '${await startError(_svc(p))}';
      expect(e, contains('bad request user=*** pass=***'));
      expect(e, isNot(contains(secret)));
    });

    // Synthetic credentials with characters JSON escapes, as the service
    // would quote them inside its reply.
    const user = 'u-"syn"';
    const pass = r'p\syn"7';
    final quotedPass = jsonEncode(pass).substring(1, jsonEncode(pass).length - 1);
    Future<Object?> startWith(_Proc p) async {
      try {
        return await _svc(p).start(corePort: 1, user: user, pass: pass, rules: const [], budget: _short);
      } catch (e) {
        return e;
      }
    }

    test('a JSON reply whose error quotes the request: the error is kept, the credentials are not', () async {
      final reply = jsonEncode({
        'ok': false,
        'running': false,
        'error': 'bad tun {"user":"$user","pass":"$pass"}',
        'detail': ['pass=$pass'],
      });
      expect(reply, contains(quotedPass), reason: 'the reply holds the password as JSON quotes it');
      final t = await startWith(_Proc('$reply\n', 0));
      expect(t, isA<TunStatus>());
      final error = (t! as TunStatus).error!;
      expect(error, startsWith('bad tun'));
      expect(error, isNot(contains(pass)));
      expect(error, isNot(contains(user)));
    });

    test('a reply that is not JSON quoting the request: a StateError without the credentials', () async {
      final e = await startWith(_Proc('{"ok":false,"error":"pass=$quotedPass user=$user\n', 0));
      expect(e, isA<StateError>().having((e) => e.message, 'message', startsWith('mimox-core svc start: not a reply')));
      expect('$e', isNot(contains(quotedPass)));
      expect('$e', isNot(contains(pass)));
      expect('$e', isNot(contains(user)));
    });
  });

  group('a write past its deadline is settled only by its own reply (M4-WIN-02)', () {
    /// A service whose processes are handed out in order; [started] counts them.
    var started = 0;
    TunService serving(List<(_Proc, Duration)> procs, {Future<SvcEvidence?> Function()? evidence}) {
      started = 0;
      return TunService(
        evidence: evidence ?? () async => null,
        startProcess: (exe, args) {
          final (p, after) = procs[started++];
          return Future.delayed(after, () => p);
        },
      );
    }

    _Proc status() => _Proc('{"ok":true,"running":true,"version":5}\n', 0);

    test('a write in time leaves nothing unsettled', () async {
      final svc = serving([(_Proc('{"ok":true,"running":false}\n', 0), Duration.zero)]);
      await svc.stop(budget: _short);
      expect(svc.unsettledWrite, isNull);
    });

    test('the client ends without a reply after the deadline: a status read does not settle it, since the '
        'service may still run the request it was sent', () async {
      final late = _Proc('', null);
      final svc = serving([(late, Duration.zero), (status(), Duration.zero)]);
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      expect(svc.unsettledWrite, contains('still running'));
      late._end(1); // the pipe broke after the request was written
      await until(() => !'${svc.unsettledWrite}'.contains('still running'));
      expect(svc.unsettledWrite, contains('ended without a reply (exit 1)'));
      final read = await svc.captureState(budget: _short);
      expect(read.state, 'unknown', reason: 'a status answered now may be overtaken by that stop');
      expect(read.evidence, startsWith('not read: '));
      expect(started, 1, reason: 'the service is not asked');
      expect(svc.unsettledWrite, isNotNull);
    });

    test('the client ends with the service\'s reply after the deadline: settled', () async {
      final late = _Proc('{"ok":true,"running":false}\n', null);
      final svc = serving([(late, Duration.zero), (status(), Duration.zero)]);
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      late._end(0);
      await until(() => svc.unsettledWrite == null);
      expect(svc.unsettledWrite, isNull);
      expect((await svc.captureState(budget: _short)).state, 'tun');
    });

    for (final (how, proc, after) in [
      (
        'never reached the pipe (exit 3)',
        _Proc('{"ok":false,"error":"pipe busy"}\n', 3),
        const Duration(milliseconds: 150),
      ),
      ('ended without a reply line at exit 0', _Proc('', 0), const Duration(milliseconds: 150)),
    ]) {
      test('a late write that $how', () async {
        final svc = serving([(proc, after)]);
        await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
        await until(() => !'${svc.unsettledWrite}'.contains('still running'));
        if (how.startsWith('never')) {
          expect(svc.unsettledWrite, isNull, reason: 'certainly not sent');
        } else {
          expect(svc.unsettledWrite, contains('without a reply'), reason: 'maybe delivered');
        }
      });
    }

    test('a late start that fails: certainly not sent, settled', () async {
      final svc = TunService(
        startProcess: (exe, args) =>
            Future.delayed(const Duration(milliseconds: 150), () => throw ProcessException(exe, args, 'denied', 5)),
      );
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      await until(() => svc.unsettledWrite == null);
      expect(svc.unsettledWrite, isNull);
    });

    test('a status read past its deadline is not a write', () async {
      final svc = serving([(_Proc('', null), Duration.zero)]);
      expect((await svc.captureState(budget: _short)).state, 'unknown');
      expect(svc.unsettledWrite, isNull);
    });

    test('the next write waits within its budget, and is not sent while the earlier one is unsettled', () async {
      final late = _Proc('', null);
      final svc = serving([
        (late, Duration.zero),
        (_Proc('{"ok":true,"running":false,"proxify":true}\n', 0), Duration.zero),
      ]);
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      final clock = Stopwatch()..start();
      await expectLater(
        svc.start(corePort: 1, user: 'u', pass: 'p', rules: const [], proxify: true, budget: _short),
        throwsA(isA<SvcNotSent>().having((e) => e.message, 'message', contains('not sent: a capture write past'))),
      );
      expect(clock.elapsed, lessThan(const Duration(seconds: 1)));
      expect(started, 1, reason: 'the process proxy is not asked for');
      Timer(const Duration(milliseconds: 30), () => late._end(0));
      late._out.add(utf8.encode('{"ok":true,"running":false}\n'));
      final t = await svc.start(corePort: 1, user: 'u', pass: 'p', rules: const [], proxify: true, budget: _short);
      expect(t.proxify, isTrue, reason: 'sent once the earlier stop\'s own reply settled it');
      expect(started, 2);
    });

    test('its pipe breaks within the budget: the same judgment as past it, unsettled', () async {
      final svc = serving([(_Proc('ERROR read pipe: the pipe has been ended\n', 1), Duration.zero)]);
      await expectLater(svc.stop(budget: _short), throwsA(isA<StateError>()));
      await until(() => svc.unsettledWrite != null);
      expect(svc.unsettledWrite, contains('without a reply (exit 1)'));
      expect((await svc.captureState(budget: _short)).state, 'unknown');
      expect(started, 1, reason: 'not asked: a status may overtake the stop');
      await expectLater(svc.stop(budget: _short), throwsA(isA<SvcNotSent>()));
    });

    test('a pipe that refuses (exit 3, not absent): not sent, nothing unsettled; an absent pipe is not '
        'installed', () async {
      final svc = serving([
        (_Proc('{"ok":false,"error":"Access is denied."}\n', 3), Duration.zero),
        (_Proc('{"ok":false,"error":"service not running","absent":true}\n', 3), Duration.zero),
      ]);
      await expectLater(
        svc.stop(budget: _short),
        throwsA(isA<SvcNotSent>().having((e) => e.message, 'message', contains('Access is denied'))),
      );
      expect(svc.unsettledWrite, isNull);
      expect((await svc.stop(budget: _short)).installed, isFalse);
    });

    group('settled only on evidence that it can no longer act', () {
      const why = 'mimox-core svc stop ended without a reply (exit 1)';
      SvcEvidence? seen;
      TunService carried(Map<String, Object?> hold) =>
          serving([for (var i = 0; i < 4; i++) (status(), Duration.zero)], evidence: () async => seen)..carry(hold);
      DateTime ms(int t) => DateTime.fromMillisecondsSinceEpoch(t);

      setUp(() => seen = null);

      test('its client was seen to end: a service process created after that settles it', () async {
        final svc = carried({'why': why, 'since': 4000, 'ended': 5000});
        expect(svc.hold, {'why': 'from an earlier run: $why', 'since': 4000, 'ended': 5000});
        seen = (service: ms(5000), boot: ms(1000));
        expect((await svc.captureState(budget: _short)).state, 'unknown', reason: 'that process is not newer');
        seen = (service: ms(5001), boot: ms(1000));
        expect((await svc.captureState(budget: _short)).state, 'tun');
        expect(svc.hold, isNull);
        expect(svc.settledBy, contains('the service process was created at'));
      });

      test('an older journal\'s hold ({why, until}, until a presumed deadline): its client may still run, so '
          'a service process created after that until does not settle it; it was sent before now', () async {
        final svc = carried({'why': why, 'until': 5000});
        seen = (service: DateTime.now().add(const Duration(days: 1)), boot: ms(1000));
        expect((await svc.captureState(budget: _short)).state, 'unknown');
        expect(svc.hold, allOf(containsPair('since', greaterThan(5000)), isNot(contains('ended'))));
        seen = (service: null, boot: DateTime.now().subtract(const Duration(seconds: 1)));
        expect((await svc.captureState(budget: _short)).state, 'unknown', reason: 'Windows started before it');
      });

      test('its client may still run (paused past any presumed deadline): no service process created later '
          'settles it, a Windows start after it was sent does', () async {
        final svc = carried({'why': why, 'since': 4000});
        expect(svc.hold, {'why': 'from an earlier run: $why', 'since': 4000});
        seen = (service: DateTime.now().add(const Duration(days: 1)), boot: ms(1000));
        expect((await svc.captureState(budget: _short)).state, 'unknown');
        expect(svc.unsettledWrite, isNotNull, reason: 'the old client may still reach the new process');
        seen = (service: null, boot: ms(4001));
        expect((await svc.captureState(budget: _short)).state, 'tun');
        expect(svc.settledBy, contains('Windows started at'));
      });

      for (final (how, fails) in [
        ('cannot be read', () async => null),
        ('throws', () async => throw StateError('injected: RPC server unavailable')),
      ]) {
        test('evidence that $how leaves it unsettled', () async {
          final svc = serving([(status(), Duration.zero)], evidence: fails)
            ..carry({'why': why, 'since': 4000, 'ended': 5000});
          expect((await svc.captureState(budget: _short)).state, 'unknown');
          expect(await svc.settle(_short), contains(why));
          expect(started, 0);
        });
      }

      test('evidence that does not answer: the read and the settle keep to the time given', () async {
        final svc = serving([(status(), Duration.zero)], evidence: () => Completer<SvcEvidence?>().future)
          ..carry({'why': why, 'since': 4000, 'ended': 5000});
        final clock = Stopwatch()..start();
        expect((await svc.captureState(budget: _short)).state, 'unknown');
        expect(await svc.settle(_short), contains(why));
        expect(clock.elapsed, lessThan(const Duration(milliseconds: 600)));
      });

      test('in this run: until is kept only once the client was seen to end', () async {
        final late = _Proc('', null);
        final svc = serving([(late, Duration.zero)]);
        final before = DateTime.now().millisecondsSinceEpoch;
        await expectLater(svc.stop(budget: _short), throwsA(isA<SvcLate>()));
        expect(svc.hold, allOf(containsPair('since', greaterThanOrEqualTo(before)), isNot(contains('ended'))));
        late._end(1);
        await until(() => !'${svc.unsettledWrite}'.contains('still running'));
        expect(svc.hold, containsPair('ended', greaterThanOrEqualTo(svc.hold!['since']! as int)));
      });
    });

    test('a write whose output cannot be read once it started: maybe delivered, not "not sent"', () async {
      final p = _Proc('', null);
      p._out.addError(const FileSystemException('injected: the pipe read failed'));
      p._end(0);
      final svc = serving([(p, Duration.zero)]);
      await expectLater(
        svc.stop(budget: _short),
        throwsA(
          allOf(
            isA<StateError>().having((e) => e.message, 'message', contains('no reply read')),
            isNot(isA<SvcNotSent>()),
          ),
        ),
      );
      expect(svc.unsettledWrite, contains('with its output unread'));
    });

    test('a write past its deadline says, once its process ended, whether it reached the pipe', () async {
      final never = TunService(
        evidence: () async => null,
        startProcess: (exe, args) =>
            Future.delayed(const Duration(milliseconds: 150), () => throw ProcessException(exe, args, 'denied', 5)),
      );
      final e1 = await never.stop(budget: _short).then<Object?>((_) => null, onError: (Object e) => e);
      expect((await (e1! as SvcLate).outcome).reached, isFalse);
      final late = _Proc('', null);
      final svc = serving([(late, Duration.zero)]);
      final e2 = await svc.stop(budget: _short).then<Object?>((_) => null, onError: (Object e) => e);
      late._end(1);
      expect(await (e2! as SvcLate).outcome, (reached: true, reply: null));
    });

    group('one decoding for a reply in the deadline and after it', () {
      const user = 'mu-6f1c', pass = 'mp-9d2e';
      // v5 refusing a TUN start while the process proxy runs: a reply, a refusal.
      const refused =
          '{"ok":false,"error":"start: the process proxy is running (stop it first)","running":false,"proxify":true,"version":5}';
      // A JSON reply whose fields are of the wrong type, one quoting the credentials.
      const wrong = '{"ok":true,"running":"user $user pass $pass","version":5}';
      Future<Object?> startOn(TunService svc) => svc
          .start(corePort: 1, user: user, pass: pass, rules: const [], budget: _short)
          .then<Object?>((t) => t, onError: (Object e) => e);

      test('in the deadline, a refusal: the status with its error, settled', () async {
        final svc = serving([(_Proc('$refused\n', 0), Duration.zero)]);
        final t = await startOn(svc);
        expect(t, isA<TunStatus>().having((t) => t.error, 'error', contains('the process proxy is running')));
        expect((t! as TunStatus).proxify, isTrue);
        expect(svc.unsettledWrite, isNull);
      });

      test('in the deadline, fields of the wrong type: an error that names the field, without the credentials; '
          'maybe delivered, unsettled', () async {
        final svc = serving([(_Proc('$wrong\n', 0), Duration.zero)]);
        final e = await startOn(svc);
        expect(e, allOf(isA<StateError>(), isNot(isA<SvcNotSent>())));
        final message = (e! as StateError).message;
        expect(
          message,
          'mimox-core svc start: not a status: running is text',
          reason: 'the field and why, not its value',
        );
        await until(() => svc.unsettledWrite != null);
        expect(svc.unsettledWrite, contains('with a reply that is not a status'));
        expect(svc.unsettledWrite, allOf(isNot(contains(pass)), isNot(contains(user))));
      });

      test('after the deadline, a refusal: the outcome has the status with its error, settled', () async {
        final late = _Proc('', null);
        final svc = serving([(late, Duration.zero)]);
        final e = await startOn(svc);
        late
          .._out.add(utf8.encode('$refused\n'))
          .._end(0);
        final o = await (e! as SvcLate).outcome;
        expect(o.reached, isTrue);
        expect(o.reply?.error, contains('the process proxy is running'));
        await until(() => svc.unsettledWrite == null);
        expect(svc.unsettledWrite, isNull, reason: 'the reply settled it');
      });

      test('after the deadline, fields of the wrong type: no reply in the outcome (unknown), unsettled with why, '
          'without the credentials, and no error left unhandled', () async {
        final late = _Proc('', null);
        final svc = serving([(late, Duration.zero)]);
        final e = await startOn(svc);
        late
          .._out.add(utf8.encode('$wrong\n'))
          .._end(0);
        expect(await (e! as SvcLate).outcome, (reached: true, reply: null));
        await until(() => !'${svc.unsettledWrite}'.contains('still running'));
        expect(svc.unsettledWrite, allOf(contains('with a reply that is not a status'), contains('running is text')));
        expect(svc.unsettledWrite, allOf(isNot(contains(pass)), isNot(contains(user))));
      });

      test('after the deadline, output that is not JSON: unknown, unsettled with why', () async {
        final late = _Proc('', null);
        final svc = serving([(late, Duration.zero)]);
        final e = await startOn(svc);
        late
          .._out.add(utf8.encode('{"ok":true,\n'))
          .._end(0);
        expect(await (e! as SvcLate).outcome, (reached: true, reply: null));
        expect(svc.unsettledWrite, contains('with a reply that is not a status'));
      });

      test('after the deadline, a reply without running: unknown, unsettled with the field, no error left '
          'unhandled', () async {
        final late = _Proc('', null);
        final svc = serving([(late, Duration.zero)]);
        final e = await startOn(svc);
        late
          .._out.add(utf8.encode('{"ok":true,"rules":0,"version":"5"}\n'))
          .._end(0);
        expect(await (e! as SvcLate).outcome, (reached: true, reply: null));
        expect(svc.unsettledWrite, contains('(mimox-core svc start: not a status: running is missing)'));
      });

      // Counts out of range: 1e309 decodes as infinity, which has no int.
      // The stats key is the service's own: why never quotes it.
      final counts = {
        'rules 1e309': ('"rules":1e309', 'rules is not a count'),
        'rules -1': ('"rules":-1', 'rules is not a count'),
        'rules 1.5': ('"rules":1.5', 'rules is not a count'),
        'rules 2^53+2': ('"rules":9007199254740994', 'rules is not a count'),
        'rules as text': ('"rules":"3"', 'rules is text'),
        'stats null': ('"stats":{"$user":null}', 'a stats value is not a count'),
        'stats 1e309': ('"stats":{"$user":1e309}', 'a stats value is not a count'),
        'stats as text': ('"stats":{"$user":"$pass"}', 'a stats value is not a count'),
      };
      for (final MapEntry(key: name, value: (field, why)) in counts.entries) {
        final reply = '{"ok":true,"running":true,$field,"version":"5"}';
        test('$name, in the deadline: an error with the field and why, unsettled', () async {
          final svc = serving([(_Proc('$reply\n', 0), Duration.zero)]);
          final e = await startOn(svc);
          expect(e, allOf(isA<StateError>(), isNot(isA<SvcNotSent>())));
          expect((e! as StateError).message, 'mimox-core svc start: not a status: $why');
          await until(() => svc.unsettledWrite != null);
          expect(
            svc.unsettledWrite,
            contains('with a reply that is not a status (mimox-core svc start: not a status: $why)'),
          );
          expect(svc.unsettledWrite, allOf(isNot(contains(user)), isNot(contains(pass))));
        });
        test('$name, after the deadline: unknown, unsettled with the field and why, no error left unhandled', () async {
          final late = _Proc('', null);
          final svc = serving([(late, Duration.zero)]);
          final e = await startOn(svc);
          late
            .._out.add(utf8.encode('$reply\n'))
            .._end(0);
          expect(await (e! as SvcLate).outcome, (reached: true, reply: null));
          expect(svc.unsettledWrite, contains('(mimox-core svc start: not a status: $why)'));
          expect(svc.unsettledWrite, allOf(isNot(contains(user)), isNot(contains(pass))));
        });
      }

      test('in the deadline, a reply without ok: an error that names it, unsettled', () async {
        final svc = serving([(_Proc('{"running":false,"version":"5"}\n', 0), Duration.zero)]);
        final e = await startOn(svc);
        expect(e, allOf(isA<StateError>(), isNot(isA<SvcNotSent>())));
        expect((e! as StateError).message, 'mimox-core svc start: not a status: ok is missing');
        await until(() => svc.unsettledWrite != null);
      });

      for (final (name, rulesField, rules) in [
        ('rules at 2^53', '"rules":9007199254740992,', 1 << 53),
        ('rules omitted', '', 0),
      ]) {
        final reply = '{"ok":true,"running":true,$rulesField"stats":{"tcp":9007199254740992,"udp":0}}\n';
        final status = isA<TunStatus>().having((t) => t.rules, 'rules', rules).having((t) => t.stats, 'stats', {
          'tcp': 1 << 53,
          'udp': 0,
        });
        test('$name with valid stats, in the deadline: a status', () async {
          final svc = serving([(_Proc(reply, 0), Duration.zero)]);
          expect(await startOn(svc), status);
          expect(svc.unsettledWrite, isNull);
        });
        test('$name with valid stats, after the deadline: a status that settles the write', () async {
          final late = _Proc('', null);
          final svc = serving([(late, Duration.zero)]);
          final e = await startOn(svc);
          late
            .._out.add(utf8.encode(reply))
            .._end(0);
          final outcome = await (e! as SvcLate).outcome;
          expect(outcome.reached, isTrue);
          expect(outcome.reply, status);
          expect(svc.unsettledWrite, isNull);
        });
      }
    });

    test('a write waits for the one in flight, in order, and one no longer wanted at its turn is not sent', () async {
      final first = _Proc('{"ok":true,"running":true}\n', 0, exitAfter: const Duration(milliseconds: 50));
      final svc = serving([(first, Duration.zero), (_Proc('{"ok":true,"running":false}\n', 0), Duration.zero)]);
      final a = svc.start(corePort: 1, user: 'mu', pass: 'mp', rules: const [], budget: const Duration(seconds: 1));
      var wanted = true;
      final b = svc.start(
        corePort: 1,
        user: 'mu',
        pass: 'mp',
        rules: const [],
        budget: const Duration(seconds: 1),
        wanted: () => wanted,
      );
      final c = svc.stop(budget: const Duration(seconds: 1));
      await Future<void>.delayed(const Duration(milliseconds: 10));
      expect(started, 1, reason: 'the others wait for the first to end');
      wanted = false; // the core exited meanwhile
      expect((await a).running, isTrue);
      await expectLater(
        b,
        throwsA(isA<SvcNotSent>().having((e) => e.message, 'message', contains('no longer wanted'))),
      );
      expect((await c).running, isFalse);
      expect(started, 2);
    });

    test('settle waits at most the time given', () async {
      final late = _Proc('', null);
      final svc = serving([(late, Duration.zero)]);
      await expectLater(svc.stop(budget: _short), throwsA(isA<TimeoutException>()));
      final clock = Stopwatch()..start();
      expect(await svc.settle(_short), contains('still running'));
      expect(clock.elapsed, lessThan(const Duration(seconds: 1)));
    });
  });
}

Future<void> until(bool Function() ok) async {
  for (var i = 0; i < 200 && !ok(); i++) {
    await Future<void>.delayed(const Duration(milliseconds: 5));
  }
}
