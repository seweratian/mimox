import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../platform/startup.dart';
import '../session/controller.dart';
import '../ui/card_panel.dart';
import '../ui/common.dart';
import '../ui/mimo_dropdown.dart';
import '../ui/segments.dart';
import '../ui/theme.dart';
import 'program_picker.dart';

Future<void> showProgramRules(BuildContext context, AppController c) =>
    showCardPanel<void>(
      context,
      width: 560,
      builder: (_) =>
          SizedBox(height: 640, child: RulesPage(c, set: RuleSet.process)),
    );

Map<String, String> get _actions => {
  'follow_rules': tr('按配置规则'),
  'force_group': tr('强制走指定策略组'),
  'direct': tr('直连'),
  'reject': tr('拒绝'),
};
Map<String, String> get _positions => {
  'prepend': tr('所有订阅规则之前'),
  'append': tr('最后一条 MATCH 之前'),
};

/// Marks a rule after MATCH.
class _Unreachable extends StatelessWidget {
  const _Unreachable();

  @override
  Widget build(BuildContext context) => Text(
    tr('在 MATCH 之后，永远不会命中'),
    style: TextStyle(color: Mimo.of(context).fair),
  );
}

/// The rules the engine matches with now, in order: what the compiled
/// profile and the user's rules became. Read-only.
class _RuntimeRules extends StatelessWidget {
  const _RuntimeRules(this.api);
  final DaemonApi api;

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(tr('运行中的规则')),
    content: SizedBox(
      width: 520,
      height: 480,
      child: FutureBuilder<List<RuntimeRule>>(
        future: api.runtimeRules(),
        builder: (context, snap) {
          if (snap.hasError) return Center(child: Text(tr('读取失败')));
          final rules = snap.data;
          if (rules == null) {
            return const Center(child: CircularProgressIndicator());
          }
          final end = rules.indexWhere((r) => r.type == 'Match' && !r.disabled);
          return ListView.builder(
            key: const Key('runtime-rules-list'),
            itemCount: rules.length,
            itemBuilder: (context, i) {
              final r = rules[i];
              return ListTile(
                dense: true,
                enabled: !r.disabled,
                leading: Text('${i + 1}'),
                title: Text(
                  r.payload.isEmpty ? r.type : '${r.type},${r.payload}',
                  overflow: TextOverflow.ellipsis,
                ),
                subtitle: end >= 0 && i > end ? const _Unreachable() : null,
                trailing: Text(r.proxy),
              );
            },
          );
        },
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(tr('关闭')),
      ),
    ],
  );
}

class RulesPage extends StatefulWidget {
  const RulesPage(this.c, {super.key, this.set = RuleSet.user, this.profile});
  final AppController c;
  final RuleSet set;
  final Profile? profile;
  @override
  State<RulesPage> createState() => _RulesState();
}

class _RulesState extends State<RulesPage> {
  AppController get c => widget.c;
  bool get process => widget.set == RuleSet.process;
  late Profile? profile =
      widget.profile ??
      c.profiles
          .where(
            (p) =>
                p.id ==
                (process
                    ? c.sessionSnapshot?.active?.profileId ??
                          c.selectedProfileId
                    : c.selectedProfileId),
          )
          .firstOrNull;
  late bool global = widget.profile == null;
  String position = 'append';
  List<CatalogRule> rows = [];
  List<String> groups = [];
  bool loading = true, writing = false, failed = false;
  int generation = 0;

  /// The policy group a rule forces its programs through is not one of this
  /// profile, so they cannot go online. A group of the same name in another
  /// profile does not count.
  bool lost(CatalogRule r) =>
      r.action == 'force_group' &&
      (r.targetProfileId != profile?.id ||
          groups.isNotEmpty && !groups.contains(r.targetGroup));
  bool can(String verb) => c.supports('${widget.set.operation}.$verb');
  @override
  void initState() {
    super.initState();
    load();
  }

  Future<void> load() async {
    final token = ++generation;
    setState(() {
      loading = true;
      failed = false;
    });
    final owner = profile;
    try {
      final data = await c.api.rules(
        widget.set,
        profileId: process || global ? null : owner?.id,
      );
      final names = <String>{};
      if (owner != null) {
        if (!process && c.sessionSnapshot?.active?.profileId == owner.id) {
          names.addAll(c.proxyGroups.map((g) => g.name));
        }
        try {
          if (!process) {
            names.addAll((await c.api.profileDetail(owner.id)).groups);
          }
          if (c.supports('compile.preview') && mounted) {
            names.addAll((await c.api.preview(owner.id)).groups);
          }
        } on ApiException {
          /* A profile can still be edited before it compiles. */
        }
      }
      if (mounted && generation == token) {
        setState(() {
          rows = data;
          groups = names.toList();
        });
      }
    } catch (_) {
      if (mounted && generation == token) setState(() => failed = true);
    } finally {
      if (mounted && generation == token) setState(() => loading = false);
    }
  }

  Future<void> write(Future<int> Function() change, {int expected = 1}) async {
    if (writing || c.busy) return;
    setState(() => writing = true);
    try {
      final count = await change();
      if (!mounted) return;
      if (count != expected) {
        snack(context, tr('已保存 {0}/{1} 条，请检查输入后重试', [count, expected]));
      }
      await load();
    } finally {
      if (mounted) setState(() => writing = false);
    }
  }

  Future<void> skipLan(bool on) async {
    await c.saveSettings({'processSkipLan': on});
    if (!mounted) return;
    setState(() {});
    if (c.displayError case final error?) snack(context, error);
  }

  Future<void> edit([CatalogRule? row]) async {
    final saved = await showDialog<bool>(
      context: context,
      builder: (_) => _RuleEditor(
        process: process,
        allowProcessTypes: !c.remote && c.hostBridge == null,
        profile: profile,
        groups: groups,
        rule:
            row ??
            CatalogRule(
              profileId: global ? null : profile?.id,
              position: position,
            ),
        save: (rule) async {
          if (await c.editor.saveRules(widget.set, [rule]) == 0) {
            return c.displayError ?? tr('保存规则失败');
          }
          if (!process) {
            global = rule.profileId == null;
            position = rule.position;
          }
          return null;
        },
      ),
    );
    if (saved == true && mounted) await load();
  }

  Future<void> pick(BuildContext from) async {
    final batch = await pickPrograms(
      from,
      c,
      rows,
      profile: profile,
      groups: groups,
    );
    if (mounted && batch.isNotEmpty) {
      await write(
        () => c.editor.saveRules(widget.set, batch),
        expected: batch.length,
      );
    }
  }

  @override
  Widget build(BuildContext context) {
    final shown = rows.where((r) => process || r.position == position).toList();
    // The compiler puts the second position before the first MATCH there is,
    // so a MATCH only ends its own list.
    final end = shown.indexWhere(
      (r) => r.enabled && r.raw.toUpperCase().startsWith('MATCH,'),
    );
    final ready = !loading && !writing && !failed;
    final drag = ready && can('reorder') && shown.length > 1;
    final add = ready && can('upsert');
    final scan = process && c.editor.canScanPrograms;
    return Scaffold(
      appBar: AppBar(
        title: Text(process ? tr('选择程序') : tr('我的规则')),
        leading: const CloseButton(),
        actions: [
          if (can('upsert') && scan)
            IconButton(
              key: const Key('manual-rule'),
              tooltip: tr('手动添加'),
              icon: const Icon(Icons.edit_outlined),
              onPressed: add ? () => edit() : null,
            ),
          if (!process && c.serving && c.supports('session.rules'))
            IconButton(
              key: const Key('runtime-rules'),
              tooltip: tr('运行中的规则'),
              icon: const Icon(Icons.playlist_play_rounded),
              onPressed: () => showDialog<void>(
                context: context,
                builder: (_) => _RuntimeRules(c.api),
              ),
            ),
          IconButton(
            tooltip: tr('刷新'),
            icon: const Icon(Icons.refresh_rounded),
            onPressed: writing ? null : load,
          ),
        ],
      ),
      body: Column(
        children: [
          if (!process)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: Column(
                children: [
                  MimoDropdownField<String>(
                    key: ValueKey(global ? 'global' : profile?.id),
                    initialValue: global ? 'global' : profile?.id,
                    decoration: InputDecoration(labelText: tr('作用范围')),
                    items: [
                      DropdownMenuItem(
                        value: 'global',
                        child: Text(tr('全部配置')),
                      ),
                      for (final p in c.profiles)
                        DropdownMenuItem(
                          value: p.id,
                          child: Text(p.name, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                    onChanged: writing
                        ? null
                        : (v) {
                            if (v == null) return;
                            global = v == 'global';
                            if (!global) {
                              profile = c.profiles.firstWhere((p) => p.id == v);
                            }
                            load();
                          },
                  ),
                  const SizedBox(height: 8),
                  SlidingSegments<String>(
                    height: 36,
                    radius: 12,
                    fontSize: 12,
                    segments: [
                      for (final e in _positions.entries)
                        Segment(e.key, e.value),
                    ],
                    selected: position,
                    onChanged: writing
                        ? null
                        : (v) => setState(() => position = v),
                  ),
                ],
              ),
            ),
          if (process && !c.canTun && !c.canProxify && c.localCapture != null)
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 8),
              child: Card(
                margin: EdgeInsets.zero,
                child: ListTile(
                  dense: true,
                  leading: const Icon(Icons.admin_panel_settings_outlined),
                  title: Text(tr('未安装 MimoX 特权服务')),
                  subtitle: Text(tr('进程规则可先编辑保存，安装服务后即可启用 TUN 或进程代理')),
                  trailing: FilledButton.tonal(
                    onPressed: () =>
                        showServiceSetup(context, c, wantProcess: true),
                    child: Text(tr('安装服务')),
                  ),
                ),
              ),
            ),
          if (process)
            Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
              child: Text(
                tr('按顺序匹配，第一条命中的规则生效。UDP（多数游戏在用）要走代理，节点本身得支持 UDP。'),
                style: Theme.of(context).textTheme.bodySmall,
              ),
            ),
          if (c.settings.processSkipLan case final skip? when process)
            SwitchListTile(
              key: const Key('process-skip-lan'),
              dense: true,
              title: Text(tr('不代理局域网')),
              subtitle: Text(tr('打印机、NAS 和局域网联机不经过进程代理')),
              value: skip,
              onChanged: ready && !c.busy && c.supports('settings.set')
                  ? skipLan
                  : null,
            ),
          if (c.live && c.allows('session.submit') && can('upsert'))
            TextButton.icon(
              icon: const Icon(Icons.sync),
              label: Text(tr('重新应用当前配置')),
              onPressed: !ready || c.busy
                  ? null
                  : () async {
                      await c.applyPending();
                      if (mounted) {
                        snack(
                          this.context,
                          c.displayError == null ? tr('已应用') : tr('应用失败，请检查配置'),
                        );
                      }
                    },
            ),
          Expanded(
            child: loading
                ? const Center(child: CircularProgressIndicator())
                : failed
                ? Center(
                    child: TextButton(onPressed: load, child: Text(tr('重试'))),
                  )
                : shown.isEmpty
                ? Empty(
                    Icons.rule,
                    process
                        ? tr('还没有程序规则')
                        : tr(
                            '还没有自己的规则。\n自己的规则叠加在订阅规则上，订阅更新后也保留；\n默认插在最后一条 MATCH 之前。',
                          ),
                  )
                : ReorderableListView.builder(
                    buildDefaultDragHandles: false,
                    padding: const EdgeInsets.only(bottom: 16),
                    itemCount: shown.length,
                    onReorderItem: (from, to) {
                      if (!drag || from == to) return;
                      final order = [...shown];
                      order.insert(to, order.removeAt(from));
                      write(() => c.editor.reorderRules(widget.set, order));
                    },
                    itemBuilder: (context, i) {
                      final r = shown[i];
                      return ListTile(
                        key: ValueKey('rule-${r.id}'),
                        leading: drag
                            ? ReorderableDragStartListener(
                                index: i,
                                child: const Icon(Icons.drag_handle),
                              )
                            : null,
                        title: Text(
                          process
                              ? (r.name.isEmpty ? r.pattern : r.name)
                              : r.raw,
                          maxLines: 2,
                          overflow: TextOverflow.ellipsis,
                        ),
                        subtitle: !process && end >= 0 && i > end
                            ? const _Unreachable()
                            : Text(
                                process
                                    ? [
                                        if (r.name.isNotEmpty) r.pattern,
                                        if (lost(r))
                                          tr('策略组「{0}」不在当前配置，已停止联网，点此重选', [
                                            r.targetGroup ?? '',
                                          ])
                                        else if (r.action == 'force_group')
                                          tr('强制走「{0}」', [r.targetGroup])
                                        else
                                          _actions[r.action]!,
                                        if (r.children) tr('包含子进程'),
                                      ].join(' · ')
                                    : _positions[r.position]!,
                                maxLines: 2,
                                overflow: TextOverflow.ellipsis,
                                style: lost(r)
                                    ? TextStyle(
                                        color: Theme.of(context)
                                            .colorScheme
                                            .error,
                                      )
                                    : null,
                              ),
                        onTap: add ? () => edit(r) : null,
                        trailing: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Switch(
                              value: r.enabled,
                              onChanged: add
                                  ? (v) => write(
                                      () => c.editor.saveRules(widget.set, [
                                        r,
                                      ], active: v),
                                    )
                                  : null,
                            ),
                            if (can('delete'))
                              IconButton(
                                tooltip: tr('删除'),
                                icon: const Icon(Icons.delete_outline),
                                onPressed: ready
                                    ? () async {
                                        final yes = await confirm(
                                          context,
                                          tr('删除规则？'),
                                          process ? r.pattern : r.raw,
                                          ok: tr('删除'),
                                          danger: true,
                                        );
                                        if (mounted && yes) {
                                          await write(
                                            () => c.editor.deleteRule(
                                              widget.set,
                                              r.id!,
                                            ),
                                          );
                                        }
                                      }
                                    : null,
                              ),
                          ],
                        ),
                      );
                    },
                  ),
          ),
          if (can('upsert'))
            SafeArea(
              top: false,
              child: Padding(
                padding: const EdgeInsets.all(12),
                child: Builder(
                  builder: (from) => FilledButton.icon(
                    key: const Key('add-rule'),
                    icon: const Icon(Icons.add_rounded),
                    label: Text(scan ? tr('选择程序') : tr('添加规则')),
                    onPressed: add ? () => scan ? pick(from) : edit() : null,
                  ),
                ),
              ),
            ),
        ],
      ),
    );
  }
}

class _RuleEditor extends StatefulWidget {
  const _RuleEditor({
    required this.process,
    required this.allowProcessTypes,
    required this.profile,
    required this.groups,
    required this.rule,
    required this.save,
  });
  final bool process;
  final bool allowProcessTypes;
  final Profile? profile;
  final List<String> groups;
  final CatalogRule rule;

  /// Saves the rule; the daemon's reason when it was refused, else null.
  final Future<String?> Function(CatalogRule rule) save;
  @override
  State<_RuleEditor> createState() => _EditorState();
}

class _EditorState extends State<_RuleEditor> {
  CatalogRule get r => widget.rule;
  late String name = r.name,
      pattern = r.pattern,
      kind = r.matchKind,
      action = r.action,
      position = r.position,
      raw = r.raw;
  late bool children = r.children, global = r.profileId == null;

  /// The forced policy group. One that is not in this profile is not kept:
  /// the user picks again.
  late String? group =
      r.targetProfileId == widget.profile?.id && groups.contains(r.targetGroup)
      ? r.targetGroup
      : null;
  List<String> get groups => widget.groups;
  bool saving = false;
  String? error;
  static const types = [
    'DOMAIN-SUFFIX',
    'DOMAIN',
    'DOMAIN-KEYWORD',
    'DOMAIN-REGEX',
    'GEOSITE',
    'IP-CIDR',
    'IP-CIDR6',
    'GEOIP',
    'IP-ASN',
    'SRC-IP-CIDR',
    'DST-PORT',
    'SRC-PORT',
    'IN-PORT',
    'PROCESS-NAME',
    'PROCESS-PATH',
    'NETWORK',
    'RULE-SET',
    'MATCH',
  ];
  late final parts = r.raw.split(',').map((s) => s.trim()).toList();
  late bool custom =
      r.id != null &&
      (!types.contains(parts.first) ||
          parts.length !=
              (parts.first == 'MATCH' ? 2 : 3) +
                  (parts.last == 'no-resolve' ? 1 : 0));
  late String type = r.id == null ? 'DOMAIN-SUFFIX' : parts.first,
      payload = r.id == null ? '' : parts.elementAtOrNull(1) ?? '',
      target = r.id == null
          ? 'DIRECT'
          : parts.elementAtOrNull(type == 'MATCH' ? 1 : 2) ?? 'DIRECT';
  late bool resolve = parts.last == 'no-resolve';
  Widget drop(
    String label,
    String? value,
    Map<String, String> items,
    ValueChanged<String> change,
  ) => MimoDropdownField<String>(
    initialValue: value,
    decoration: InputDecoration(labelText: label),
    items: [
      for (final e in items.entries)
        DropdownMenuItem(
          value: e.key,
          child: Text(e.value, overflow: TextOverflow.ellipsis),
        ),
    ],
    onChanged: (v) {
      if (v != null) setState(() => change(v));
    },
  );
  Widget field(
    String label,
    String initial,
    ValueChanged<String> change, {
    String? hint,
  }) => TextFormField(
    key: ValueKey(label),
    initialValue: initial,
    decoration: InputDecoration(labelText: label, hintText: hint),
    onChanged: change,
  );
  Future<void> save() async {
    final text = custom
        ? raw.trim()
        : [
            type,
            if (type != 'MATCH') payload.trim(),
            target,
            if (resolve && type != 'MATCH') 'no-resolve',
          ].join(',');
    setState(() {
      saving = true;
      error = null;
    });
    final failure = await widget.save(
      CatalogRule(
        id: r.id,
        enabled: r.enabled,
        profileId: widget.process || global
            ? null
            : widget.profile?.id ?? r.profileId,
        raw: text,
        position: position,
        name: name.trim(),
        pattern: pattern.trim(),
        matchKind: kind,
        action: action,
        children: children,
        targetProfileId: action == 'force_group' ? widget.profile?.id : null,
        targetGroup: action == 'force_group' ? group : null,
      ),
    );
    if (!mounted) return;
    if (failure == null) return Navigator.pop(context, true);
    setState(() {
      saving = false;
      error = failure;
    });
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(r.id == null ? tr('添加规则') : tr('编辑规则')),
    scrollable: true,
    content: SizedBox(
      width: 420,
      child: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (widget.process) ...[
            field(tr('名称（可不填）'), name, (v) => name = v),
            drop(tr('匹配方式'), kind, {
              'exe_name': tr('程序名'),
              'exe_path': tr('完整路径'),
              'name_glob': tr('程序名通配符'),
              'path_glob': tr('路径通配符'),
            }, (v) => kind = v),
            field(tr('匹配内容'), pattern, (v) => pattern = v, hint: r'D:\Games\*'),
            SwitchListTile(
              contentPadding: EdgeInsets.zero,
              title: Text(tr('包含子进程')),
              value: children,
              onChanged: (v) => setState(() => children = v),
            ),
            drop(tr('动作'), action, {
              for (final a in _actions.entries)
                if (a.key != 'force_group' ||
                    a.key == action ||
                    groups.isNotEmpty)
                  a.key: a.value,
            }, (v) => action = v),
            if (action == 'force_group')
              ForcedGroupField(
                groups: groups,
                value: group,
                onChanged: (v) => setState(() => group = v),
              ),
          ] else ...[
            SwitchListTile(
              contentPadding: EdgeInsets.zero,
              title: Text(tr('编辑原始规则')),
              value: custom,
              onChanged: (v) => setState(() {
                if (!v) {
                  final fields = raw.split(',').map((s) => s.trim()).toList();
                  final match = fields.first == 'MATCH';
                  final option = fields.last == 'no-resolve';
                  if (!types.contains(fields.first) ||
                      fields.length != (match ? 2 : 3) + (option ? 1 : 0)) {
                    error = tr('这条规则只能用原始文本编辑');
                    return;
                  }
                  type = fields.first;
                  payload = match ? '' : fields[1];
                  target = fields[match ? 1 : 2];
                  resolve = option;
                }
                error = null;
                custom = v;
                if (v) {
                  raw = [
                    type,
                    if (type != 'MATCH') payload,
                    target,
                    if (resolve) 'no-resolve',
                  ].join(',');
                }
              }),
            ),
            if (custom)
              field(
                tr('规则'),
                raw,
                (v) => raw = v,
                hint: 'DOMAIN-SUFFIX,example.com,DIRECT',
              )
            else ...[
              drop(
                tr('类型'),
                type,
                {
                  for (final t in types)
                    if (widget.allowProcessTypes ||
                        t == type ||
                        (t != 'PROCESS-NAME' && t != 'PROCESS-PATH'))
                      t: t,
                },
                (v) {
                  type = v;
                  resolve = false;
                },
              ),
              if (type != 'MATCH')
                field(
                  tr('内容'),
                  payload,
                  (v) => payload = v,
                  hint: tr('例如 example.com'),
                ),
              drop(tr('走哪个策略组'), target, {
                for (final g in [...groups, ...builtinProxies, target]) g: g,
              }, (v) => target = v),
              if (const [
                'IP-CIDR',
                'IP-CIDR6',
                'GEOIP',
                'IP-ASN',
                'RULE-SET',
              ].contains(type))
                CheckboxListTile(
                  title: Text(tr('no-resolve（不为匹配而解析域名）')),
                  value: resolve,
                  onChanged: (v) => setState(() => resolve = v == true),
                ),
            ],
            drop(tr('位置'), position, _positions, (v) => position = v),
            SwitchListTile(
              contentPadding: EdgeInsets.zero,
              title: Text(tr('用于全部配置')),
              value: global,
              onChanged: widget.profile == null
                  ? null
                  : (v) => setState(() => global = v),
            ),
          ],
          if (error case final reason?)
            Text(
              reason,
              style: TextStyle(color: Theme.of(context).colorScheme.error),
            ),
        ],
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(tr('取消')),
      ),
      FilledButton(
        key: const Key('save-rule'),
        onPressed:
            saving || widget.process && action == 'force_group' && group == null
            ? null
            : save,
        child: Text(tr('保存')),
      ),
    ],
  );
}
