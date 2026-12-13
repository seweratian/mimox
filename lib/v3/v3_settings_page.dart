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
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag;
import '../ui/widgets.dart' show IconBadge, LogoMark, SettingsGroup;
import 'v3_android_settings.dart';
import 'v3_client.dart' show RuleSet, V3PrivilegedCapabilities;
import 'v3_controller.dart';
import 'v3_home_widgets.dart' show V3TakeoverModes;
import 'v3_remote_ui.dart';
import 'v3_ui_prefs.dart';
import 'v3_rules_page.dart';
import 'v3_startup.dart';
import 'v3_advanced_settings_page.dart';
import 'v3_tools_page.dart';
import 'v3_dns_page.dart';
import 'v3_url_scheme.dart' show V3UrlSchemes;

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
    var replace = widget.c.hasUserData;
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
    final m = Mimo.of(context);
    final note = TextStyle(fontSize: 12, color: m.muted);
    Widget icon(IconData i, [Color? color]) =>
        IconBadge(i, size: 32, color: color);
    Widget toggle(String key, String title, IconData i) => SwitchListTile(
      secondary: icon(i),
      title: Text(title),
      value: s[key] == true,
      onChanged: c.busy || !c.allows('settings.set')
          ? null
          : (v) async {
              if (key == 'allowLan' && v) {
                final creds = await lanCredentials(
                  context,
                  s['lanUser'] as String?,
                );
                if (creds != null && mounted) {
                  await c.saveSettings({
                    key: true,
                    'lanUser': creds.$1,
                    'lanPassword': creds.$2,
                  });
                }
              } else {
                await c.saveSettings({key: v});
              }
            },
    );
    final mode = s['mode'] is String ? s['mode'] as String : 'rule';
    final caps = c.remote ? null : c.capabilities.privileged;

    final general = SettingsGroup(
      title: tr('常规'),
      margin: _groupMargin,
      children: [
        ListTile(
          leading: icon(Icons.lan_rounded, Mimo.cyan),
          title: Text(tr('混合端口')),
          subtitle: Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _port,
                    keyboardType: TextInputType.number,
                    decoration: const InputDecoration(isDense: true),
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
          ),
        ),
        ListTile(
          leading: icon(Icons.alt_route_rounded, Mimo.violet),
          title: Text(tr('代理模式')),
          subtitle: Padding(
            padding: const EdgeInsets.only(top: 8, bottom: 4),
            child: SlidingSegments<String>(
              key: const Key('v3-settings-mode'),
              height: 36,
              radius: 12,
              fontSize: 12.5,
              segments: [
                Segment('rule', tr('规则')),
                Segment('global', tr('全局')),
                Segment('direct', tr('直连')),
              ],
              selected: const ['rule', 'global', 'direct'].contains(mode)
                  ? mode
                  : 'rule',
              onChanged: c.busy || !c.allows('session.mode')
                  ? null
                  : (v) => v == mode ? null : c.setRunMode(v),
            ),
          ),
        ),
        toggle('allowLan', tr('允许局域网连接'), Icons.wifi_tethering_rounded),
        toggle('ipv6', 'IPv6', Icons.six_ft_apart_rounded),
        toggle('sniffer', tr('域名嗅探'), Icons.travel_explore_rounded),
        Padding(
          padding: const EdgeInsets.fromLTRB(18, 8, 16, 12),
          child: Text(tr('代理模式立即生效，其他设置在下次连接或切换时生效'), style: note),
        ),
      ],
    );

    final showTray = widget.showCloseToTray && !c.remote;
    final links = V3UrlSchemes.supported && !c.remote;
    final integration = showTray || caps != null || links
        ? SettingsGroup(
            title: tr('系统集成'),
            margin: _groupMargin,
            children: [
              if (links) ...[
                const StartupTile(),
                ListTile(
                  leading: icon(Icons.admin_panel_settings_outlined),
                  title: Text(tr('安装或卸载服务与驱动')),
                  subtitle: const Text('mimox-svc · WPF / NDIS'),
                  onTap: () => showDialog<void>(
                    context: context,
                    builder: (context) => AlertDialog(
                      scrollable: true,
                      title: Text(tr('安装或卸载服务与驱动')),
                      content: SelectableText(serviceInstructions),
                      actions: [
                        TextButton(
                          onPressed: () => Navigator.pop(context),
                          child: Text(tr('知道了')),
                        ),
                      ],
                    ),
                  ),
                ),
              ],
              if (showTray)
                SwitchListTile(
                  key: const Key('v3-close-to-tray-switch'),
                  secondary: icon(Icons.minimize_rounded),
                  title: Text(tr('关闭窗口时最小化到托盘')),
                  subtitle: Text(tr('开启后点击窗口关闭按钮会隐藏到系统托盘；可在托盘菜单中选择退出')),
                  value: c.closeToTray,
                  onChanged: (v) {
                    c.setCloseToTray(v);
                    final cb = widget.onCloseToTrayChanged;
                    if (cb != null) unawaited(Future.value(cb(v)));
                  },
                ),
              if (links)
                ListTile(
                  leading: icon(Icons.link_rounded, Mimo.cyan),
                  title: Text(tr('订阅链接')),
                  subtitle: Text(
                    tr('mimox:// 与 clash:// 链接由 MimoX 打开，导入前先预览确认'),
                  ),
                ),
              if (caps != null) _PrivilegedTile(c: c, caps: caps),
            ],
          )
        : null;

    final backup = c.allows('backup.export') || c.allows('backup.import')
        ? SettingsGroup(
            title: tr('备份'),
            margin: _groupMargin,
            children: [
              ListTile(
                leading: icon(Icons.backup_rounded, m.fair),
                title: Text(tr('口令（可选，加密为 .mimoxbak）')),
                subtitle: Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: TextField(
                    controller: _pass,
                    obscureText: true,
                    decoration: const InputDecoration(isDense: true),
                  ),
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 10, 16, 12),
                child: Wrap(
                  alignment: WrapAlignment.end,
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    OutlinedButton.icon(
                      onPressed: c.busy || !c.allows('backup.import')
                          ? null
                          : _import,
                      icon: const Icon(Icons.settings_backup_restore, size: 18),
                      label: Text(tr('恢复备份')),
                    ),
                    FilledButton.icon(
                      onPressed: c.busy || !c.allows('backup.export')
                          ? null
                          : _export,
                      icon: const Icon(Icons.save_alt_rounded, size: 18),
                      label: Text(tr('导出备份')),
                    ),
                  ],
                ),
              ),
            ],
          )
        : null;

    final migration = c.remote
        ? null
        : SettingsGroup(
            key: _migrationCard,
            title: tr('从旧版 MimoX 迁移'),
            margin: _groupMargin,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Row(
                      children: [
                        icon(Icons.move_down_rounded, Mimo.indigo),
                        const SizedBox(width: 12),
                        Expanded(
                          child: Text(
                            tr('只读导入，不会修改或删除旧版数据；如当前已连接请先断开'),
                            key: const Key('v3-legacy-notice'),
                            style: note,
                          ),
                        ),
                      ],
                    ),
                    const SizedBox(height: 10),
                    if (_detectingLegacy)
                      Text(tr('正在探测旧版数据库...'), style: note)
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
                        isDense: true,
                      ),
                    ),
                    const SizedBox(height: 10),
                    Wrap(
                      alignment: WrapAlignment.end,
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
              ),
            ],
          );

    final about = SettingsGroup(
      title: tr('关于'),
      margin: _groupMargin,
      children: [
        ListTile(
          leading: const LogoMark(size: 32),
          title: const Text('MimoX'),
          subtitle: Text(tr('守护进程协议 {0}', [c.hello?.version ?? '?'])),
        ),
        ListTile(
          leading: icon(Icons.public_rounded, Mimo.cyan),
          title: Text(tr('地球贴图')),
          subtitle: Text(
            tr(
              'NASA Blue Marble / Black Marble（公有领域）· 云图：Solar System Scope（CC BY 4.0）',
            ),
          ),
        ),
      ],
    );

    final left = <Widget>[
      if (widget.prefs case final prefs?) _Appearance(prefs),
      general,
      if (c.supports('settings.set') || hasTools(c))
        SettingsGroup(
          title: tr('工具'),
          margin: _groupMargin,
          children: [
            if (c.supports('settings.set')) ...[
              ListTile(
                leading: icon(Icons.tune, Mimo.indigo),
                title: Text(tr('高级设置')),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute(builder: (_) => AdvancedSettingsPage(c)),
                ),
              ),
              ListTile(
                leading: icon(Icons.dns_rounded, Mimo.indigo),
                title: Text(tr('DNS 与 TUN')),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute(builder: (_) => DnsPage(c)),
                ),
              ),
            ],
            if (hasTools(c))
              ListTile(
                leading: icon(Icons.handyman_outlined, Mimo.cyan),
                title: Text(tr('工具箱')),
                trailing: const Icon(Icons.chevron_right_rounded),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute(builder: (_) => ToolsPage(c)),
                ),
              ),
          ],
        ),
      ?integration,
      if (c.supports('rule.list') || c.supports('proxifierRule.list'))
        SettingsGroup(
          title: tr('规则'),
          margin: _groupMargin,
          children: [
            if (c.supports('rule.list'))
              ListTile(
                leading: icon(Icons.rule),
                title: Text(tr('自定义规则')),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute(builder: (_) => RulesPage(c)),
                ),
              ),
            if (c.supports('proxifierRule.list'))
              ListTile(
                leading: icon(Icons.apps),
                title: Text(tr('进程规则')),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute(
                    builder: (_) => RulesPage(c, set: RuleSet.process),
                  ),
                ),
              ),
          ],
        ),
      V3AndroidSettingsSection(controller: c, prefs: widget.prefs),
    ];
    final right = <Widget>[
      if (widget.remoteTargets != null)
        Padding(
          padding: _groupMargin,
          child: V3RemoteDevicesCard(widget.remoteTargets!),
        ),
      ?backup,
      ?migration,
      about,
    ];
    // Every group is built eagerly (no lazy list), so the overview banner
    // can scroll the migration card into view.
    return LayoutBuilder(
      builder: (context, box) {
        final two = twoColumns(box.maxWidth);
        Widget col(List<Widget> w) =>
            Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: w);
        return LayoutSwitchFade(
          layout: two,
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
            child: two
                ? Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: col(left)),
                      const SizedBox(width: 16),
                      Expanded(child: col(right)),
                    ],
                  )
                : col([...left, ...right]),
          ),
        );
      },
    );
  }
}

const _groupMargin = EdgeInsets.only(bottom: 16);

/// The Windows privileged service (mimox-svc): whether it answers, its
/// protocol and what it can do, and the takeover in use. The detailed
/// choices (stack, rules) are in the home page's session details.
class _PrivilegedTile extends StatelessWidget {
  const _PrivilegedTile({required this.c, required this.caps});
  final V3Controller c;
  final V3PrivilegedCapabilities caps;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final ok = caps.serviceAvailable;
    return Padding(
      key: const Key('v3-settings-privileged'),
      padding: const EdgeInsets.fromLTRB(16, 12, 16, 14),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              IconBadge(
                Icons.admin_panel_settings_rounded,
                size: 32,
                color: ok ? m.good : m.fair,
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      tr('特权模式'),
                      style: const TextStyle(fontWeight: FontWeight.w600),
                    ),
                    const SizedBox(height: 4),
                    Wrap(
                      spacing: 6,
                      runSpacing: 4,
                      children: [
                        Tag(
                          ok ? 'mimox-svc' : tr('服务未就绪'),
                          color: ok ? m.good : m.fair,
                        ),
                        if (ok && caps.serviceVersion.isNotEmpty)
                          Tag(tr('协议 v{0}', [caps.serviceVersion])),
                        if (caps.tunSupported) Tag('TUN', color: Mimo.cyan),
                        if (caps.proxifierSupported)
                          Tag(
                            caps.ndisAvailable ? 'NDIS' : tr('NDIS 未就绪'),
                            color: caps.ndisAvailable ? Mimo.violet : m.muted,
                          ),
                      ],
                    ),
                  ],
                ),
              ),
            ],
          ),
          if (V3TakeoverModes.available(c)) ...[
            const SizedBox(height: 12),
            V3TakeoverModes(c),
          ],
          const SizedBox(height: 6),
          Text(
            tr('关闭 / TUN / 进程代理；再点一次已选的模式即关闭。规则与网络栈在首页「会话详情」中设置'),
            style: TextStyle(fontSize: 12, color: m.muted),
          ),
        ],
      ),
    );
  }
}

/// 外观: theme mode, palette, home view and language; this device's own
/// choice, also while a router is shown.
class _Appearance extends StatelessWidget {
  const _Appearance(this.prefs);
  final V3UiPrefs prefs;

  @override
  Widget build(BuildContext context) {
    Widget icon(IconData i, Color c) => IconBadge(i, color: c, size: 32);
    return SettingsGroup(
      key: const Key('v3-appearance'),
      title: tr('外观'),
      margin: _groupMargin,
      children: [
        // Always the first entry, in every mode, as 1.0.x had it.
        ListTile(
          leading: icon(Icons.tune_rounded, Mimo.violet),
          title: Text(tr('界面模式')),
          // The selector sits under the title so long translations still fit.
          subtitle: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(switch (prefs.homeView) {
                V3HomeView.earth => tr('地球：首页是地球，节点按地区显示为地标'),
                V3HomeView.simple => tr('标准'),
                V3HomeView.pro => tr('高级：显示全部开发和调试入口'),
              }),
              const SizedBox(height: 8),
              SlidingSegments<V3HomeView>(
                key: const Key('v3-ui-mode'),
                height: 36,
                radius: 12,
                fontSize: 12.5,
                segments: [
                  Segment(V3HomeView.earth, tr('地球'), icon: Icons.public),
                  Segment(V3HomeView.simple, tr('标准')),
                  Segment(V3HomeView.pro, tr('高级')),
                ],
                selected: prefs.homeView,
                onChanged: (v) => prefs.homeView = v,
              ),
              const SizedBox(height: 4),
            ],
          ),
        ),
        ListTile(
          leading: icon(Icons.dark_mode_rounded, Mimo.indigo),
          title: Text(tr('主题模式')),
          subtitle: Padding(
            padding: const EdgeInsets.only(top: 8, bottom: 4),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                SlidingSegments<ThemeMode>(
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
                if (prefs.space) ...[
                  const SizedBox(height: 6),
                  Text(tr('地球模式下所有页面使用太空深色')),
                ],
              ],
            ),
          ),
        ),
        ListTile(
          leading: icon(Icons.color_lens_rounded, Mimo.violet),
          title: Text(tr('配色方案')),
          subtitle: Padding(
            padding: const EdgeInsets.only(top: 10, bottom: 4),
            child: _PaletteSwatches(prefs),
          ),
        ),
        ListTile(
          leading: icon(Icons.translate_rounded, Mimo.cyan),
          title: Text(tr('语言')),
          trailing: MimoDropdown<String>(
            key: const Key('v3-language'),
            value: prefs.language,
            items: [
              DropdownMenuItem(value: 'system', child: Text(tr('跟随系统'))),
              DropdownMenuItem(value: 'zh', child: Text(tr('中文'))),
              const DropdownMenuItem(value: 'en', child: Text('English')),
            ],
            onChanged: (v) => prefs.language = v!,
          ),
        ),
      ],
    );
  }
}

/// Every palette as a round gradient swatch; the chosen one ringed.
class _PaletteSwatches extends StatelessWidget {
  const _PaletteSwatches(this.prefs);
  final V3UiPrefs prefs;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return Wrap(
      key: const Key('v3-palette'),
      spacing: 10,
      runSpacing: 10,
      children: [
        for (final p in palettes)
          Tooltip(
            message: p.name,
            child: InkWell(
              key: Key('v3-palette-${p.id}'),
              customBorder: const CircleBorder(),
              onTap: () => prefs.palette = p,
              child: AnimatedContainer(
                duration: const Duration(milliseconds: 180),
                curve: Curves.easeOutCubic,
                width: 34,
                height: 34,
                padding: const EdgeInsets.all(3),
                decoration: BoxDecoration(
                  shape: BoxShape.circle,
                  border: Border.all(
                    color: p.id == prefs.palette.id
                        ? cs.primary
                        : Colors.transparent,
                    width: 2,
                  ),
                ),
                child: DecoratedBox(
                  decoration: BoxDecoration(
                    shape: BoxShape.circle,
                    gradient: LinearGradient(
                      begin: Alignment.topLeft,
                      end: Alignment.bottomRight,
                      colors: p.accent,
                    ),
                  ),
                  child: p.id == prefs.palette.id
                      ? const Icon(
                          Icons.check_rounded,
                          size: 16,
                          color: Colors.white,
                        )
                      : null,
                ),
              ),
            ),
          ),
      ],
    );
  }
}
