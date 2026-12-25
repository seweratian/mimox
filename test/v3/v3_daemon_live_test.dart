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

      final hello = await api.hello();
      expect(hello.version, isNotEmpty);
      expect(
        hello.operations,
        containsAll([
          'webdav.test',
          'webdav.list',
          'webdav.upload',
          'webdav.restore',
          'update.check',
          'update.download',
        ]),
      );
      await expectLater(
        api.davFiles(
          const DavAccount('http://localhost/', 'user', 'password'),
          test: true,
        ),
        throwsA(
          isA<V3ApiException>().having((e) => e.code, 'code', 'InvalidRequest'),
        ),
      );
      final profile = await api.importProfile(
        name: 'live',
        content: utf8.encode(_yaml),
      );
      expect(profile.id, matches(RegExp(r'^[1-9][0-9]*$')));
      expect((await api.profiles()).map((p) => p.id), [profile.id]);
      final preview = await api.preview(profile.id);
      expect(preview.groups, contains('Main'));
      final node = (await api.profileDetail(profile.id)).nodes.single;
      expect(node.ipFamily, 'v4');
      expect(preview.nodeIds['A'], node.id);
      expect((await api.locateNode(node.id)).country, '');
      expect(await api.dnsStatus(nodeId: node.id), 'not_applicable');
      expect((await api.versions()).pins['mihomo'], 'v1.19.34');
      expect((await api.geoStatus()).files, hasLength(2));
      expect((await api.diagnostics()).take(4), [80, 75, 3, 4]);
      expect(await api.rawConfig(profile.id), isNot(contains('127.0.0.1')));
      expect(
        await api.rawConfig(profile.id, redact: false),
        contains('127.0.0.1'),
      );
      final probes = await api.updateSettings({
        'delayTimeoutMs': 750,
        'delayConcurrency': 3,
        'delayTestUrl': 'https://example.com/check',
      });
      expect(probes['delayConcurrency'], 3);
      await expectLater(
        api.logs('0'),
        throwsA(
          isA<V3ApiException>().having(
            (e) => e.code,
            'code',
            'SessionInactive',
          ),
        ),
      );

      for (final set in RuleSet.values) {
        final rule = await api.saveRule(
          set,
          V3Rule(
            raw: 'DOMAIN,example.org,DIRECT',
            pattern: 'editor.exe',
            children: true,
            profileId: profile.id,
            action: 'force_group',
            targetGroup: 'Main',
          ),
        );
        expect(
          (await api.rules(set, profileId: profile.id)).single.id,
          rule.id,
        );
        if (set == RuleSet.user) expect(await api.rules(set), isEmpty);
        await api.orderRules(
          set,
          [rule.id!],
          profileId: profile.id,
          position: 'append',
        );
        expect((await api.saveRule(set, rule, active: false)).enabled, isFalse);
        await api.deleteRule(set, rule.id!);
        expect(await api.rules(set, profileId: profile.id), isEmpty);
      }
      final member = await api.addMember(
        profile.id,
        'Main',
        'builtin',
        'DIRECT',
        'tail',
      );
      expect((await api.additions(profile.id)).single.value, 'DIRECT');
      expect(
        (await api.profileDetail(profile.id)).additions.single.id,
        member.id,
      );
      await api.removeMember(member.id);
      expect(await api.additions(profile.id), isEmpty);

      final other = await api.importProfile(
        name: 'source',
        content: utf8.encode(
          _yaml.replaceAll('name: A', 'name: B').replaceAll('[A]', '[B]'),
        ),
      );
      final sourceNode = (await api.profileDetail(other.id)).nodes.single;
      final cross = await api.addMember(
        profile.id,
        'Main',
        'node',
        sourceNode.id,
        'tail',
      );
      expect((await api.additions(profile.id)).single.value, sourceNode.id);
      await api.removeMember(cross.id);
      await api.updateProfile(other.id, {'ruleSource': 'borrow:${profile.id}'});
      await api.setBorrow(
        profileId: other.id,
        sourceProfileId: profile.id,
        group: 'Main',
        mode: 'pick',
        nodeIds: [sourceNode.id],
        userSet: true,
      );
      final borrowed = await api.profileDetail(other.id);
      expect(borrowed.ruleSource, 'borrow:${profile.id}');
      expect(borrowed.borrow.single.nodeIds, [sourceNode.id]);
      await api.setBorrow(profileId: other.id, group: 'Main', remove: true);
      expect((await api.profileDetail(other.id)).borrow, isEmpty);
      await api.deleteProfile(other.id);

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
