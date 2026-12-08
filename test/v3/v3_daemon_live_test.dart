// Optional end-to-end check of the V3 client against a real mimoxd in a
// private temporary data directory. No session is started, so no engine
// runs and no port or system setting changes.
//
// The daemon comes from MIMOX_V3_DAEMON_BIN or build/v3 (see
// tools/build_v3_desktop.ps1); without one the test is skipped. On Windows a
// starting mimoxd reads the current user's Internet Settings, so there it
// also needs MIMOX_V3_LIVE_TEST=1.

import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_daemon_process.dart';

const _yaml = '''
proxies:
  - {name: A, type: socks5, server: 127.0.0.1, port: 1}
proxy-groups:
  - {name: Main, type: select, proxies: [A]}
rules:
  - MATCH,Main
''';

String? _skipReason(V3Binaries? bins) {
  if (bins == null) {
    return 'no mimoxd: set MIMOX_V3_DAEMON_BIN or build build/v3';
  }
  if (Platform.isWindows && Platform.environment['MIMOX_V3_LIVE_TEST'] != '1') {
    return 'reads Internet Settings on Windows; set MIMOX_V3_LIVE_TEST=1';
  }
  return null;
}

void main() {
  final bins = V3Binaries.locate(appDir: Directory.systemTemp.path);

  test(
    'a launched mimoxd serves the workbench calls and is released',
    () async {
      final root = await Directory.systemTemp.createTemp('mimox-v3-live-');
      addTearDown(() => root.delete(recursive: true));
      final dataDir = '${root.path}${Platform.pathSeparator}v3';
      final daemon = await V3DaemonProcess.attachOrLaunch(
        dataDir,
        binaries: bins,
      );
      addTearDown(daemon.shutdown);
      expect(daemon.owned, isTrue);
      final api = daemon.client;

      expect((await api.hello()).version, isNotEmpty);
      final profile = await api.importProfile(
        name: 'live',
        content: utf8.encode(_yaml),
      );
      expect(profile.id, matches(RegExp(r'^[1-9][0-9]*$')));
      expect((await api.profiles()).map((p) => p.id), [profile.id]);
      final preview = await api.preview(profile.id);
      expect(preview.groups, contains('Main'));

      final settings = await api.updateSettings({'mode': 'global'});
      expect(settings['mode'], 'global');
      final backup = await api.exportBackup(passphrase: 'live-test');
      expect(backup, isNotEmpty);
      await api.deleteProfile(profile.id);
      expect(await api.profiles(), isEmpty);
      await api.importBackup(backup, passphrase: 'live-test');
      expect((await api.profiles()).single.name, 'live');

      final snapshot = await api.inspect();
      expect(snapshot.status, 'Idle');
      expect(snapshot.active, isNull);

      await daemon.shutdown();
      final stale = await V3Client.discover(dataDir);
      if (stale != null) {
        addTearDown(stale.close);
        await expectLater(stale.hello(), throwsA(isA<V3ApiException>()));
      }
    },
    skip: _skipReason(bins),
    timeout: const Timeout(Duration(minutes: 2)),
  );
}
