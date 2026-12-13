// 分应用代理 for the V3 VPN on Android: every app, the chosen apps direct
// (bypass), or only the chosen apps through the VPN. Icons, search, system
// apps, bulk choices and clipboard import / export, as 1.0.x had them. The
// choice is saved for `:core`; a live VPN takes it on its next connect.

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Empty, confirm, snack;
import '../ui/segments.dart';
import '../ui/theme.dart';
import 'v3_android_platform.dart';
import 'v3_controller.dart';

/// Package prefixes of common apps from mainland China, for the quick
/// "国内应用" pick (by name only, so neither complete nor certain).
const _cnPrefixes = [
  'com.tencent.', 'com.taobao.', 'com.alibaba.', 'com.alipay.', //
  'com.eg.android.alipaygphone', 'com.sina.', 'com.baidu.', 'com.netease.',
  'com.xunmeng.', 'com.jingdong.', 'com.jd.', 'com.ss.android.', 'com.zhihu.',
  'com.sankuai.', 'com.dianping.', 'com.meituan.', 'com.xiaomi.', 'com.miui.',
  'com.huawei.', 'com.hihonor.', 'com.oppo.', 'com.coloros.', 'com.heytap.',
  'com.vivo.', 'com.bbk.', 'tv.danmaku.bili', 'com.bilibili.', 'com.kuaishou.',
  'com.smile.gifmaker', 'com.autonavi.', 'com.ucmobile', 'com.youku.',
  'com.qiyi.', 'com.iqiyi.', 'com.unionpay', 'com.icbc', 'com.chinamworld.',
  'cmb.pb', 'com.cmbchina.', 'com.ccb.', 'com.douban.', 'com.xingin.',
  'com.ximalaya.', 'com.kugou.', 'com.sohu.', 'com.qihoo.', 'com.wuba.',
  'ctrip.', 'com.ctrip.', 'com.mobileticket', 'com.sdu.didi.', 'com.didi.',
  'com.eastmoney.', 'com.hexin.', 'com.meitu.', 'com.mt.mtxx', 'com.cainiao.',
  'com.dragon.read', 'com.tmall.', 'com.achievo.vipshop', 'com.pinduoduo',
  'com.shizhuang.', 'com.yuanshen', 'com.mihoyo.', 'cn.',
];

bool looksChinese(String pkg) {
  final p = pkg.toLowerCase();
  return _cnPrefixes.any(p.startsWith);
}

/// Rebuilds the VPN of the live session: stop, then start the same profile.
Future<void> reconnectV3(V3Controller c) async {
  final id = c.sessionSnapshot?.active?.profileId;
  if (id == null) return;
  await c.disconnect();
  if (c.displayError == null) await c.connect(id);
}

class V3AndroidVpnPage extends StatefulWidget {
  const V3AndroidVpnPage({
    super.key,
    required this.controller,
    required this.platform,
  });

  final V3Controller controller;
  final V3AndroidPlatform platform;

  @override
  State<V3AndroidVpnPage> createState() => _V3AndroidVpnPageState();
}

class _V3AndroidVpnPageState extends State<V3AndroidVpnPage> {
  V3AndroidVpnPrefs? _prefs;
  V3PerAppMode _mode = V3PerAppMode.all;
  final _sel = <String>{};
  List<V3InstalledApp>? _apps;
  Object? _error;
  String _q = '';
  bool _system = false;
  bool _saving = false;

  /// Icons asked for once per app while the page is open.
  final _icons = <String, Future<Uint8List?>>{};

  @override
  void initState() {
    super.initState();
    unawaited(_load());
  }

  Future<void> _load() async {
    try {
      final prefs = await widget.platform.getVpnPrefs();
      final apps = await widget.platform.listApps();
      if (!mounted) return;
      apps.sort(
        (a, b) => a.label.toLowerCase().compareTo(b.label.toLowerCase()),
      );
      setState(() {
        _prefs = prefs;
        _mode = prefs.perAppMode;
        _sel
          ..clear()
          ..addAll(prefs.packages);
        _apps = apps;
      });
    } on Object catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  List<V3InstalledApp> _visible() {
    final q = _q.toLowerCase();
    return [
      for (final a in _apps ?? const <V3InstalledApp>[])
        if ((_system || !a.system || _sel.contains(a.package)) &&
            (q.isEmpty ||
                a.label.toLowerCase().contains(q) ||
                a.package.toLowerCase().contains(q)))
          a,
    ];
  }

  Future<void> _menu(String v) async {
    final shown = _visible();
    final all = _apps ?? const <V3InstalledApp>[];
    switch (v) {
      case 'all':
        setState(() => _sel.addAll(shown.map((a) => a.package)));
      case 'invert':
        setState(() {
          for (final a in shown) {
            if (!_sel.remove(a.package)) _sel.add(a.package);
          }
        });
      case 'none':
        setState(_sel.clear);
      case 'cn':
        final cn = [
          for (final a in all)
            if (looksChinese(a.package)) a.package,
        ];
        setState(() => _sel.addAll(cn));
        snack(context, tr('按包名选中了 {0} 个国内应用，请检查一遍', [cn.length]));
      case 'export':
        await Clipboard.setData(
          ClipboardData(text: (_sel.toList()..sort()).join('\n')),
        );
        if (mounted) snack(context, tr('已复制 {0} 个包名', [_sel.length]));
      case 'import':
        final text = (await Clipboard.getData('text/plain'))?.text ?? '';
        final known = {for (final a in all) a.package};
        final got = {
          for (final l in text.split(RegExp(r'[\s,;]+')))
            if (known.contains(l.trim())) l.trim(),
        };
        if (!mounted) return;
        setState(() => _sel.addAll(got));
        snack(context, tr('从剪贴板导入了 {0} 个已安装的应用', [got.length]));
    }
  }

  Future<void> _save() async {
    final prefs = _prefs;
    if (prefs == null || _saving) return;
    if (_mode == V3PerAppMode.only && _sel.isEmpty) {
      snack(context, tr('白名单至少要选一个应用'));
      return;
    }
    setState(() => _saving = true);
    try {
      await widget.platform.setVpnPrefs(
        prefs.copyWith(perAppMode: _mode, packages: _sel.toList()..sort()),
      );
    } on Object catch (e) {
      if (mounted) {
        setState(() => _saving = false);
        snack(context, tr('保存失败：{0}', ['$e']));
      }
      return;
    }
    if (!mounted) return;
    setState(() => _saving = false);
    final c = widget.controller;
    if (c.serving &&
        await confirm(
          context,
          tr('重新连接？'),
          tr('分应用设置在下次连接时生效。现在重新连接会断开几秒。'),
          ok: tr('重新连接'),
        )) {
      await reconnectV3(c);
    }
    if (mounted) Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final apps = _visible()
      ..sort(
        (a, b) =>
            (_sel.contains(b.package) ? 1 : 0) -
            (_sel.contains(a.package) ? 1 : 0),
      );
    Widget tile(V3InstalledApp a) => CheckboxListTile(
      key: Key('v3-app-${a.package}'),
      value: _sel.contains(a.package),
      secondary: SizedBox.square(
        dimension: 36,
        child: FutureBuilder<Uint8List?>(
          future: _icons.putIfAbsent(
            a.package,
            () => widget.platform
                .appIcon(a.package)
                .catchError((Object _) => null),
          ),
          builder: (context, snap) => snap.data == null
              ? Icon(Icons.android_rounded, color: m.muted)
              : Image.memory(snap.data!, gaplessPlayback: true),
        ),
      ),
      title: Text(a.label, maxLines: 1, overflow: TextOverflow.ellipsis),
      subtitle: Text(
        a.package,
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
        style: const TextStyle(fontSize: 11),
      ),
      onChanged: (v) => setState(
        () => v == true ? _sel.add(a.package) : _sel.remove(a.package),
      ),
    );
    final ready = _prefs != null && _apps != null;
    return Scaffold(
      appBar: AppBar(
        title: Text(tr('分应用代理')),
        actions: [
          if (ready && _mode != V3PerAppMode.all)
            PopupMenuButton<String>(
              key: const Key('v3-perapp-menu'),
              onSelected: _menu,
              itemBuilder: (_) => [
                PopupMenuItem(value: 'cn', child: Text(tr('选中国内应用'))),
                PopupMenuItem(value: 'all', child: Text(tr('全选（当前列表）'))),
                PopupMenuItem(value: 'invert', child: Text(tr('反选（当前列表）'))),
                PopupMenuItem(value: 'none', child: Text(tr('全部取消'))),
                const PopupMenuDivider(),
                PopupMenuItem(value: 'import', child: Text(tr('从剪贴板导入'))),
                PopupMenuItem(value: 'export', child: Text(tr('导出到剪贴板'))),
              ],
            ),
          TextButton(
            key: const Key('v3-perapp-save'),
            onPressed: ready && !_saving ? _save : null,
            child: Text(tr('保存')),
          ),
        ],
      ),
      body: _error != null
          ? Empty(Icons.error_outline_rounded, tr('读取失败：{0}', ['$_error']))
          : !ready
          ? const Center(child: CircularProgressIndicator())
          : Column(
              children: [
                Padding(
                  padding: const EdgeInsets.all(12),
                  child: SlidingSegments<V3PerAppMode>(
                    key: const Key('v3-perapp-mode'),
                    segments: [
                      Segment(V3PerAppMode.all, tr('全部')),
                      Segment(V3PerAppMode.bypass, tr('黑名单')),
                      Segment(V3PerAppMode.only, tr('白名单')),
                    ],
                    selected: _mode,
                    onChanged: (v) => setState(() => _mode = v),
                  ),
                ),
                if (_mode == V3PerAppMode.all)
                  Expanded(child: Empty(Icons.apps, tr('所有应用都走代理（MimoX 自身除外）')))
                else ...[
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
                    child: Text(
                      _mode == V3PerAppMode.bypass
                          ? tr('选中的应用不走代理（直连），其余都走代理')
                          : tr('只有选中的应用走代理'),
                      style: TextStyle(color: m.muted, fontSize: 12.5),
                    ),
                  ),
                  Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 16),
                    child: Row(
                      children: [
                        Expanded(
                          child: TextField(
                            key: const Key('v3-perapp-search'),
                            decoration: InputDecoration(
                              prefixIcon: const Icon(Icons.search),
                              hintText: tr('搜索应用'),
                              isDense: true,
                            ),
                            onChanged: (v) => setState(() => _q = v.trim()),
                          ),
                        ),
                        const SizedBox(width: 8),
                        FilterChip(
                          key: const Key('v3-perapp-system'),
                          label: Text(tr('系统应用')),
                          selected: _system,
                          onSelected: (v) => setState(() => _system = v),
                        ),
                      ],
                    ),
                  ),
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 6, 16, 0),
                    child: Align(
                      alignment: Alignment.centerLeft,
                      child: Text(
                        tr('已选 {0} 个', [_sel.length]),
                        style: TextStyle(color: m.muted, fontSize: 12),
                      ),
                    ),
                  ),
                  Expanded(
                    child: LayoutBuilder(
                      builder: (context, box) {
                        final cols = (box.maxWidth / 380).floor().clamp(1, 3);
                        if (cols == 1) {
                          return ListView.builder(
                            itemCount: apps.length,
                            itemBuilder: (_, i) => tile(apps[i]),
                          );
                        }
                        return GridView.builder(
                          gridDelegate:
                              SliverGridDelegateWithFixedCrossAxisCount(
                                crossAxisCount: cols,
                                mainAxisExtent: 72,
                              ),
                          itemCount: apps.length,
                          itemBuilder: (_, i) => tile(apps[i]),
                        );
                      },
                    ),
                  ),
                ],
              ],
            ),
    );
  }
}
