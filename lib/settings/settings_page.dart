// The settings page: appearance, network and mode, desktop behaviour,
// backups and updates.

import 'dart:async';
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';

import '../api/client.dart'
    show ManagedSettings, RuleSet, PrivilegedCapabilities;
import '../home/takeover_modes.dart';
import '../l10n/l10n.dart';
import '../platform/desktop_shell.dart' show DesktopShell;
import '../platform/login_start.dart';
import '../platform/startup.dart';
import '../profiles/rules_page.dart';
import '../session/controller.dart';
import '../session/ui_prefs.dart';
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag, snack;
import '../ui/mimo_dropdown.dart';
import '../ui/palettes.dart';
import '../ui/segments.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, LogoMark, SettingsGroup;
import 'advanced_settings_page.dart';
import 'android_settings.dart';
import 'backup_page.dart';
import 'dns_page.dart';
import 'remote_ui.dart';
import 'tools_page.dart';
import 'update_ui.dart';

class SettingsPage extends StatefulWidget {
  const SettingsPage(
    this.c, {
    super.key,
    required this.showCloseToTray,
    this.onCloseToTrayChanged,
    this.remoteTargets,
    this.prefs,
  });

  final AppController c;
  final bool showCloseToTray;
  final Future<void> Function(bool value)? onCloseToTrayChanged;

  /// Saved routers: the remote devices card at the bottom, when given.
  final RemoteTargets? remoteTargets;

  /// Theme, palette and home view: the appearance group, when given.
  final UiPrefs? prefs;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  final _port = TextEditingController();

  ManagedSettings? _shown;

  @override
  void dispose() {
    _port.dispose();
    super.dispose();
  }

  void _show(String message) {
    if (mounted) {
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(message)));
    }
  }

  Future<void> _savePort() async {
    final text = _port.text.trim();
    final port = text.isEmpty ? 7890 : int.tryParse(text);
    if (!validProxyPort(context, widget.c.settings, 'mixedPort', port)) {
      return;
    }
    await widget.c.saveSettings({'mixedPort': port});
    if (widget.c.displayError == null) _show(tr('已保存，重新连接后生效'));
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.settings;
    if (!identical(_shown, s)) {
      _shown = s;
      _port.text = '${s.mixedPort}';
    }
    final m = Mimo.of(context);
    final note = TextStyle(fontSize: 12, color: m.muted);
    Widget icon(IconData i, [Color? color]) =>
        IconBadge(i, size: 32, color: color);
    Widget toggle(
      String key,
      bool value,
      String title,
      IconData i, {
      String? note,
    }) => SwitchListTile(
      secondary: icon(i),
      title: Text(title),
      subtitle: note == null ? null : Text(note),
      value: value,
      onChanged: c.busy || !c.allows('settings.set')
          ? null
          : (v) => c.saveSettings({key: v}),
    );
    final mode = s.mode;
    final caps = c.localCapture;

    final general = SettingsGroup(
      title: tr('常规'),
      margin: _groupMargin,
      children: [
        if (c.allows('settings.set'))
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
                      decoration: InputDecoration(
                        isDense: true,
                        hintText: tr('默认 7890（填 0 自动分配）'),
                      ),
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
              key: const Key('settings-mode'),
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
        if (c.allows('settings.set')) ...[
          LanSharingTile(c),
          toggle('ipv6', s.ipv6, 'IPv6', Icons.six_ft_apart_rounded),
          toggle(
            'sniffer',
            s.sniffer,
            tr('域名嗅探'),
            Icons.travel_explore_rounded,
            note: tr('让域名规则对直接连 IP 的应用也生效；订阅自带嗅探设置时以订阅为准'),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(18, 8, 16, 12),
            child: Text(tr('代理模式立即生效，其他设置在下次连接或切换时生效'), style: note),
          ),
        ],
      ],
    );

    final processRules =
        c.canConfigureProcesses ||
        (caps != null && c.supports('proxifierRule.list'));
    final showTray = widget.showCloseToTray && !c.remote;
    final desktop = DesktopShell.integrated && !c.remote;
    final integration = showTray || caps != null || desktop
        ? SettingsGroup(
            title: tr('系统集成'),
            margin: _groupMargin,
            children: [
              if (desktop) const StartupTile(),
              if (desktop)
                ListTile(
                  leading: icon(Icons.admin_panel_settings_outlined),
                  title: Text(serviceSetupTitle),
                  subtitle: Text(
                    Platform.isWindows
                        ? 'mimox-svc · WPF / NDIS'
                        : 'mimox-svc · TUN',
                  ),
                  onTap: () => showServiceSetup(context, c),
                ),
              if (showTray)
                SwitchListTile(
                  key: const Key('close-to-tray-switch'),
                  secondary: icon(Icons.minimize_rounded),
                  title: Text(tr('关闭窗口时最小化到托盘')),
                  subtitle: Text(tr('开启后点击窗口关闭按钮会隐藏到系统托盘；可在托盘菜单中选择退出')),
                  value: c.closeToTray,
                  onChanged: (v) async {
                    c.setCloseToTray(v);
                    try {
                      await widget.onCloseToTrayChanged?.call(v);
                    } catch (_) {
                      if (context.mounted) {
                        snack(context, tr('设置没有保存，重新启动后会恢复原样'));
                      }
                    }
                  },
                ),
              if (desktop)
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

    final backup =
        c.allows('backup.export') || c.allows('backup.import') || hasCloud(c)
        ? SettingsGroup(
            title: tr('备份'),
            margin: _groupMargin,
            children: [
              ListTile(
                leading: icon(Icons.backup_rounded, m.fair),
                title: Text(tr('备份与恢复')),
                subtitle: Text(hasCloud(c) ? tr('WebDAV 加密云同步') : tr('本地备份')),
                trailing: const Icon(Icons.chevron_right),
                onTap: () => Navigator.push(
                  context,
                  MaterialPageRoute<void>(builder: (_) => BackupPage(c)),
                ),
              ),
            ],
          )
        : null;

    final about = SettingsGroup(
      title: tr('关于'),
      margin: _groupMargin,
      children: [
        ListTile(
          leading: const LogoMark(size: 32),
          title: const Text('MimoX'),
          subtitle: Text(tr('守护进程协议 {0}', [c.hello?.version ?? '?'])),
        ),
        if (!c.remote &&
            c.supports('update.check') &&
            c.supports('update.download'))
          if (UpdateScope.of(context) case final updates?)
            UpdateTiles(s: updates, icon: icon),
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
      if (c.allows('settings.set') || c.allows('session.mode')) general,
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
                title: Text(
                  c.localCapture != null ? tr('DNS 与 TUN') : tr('DNS'),
                ),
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
      if (c.supports('rule.list') || processRules)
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
            if (processRules)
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
      AndroidSettingsSection(controller: c, prefs: widget.prefs),
    ];
    final right = <Widget>[
      if (widget.remoteTargets != null)
        Padding(
          padding: _groupMargin,
          child: RemoteDevicesCard(widget.remoteTargets!),
        ),
      ?backup,
      about,
    ];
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
  final AppController c;
  final PrivilegedCapabilities caps;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final ok = caps.canTun || caps.canProxify;
    return Padding(
      key: const Key('settings-privileged'),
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
                        if (caps.serviceVersion.isNotEmpty)
                          Tag(tr('协议 v{0}', [caps.serviceVersion])),
                        if (caps.tunSupported) Tag('TUN', color: Mimo.cyan),
                        if (caps.canProxify) Tag('NDIS', color: Mimo.violet),
                      ],
                    ),
                  ],
                ),
              ),
            ],
          ),
          if (TakeoverModes.available(c)) ...[
            const SizedBox(height: 12),
            TakeoverModes(c),
          ],
        ],
      ),
    );
  }
}

/// 外观: theme mode, palette, home view and language; this device's own
/// choice, also while a router is shown.
class _Appearance extends StatelessWidget {
  const _Appearance(this.prefs);
  final UiPrefs prefs;

  @override
  Widget build(BuildContext context) {
    Widget icon(IconData i, Color c) => IconBadge(i, color: c, size: 32);
    return SettingsGroup(
      key: const Key('appearance'),
      title: tr('外观'),
      margin: _groupMargin,
      children: [
        // Always the first entry, in every mode.
        ListTile(
          leading: icon(Icons.tune_rounded, Mimo.violet),
          title: Text(tr('界面模式')),
          // The selector sits under the title so long translations still fit.
          subtitle: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(switch (prefs.homeView) {
                HomeView.earth => tr('地球：首页是地球，节点按地区显示为地标'),
                HomeView.simple => tr('标准'),
                HomeView.pro => tr('高级：显示全部开发和调试入口'),
              }),
              const SizedBox(height: 8),
              SlidingSegments<HomeView>(
                key: const Key('ui-mode'),
                height: 36,
                radius: 12,
                fontSize: 12.5,
                segments: [
                  Segment(HomeView.earth, tr('地球'), icon: Icons.public),
                  Segment(HomeView.simple, tr('标准')),
                  Segment(HomeView.pro, tr('高级')),
                ],
                selected: prefs.homeView,
                onChanged: (v) => prefs.homeView = v,
              ),
              const SizedBox(height: 4),
            ],
          ),
        ),
        ListTile(
          leading: icon(Icons.translate_rounded, Mimo.cyan),
          title: Text(tr('语言')),
          trailing: MimoDropdown<String>(
            key: const Key('language'),
            value: prefs.language,
            items: [
              DropdownMenuItem(value: 'system', child: Text(tr('跟随系统'))),
              DropdownMenuItem(value: 'zh', child: Text(tr('中文'))),
              const DropdownMenuItem(value: 'en', child: Text('English')),
            ],
            onChanged: (v) => prefs.language = v!,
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
                  key: const Key('theme-mode'),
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
      ],
    );
  }
}

/// Every palette as a round gradient swatch; the chosen one ringed.
class _PaletteSwatches extends StatelessWidget {
  const _PaletteSwatches(this.prefs);
  final UiPrefs prefs;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    return Wrap(
      key: const Key('palette'),
      spacing: 10,
      runSpacing: 10,
      children: [
        for (final p in palettes)
          Tooltip(
            message: p.name,
            child: InkWell(
              key: Key('palette-${p.id}'),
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
