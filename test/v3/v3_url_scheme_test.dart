import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_desktop_shell.dart';
import 'package:mimox/v3/v3_url_scheme.dart';

/// An in-memory registry: the merged HKCR view is the HKCU entry if any,
/// else the machine-wide one. No test touches the real registry.
class _FakeReg {
  _FakeReg({this.machine = const {}});

  final Map<String, String> machine; // scheme -> command (HKLM)
  final user = <String, Map<String, String>>{}; // key -> value name -> data
  final calls = <List<String>>[];

  Future<V3RegResult> run(List<String> args) async {
    calls.add(args);
    final key = args[1];
    if (args[0] == 'query') {
      final scheme = RegExp(r'\\([a-z]+)\\shell\\open\\command$')
          .firstMatch(key)!
          .group(1)!;
      final userCmd =
          user['HKCU\\Software\\Classes\\$scheme\\shell\\open\\command']?[''];
      final command = key.startsWith('HKCR')
          ? userCmd ?? machine[scheme]
          : userCmd;
      return command == null
          ? (exitCode: 1, stdout: '')
          : (exitCode: 0, stdout: '    (Default)    REG_SZ    $command\r\n');
    }
    final name = args[2] == '/ve' ? '' : args[3];
    final data = args[args.indexOf('/d') + 1];
    (user[key] ??= {})[name] = data;
    return (exitCode: 0, stdout: '');
  }

  String? command(String scheme) =>
      user['HKCU\\Software\\Classes\\$scheme\\shell\\open\\command']?[''];
}

void main() {
  const exe = r'C:\Users\u\AppData\Local\Programs\MimoX\mimox.exe';

  test('a clean machine gets both schemes, pointing at this exe', () async {
    final reg = _FakeReg();
    final written = await V3UrlSchemes(reg: reg.run).ensureRegistered(exe);
    expect(written, ['mimox', 'clash']);
    for (final scheme in ['mimox', 'clash']) {
      expect(reg.command(scheme), '"$exe" "%1"');
      expect(reg.user['HKCU\\Software\\Classes\\$scheme']?['URL Protocol'], '');
      expect(
        reg.user['HKCU\\Software\\Classes\\$scheme\\DefaultIcon']?[''],
        '"$exe",0',
      );
    }
    // Already current: nothing is written again.
    reg.calls.clear();
    expect(await V3UrlSchemes(reg: reg.run).ensureRegistered(exe), isEmpty);
    expect(reg.calls.where((c) => c.first == 'add'), isEmpty);
  });

  test(
    'another Clash client keeps clash://, per user or machine-wide',
    () async {
      for (final other in [
        _FakeReg(
          machine: {'clash': r'"C:\Program Files\Other\other.exe" "%1"'},
        ),
        _FakeReg()
          ..user['HKCU\\Software\\Classes\\clash\\shell\\open\\command'] = {
            '': r'"C:\Tools\clash-verge.exe" "%1"',
          },
      ]) {
        final before = other.command('clash');
        final written = await V3UrlSchemes(reg: other.run)
            .ensureRegistered(exe);
        expect(written, ['mimox']);
        expect(other.command('clash'), before);
        expect(
          other.calls.where((c) => c.first == 'add' && c[1].contains('clash')),
          isEmpty,
        );
      }
    },
  );

  test('an older or moved MimoX is replaced for both schemes', () async {
    const old = r'"D:\Portable\MimoX\mimox.exe" "%1"';
    final reg = _FakeReg(machine: {'clash': old, 'mimox': old});
    final written = await V3UrlSchemes(reg: reg.run).ensureRegistered(exe);
    expect(written, ['mimox', 'clash']);
    expect(reg.command('clash'), '"$exe" "%1"');
    expect(reg.command('mimox'), '"$exe" "%1"');
  });

  test(
    'mimox:// always follows this exe; registry errors do not throw',
    () async {
      final reg = _FakeReg(machine: {'mimox': r'"C:\x\other.exe" "%1"'});
      expect(await V3UrlSchemes(reg: reg.run).ensureRegistered(exe), [
        'mimox',
        'clash',
      ]);
      expect(reg.command('mimox'), '"$exe" "%1"');

      Future<V3RegResult> broken(List<String> args) async =>
          throw const FormatException('reg.exe missing');
      expect(await V3UrlSchemes(reg: broken).ensureRegistered(exe), isEmpty);
      expect(await const V3UrlSchemes().ensureRegistered(''), isEmpty);
    },
  );

  test('never registers under tests', () {
    expect(V3DesktopShell.integrated, isFalse);
  });
}
