// What MimoX writes for the Linux desktop: its menu entry, and the mimox://
// and clash:// handlers.
import 'dart:io';

const linuxAppId = 'io.github.seweratian.mimox';

String _xdgHome(String variable, String fallback) {
  final set = Platform.environment[variable];
  return set != null && set.startsWith('/')
      ? set
      : '${Platform.environment['HOME'] ?? ''}/$fallback';
}

String xdgConfigHome() => _xdgHome('XDG_CONFIG_HOME', '.config');

/// [value] as a string of a desktop entry.
String desktopEntryString(String value) => value.replaceAll(r'\', r'\\');

/// [exe] quoted as the program of an `Exec` line.
String desktopEntryCommand(String exe) {
  final quoted = exe
      .replaceAllMapped(RegExp(r'["`$\\]'), (m) => '\\${m[0]}')
      .replaceAll('%', '%%');
  return desktopEntryString('"$quoted"');
}

/// Runs `xdg-mime` with the given arguments; its standard output, or null
/// when it failed.
typedef XdgMime = Future<String?> Function(List<String> args);

Future<String?> runXdgMime(List<String> args) async {
  final r = await Process.run('xdg-mime', args);
  return r.exitCode == 0 ? '${r.stdout}' : null;
}

/// Keeps a menu entry for the running copy and its links, under the rules of
/// Windows (`V3UrlSchemes`): mimox:// always opens this copy, clash:// only
/// when nothing else handles it. The .deb brings its own menu entry.
class LinuxUrlSchemes {
  LinuxUrlSchemes({
    String? dataHome,
    this.packaged = '/usr/share/applications/$linuxAppId.desktop',
    this.mime = runXdgMime,
  }) : dataHome = dataHome ?? _xdgHome('XDG_DATA_HOME', '.local/share');

  final String dataHome;

  /// The menu entry the .deb installs.
  final String packaged;
  final XdgMime mime;

  static const _entry = '$linuxAppId.desktop';

  /// A desktop without xdg-mime, or a read-only home, has no links; it never
  /// blocks startup.
  Future<void> ensureRegistered(String exe) async {
    try {
      final command = 'Exec=${desktopEntryCommand(exe)} %u';
      // Asked before the entry below can answer for clash://.
      final clash = await mime(['query', 'default', 'x-scheme-handler/clash']);
      final system = File(packaged);
      final own = File('$dataHome/applications/$_entry');
      if (await system.exists() &&
          (await system.readAsString()).split('\n').contains(command)) {
        // It would hide the package's entry, also after the copy is gone.
        if (await own.exists()) await own.delete();
      } else {
        final icon =
            '${File(exe).parent.path}/data/flutter_assets/assets/icon/icon_1024.png';
        final content =
            '[Desktop Entry]\nType=Application\nName=MimoX\n'
            'Categories=Network;\nTerminal=false\n'
            'StartupWMClass=$linuxAppId\n'
            'Icon=${desktopEntryString(icon)}\n'
            'TryExec=${desktopEntryString(exe)}\n'
            '$command\n'
            'MimeType=x-scheme-handler/mimox;\n';
        if (!await own.exists() || await own.readAsString() != content) {
          await own.parent.create(recursive: true);
          await own.writeAsString(content, flush: true);
        }
      }
      for (final (scheme, current) in [
        ('mimox', await mime(['query', 'default', 'x-scheme-handler/mimox'])),
        ('clash', clash),
      ]) {
        final free = current != null && current.trim().isEmpty;
        if (free || scheme == 'mimox' && current?.trim() != _entry) {
          await mime(['default', _entry, 'x-scheme-handler/$scheme']);
        }
      }
    } on IOException catch (e) {
      stderr.writeln('v3-linux-desktop: $e');
    }
  }
}
