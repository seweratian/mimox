// 设置 → Android: the VPN options v2rayNG / NekoBox have, the quick
// settings tiles with a guide per phone maker, the notification card,
// connect, light mode, background UI sleep and the dynamic accent. Shown
// only on Android and only for this device, never for a router.

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../platform/android_platform.dart';
import '../session/controller.dart';
import '../session/ui_prefs.dart';
import '../ui/common.dart' show push, snack;
import '../ui/segments.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, SettingsGroup, SettingTitle;
import 'android_vpn_page.dart';

class AndroidSettingsSection extends StatefulWidget {
  const AndroidSettingsSection({
    super.key,
    required this.controller,
    this.prefs,
    this.platform,
  });

  final AppController controller;

  /// Light mode, background sleep and dynamic colour live here, when given.
  final UiPrefs? prefs;

  /// Defaults to [AndroidPlatform.current]: null off Android, which hides
  /// the section.
  final AndroidPlatform? platform;

  @override
  State<AndroidSettingsSection> createState() => _AndroidSettingsSectionState();
}

class _AndroidSettingsSectionState extends State<AndroidSettingsSection> {
  AndroidVpnPrefs? _vpn;
  CardMode? _card;
  bool _accent = false;
  Object? _error;

  AndroidPlatform? get _platform => widget.platform ?? AndroidPlatform.current;

  bool get _shown => _platform != null && !widget.controller.remote;

  @override
  void initState() {
    super.initState();
    if (_shown) unawaited(_load());
  }

  Future<void> _load() async {
    final p = _platform!;
    try {
      final vpn = await p.getVpnPrefs();
      final card = await p.getCardMode();
      final accent = await p.systemAccent();
      if (!mounted) return;
      setState(() {
        _vpn = vpn;
        _card = card;
        _accent = accent != null;
        _error = null;
      });
    } on Object catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  /// Ends once every VPN option set so far is saved, or failed to be.
  Future<void> _saved = Future.value();

  /// Saves one VPN option over those set before it, which may still be on
  /// their way: the host takes the whole of them each time.
  void _setVpn(AndroidVpnPrefs Function(AndroidVpnPrefs now) change) {
    final platform = _platform!;
    _saved = _saved.then((_) => _saveVpn(platform, change));
  }

  /// Saves also once the page is left. A live VPN takes an option of its
  /// tunnel when rebuilt, so offer that.
  Future<void> _saveVpn(
    AndroidPlatform platform,
    AndroidVpnPrefs Function(AndroidVpnPrefs now) change,
  ) async {
    final before = _vpn!, next = change(before);
    try {
      await platform.setVpnPrefs(next);
    } on Object catch (e) {
      if (mounted) snack(context, tr('保存失败：{0}', ['$e']));
      return;
    }
    _vpn = next;
    if (!mounted) return;
    setState(() {});
    final tunnel = next.startOnBoot == before.startOnBoot;
    final c = widget.controller;
    if (!c.serving || !tunnel) return;
    ScaffoldMessenger.of(context)
      ..hideCurrentSnackBar()
      ..showSnackBar(
        SnackBar(
          behavior: SnackBarBehavior.floating,
          content: Text(tr('这个设置在下次连接时生效')),
          action: SnackBarAction(
            label: tr('重新连接'),
            onPressed: () => unawaited(reconnectSession(c)),
          ),
        ),
      );
  }

  Future<void> _openPerApp() async {
    // The page reads all the VPN options and saves them back.
    await _saved;
    if (!mounted) return;
    await push<void>(
      context,
      AndroidVpnPage(controller: widget.controller, platform: _platform!),
    );
    // The page saved or not: read what :core will use.
    try {
      final vpn = await _platform!.getVpnPrefs();
      if (mounted) setState(() => _vpn = vpn);
    } on Object {
      // Keep what is shown.
    }
  }

  @override
  Widget build(BuildContext context) {
    if (!_shown) return const SizedBox.shrink();
    final p = _platform!;
    final m = Mimo.of(context);
    Widget icon(IconData i, [Color? color]) =>
        IconBadge(i, size: 32, color: color);
    final vpn = _vpn;
    final c = widget.controller;
    final port = c.settings.mixedPort;

    final vpnGroup = SettingsGroup(
      title: 'VPN',
      margin: const EdgeInsets.only(bottom: 16),
      children: [
        if (_error != null)
          ListTile(
            leading: icon(Icons.error_outline_rounded, m.bad),
            title: Text(tr('读取失败：{0}', ['$_error'])),
            trailing: TextButton(onPressed: _load, child: Text(tr('重试'))),
          ),
        ListTile(
          key: const Key('android-perapp'),
          leading: icon(Icons.apps_rounded, Mimo.violet),
          title: SettingTitle(
            tr('分应用代理'),
            help: tr(
              '选择哪些应用走代理，没选中的应用像没开 VPN 一样上网。\n\n国内应用卡顿、银行应用拒绝使用时，把它们排除即可。对两种内核都有效。',
            ),
          ),
          subtitle: vpn == null
              ? null
              : Text(switch (vpn.perAppMode) {
                  PerAppMode.all => tr('全部应用走代理'),
                  PerAppMode.bypass => tr('黑名单：{0} 个应用不走代理', [
                    vpn.packages.length,
                  ]),
                  PerAppMode.only => tr('白名单：只有 {0} 个应用走代理', [
                    vpn.packages.length,
                  ]),
                }),
          trailing: const Icon(Icons.chevron_right_rounded),
          onTap: vpn == null ? null : _openPerApp,
        ),
        SwitchListTile(
          key: const Key('android-allow-bypass'),
          secondary: icon(Icons.alt_route_rounded),
          title: SettingTitle(
            tr('允许应用绕过 VPN'),
            help: tr(
              '开启后，应用可以自己申请不经过 VPN。只有应用主动这样做才有区别，大多数应用不会。\n\n不想有流量漏到 VPN 外面，就保持关闭。',
            ),
          ),
          subtitle: Text(tr('应用可以自己选择不走 VPN（例如部分银行、游戏加速器）；默认关闭更严格')),
          value: vpn?.allowBypass ?? false,
          onChanged: vpn == null
              ? null
              : (v) => _setVpn((now) => now.copyWith(allowBypass: v)),
        ),
        SwitchListTile(
          key: const Key('android-bypass-lan'),
          secondary: icon(Icons.lan_outlined),
          title: SettingTitle(
            tr('绕过局域网'),
            help: tr('访问家里的设备时直接连接，不经过 VPN。\n\n开着 VPN 找不到打印机、NAS 或不能投屏时，请打开它。'),
          ),
          subtitle: Text(tr('局域网地址（打印机、NAS、投屏）不进入 VPN')),
          value: vpn?.bypassLan ?? false,
          onChanged: vpn == null
              ? null
              : (v) => _setVpn((now) => now.copyWith(bypassLan: v)),
        ),
        SwitchListTile(
          key: const Key('android-http-proxy'),
          secondary: icon(Icons.http_rounded),
          title: SettingTitle(
            tr('附加 HTTP 代理'),
            help: tr(
              '让支持系统代理的应用（如浏览器）直接把请求交给 MimoX，少走一层转换，可能更快更省电。\n\n个别应用因此联网异常时请关闭。',
            ),
          ),
          subtitle: Text(
            tr('给 VPN 附带 127.0.0.1:{0} 的 HTTP 代理，读取系统代理的应用直接走它（Android 10+）', [
              port,
            ]),
          ),
          value: vpn?.appendHttpProxy ?? false,
          onChanged: vpn == null
              ? null
              : (v) => _setVpn((now) => now.copyWith(appendHttpProxy: v)),
        ),
        SwitchListTile(
          key: const Key('android-ipv6'),
          secondary: icon(Icons.six_ft_apart_rounded),
          title: SettingTitle(
            tr('TUN IPv6'),
            help: tr(
              '让 VPN 也接管 IPv6 流量。设置页的 IPv6 也要打开才有用。\n\n关闭后 VPN 只提供 IPv4；网络有 IPv6 时，系统会让应用改用 IPv4。',
            ),
          ),
          subtitle: Text(tr('配置也开启 IPv6 时，VPN 才分配 IPv6 地址和路由')),
          value: vpn?.ipv6 ?? true,
          onChanged: vpn == null
              ? null
              : (v) => _setVpn((now) => now.copyWith(ipv6: v)),
        ),
        SwitchListTile(
          key: const Key('android-boot'),
          secondary: icon(Icons.power_settings_new_rounded),
          title: Text(tr('开机后自动连接')),
          subtitle: Text(
            tr(
              '手机重启并解锁后，自动连上次的配置。小米、OPPO、vivo、华为等手机默认会拦截，还要在系统的应用设置里允许 MimoX「自启动」',
            ),
          ),
          value: vpn?.startOnBoot ?? false,
          onChanged: vpn == null
              ? null
              : (v) => _setVpn((now) => now.copyWith(startOnBoot: v)),
        ),
        ListTile(
          key: const Key('android-vpn-settings'),
          leading: icon(Icons.vpn_lock_outlined),
          title: SettingTitle(
            tr('系统 VPN 设置'),
            help: tr(
              '打开系统页面。「始终开启」让系统自动保持 VPN；「屏蔽未使用 VPN 的连接」在 VPN 断开时禁止一切联网，防止泄露。\n\n开了屏蔽后，断开 MimoX 就会完全没有网络，这是正常现象。',
            ),
          ),
          subtitle: Text(tr('「始终开启的 VPN」和「屏蔽未使用 VPN 的连接」在系统里设置')),
          trailing: const Icon(Icons.open_in_new_rounded, size: 18),
          onTap: () => unawaited(p.openVpnSettings()),
        ),
      ],
    );

    final card = _card;
    final notifyGroup = SettingsGroup(
      title: tr('通知与快捷开关'),
      margin: const EdgeInsets.only(bottom: 16),
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 12, 16, 12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  icon(Icons.notifications_active_outlined, Mimo.violet),
                  const SizedBox(width: 14),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          tr('通知栏控制卡片'),
                          style: Theme.of(context).textTheme.bodyLarge,
                        ),
                        const SizedBox(height: 2),
                        Text(
                          switch (card ?? CardMode.card) {
                            CardMode.media => tr(
                              '固定在通知栏媒体区，⏮ ⏭ 切换节点、中间按钮连接 / 断开（会与音乐播放器共用位置）',
                            ),
                            CardMode.plain => tr('显示当前节点和实时网速的精简通知，断开即消失'),
                            CardMode.card => tr(
                              '标准系统通知按钮（不抢占音乐播放器、不每秒刷新防折叠），支持断开和切换节点',
                            ),
                          },
                          style: Theme.of(context).textTheme.bodySmall
                              ?.copyWith(color: m.muted),
                        ),
                      ],
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 10),
              SlidingSegments<CardMode>(
                key: const Key('android-card-mode'),
                segments: [
                  Segment(CardMode.card, tr('原生卡片')),
                  Segment(CardMode.media, tr('媒体卡片')),
                  Segment(CardMode.plain, tr('普通通知')),
                ],
                selected: card,
                onChanged: card == null
                    ? null
                    : (v) async {
                        try {
                          await p.setCardMode(v);
                        } on Object catch (e) {
                          if (context.mounted) {
                            snack(context, tr('保存失败：{0}', ['$e']));
                          }
                          return;
                        }
                        if (!mounted) return;
                        setState(() => _card = v);
                        if (c.serving && context.mounted) {
                          snack(context, tr('通知栏样式已立即生效'));
                        }
                      },
              ),
            ],
          ),
        ),
        if (card == CardMode.card)
          ListTile(
            key: const Key('android-notify-settings'),
            leading: icon(Icons.tune_rounded, Mimo.cyan),
            title: Text(tr('防折叠 / 通知设置')),
            subtitle: Text(
              tr(
                '若在澎湃 OS 等系统上跨夜被归入「更多通知」，长按卡片点「设为重要 / 移出更多通知」，或点此进通知设置关闭过滤即可永久置顶',
              ),
            ),
            trailing: const Icon(Icons.open_in_new_rounded, size: 18),
            onTap: () => unawaited(p.openNotificationSettings()),
          ),
        ListTile(
          key: const Key('android-tiles'),
          leading: icon(Icons.toggle_on_outlined, Mimo.cyan),
          title: Text(tr('通知栏快捷开关')),
          subtitle: Text(tr('下拉控制中心就能开关 VPN 或弹窗切换节点，不用打开 MimoX')),
          trailing: const Icon(Icons.chevron_right_rounded),
          onTap: () => unawaited(showTileGuide(context, p)),
        ),
        ListTile(
          key: const Key('android-widget'),
          leading: icon(Icons.widgets_outlined, Mimo.cyan),
          title: Text(tr('桌面小组件')),
          subtitle: Text(tr('在桌面上看连接状态和当前节点，点一下就能连接或断开')),
          trailing: const Icon(Icons.add_rounded),
          onTap: () async {
            if (!await p.requestWidget() && context.mounted) {
              snack(context, tr('这个桌面不支持直接添加：长按桌面空白处，在小组件里找到 MimoX'));
            }
          },
        ),
      ],
    );

    final prefs = widget.prefs;
    final uiGroup = prefs == null
        ? null
        : ListenableBuilder(
            listenable: prefs,
            builder: (context, _) => SettingsGroup(
              title: tr('省电与外观'),
              margin: const EdgeInsets.only(bottom: 16),
              children: [
                SwitchListTile(
                  key: const Key('android-light-mode'),
                  secondary: icon(Icons.energy_savings_leaf_outlined, m.good),
                  title: Text(tr('省电模式')),
                  subtitle: Text(
                    prefs.systemPowerSave
                        ? tr('已跟随系统开启')
                        : tr('暂停地球漂移和呼吸光效，系统省电时自动开启'),
                  ),
                  value: prefs.lightMode,
                  onChanged: prefs.systemPowerSave
                      ? null
                      : (v) => prefs.lightMode = v,
                ),
                SwitchListTile(
                  key: const Key('android-sleep'),
                  secondary: icon(Icons.bolt_rounded, Mimo.cyan),
                  title: Text(tr('后台省电模式')),
                  subtitle: Text(
                    tr(
                      '已连接并退到后台后自动关闭界面进程，仅保留独立 VPN 内核、控制卡片与磁贴（不断网、不中断听歌，省约 100 MB 内存）',
                    ),
                  ),
                  value: prefs.backgroundSleep,
                  onChanged: (v) => prefs.backgroundSleep = v,
                ),
                if (prefs.backgroundSleep)
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      children: [
                        Text(
                          tr('退到后台等待时间（切回会取消；未连接时不退出）'),
                          style: Theme.of(context).textTheme.bodySmall
                              ?.copyWith(color: m.muted),
                        ),
                        const SizedBox(height: 8),
                        SlidingSegments<int>(
                          key: const Key('android-sleep-delay'),
                          segments: [
                            Segment(15, tr('15 秒')),
                            Segment(30, tr('30 秒')),
                            Segment(60, tr('60 秒')),
                          ],
                          selected: prefs.backgroundSleepSeconds,
                          onChanged: (v) => prefs.backgroundSleepSeconds = v,
                        ),
                      ],
                    ),
                  ),
                SwitchListTile(
                  key: const Key('android-dynamic-color'),
                  secondary: icon(Icons.palette_rounded, Mimo.pink),
                  title: Text(tr('动态取色')),
                  subtitle: Text(
                    _accent
                        ? tr('强调色跟随壁纸（Android 12+）')
                        : tr('需要 Android 12 及以上，当前使用所选配色'),
                  ),
                  value: _accent && prefs.dynamicColor,
                  onChanged: _accent ? (v) => prefs.dynamicColor = v : null,
                ),
              ],
            ),
          );

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [vpnGroup, notifyGroup, ?uiGroup],
    );
  }
}

/// 通知栏快捷开关: whether the tiles are added, buttons to ask the system to
/// add them, the steps for the phone's maker when it does not (HyperOS,
/// ColorOS, OriginOS, HarmonyOS), and the auto-start page the tiles need there.
Future<void> showTileGuide(
  BuildContext context,
  AndroidPlatform platform,
) async {
  final TileInfo info;
  try {
    info = await platform.tileInfo();
  } on Object catch (e) {
    if (context.mounted) snack(context, tr('读取失败：{0}', ['$e']));
    return;
  }
  if (!context.mounted) return;
  await showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    constraints: const BoxConstraints(maxWidth: 560),
    builder: (_) => TileGuide(platform: platform, info: info),
  );
}

class TileGuide extends StatefulWidget {
  const TileGuide({super.key, required this.platform, required this.info});
  final AndroidPlatform platform;
  final TileInfo info;

  @override
  State<TileGuide> createState() => _TileGuideState();
}

class _TileGuideState extends State<TileGuide> {
  late bool _added = widget.info.added;
  late bool _nodeAdded = widget.info.nodeAdded;
  bool _askingMain = false;
  bool _askingNode = false;
  String? _note;

  Future<void> _ask({required bool node}) async {
    setState(() {
      if (node) {
        _askingNode = true;
      } else {
        _askingMain = true;
      }
      _note = null;
    });
    String r;
    try {
      r = node
          ? await widget.platform.requestNodeTile()
          : await widget.platform.requestTile();
    } on Object {
      r = 'manual';
    }
    if (!mounted) return;
    setState(() {
      if (node) {
        _askingNode = false;
      } else {
        _askingMain = false;
      }
      switch (r) {
        case 'added' || 'already':
          if (node) {
            _nodeAdded = true;
          } else {
            _added = true;
          }
          _note = tr('已添加到快捷开关');
        case 'declined':
          _note = tr('没有添加');
        default:
          _note = tr('系统没有弹出添加提示，请按下面的步骤手动添加');
      }
    });
  }

  List<String> get _steps => switch (widget.info.brand) {
    'xiaomi' => [
      tr('从屏幕右上角下拉，打开控制中心'),
      tr('点右上角的编辑（铅笔）图标'),
      tr('在下方「更多开关」里找到 MimoX，点它或拖到上方'),
    ],
    'oppo' => [
      tr('从屏幕顶部下拉两次，展开控制中心'),
      tr('点右上角的编辑（铅笔）图标'),
      tr('在下方找到 MimoX，长按拖到上方'),
    ],
    'vivo' => [
      tr('从屏幕右上角下拉，打开控制中心'),
      tr('点右上角的编辑图标（部分版本在设置 → 控制中心 → 编辑开关）'),
      tr('找到 MimoX，点它或拖到上方'),
    ],
    'huawei' => [tr('从屏幕右上角下拉，打开控制中心'), tr('点编辑（铅笔）图标'), tr('找到 MimoX，拖到上方')],
    _ => [tr('下拉通知栏两次，展开快捷设置'), tr('点编辑（铅笔）图标'), tr('找到 MimoX，长按拖到上方')],
  };

  bool get _vendor =>
      const {'xiaomi', 'oppo', 'vivo', 'huawei'}.contains(widget.info.brand);

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final t = Theme.of(context).textTheme;
    Widget tileCard({
      required Key key,
      required String name,
      required String desc,
      required bool added,
      required bool asking,
      required String buttonLabel,
      required VoidCallback onAdd,
    }) => Container(
      key: key,
      padding: const EdgeInsets.all(12),
      decoration: BoxDecoration(
        color: m.panelHigh,
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: m.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(name, style: t.titleSmall),
                    const SizedBox(height: 2),
                    Text(desc, style: TextStyle(color: m.muted, fontSize: 12)),
                  ],
                ),
              ),
              const SizedBox(width: 8),
              Chip(
                avatar: Icon(
                  added
                      ? Icons.check_circle_rounded
                      : Icons.radio_button_unchecked_rounded,
                  size: 16,
                  color: added ? m.good : m.muted,
                ),
                label: Text(added ? tr('已添加') : tr('未添加')),
              ),
            ],
          ),
          // Android 13+ can ask the system to add a tile.
          if (widget.info.sdk >= 33) ...[
            const SizedBox(height: 10),
            FilledButton.icon(
              onPressed: asking ? null : onAdd,
              icon: asking
                  ? const SizedBox.square(
                      dimension: 16,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    )
                  : const Icon(Icons.add_rounded),
              label: Text(buttonLabel),
            ),
          ],
        ],
      ),
    );

    return SafeArea(
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(20, 4, 20, 20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(tr('通知栏快捷开关'), style: t.titleLarge),
            const SizedBox(height: 6),
            Text(
              tr('下拉控制中心就能开关 VPN 或弹窗切换节点，不用打开 MimoX'),
              style: TextStyle(color: m.muted),
            ),
            const SizedBox(height: 14),
            tileCard(
              key: const Key('tile-toggle'),
              name: 'MimoX',
              desc: tr('连接 / 断开开关，已连接时副标题显示当前节点'),
              added: _added,
              asking: _askingMain,
              buttonLabel: tr('添加开关磁贴'),
              onAdd: () => _ask(node: false),
            ),
            const SizedBox(height: 10),
            tileCard(
              key: const Key('tile-node'),
              name: tr('切换节点'),
              desc: tr('在控制中心直接弹出原生列表选节点，无需跳回 App'),
              added: _nodeAdded,
              asking: _askingNode,
              buttonLabel: tr('添加切节点磁贴'),
              onAdd: () => _ask(node: true),
            ),
            if (_note != null) ...[
              const SizedBox(height: 8),
              Text(_note!, style: TextStyle(color: m.muted, fontSize: 13)),
            ],
            const SizedBox(height: 16),
            Text(tr('手动添加'), style: t.titleSmall),
            const SizedBox(height: 4),
            Text(
              tr('可在编辑页同时添加「MimoX」和「切换节点」两个磁贴。'),
              style: TextStyle(color: m.muted, fontSize: 13),
            ),
            const SizedBox(height: 8),
            for (final (i, step) in _steps.indexed)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    SizedBox(
                      width: 22,
                      child: Text(
                        '${i + 1}.',
                        style: TextStyle(color: m.muted),
                      ),
                    ),
                    Expanded(child: Text(step)),
                  ],
                ),
              ),
            const SizedBox(height: 12),
            Text(tr('点了没反应？'), style: t.titleSmall),
            const SizedBox(height: 6),
            Text(
              _vendor
                  ? tr(
                      '这类系统默认不让后台应用被唤醒，快捷开关点了会没反应。请在「自启动」里允许 MimoX，并把电池策略设为「无限制」。',
                    )
                  : tr('请在应用设置里把 MimoX 的电池使用设为「无限制」。'),
              style: TextStyle(color: m.muted, fontSize: 13),
            ),
            const SizedBox(height: 4),
            Text(
              tr('系统不允许后台连接时，点开关会打开 MimoX 并自动连接。'),
              style: TextStyle(color: m.muted, fontSize: 13),
            ),
            const SizedBox(height: 10),
            OutlinedButton.icon(
              key: const Key('tile-autostart'),
              onPressed: () => unawaited(widget.platform.openAutostart()),
              icon: const Icon(Icons.open_in_new_rounded),
              label: Text(_vendor ? tr('打开自启动设置') : tr('打开应用设置')),
            ),
            const SizedBox(height: 6),
            TextButton.icon(
              key: const Key('tile-notify-settings'),
              onPressed: () =>
                  unawaited(widget.platform.openNotificationSettings()),
              icon: const Icon(Icons.notifications_outlined),
              label: Text(tr('打开通知设置')),
            ),
          ],
        ),
      ),
    );
  }
}
