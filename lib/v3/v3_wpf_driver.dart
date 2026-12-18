// Windows Packet Filter, the NDIS driver the process proxy runs on. Its
// licence does not let MimoX ship it, so MimoX fetches the vendor's own
// installer from the project's GitHub releases, checks it and opens it.

import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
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
  const V3WpfDriver({this.run = runSystem32, this.open = HttpClient.new});

  final V3ProcessRunner run;
  final HttpClient Function() open;

  static const _repo = 'github.com/wiresock/ndisapi';
  static const releasesUrl = 'https://$_repo/releases';
  static const _latest =
      'https://api.github.com/repos/wiresock/ndisapi/releases/latest';

  /// msiexec's "done, restart to finish" codes.
  static const _needsRestart = {3010, 1641};

  static String get arch {
    final a =
        Platform.environment['PROCESSOR_ARCHITEW6432'] ??
        Platform.environment['PROCESSOR_ARCHITECTURE'] ??
        '';
    return a.toUpperCase() == 'ARM64' ? 'arm64' : 'x64';
  }

  /// Whether the driver's service exists.
  Future<bool> installed() async =>
      (await run('sc.exe', ['query', 'ndisrd'])).exitCode == 0;

  Future<({int exitCode, String stdout})> _powershell(String script) => run(
    r'WindowsPowerShell\v1.0\powershell.exe',
    ['-NoProfile', '-NonInteractive', '-Command', script],
  );

  /// The installer for [arch] in GitHub's answer for the latest release:
  /// only a file of the project's own releases, with its SHA-256 when
  /// GitHub gives one.
  static ({Uri url, String? sha256}) pickInstaller(String body, String arch) {
    final release = jsonDecode(body);
    final assets = release is Map ? release['assets'] : null;
    for (final a in assets is List ? assets : const []) {
      if (a is! Map || !'${a['name']}'.toLowerCase().endsWith('.$arch.msi')) {
        continue;
      }
      final url = Uri.tryParse('${a['browser_download_url']}');
      if (url == null ||
          !'$url'.startsWith('$releasesUrl/download/') ||
          url.pathSegments.contains('..')) {
        continue;
      }
      final digest = '${a['digest']}';
      return (
        url: url,
        sha256: digest.startsWith('sha256:') ? digest.substring(7) : null,
      );
    }
    throw V3WpfError(tr('官方发布页里没有适合这台电脑的安装程序'));
  }

  Future<HttpClientResponse> _get(HttpClient client, Uri url) async {
    final res = await (await client.getUrl(url))
        .close()
        .timeout(const Duration(seconds: 30));
    if (res.statusCode != HttpStatus.ok) {
      throw V3WpfError(tr('下载失败：HTTP {0}', [res.statusCode]));
    }
    return res;
  }

  Future<void> _download(
    int? proxyPort,
    File to,
    void Function(double) onProgress,
  ) async {
    final client = open()
      ..connectionTimeout = const Duration(seconds: 15)
      ..userAgent = 'MimoX'
      ..findProxy = (_) =>
          proxyPort == null ? 'DIRECT' : 'PROXY 127.0.0.1:$proxyPort';
    try {
      final list = await _get(client, Uri.parse(_latest));
      final asset = pickInstaller(
        await list
            .transform(utf8.decoder)
            .join()
            .timeout(const Duration(seconds: 30)),
        arch,
      );
      final res = await _get(client, asset.url);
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
      final sum = asset.sha256;
      if (sum != null &&
          (await sha256.bind(to.openRead()).first).toString() !=
              sum.toLowerCase()) {
        throw V3WpfError(tr('下载的安装程序和官方发布的不一致，没有运行'));
      }
    } finally {
      client.close(force: true);
    }
  }

  /// Downloads the installer, through MimoX's own port first when
  /// [proxyPort] is given, checks its signature and opens it; the installer
  /// asks for administrator rights itself. [wanted] turns false when the
  /// user left: nothing is opened after that. True when the driver works
  /// now, false when Windows must restart first.
  Future<bool> install({
    int? proxyPort,
    required bool Function() wanted,
    required void Function(double) onProgress,
  }) async {
    final dir = await Directory.systemTemp.createTemp('mimox-wpf');
    try {
      final msi = File('${dir.path}${Platform.pathSeparator}wpf.msi');
      try {
        await _download(proxyPort, msi, onProgress);
      } on Exception {
        // MimoX's port may ask for the LAN password, or its node be down.
        if (proxyPort == null || !wanted()) rethrow;
        await _download(null, msi, onProgress);
      }
      final path = msi.path.replaceAll("'", "''");
      final status = (await _powershell(
        "(Get-AuthenticodeSignature -LiteralPath '$path').Status",
      )).stdout.trim();
      if (status != 'Valid') {
        throw V3WpfError(tr('安装程序的数字签名无效（{0}），没有运行', [status]));
      }
      if (!wanted()) return false;
      final code = (await run('msiexec.exe', ['/i', msi.path])).exitCode;
      if (code == 1602) throw V3WpfError(tr('安装被取消'));
      if (code != 0 && !_needsRestart.contains(code)) {
        throw V3WpfError(tr('安装程序没有完成（代码 {0}）', [code]));
      }
      final ready = await installed();
      if (!ready && code == 0) throw V3WpfError(tr('安装程序结束了，但没有找到驱动'));
      return ready;
    } finally {
      try {
        await dir.delete(recursive: true);
      } on FileSystemException {
        // Windows may still hold the file; it is in the temp folder.
      }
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
    for (final product in products) {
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
    }
    return !await installed();
  }
}

/// The driver's state with its one action: install, or remove.
class V3WpfDriverTile extends StatefulWidget {
  const V3WpfDriverTile({
    super.key,
    this.driver = const V3WpfDriver(),
    this.proxyPort,
    this.canUninstall = true,
    this.onChanged,
  });

  final V3WpfDriver driver;

  /// MimoX's own port while it is connected.
  final int? proxyPort;

  /// False while a running session may use the driver.
  final bool canUninstall;
  final Future<void> Function()? onChanged;

  @override
  State<V3WpfDriverTile> createState() => _V3WpfDriverTileState();
}

class _V3WpfDriverTileState extends State<V3WpfDriverTile> {
  bool? _installed;
  bool _busy = false;
  double? _progress;
  String? _note;

  @override
  void initState() {
    super.initState();
    unawaited(_check());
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

  Future<void> _act(Future<bool> Function() action, String restart) async {
    setState(() {
      _busy = true;
      _progress = _note = null;
    });
    String? note;
    try {
      if (!await action()) note = restart;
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

  void _install() => unawaited(
    _act(
      () => widget.driver.install(
        proxyPort: widget.proxyPort,
        wanted: () => mounted,
        onProgress: (p) {
          if (mounted) setState(() => _progress = p);
        },
      ),
      tr('驱动已安装，重启电脑后才能使用'),
    ),
  );

  void _uninstall() =>
      unawaited(_act(widget.driver.uninstall, tr('重启电脑后驱动才会完全移除')));

  @override
  Widget build(BuildContext context) {
    final on = _installed;
    final m = Mimo.of(context);
    final VoidCallback? act = _busy || on == null
        ? null
        : !on
        ? _install
        : widget.canUninstall
        ? _uninstall
        : null;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ListTile(
          contentPadding: EdgeInsets.zero,
          title: Text(tr('进程代理驱动')),
          subtitle: Text(switch (on) {
            null => tr('正在检查 Windows Packet Filter'),
            true => tr('Windows Packet Filter 已安装'),
            false => tr('进程代理需要它。下载官方安装程序并打开'),
          }),
          trailing: on == true
              ? OutlinedButton(
                  key: const Key('v3-wpf-uninstall'),
                  onPressed: act,
                  child: Text(tr('卸载驱动')),
                )
              : FilledButton.tonal(
                  key: const Key('v3-wpf-install'),
                  onPressed: act,
                  child: Text(tr('安装驱动')),
                ),
        ),
        if (_busy) LinearProgressIndicator(value: _progress),
        if (on == true && !widget.canUninstall)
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
  }
}
