import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/platform/linux_desktop.dart';
import 'package:mimox/platform/login_start.dart';

void main() {
  late Directory home;
  setUp(() => home = Directory.systemTemp.createTempSync('mimox-xdg'));
  tearDown(() => home.deleteSync(recursive: true));

  /// An xdg-mime whose answers live in [defaults].
  XdgMime fake(Map<String, String> defaults) => (args) async {
    if (args.first == 'query') return '${defaults[args.last] ?? ''}\n';
    defaults[args.last] = args[1];
    return '';
  };
  const mimox = 'x-scheme-handler/mimox', clash = 'x-scheme-handler/clash';
  const entry = '$linuxAppId.desktop';
  File own() => File('${home.path}/applications/$entry');
  LinuxUrlSchemes schemes(XdgMime mime, {String? packaged}) => LinuxUrlSchemes(
    dataHome: home.path,
    packaged: packaged ?? '${home.path}/none',
    mime: mime,
  );

  test('a portable copy writes its menu entry and takes free links', () async {
    final defaults = {mimox: 'old.desktop'};
    await schemes(fake(defaults)).ensureRegistered('/opt/a b/mimox');
    expect(own().readAsStringSync(), contains('Exec="/opt/a b/mimox" %u\n'));
    expect(defaults, {mimox: entry, clash: entry});
  });

  test('another Clash client keeps clash://', () async {
    final defaults = {clash: 'verge.desktop'};
    await schemes(fake(defaults)).ensureRegistered('/opt/mimox/mimox');
    expect(defaults, {mimox: entry, clash: 'verge.desktop'});
  });

  test('the package brings its own entry', () async {
    own()
      ..createSync(recursive: true)
      ..writeAsStringSync('stale');
    final packaged = File('${home.path}/system.desktop')
      ..writeAsStringSync('[Desktop Entry]\nExec="/opt/mimox/mimox" %u\n');
    final defaults = <String, String>{};
    await schemes(
      fake(defaults),
      packaged: packaged.path,
    ).ensureRegistered('/opt/mimox/mimox');
    expect(own().existsSync(), isFalse);
    expect(defaults, {mimox: entry, clash: entry});
  });

  test('a desktop without xdg-mime never blocks startup', () async {
    await schemes((_) => throw const ProcessException('xdg-mime', []))
        .ensureRegistered('/opt/mimox/mimox');
  });

  test('Exec quoting follows the desktop entry specification', () {
    expect(desktopEntryCommand(r'/a"b$c`d\e%f'), r'"/a\\"b\\$c\\`d\\\\e%%f"');
  });

  test('sign-in start: on, off, and another copy counts as off', () async {
    for (final startup in [
      FileStartup.autostart('/opt/mimox/mimox', home.path),
      FileStartup.launchAgent('/Applications/A&B.app/mimox', home.path),
    ]) {
      expect(await startup.enabled(), isFalse);
      expect(await startup.set(true), isTrue);
      expect(File(startup.path).readAsStringSync(), contains('--minimized'));
      File(startup.path).writeAsStringSync('another copy');
      expect(await startup.enabled(), isFalse);
      expect(await startup.set(false), isTrue);
      expect(File(startup.path).existsSync(), isFalse);
    }
    expect(
      FileStartup.launchAgent('/Applications/A&B.app/mimox', '').content,
      contains('<string>/Applications/A&amp;B.app/mimox</string>'),
    );
  });
}
