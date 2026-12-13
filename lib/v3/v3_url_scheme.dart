// Registers the mimox:// and clash:// URL schemes for the current Windows
// user, pointing at the running mimox.exe.
import 'dart:io';

/// One `reg.exe` call: its exit code and standard output.
typedef V3RegResult = ({int exitCode, String stdout});

/// Runs `reg.exe` with the given arguments.
typedef V3RegRunner = Future<V3RegResult> Function(List<String> args);

Future<V3RegResult> runRegistry(List<String> args) async {
  final r = await Process.run(
    (Platform.environment['SystemRoot'] ?? r'C:\Windows') +
        r'\System32\reg.exe',
    args,
  );
  return (exitCode: r.exitCode, stdout: '${r.stdout}');
}

/// Keeps `HKCU\Software\Classes\mimox` and `...\clash` pointing at this
/// app, under the rules the old app and mimox-setup follow:
///
/// * mimox:// always names the running mimox.exe;
/// * clash:// is written only when nothing handles it yet or an (older)
///   MimoX does. The merged `HKCR` view is checked first, so another Clash
///   client registered per user or machine-wide is never shadowed.
///
/// Registry errors never block startup.
class V3UrlSchemes {
  const V3UrlSchemes({this.reg = runRegistry});

  /// Runs `reg.exe`; tests pass an in-memory registry.
  final V3RegRunner reg;

  /// Only the Windows desktop app registers, and never under tests.
  static bool get supported =>
      Platform.isWindows && !Platform.environment.containsKey('FLUTTER_TEST');

  /// Whether a scheme whose current command is [effectiveCommand] should
  /// be (re)written to open [exe].
  static bool shouldRegister({
    required String? effectiveCommand,
    required String exe,
    required bool overwriteOther,
  }) {
    final command = effectiveCommand?.trim().toLowerCase() ?? '';
    if (command.isEmpty) return true;
    if (command.contains(_command(exe).toLowerCase())) return false;
    return overwriteOther || command.contains('mimox.exe');
  }

  /// Registers both schemes for [exe]; returns those it wrote.
  Future<List<String>> ensureRegistered(String exe) async {
    if (exe.isEmpty) return const [];
    final written = <String>[];
    for (final (scheme, desc, overwriteOther) in const [
      ('mimox', 'URL:MimoX Protocol', true),
      ('clash', 'URL:Clash Protocol', false),
    ]) {
      try {
        if (await _ensure(scheme, desc, exe, overwriteOther)) {
          written.add(scheme);
        }
      } catch (_) {
        // Never block app startup on registry errors.
      }
    }
    return written;
  }

  static String _command(String exe) => '"$exe" "%1"';

  Future<bool> _ensure(
    String scheme,
    String desc,
    String exe,
    bool overwriteOther,
  ) async {
    final base = 'HKCU\\Software\\Classes\\$scheme';
    final cmdKey = '$base\\shell\\open\\command';
    String? effective;
    final merged = await reg([
      'query',
      'HKCR\\$scheme\\shell\\open\\command',
      '/ve',
    ]);
    if (merged.exitCode == 0) {
      effective = merged.stdout;
    } else {
      final user = await reg(['query', cmdKey, '/ve']);
      if (user.exitCode == 0) effective = user.stdout;
    }
    if (!shouldRegister(
      effectiveCommand: effective,
      exe: exe,
      overwriteOther: overwriteOther,
    )) {
      return false;
    }
    for (final args in [
      ['add', base, '/ve', '/t', 'REG_SZ', '/d', desc, '/f'],
      ['add', base, '/v', 'URL Protocol', '/t', 'REG_SZ', '/d', '', '/f'],
      [
        'add',
        '$base\\DefaultIcon',
        '/ve',
        '/t',
        'REG_SZ',
        '/d',
        '"$exe",0',
        '/f',
      ],
      ['add', cmdKey, '/ve', '/t', 'REG_SZ', '/d', _command(exe), '/f'],
    ]) {
      final r = await reg(args);
      if (r.exitCode != 0) return false;
    }
    return true;
  }
}
