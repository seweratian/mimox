// Windows Packet Filter, the NDIS driver the process proxy runs on. Its
// licence does not let MimoX ship it, so MimoX fetches one known version of
// the vendor's own installer from the project's GitHub releases, checks it
// and opens it.

import 'dart:async';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show confirm;
import '../ui/theme.dart';

/// What went wrong, in the user's language.
class V3WpfError implements Exception {
  const V3WpfError(this.message);
  final String message;
  @override
  String toString() => message;
}

typedef V3ProcessRunner = Future<({int exitCode, String stdout})> Function(
  String tool,
  List<String> args,
);

/// Runs a Windows tool by its full System32 path.
Future<({int exitCode, String stdout})> runSystem32(
  String tool,
  List<String> args,
) async {
  final r = await Process.run(
    '${Platform.environment['SystemRoot'] ?? r'C:\Windows'}\\System32\\$tool',
    args,
  );
  return (exitCode: r.exitCode, stdout: '${r.stdout}');
}

class V3WpfDriver {
  const V3WpfDriver({
    required this.connected,
    this.run = runSystem32,
    this.http = HttpClient.new,
    this.sha256s = _sha256s,
  });

  /// Whether a session runs, starts or stops now. Windows Installer is never
  /// started then.
  final bool Function() connected;
  final V3ProcessRunner run;
  final HttpClient Function() http;

  /// The SHA-256 of the installer for each architecture.
  final Map<String, String> sha256s;

  // One version, by content: a kernel driver must not change under the user.
  // Both sums are the ones GitHub gives for the release; the x64 file was
  // also checked to be signed by The Anti-Cloud Corporation. Check both again
  // before moving to a newer version.
  static const _installers =
      'https://github.com/wiresock/ndisapi/releases/download/v3.6.2/Windows.Packet.Filter.3.6.2.1.';
  static const _sha256s = {
    'x64': '9c388c0b7f189f7fa98720bae2caecf7d64f30910838b80b438ecf8956b8502c',
    'ARM64': 'b13c6832c9e5c0c14948bbf5c17ccbe65dff55c0f6069df01494d97ebd1f3d69',
  };

  /// msiexec's "done, restart to finish" codes.
  static const _needsRestart = {3010, 1641};

  static String get arch {
    final a =
        Platform.environment['PROCESSOR_ARCHITEW6432'] ??
        Platform.environment['PROCESSOR_ARCHITECTURE'] ??
        '';
    return a.toUpperCase() == 'ARM64' ? 'ARM64' : 'x64';
  }

  /// Whether the driver's service exists.
  Future<bool> installed() async =>
      (await run('sc.exe', ['query', 'ndisrd'])).exitCode == 0;

  Future<({int exitCode, String stdout})> _powershell(String script) => run(
    r'WindowsPowerShell\v1.0\powershell.exe',
    ['-NoProfile', '-NonInteractive', '-Command', script],
  );

  Future<void> _fetch(
    int? proxyPort,
    File to,
    void Function(double) onProgress,
  ) async {
    final client = http()
      ..connectionTimeout = const Duration(seconds: 15)
      ..userAgent = 'MimoX'
      ..findProxy = (_) =>
          proxyPort == null ? 'DIRECT' : 'PROXY 127.0.0.1:$proxyPort';
    try {
      final res = await (await client.getUrl(
        Uri.parse('$_installers$arch.msi'),
      )).close().timeout(const Duration(seconds: 30));
      if (res.statusCode != HttpStatus.ok) {
        throw V3WpfError(tr('下载失败：HTTP {0}', [res.statusCode]));
      }
      final sink = to.openWrite();
      var got = 0;
      try {
        await for (final b in res.timeout(const Duration(seconds: 60))) {
          sink.add(b);
          got += b.length;
          if (res.contentLength > 0) onProgress(got / res.contentLength);
        }
      } finally {
        await sink.close();
      }
    } finally {
      client.close(force: true);
    }
  }

  /// Downloads the installer into a folder of its own, through MimoX's own
  /// port first when [proxyPort] is given. The caller ends with [open] or
  /// [discard].
  Future<File> download({
    int? proxyPort,
    required void Function(double) onProgress,
  }) async {
    final dir = await Directory.systemTemp.createTemp('mimox-wpf');
    final msi = File('${dir.path}${Platform.pathSeparator}wpf.msi');
    try {
      try {
        await _fetch(proxyPort, msi, onProgress);
      } on Exception {
        // MimoX's port may ask for the LAN password, or its node be down.
        if (proxyPort == null) rethrow;
        await _fetch(null, msi, onProgress);
      }
      return msi;
    } on Object {
      await discard(msi);
      rethrow;
    }
  }

  Future<void> discard(File msi) async {
    try {
      await msi.parent.delete(recursive: true);
    } on FileSystemException {
      // Windows may still hold the file; it is in the temp folder.
    }
  }

  /// Checks the downloaded installer and opens it; it asks for administrator
  /// rights itself. True when the driver works now, false when Windows must
  /// restart first.
  Future<bool> open(File msi) async {
    try {
      if ((await sha256.bind(msi.openRead()).first).toString() !=
          sha256s[arch]) {
        throw V3WpfError(tr('下载的安装程序和官方发布的不一致，没有运行'));
      }
      final path = msi.path.replaceAll("'", "''");
      final status = (await _powershell(
        "(Get-AuthenticodeSignature -LiteralPath '$path').Status",
      )).stdout.trim();
      if (status != 'Valid') {
        throw V3WpfError(tr('安装程序的数字签名无效（{0}），没有运行', [status]));
      }
      if (connected()) throw V3WpfError(tr('没有断开，驱动没有安装'));
      final code = (await run('msiexec.exe', ['/i', msi.path])).exitCode;
      if (code == 1602) throw V3WpfError(tr('安装被取消'));
      if (code != 0 && !_needsRestart.contains(code)) {
        throw V3WpfError(tr('安装程序没有完成（代码 {0}）', [code]));
      }
      // The service may be registered already, but not work before that.
      if (_needsRestart.contains(code)) return false;
      if (!await installed()) throw V3WpfError(tr('安装程序结束了，但没有找到驱动'));
      return true;
    } finally {
      await discard(msi);
    }
  }

  /// Removes the driver with its own uninstaller, which asks for
  /// administrator rights. True when it is gone, false when Windows must
  /// restart first.
  Future<bool> uninstall() async {
    final found = await _powershell(
      r"Get-ItemProperty HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\* -ErrorAction SilentlyContinue | "
      r"Where-Object { $_.DisplayName -like 'Windows Packet Filter*' } | ForEach-Object { $_.PSChildName }",
    );
    final products = [
      for (final m in RegExp(
        r'^\{[0-9A-Fa-f-]{36}\}\s*$',
        multiLine: true,
      ).allMatches(found.stdout))
        m[0]!.trim(),
    ];
    if (products.isEmpty && await installed()) {
      throw V3WpfError(
        tr('没有找到驱动的卸载信息，请在 Windows「已安装的应用」里卸载 Windows Packet Filter'),
      );
    }
    var restart = false;
    for (final product in products) {
      if (connected()) throw V3WpfError(tr('断开连接后才能卸载驱动'));
      final code = (await run('msiexec.exe', [
        '/x',
        product,
        '/passive',
        '/norestart',
      ])).exitCode;
      if (code == 1602) throw V3WpfError(tr('卸载被取消'));
      if (code != 0 && !_needsRestart.contains(code)) {
        throw V3WpfError(tr('卸载没有完成（代码 {0}）', [code]));
      }
      restart |= _needsRestart.contains(code);
    }
    return !restart && !await installed();
  }
}

/// The driver's state with its one action: install, or remove. Both change
/// the network stack, so neither runs while MimoX is connected; only the
/// download may, as it can need the proxy.
class V3WpfDriverTile extends StatefulWidget {
  const V3WpfDriverTile({
    super.key,
    required this.driver,
    required this.state,
    required this.proxyPort,
    required this.disconnect,
    this.onChanged,
  });

  final V3WpfDriver driver;

  /// Tells when the driver's [V3WpfDriver.connected] may have changed.
  final Listenable state;

  /// MimoX's own port while it is connected.
  final int? Function() proxyPort;

  final Future<void> Function() disconnect;
  final Future<void> Function()? onChanged;

  @override
  State<V3WpfDriverTile> createState() => _V3WpfDriverTileState();
}

class _V3WpfDriverTileState extends State<V3WpfDriverTile> {
  bool? _installed;
  bool _busy = false;
  double? _progress;
  String? _note;

  /// Downloaded, and waiting for MimoX to disconnect.
  File? _msi;

  @override
  void initState() {
    super.initState();
    unawaited(_check());
  }

  @override
  void dispose() {
    if (_msi case final msi?) unawaited(widget.driver.discard(msi));
    super.dispose();
  }

  Future<void> _check() async {
    bool? now;
    try {
      now = await widget.driver.installed();
    } on ProcessException {
      now = null;
    }
    if (mounted) setState(() => _installed = now);
  }

  /// Runs [action], which returns what to tell the user, if anything.
  Future<void> _act(Future<String?> Function() action) async {
    setState(() {
      _busy = true;
      _progress = _note = null;
    });
    String? note;
    try {
      note = await action();
    } on V3WpfError catch (e) {
      note = e.message;
    } on Exception catch (e) {
      note = tr('下载失败：{0}', [e]);
    }
    if (!mounted) return;
    await _check();
    if (!mounted) return;
    setState(() {
      _busy = false;
      _note = note;
    });
    await widget.onChanged?.call();
  }

  Future<String?> _install() async {
    final driver = widget.driver;
    final msi =
        _msi ??
        await driver.download(
          proxyPort: widget.proxyPort(),
          onProgress: (p) {
            if (mounted) setState(() => _progress = p);
          },
        );
    if (!mounted) {
      // The user left: nothing opens after that.
      if (_msi == null) await driver.discard(msi);
      return null;
    }
    _msi = msi;
    if (widget.driver.connected()) return null; // the button asks to disconnect
    _msi = null; // open deletes it
    return await driver.open(msi) ? null : tr('驱动已安装，重启电脑后才能使用');
  }

  Future<String?> _disconnectAndInstall() async {
    await widget.disconnect();
    return widget.driver.connected() ? tr('没有断开，驱动没有安装') : _install();
  }

  Future<void> _uninstall() async {
    final sure = await confirm(
      context,
      tr('卸载驱动'),
      tr(
        'Windows Packet Filter 是整台电脑共用的驱动。其他软件（例如 ProxiFyre、WireSock）如果也在用它，卸载后会失效。',
      ),
      ok: tr('卸载'),
      danger: true,
    );
    if (!sure || !mounted) return;
    await _act(
      () async => await widget.driver.uninstall() ? null : tr('重启电脑后驱动才会完全移除'),
    );
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: widget.state,
    builder: (context, _) {
      final on = _installed;
      final m = Mimo.of(context);
      final idle = !_busy && on != null;
      final connected = widget.driver.connected();
      final waiting = _msi != null && connected;
      return Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          ListTile(
            contentPadding: EdgeInsets.zero,
            title: Text(tr('进程代理驱动')),
            subtitle: Text(switch (on) {
              null => tr('正在检查 Windows Packet Filter'),
              true => tr('Windows Packet Filter 已安装'),
              false when waiting => tr('安装程序已下载。安装时网络会短暂中断，要先断开连接'),
              false => tr('进程代理需要它。下载官方安装程序并打开'),
            }),
            trailing: on == true
                ? OutlinedButton(
                    key: const Key('v3-wpf-uninstall'),
                    onPressed: idle && !connected ? _uninstall : null,
                    child: Text(tr('卸载驱动')),
                  )
                : FilledButton.tonal(
                    key: const Key('v3-wpf-install'),
                    onPressed: idle
                        ? () => _act(waiting ? _disconnectAndInstall : _install)
                        : null,
                    child: Text(waiting ? tr('断开并安装') : tr('安装驱动')),
                  ),
          ),
          if (_busy) LinearProgressIndicator(value: _progress),
          if (on == true && connected)
            Text(
              tr('断开连接后才能卸载驱动'),
              style: TextStyle(fontSize: 12, color: m.muted),
            ),
          if (_note != null)
            Padding(
              padding: const EdgeInsets.only(top: 6),
              child: Text(
                _note!,
                key: const Key('v3-wpf-note'),
                style: TextStyle(
                  fontSize: 12.5,
                  color: Theme.of(context).colorScheme.error,
                ),
              ),
            ),
        ],
      );
    },
  );
}
