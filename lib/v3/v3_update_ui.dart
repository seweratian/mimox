import 'dart:async';
import 'dart:io';

import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_updater.dart';

class UpdateScope extends InheritedWidget {
  const UpdateScope(this.updates, {super.key, required super.child});
  final UpdateController? updates;
  static UpdateController? of(BuildContext context) =>
      context.dependOnInheritedWidgetOfExactType<UpdateScope>()?.updates;
  @override
  bool updateShouldNotify(UpdateScope oldWidget) =>
      updates != oldWidget.updates;
}

class UpdateHost extends StatefulWidget {
  const UpdateHost({
    super.key,
    required this.controller,
    required this.quit,
    required this.child,
  });
  final V3Controller controller;
  final Future<void> Function()? quit;
  final Widget child;
  @override
  State<UpdateHost> createState() => _UpdateHostState();
}

class _UpdateHostState extends State<UpdateHost> {
  UpdateController? updates;
  bool connected = false;
  @override
  void initState() {
    super.initState();
    if (!widget.controller.remote &&
        (Platform.isAndroid || Platform.isWindows && widget.quit != null)) {
      unawaited(_init());
    }
  }

  Future<void> _init() async {
    final SharedPreferences prefs;
    try {
      prefs = await SharedPreferences.getInstance();
    } catch (_) {
      return;
    }
    if (!mounted) return;
    setState(
      () => updates = UpdateController(
        widget.controller,
        prefs,
        quit: widget.quit,
      ),
    );
    widget.controller.addListener(_session);
    _session();
  }

  void _session() {
    final c = widget.controller;
    final active =
        c.serving &&
        c.supports('update.check') &&
        c.supports('update.download');
    if (active == connected) return;
    connected = active;
    if (active) unawaited(_automatic());
  }

  Future<void> _automatic() async {
    final release = await updates!.check(automatic: true);
    if (mounted && release != null && !widget.controller.paused) {
      await showUpdateDialog(context, updates!, release);
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_session);
    updates?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) =>
      UpdateScope(updates, child: widget.child);
}

/// "A newer version is out": notes, then 稍后 / 跳过此版本 / 立即更新.
Future<void> showUpdateDialog(
  BuildContext context,
  UpdateController s,
  AppRelease r,
) => showDialog<void>(
  context: context,
  barrierDismissible: false,
  builder: (c) => _UpdateDialog(s: s, r: r),
);

class _UpdateDialog extends StatefulWidget {
  const _UpdateDialog({required this.s, required this.r});
  final UpdateController s;
  final AppRelease r;

  @override
  State<_UpdateDialog> createState() => _UpdateDialogState();
}

class _UpdateDialogState extends State<_UpdateDialog> {
  String? _message;
  bool _needsPermission = false;

  Future<void> _install() async {
    setState(() {
      _message = null;
      _needsPermission = false;
    });
    final err = await widget.s.install(widget.r);
    if (!mounted) return;
    if (err == null) {
      Navigator.pop(context);
      return;
    }
    final text = err == 'permission'
        ? tr('请在打开的设置里允许 MimoX 安装更新，然后再点一次「立即更新」')
        : tr('更新失败：{0}', [err]);
    setState(() {
      _message = text;
      _needsPermission = err == 'permission';
    });
    if (ScaffoldMessenger.maybeOf(context) != null) {
      try {
        snack(context, text);
      } catch (_) {
        // UpdateHost may sit above Scaffold; inline dialog banner shows it.
      }
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = widget.s;
    final r = widget.r;
    final m = Mimo.of(context);
    return ListenableBuilder(
      listenable: s,
      builder: (context, _) {
        final p = s.progress;
        return PopScope(
          canPop: p == null,
          child: AlertDialog(
            scrollable: true,
            title: Text(tr('有新版本 {0}', [r.version])),
            content: SizedBox(
              width: 420,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Text(
                    tr('当前版本 {0}', [appVersion]),
                    style: TextStyle(color: m.muted, fontSize: 13),
                  ),
                  const SizedBox(height: 10),
                  if (r.notes.trim().isNotEmpty)
                    ConstrainedBox(
                      constraints: const BoxConstraints(maxHeight: 260),
                      child: SingleChildScrollView(
                        child: SelectableText(
                          r.notes.trim(),
                          style: const TextStyle(fontSize: 13),
                        ),
                      ),
                    ),
                  if (p != null) ...[
                    const SizedBox(height: 14),
                    LinearProgressIndicator(value: p > 0 && p < 1 ? p : null),
                    const SizedBox(height: 6),
                    Text(
                      p == 0
                          ? tr('正在下载并校验更新包…')
                          : p >= 1
                          ? tr('正在打开系统安装程序…')
                          : tr('正在下载… {0}%', [(p * 100).round()]),
                      style: TextStyle(color: m.muted, fontSize: 12),
                    ),
                  ],
                  if (_message != null) ...[
                    const SizedBox(height: 12),
                    Container(
                      key: const Key('v3-update-dialog-message'),
                      width: double.infinity,
                      padding: const EdgeInsets.all(10),
                      decoration: BoxDecoration(
                        color: (_needsPermission ? m.fair : m.bad).withValues(
                          alpha: 0.12,
                        ),
                        borderRadius: BorderRadius.circular(10),
                        border: Border.all(
                          color: (_needsPermission ? m.fair : m.bad).withValues(
                            alpha: 0.4,
                          ),
                        ),
                      ),
                      child: Text(
                        _message!,
                        style: TextStyle(
                          color: _needsPermission ? m.fair : m.bad,
                          fontSize: 12.5,
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
            actions: p != null
                ? const []
                : [
                    TextButton(
                      onPressed: () async {
                        await s.skip(r.version);
                        if (context.mounted) Navigator.pop(context);
                      },
                      child: Text(tr('跳过此版本')),
                    ),
                    TextButton(
                      onPressed: () => Navigator.pop(context),
                      child: Text(tr('稍后')),
                    ),
                    FilledButton(onPressed: _install, child: Text(tr('立即更新'))),
                  ],
          ),
        );
      },
    );
  }
}

/// 设置 → 关于: version, 检查更新, and the on-connect switch.
class UpdateTiles extends StatelessWidget {
  const UpdateTiles({super.key, required this.s, required this.icon});
  final UpdateController s;
  final Widget Function(IconData) icon;

  @override
  Widget build(BuildContext context) {
    final u = s;
    return ListenableBuilder(
      listenable: u,
      builder: (context, _) => Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          ListTile(
            leading: icon(Icons.system_update_alt_rounded),
            title: Text(tr('检查更新')),
            subtitle: Text(
              u.checking
                  ? tr('正在检查…')
                  : u.error != null
                  ? tr('检查失败：{0}', [u.error])
                  : u.hasUpdate
                  ? tr('有新版本 {0}', [u.latest!.version])
                  : u.latest != null && u.latest!.tag.isNotEmpty
                  ? tr('已是最新版本 {0}', [appVersion])
                  : tr('当前版本 {0}', [appVersion]),
            ),
            trailing: u.checking
                ? const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                : null,
            onTap: u.checking
                ? null
                : () async {
                    final r = await u.check();
                    if (!context.mounted) return;
                    if (r != null) {
                      await showUpdateDialog(context, s, r);
                    } else if (u.error == null) {
                      snack(
                        context,
                        u.latest?.tag.isEmpty != false
                            ? tr('还没有发布的版本')
                            : tr('已是最新版本 {0}', [appVersion]),
                      );
                    }
                  },
          ),
          if (Platform.isAndroid)
            UpdateCacheTile(
              icon: icon(Icons.cleaning_services_outlined),
              installing: u.progress != null,
            ),
          SwitchListTile(
            secondary: icon(Icons.update_rounded),
            title: Text(tr('连接时检查更新')),
            subtitle: Text(tr('连接后检查 GitHub，每 6 小时最多一次，有新版本时提醒')),
            value: u.checkOnConnect,
            onChanged: (v) => u.checkOnConnect = v,
          ),
        ],
      ),
    );
  }
}

/// Read only on demand. Opening Settings alone must not parse APK archives.
class UpdateCacheTile extends StatefulWidget {
  const UpdateCacheTile({
    super.key,
    required this.icon,
    required this.installing,
  });
  final Widget icon;
  final bool installing;
  @override
  State<UpdateCacheTile> createState() => _UpdateCacheTileState();
}

class _UpdateCacheTileState extends State<UpdateCacheTile> {
  bool _busy = false;
  String? _status;

  Future<void> _check() async {
    if (_busy || widget.installing) return;
    setState(() => _busy = true);
    try {
      final info = await _read('updateCacheStats');
      if (!mounted) return;
      setState(() => _status = info.summary);
      if (info.removable == 0 || widget.installing) return;
      final confirm = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          title: Text(tr('清理旧安装包')),
          content: Text(
            "${info.summary}\n\n${tr('仅清理已安装版本及更早的安装包，保留待更新的安装包。')}",
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(context, false),
              child: Text(tr('取消')),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(context, true),
              child: Text(tr('清理旧安装包')),
            ),
          ],
        ),
      );
      if (confirm != true || !mounted || widget.installing) return;
      final result = await _read('cleanUpdateCache');
      if (mounted) {
        setState(() => _status = result.summary);
        snack(context, tr('已释放 {0}', [fmtBytes(result.deleted)]));
      }
    } on Exception {
      if (mounted) setState(() => _status = tr('无法读取更新包缓存，点按重试'));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<({String summary, int removable, int deleted})> _read(
    String method,
  ) async {
    final data = await UpdateController.channel.invokeMethod<Object?>(method);
    if (data
        case {
          'bytes': int bytes,
          'reclaimableBytes': int old,
          'deletedBytes': int deleted,
          'failures': int errors,
        }
        when bytes >= old && old >= 0 && deleted >= 0 && errors >= 0) {
      final text = tr('共 {0}，可清理 {1}', [fmtBytes(bytes), fmtBytes(old)]);
      return (
        summary: errors == 0 ? text : "$text\n${tr('部分文件无法检查或清理')}",
        removable: old,
        deleted: deleted,
      );
    }
    throw const FormatException();
  }

  @override
  Widget build(BuildContext context) => ListTile(
    leading: widget.icon,
    title: Text(tr('更新包缓存')),
    subtitle: Text(_busy ? tr('正在检查…') : _status ?? tr('查看更新包占用')),
    onTap: _busy || widget.installing ? null : _check,
  );
}
