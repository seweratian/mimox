// The settings page: appearance, network and mode, desktop behaviour,
// backups and the read-only migration from the old app's database.

import 'dart:async';
import 'dart:io' show Directory, File, Platform;

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import '../l10n/l10n.dart';
import '../ui/mimo_dropdown.dart';
import '../ui/palettes.dart';
import '../ui/segments.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, SettingsGroup;
import 'v3_controller.dart';
import 'v3_remote_ui.dart';
import 'v3_ui_prefs.dart';
import 'v3_widgets.dart';

/// A detected legacy MimoX SQLite database candidate.
class V3LegacyCandidate {
  const V3LegacyCandidate({required this.dbPath, required this.legacyDataDir});

  final String dbPath;
  final String legacyDataDir;
}

typedef V3LegacyDetector = Future<List<V3LegacyCandidate>> Function();

/// Probes standard legacy SQLite locations without touching any files.
Future<List<V3LegacyCandidate>> detectLegacyCandidates() async {
  final found = <V3LegacyCandidate>[];
  final seen = <String>{};
  Directory? docs;
  Directory? support;
  try {
    docs = await getApplicationDocumentsDirectory();
  } catch (_) {}
  try {
    support = await getApplicationSupportDirectory();
  } catch (_) {}
  final dataDir = support?.path ?? docs?.path ?? '';
  final sep = Platform.pathSeparator;
  final paths = <String>[
    if (docs != null) '${docs.path}${sep}mimox.sqlite',
    if (support != null) '${support.path}${sep}mimox.sqlite',
    if (support != null) '${support.path}${sep}mimox.db',
  ];
  for (final p in paths) {
    if (!seen.add(p.toLowerCase())) continue;
    try {
      if (await File(p).exists()) {
        found.add(V3LegacyCandidate(dbPath: p, legacyDataDir: dataDir));
      }
    } catch (_) {}
  }
  return found;
}

class V3SettingsPage extends StatefulWidget {
  const V3SettingsPage(
    this.c, {
    super.key,
    required this.legacyDetector,
    required this.showCloseToTray,
    this.onCloseToTrayChanged,
    this.focusMigration = false,
    this.remoteTargets,
    this.prefs,
  });

  final V3Controller c;
  final V3LegacyDetector legacyDetector;
  final bool showCloseToTray;
  final FutureOr<void> Function(bool value)? onCloseToTrayChanged;

  /// Scrolls the migration card into view on open (from the overview banner).
  final bool focusMigration;

  /// Saved routers: the remote devices card at the bottom, when given.
  final V3RemoteTargets? remoteTargets;

  /// Theme, palette and home view: the appearance group, when given.
  final V3UiPrefs? prefs;

  @override
  State<V3SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<V3SettingsPage> {
  final _port = TextEditingController();
  final _pass = TextEditingController();
  final _legacyPath = TextEditingController();
  final _migrationCard = GlobalKey();
  String? _legacyDataDir;
  List<V3LegacyCandidate> _legacyCandidates = const [];
  var _detectingLegacy = false;
  Map<String, dynamic>? _shown;

  @override
  void initState() {
    super.initState();
    unawaited(_detectLegacy());
    if (widget.focusMigration) {
      WidgetsBinding.instance.addPostFrameCallback((_) {
        final target = _migrationCard.currentContext;
        if (target != null && target.mounted) {
          unawaited(Scrollable.ensureVisible(target));
        }
      });
    }
  }

  @override
  void dispose() {
    _port.dispose();
    _pass.dispose();
    _legacyPath.dispose();
    super.dispose();
  }

  Future<void> _detectLegacy() async {
    setState(() => _detectingLegacy = true);
    try {
      final found = await widget.legacyDetector();
      if (!mounted) return;
      setState(() {
        _legacyCandidates = found;
        if (_legacyPath.text.isEmpty && found.isNotEmpty) {
          _legacyPath.text = found.first.dbPath;
          _legacyDataDir = found.first.legacyDataDir;
        }
      });
    } finally {
      if (mounted) setState(() => _detectingLegacy = false);
    }
  }

  Future<void> _pickLegacyFile() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择旧版数据库文件'));
    if (file == null || file.path == null || !mounted) return;
    setState(() {
      _legacyPath.text = file.path!;
      _legacyDataDir = null;
    });
  }

  Future<void> _migrateLegacy() async {
    final dbPath = _legacyPath.text.trim();
    if (dbPath.isEmpty) {
      _show(tr('请先选择或填写旧版数据库路径'));
      return;
    }
    // The daemon refuses to overwrite a catalog with data (CatalogNotEmpty)
    // unless replace is confirmed; it backs the catalog up first.
    var replace = widget.c.profiles.isNotEmpty;
    if (await _confirmMigration(replace) != true || !mounted) return;
    var res = await widget.c.migrateLegacy(
      dbPath: dbPath,
      legacyDataDir: _legacyDataDir,
      replace: replace,
    );
    if (res == null &&
        !replace &&
        widget.c.lastErrorCode == 'CatalogNotEmpty') {
      // Overrides or rules without a profile, or data added meanwhile.
      replace = true;
      if (!mounted || await _confirmMigration(replace) != true || !mounted) {
        return;
      }
      res = await widget.c.migrateLegacy(
        dbPath: dbPath,
        legacyDataDir: _legacyDataDir,
        replace: replace,
      );
    }
    if (res != null && mounted) {
      final counts = tr('已迁移 {0} 个配置、{1} 个节点、{2} 条覆写、{3} 条规则', [
        res.profiles,
        res.nodes,
        res.overrides,
        res.rules,
      ]);
      final backup = res.backupPath;
      _show(
        backup == null ? counts : '$counts\n${tr('原有数据已备份到 {0}', [backup])}',
      );
    }
  }

  Future<bool?> _confirmMigration(bool replace) => showDialog<bool>(
    context: context,
    builder: (context) => AlertDialog(
      title: Text(tr('从旧版 MimoX 迁移')),
      content: Text(
        replace
            ? tr(
                '将覆盖当前 V3 中的现有数据（覆盖前会自动备份），并只读导入旧版配置、节点、规则与覆写（不会修改或删除旧版文件）。继续？',
              )
            : tr('将只读导入旧版配置、节点、规则与覆写到 V3（不会修改或删除旧版文件）。继续？'),
        key: replace ? const Key('v3-legacy-replace-warning') : null,
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context, false),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-legacy-confirm'),
          onPressed: () => Navigator.pop(context, true),
          child: Text(replace ? tr('备份并覆盖迁移') : tr('开始只读迁移')),
        ),
      ],
    ),
  );

  void _show(String message) {
    if (mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(message)));
    }
  }

  Future<void> _savePort() async {
    final port = int.tryParse(_port.text.trim());
    if (port == null || port < 1 || port > 65535) {
      _show(tr('端口应为 1 到 65535'));
      return;
    }
    await widget.c.saveSettings({'mixedPort': port});
    if (widget.c.lastError == null) _show(tr('已保存，重新连接后生效'));
  }

  Future<void> _export() async {
    final pass = _pass.text;
    final data = await widget.c.exportBackup(passphrase: pass);
    if (data == null || !mounted) return;
    final stamp = DateTime.now().toIso8601String().substring(0, 10);
    final saved = await FilePicker.saveFile(
      dialogTitle: tr('保存备份'),
      fileName: 'MimoX-v3-$stamp.${pass.isEmpty ? 'zip' : 'mimoxbak'}',
      bytes: data,
    );
    _show(saved == null ? tr('已取消') : tr('备份已保存'));
  }

  Future<void> _import() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择备份'));
    if (file == null) return;
    final bytes = await file.readAsBytes();
    if (!mounted) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('恢复备份')),
        content: Text(tr('恢复会先断开连接，并替换全部配置和设置。继续？')),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('恢复')),
          ),
        ],
      ),
    );
    if (ok != true) return;
    if (await widget.c.importBackup(bytes, passphrase: _pass.text)) {
      _show(tr('已恢复'));
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.managedSettings;
    if (!identical(_shown, s)) {
      _shown = s;
      _port.text = '${s['mixedPort'] ?? ''}';
    }
    final mode = s['mode'] is String ? s['mode'] as String : 'rule';
    Widget toggle(String key, String title) => SwitchListTile(
      contentPadding: EdgeInsets.zero,
      title: Text(title),
      value: s[key] == true,
      onChanged: c.busy || !c.allows('settings.set')
          ? null
          : (v) => c.saveSettings({key: v}),
    );
    // Every card is built eagerly, so the overview banner can scroll the
    // migration card into view.
    return SingleChildScrollView(
      padding: const EdgeInsets.all(16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (widget.prefs case final prefs?) _Appearance(prefs),
          V3Section(
            title: tr('网络'),
            children: [
              Row(
                children: [
                  Expanded(
                    child: TextField(
                      controller: _port,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: tr('混合端口')),
                      onSubmitted: (_) => _savePort(),
                    ),
                  ),
                  const SizedBox(width: 8),
                  FilledButton.tonal(
                    onPressed: c.busy || !c.allows('settings.set')
                        ? null
                        : _savePort,
                    child: Text(tr('保存')),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Text(tr('代理模式')),
                  const SizedBox(width: 16),
                  DropdownButton<String>(
                    value: const ['rule', 'global', 'direct'].contains(mode)
                        ? mode
                        : 'rule',
                    onChanged: c.busy || !c.allows('session.mode')
                        ? null
                        : (v) => c.setRunMode(v!),
                    items: [
                      DropdownMenuItem(value: 'rule', child: Text(tr('规则'))),
                      DropdownMenuItem(value: 'global', child: Text(tr('全局'))),
                      DropdownMenuItem(value: 'direct', child: Text(tr('直连'))),
                    ],
                  ),
                ],
              ),
              toggle('allowLan', tr('允许局域网连接')),
              toggle('ipv6', 'IPv6'),
              toggle('sniffer', tr('域名嗅探')),
              Text(
                tr('代理模式立即生效，其他设置在下次连接或切换时生效'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ),
          if (widget.showCloseToTray && !c.remote)
            V3Section(
              title: tr('桌面行为'),
              children: [
                SwitchListTile(
                  key: const Key('v3-close-to-tray-switch'),
                  contentPadding: EdgeInsets.zero,
                  title: Text(tr('关闭窗口时最小化到托盘')),
                  subtitle: Text(tr('开启后点击窗口关闭按钮会隐藏到系统托盘；可在托盘菜单中选择退出')),
                  value: c.closeToTray,
                  onChanged: (v) {
                    c.setCloseToTray(v);
                    final cb = widget.onCloseToTrayChanged;
                    if (cb != null) unawaited(Future.value(cb(v)));
                  },
                ),
              ],
            ),
          if (c.allows('backup.export') || c.allows('backup.import'))
            V3Section(
              title: tr('备份'),
              children: [
                TextField(
                  controller: _pass,
                  obscureText: true,
                  decoration: InputDecoration(
                    labelText: tr('口令（可选，加密为 .mimoxbak）'),
                  ),
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    FilledButton(
                      onPressed: c.busy || !c.allows('backup.export')
                          ? null
                          : _export,
                      child: Text(tr('导出备份')),
                    ),
                    OutlinedButton(
                      onPressed: c.busy || !c.allows('backup.import')
                          ? null
                          : _import,
                      child: Text(tr('恢复备份')),
                    ),
                  ],
                ),
              ],
            ),
          if (!c.remote)
            V3Section(
              key: _migrationCard,
              title: tr('从旧版 MimoX 迁移'),
              children: [
                Text(
                  tr('只读导入，不会修改或删除旧版数据；如当前已连接请先断开'),
                  key: const Key('v3-legacy-notice'),
                  style: Theme.of(context).textTheme.bodySmall,
                ),
                const SizedBox(height: 8),
                if (_detectingLegacy)
                  Text(tr('正在探测旧版数据库...'))
                else if (_legacyCandidates.isNotEmpty)
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [
                      for (final cand in _legacyCandidates)
                        ActionChip(
                          label: Text(cand.dbPath),
                          onPressed: c.busy
                              ? null
                              : () => setState(() {
                                  _legacyPath.text = cand.dbPath;
                                  _legacyDataDir = cand.legacyDataDir;
                                }),
                        ),
                    ],
                  ),
                const SizedBox(height: 8),
                TextField(
                  key: const Key('v3-legacy-db-path'),
                  controller: _legacyPath,
                  decoration: InputDecoration(
                    labelText: tr('旧版数据库路径（mimox.sqlite / mimox.db）'),
                  ),
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    OutlinedButton(
                      key: const Key('v3-legacy-pick'),
                      onPressed: c.busy ? null : _pickLegacyFile,
                      child: Text(tr('选择旧版数据库文件')),
                    ),
                    FilledButton(
                      key: const Key('v3-legacy-migrate'),
                      onPressed: c.busy ? null : _migrateLegacy,
                      child: Text(tr('开始只读迁移')),
                    ),
                  ],
                ),
                if (c.lastMigrationResult != null) ...[
                  const SizedBox(height: 8),
                  Text(
                    tr('已迁移 {0} 个配置、{1} 个节点、{2} 条覆写、{3} 条规则', [
                      c.lastMigrationResult!.profiles,
                      c.lastMigrationResult!.nodes,
                      c.lastMigrationResult!.overrides,
                      c.lastMigrationResult!.rules,
                    ]),
                    key: const Key('v3-legacy-result'),
                  ),
                ],
              ],
            ),
          V3Section(
            title: tr('关于'),
            children: [
              Text(
                tr('守护进程协议 {0}', [c.hello?.version ?? '?']),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ],
          ),
          if (widget.remoteTargets != null)
            V3RemoteDevicesCard(widget.remoteTargets!),
        ],
      ),
    );
  }
}

/// 外观: theme mode, palette and the home view; this device's own choice,
/// also while a router is shown.
class _Appearance extends StatelessWidget {
  const _Appearance(this.prefs);
  final V3UiPrefs prefs;

  @override
  Widget build(BuildContext context) {
    Widget icon(IconData i, Color c) => IconBadge(i, color: c, size: 34);
    return SettingsGroup(
      key: const Key('v3-appearance'),
      title: tr('外观'),
      margin: const EdgeInsets.only(bottom: 12),
      children: [
        ListTile(
          leading: icon(Icons.dark_mode_rounded, Mimo.indigo),
          title: Text(tr('主题模式')),
          subtitle: prefs.space ? Text(tr('地球模式下所有页面使用太空深色')) : null,
          trailing: SizedBox(
            width: 240,
            child: SlidingSegments<ThemeMode>(
              key: const Key('v3-theme-mode'),
              height: 34,
              radius: 12,
              fontSize: 12.5,
              segments: [
                Segment(ThemeMode.system, tr('跟随系统')),
                Segment(ThemeMode.light, tr('浅色')),
                Segment(ThemeMode.dark, tr('深色')),
              ],
              selected: prefs.themeMode,
              onChanged: (v) => prefs.themeMode = v,
            ),
          ),
        ),
        ListTile(
          leading: icon(Icons.color_lens_rounded, Mimo.violet),
          title: Text(tr('配色方案')),
          trailing: MimoDropdown<String>(
            key: const Key('v3-palette'),
            value: prefs.palette.id,
            items: [
              for (final p in palettes)
                DropdownMenuItem(
                  value: p.id,
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Container(
                        width: 34,
                        height: 18,
                        decoration: BoxDecoration(
                          gradient: LinearGradient(colors: p.accent),
                          borderRadius: BorderRadius.circular(6),
                        ),
                      ),
                      const SizedBox(width: 10),
                      Flexible(
                        child: Text(p.name, overflow: TextOverflow.ellipsis),
                      ),
                    ],
                  ),
                ),
            ],
            onChanged: (v) => prefs.palette = paletteById(v!),
          ),
        ),
        ListTile(
          leading: icon(Icons.space_dashboard_rounded, Mimo.cyan),
          title: Text(tr('首页视图')),
          subtitle: Padding(
            padding: const EdgeInsets.only(top: 8, bottom: 4),
            child: SlidingSegments<V3HomeView>(
              key: const Key('v3-home-view-segments'),
              height: 36,
              radius: 12,
              fontSize: 12.5,
              segments: [
                Segment(V3HomeView.simple, tr('简洁'), icon: Icons.crop_square),
                Segment(
                  V3HomeView.pro,
                  tr('专业仪表盘'),
                  icon: Icons.space_dashboard_outlined,
                ),
                Segment(V3HomeView.earth, tr('3D 地球'), icon: Icons.public),
              ],
              selected: prefs.homeView,
              onChanged: (v) => prefs.homeView = v,
            ),
          ),
        ),
      ],
    );
  }
}
