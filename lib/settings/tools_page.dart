import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:archive/archive.dart';
import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../home/status_widgets.dart' show sessionStatusLabel;
import '../l10n/l10n.dart';
import '../profiles/overrides.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/mimo_dropdown.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'connections_page.dart';
import 'logs_page.dart';
import 'rule_sets_page.dart';
import 'traffic_days_page.dart';

bool hasTools(AppController c) => [
  'system.versions',
  'geodata.status',
  'session.logs',
  'compile.raw',
  'diagnostics.export',
].any(c.supports);

class ToolsPage extends StatefulWidget {
  const ToolsPage(this.c, {super.key});
  final AppController c;
  @override
  State<ToolsPage> createState() => _ToolsState();
}

class _ToolsState extends State<ToolsPage> {
  AppController get c => widget.c;
  ToolVersions? versions;
  GeoStatus? geo;
  bool loading = false, updating = false, failed = false;
  @override
  void initState() {
    super.initState();
    load();
  }

  Future<void> load() async {
    setState(() {
      loading = true;
      failed = false;
    });
    try {
      if (c.supports('system.versions')) {
        versions = await c.api.versions();
        geo = versions!.geo;
      }
      if (mounted && c.supports('geodata.status')) {
        geo = await c.api.geoStatus();
      }
    } catch (_) {
      failed = true;
    }
    if (mounted) setState(() => loading = false);
  }

  Future<void> update() async {
    if (updating || !c.supports('geodata.update')) return;
    if (!await confirm(
          context,
          tr('更新 GeoData'),
          tr('从 MetaCubeX 下载并校验 GeoSite 和 GeoIP，更新后可能需要重新连接。'),
        ) ||
        !mounted) {
      return;
    }
    setState(() => updating = true);
    try {
      geo = await c.api.updateGeo();
      if (mounted) {
        c.locations.clear();
        snack(context, tr('GeoData 已更新'));
      }
    } catch (_) {
      if (mounted) {
        snack(context, tr('更新失败，请检查文件状态'));
        await load();
      }
    } finally {
      if (mounted) setState(() => updating = false);
    }
  }

  Future<void> connections() async {
    final controller = c;
    controller.telemetry.watch(connections: true);
    try {
      await push(
        context,
        ListenableBuilder(
          listenable: controller,
          builder: (context, _) => Scaffold(
            appBar: AppBar(title: Text(tr('连接列表'))),
            body: ConnectionsPage(controller),
          ),
        ),
      );
    } finally {
      controller.telemetry.watch(connections: false);
    }
  }

  @override
  Widget build(BuildContext context) {
    Widget tile(
      IconData icon,
      Color? color,
      String title,
      String sub,
      VoidCallback open,
    ) => ListTile(
      leading: IconBadge(icon, size: 32, color: color),
      title: Text(title),
      subtitle: Text(sub),
      trailing: const Icon(Icons.chevron_right_rounded),
      onTap: open,
    );
    return Scaffold(
      appBar: AppBar(
        title: Text(tr('工具箱')),
        actions: [
          IconButton(
            tooltip: tr('刷新'),
            onPressed: loading || updating ? null : load,
            icon: const Icon(Icons.refresh),
          ),
        ],
      ),
      body: AdaptiveListView(
        padding: const EdgeInsets.only(top: 8, bottom: 24),
        children: [
          if ([
            'session.connections',
            'traffic.days',
            'session.logs',
          ].any(c.supports))
            SettingsGroup(
              title: tr('监控'),
              children: [
                if (c.supports('session.connections'))
                  tile(
                    Icons.swap_vert_rounded,
                    Mimo.cyan,
                    tr('连接列表'),
                    tr('每个连接命中的规则和实际出口'),
                    connections,
                  ),
                if (c.supports('traffic.days'))
                  tile(
                    Icons.bar_chart_rounded,
                    Mimo.cyan,
                    tr('流量统计'),
                    tr('最近一个月每天用了多少流量'),
                    () => push(context, TrafficDaysPage(c)),
                  ),
                if (c.supports('session.logs'))
                  tile(
                    Icons.article_rounded,
                    Mimo.cyan,
                    tr('日志'),
                    tr('内核日志；复制时自动脱敏'),
                    () => push(context, LogsPage(c)),
                  ),
              ],
            ),
          if (c.supports('session.ruleProviders') ||
              c.supports('override.upsert'))
            SettingsGroup(
              title: tr('定制'),
              children: [
                if (c.supports('session.ruleProviders'))
                  tile(
                    Icons.dataset_outlined,
                    null,
                    tr('规则集'),
                    tr('每个规则集的条数和更新时间，可手动更新'),
                    () => push(context, RuleSetsPage(c)),
                  ),
                if (c.supports('override.upsert'))
                  tile(
                    Icons.layers_rounded,
                    null,
                    tr('覆写'),
                    tr('YAML 合并 / JS 脚本 / 可视化，兼容 Clash Verge Rev'),
                    () => push(context, OverridesPage(c)),
                  ),
              ],
            ),
          if (c.supports('compile.raw') || c.supports('diagnostics.export'))
            SettingsGroup(
              title: tr('排查'),
              children: [
                if (c.supports('compile.raw'))
                  tile(
                    Icons.description_rounded,
                    Mimo.indigo,
                    tr('查看编译配置'),
                    tr('只读；密码、UUID、密钥默认打码'),
                    () => push(context, RunningConfigPage(c)),
                  ),
                if (c.supports('diagnostics.export'))
                  tile(
                    Icons.medical_information_rounded,
                    Mimo.indigo,
                    tr('诊断'),
                    tr('导出脱敏诊断包'),
                    () => push(context, DiagnosticsPage(c)),
                  ),
              ],
            ),
          if (c.supports('system.versions') || c.supports('geodata.status'))
            SettingsGroup(
              title: tr('内核与 GeoData'),
              help: tr(
                'mihomo 是主内核，负责规则、DNS 和大部分协议。Xray 是辅助内核，只负责连接分配给它的节点。\n\n需要哪个内核由每个节点决定，可以在节点详情里更改。',
              ),
              children: [
                if (loading || updating) const LinearProgressIndicator(),
                if (failed) ListTile(title: Text(tr('读取失败，点击重试')), onTap: load),
                if (versions case final v?)
                  for (final e in v.pins.entries)
                    ListTile(
                      leading: IconBadge(
                        Icons.memory_rounded,
                        size: 32,
                        color: Mimo.indigo,
                      ),
                      title: Text(e.key),
                      subtitle: Text(tr('清单版本 {0}', [e.value])),
                      trailing: Text(switch (v.installed[e.key]) {
                        'unverified' => tr('未核验'),
                        'missing' => tr('未安装'),
                        'embedded' => tr('内置'),
                        null => '—',
                        final tag => tag,
                      }),
                    ),
                if (geo case final g?)
                  for (final f in g.files)
                    ExpansionTile(
                      leading: IconBadge(
                        Icons.public_rounded,
                        size: 32,
                        color: f.valid ? Mimo.cyan : Mimo.of(context).muted,
                      ),
                      title: Text(f.name),
                      subtitle: Text(
                        !f.exists
                            ? tr('未安装')
                            : !f.valid
                            ? tr('文件无效')
                            : '${fmtBytes(f.size)} · ${f.modified.toString().split(".").first}',
                      ),
                      children: [
                        Padding(
                          padding: const EdgeInsets.all(16),
                          child: SelectableText('SHA-256  ${f.sha}'),
                        ),
                      ],
                    ),
                if (c.supports('geodata.update'))
                  ListTile(
                    leading: IconBadge(
                      Icons.system_update_alt_rounded,
                      size: 32,
                      color: Mimo.cyan,
                    ),
                    title: SettingTitle(
                      tr('更新 GeoData'),
                      help: tr(
                        '下载最新的 IP 归属和网站分类数据，GEOIP 和 GEOSITE 规则靠它们判断。\n\n新网站没有按预期分流时可以更新一次。',
                      ),
                    ),
                    onTap: updating || loading || geo?.updating == true
                        ? null
                        : update,
                  ),
              ],
            ),
        ],
      ),
    );
  }
}

class RunningConfigPage extends StatefulWidget {
  const RunningConfigPage(this.c, {super.key});
  final AppController c;
  @override
  State<RunningConfigPage> createState() => _ConfigState();
}

class _ConfigState extends State<RunningConfigPage>
    with WidgetsBindingObserver {
  late String? id =
      widget.c.sessionSnapshot?.active?.profileId ??
      widget.c.selectedProfileId ??
      widget.c.profiles.firstOrNull?.id;
  Future<String>? future;
  bool reveal = false;
  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    load();
  }

  void load({bool raw = false}) {
    reveal = raw;
    future = id == null ? null : widget.c.api.rawConfig(id!, redact: !raw);
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state != AppLifecycleState.resumed && mounted && reveal) setState(load);
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(
      title: Text(tr('编译配置')),
      actions: [
        IconButton(
          tooltip: reveal ? tr('打码') : tr('显示敏感字段'),
          icon: Icon(reveal ? Icons.visibility_off : Icons.visibility),
          onPressed: id == null
              ? null
              : () async {
                  if (!reveal &&
                      !await confirm(
                        context,
                        tr('显示敏感字段'),
                        tr('配置可能包含密码和密钥，请勿分享。'),
                      )) {
                    return;
                  }
                  if (mounted) setState(() => load(raw: !reveal));
                },
        ),
      ],
    ),
    body: future == null
        ? Empty(Icons.description_outlined, tr('未选择配置'))
        : Column(
            children: [
              Padding(
                padding: const EdgeInsets.all(12),
                child: MimoDropdownField<String>(
                  initialValue: id,
                  items: [
                    for (final p in widget.c.profiles)
                      DropdownMenuItem(
                        value: p.id,
                        child: Text(p.name, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: (v) => setState(() {
                    id = v;
                    load();
                  }),
                ),
              ),
              Expanded(
                child: FutureBuilder<String>(
                  key: ObjectKey(future),
                  future: future,
                  builder: (context, snap) {
                    if (snap.hasError) {
                      return Center(
                        child: TextButton(
                          onPressed: () => setState(load),
                          child: Text(tr('读取失败，点击重试')),
                        ),
                      );
                    }
                    final text = snap.data;
                    if (text == null) {
                      return const Center(child: CircularProgressIndicator());
                    }
                    return Column(
                      children: [
                        ListTile(
                          dense: true,
                          title: Text(tr('控制端口、监听地址等由 App 管理，不来自订阅')),
                          trailing: IconButton(
                            icon: const Icon(Icons.copy),
                            onPressed: () =>
                                copyText(context, text, what: tr('配置文本')),
                          ),
                        ),
                        Expanded(
                          child: SingleChildScrollView(
                            padding: const EdgeInsets.all(12),
                            child: SelectableText(
                              text,
                              style: const TextStyle(
                                fontFamily: 'monospace',
                                fontSize: 12,
                              ),
                            ),
                          ),
                        ),
                      ],
                    );
                  },
                ),
              ),
            ],
          ),
  );
}

// The process being diagnosed can itself be unavailable. Never put raw
// exceptions, request details or user-provided values in the local report.
Future<Uint8List> diagnosticBundle(AppController c) async {
  try {
    return await c.api.diagnostics();
  } on ApiException catch (error) {
    if (error.code != 'Transport' || c.remote) rethrow;
    final report = {
      'os': Platform.operatingSystem,
      'version': appVersion,
      'controlPlaneReachable': false,
      'activeAtLastRead': c.live,
      'profileCount': c.profiles.length,
      'ownNodeCount': c.libraryDetail?.ownNodes.length ?? 0,
      'libraryMemberships': c.libraryDetail?.nodes.length ?? 0,
    };
    final zip = Archive()
      ..addFile(ArchiveFile.string('diagnostics.json', jsonEncode(report)));
    return ZipEncoder().encodeBytes(zip);
  }
}

class DiagnosticsPage extends StatefulWidget {
  const DiagnosticsPage(this.c, {super.key});
  final AppController c;
  @override
  State<DiagnosticsPage> createState() => _DiagnosticsState();
}

class _DiagnosticsState extends State<DiagnosticsPage> {
  bool saving = false;
  Future<void> export() async {
    if (saving || !widget.c.supports('diagnostics.export')) return;
    setState(() => saving = true);
    try {
      final bytes = await diagnosticBundle(widget.c);
      if (!mounted) return;
      final path = await FilePicker.saveFile(
        dialogTitle: tr('导出诊断包（.zip）'),
        fileName: 'MimoX-diagnostics.zip',
        bytes: bytes,
      );
      if (mounted) snack(context, path == null ? tr('已取消') : tr('诊断包已保存'));
    } catch (_) {
      if (mounted) snack(context, tr('导出失败'));
    } finally {
      if (mounted) setState(() => saving = false);
    }
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(title: Text(tr('诊断'))),
    body: ListenableBuilder(
      listenable: widget.c,
      builder: (context, _) => ListView(
        children: [
          ListTile(
            leading: const Icon(Icons.archive_outlined),
            title: Text(tr('导出诊断包（.zip）')),
            subtitle: Text(tr('包含运行状态、服务能力和最近启动失败的脱敏原因，不含配置、日志或节点地址。')),
            onTap: saving ? null : export,
          ),
          if (saving) const LinearProgressIndicator(),
          ListTile(
            title: Text(tr('状态')),
            subtitle: Text(
              sessionStatusLabel(widget.c.sessionSnapshot?.status ?? '—'),
            ),
          ),
          if (widget.c.displayError case final error?)
            ListTile(title: Text(tr('最近错误')), subtitle: Text(error)),
        ],
      ),
    ),
  );
}
