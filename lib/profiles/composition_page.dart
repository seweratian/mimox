import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart';

class CompositionPage extends StatefulWidget {
  const CompositionPage(this.c, this.detail, {super.key, this.borrow = false});
  final AppController c;
  final ProfileDetail detail;
  final bool borrow;
  @override
  State<CompositionPage> createState() => _CompositionState();
}

class _CompositionState extends State<CompositionPage> {
  AppController get c => widget.c;
  late ProfileDetail d = widget.detail;
  String get id => d.profile.id;
  bool loading = true, failed = false;
  final sources = <String, ProfileDetail>{};
  List<String> groups = [];
  List<ImportAddition> rows = [];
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
      sources.clear();
      for (final p in c.profiles) {
        if (!mounted) return;
        if (p.id != id) sources[p.id] = await c.api.profileDetail(p.id);
      }
      if (!widget.borrow) {
        rows = await c.api.additions(id);
        groups = d.groups;
        if (c.supports('compile.preview')) {
          try {
            groups = (await c.api.preview(id)).groups;
          } on ApiException {
            /* Keep catalog groups when preview fails. */
          }
        }
      }
    } catch (_) {
      failed = true;
    }
    if (mounted) setState(() => loading = false);
  }

  Future<void> change(Future<bool> Function() op) async {
    if (loading || c.busy) return;
    setState(() => loading = true);
    try {
      final ok = await op();
      if (!mounted) return;
      if (!ok) snack(context, tr('保存失败，请检查配置'));
      if (widget.borrow) d = await c.api.profileDetail(id);
      if (mounted) await load();
    } catch (_) {
      if (mounted) {
        setState(() {
          failed = true;
          loading = false;
        });
      }
    }
  }

  Future<void> add([ImportAddition? old]) async {
    final target = await showDialog<String>(
      context: context,
      builder: (context) => SimpleDialog(
        title: Text(old == null ? tr('加入哪个策略组？') : tr('改为加入哪个组？')),
        children: [
          for (final g in groups)
            if (g != old?.group)
              SimpleDialogOption(
                onPressed: () => Navigator.pop(context, g),
                child: Text(g),
              ),
        ],
      ),
    );
    if (target == null || !mounted) return;
    final ids = old != null
        ? [old.value]
        : await Navigator.push<List<String>>(
            context,
            MaterialPageRoute(
              builder: (_) => _NodePicker(
                sources.values,
                exclude: rows
                    .where((r) => r.group == target && r.kind == 'node')
                    .map((r) => r.value)
                    .toSet(),
              ),
            ),
          );
    if (ids == null || !mounted) return;
    await change(() async {
      final count = await c.editor.addMembers(
        id,
        target,
        old?.kind ?? 'node',
        ids,
        old?.position ?? 'tail',
      );
      if (!mounted) return false;
      if (count != ids.length) {
        snack(context, tr('已保存 {0}/{1} 条，请检查输入后重试', [count, ids.length]));
        return true;
      }
      if (old != null && await c.editor.removeMember(old.id) == 0) {
        if (mounted) snack(context, tr('已加入新组，旧组仍保留此成员'));
      } else if (mounted) {
        snack(context, tr('已把 {0} 个节点加入「{1}」', [count, target]));
      }
      return true;
    });
  }

  Iterable<CatalogNode> nodes(ProfileDetail p) =>
      p.profile.isLibrary ? p.ownNodes : p.nodes;
  Widget additions() {
    final index = {
      for (final p in [...sources.values, d])
        for (final n in nodes(p)) n.id: (n, p.profile.name),
    };
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 16, 16, 96),
      children: [
        Text(tr('可以把节点库或其他订阅里的节点加入这个配置的策略组。\n它们仍然跟随各自的来源更新。')),
        if (groups.isEmpty) Text(tr('暂无策略组')),
        for (final a in rows)
          Builder(
            builder: (context) {
              final entry = a.kind == 'node' ? index[a.value] : null;
              return ListTile(
                leading: const Icon(Icons.hub_outlined),
                title: Text(
                  entry?.$1.label ??
                      (a.kind == 'node' ? tr('已删除的节点') : a.value),
                ),
                subtitle: Text(
                  [
                    if (entry != null) tr('来自 {0}', [entry.$2]),
                    if (entry?.$1.stale ?? false) tr('已从来源移除'),
                    a.orphaned
                        ? tr('目标组「{0}」已不存在，请重新选择', [a.group])
                        : tr('加入「{0}」', [a.group]),
                  ].join(' · '),
                ),
                trailing: !c.supports('addition.delete')
                    ? null
                    : PopupMenuButton<String>(
                        onSelected: (v) async {
                          if (v == 'move') {
                            await add(a);
                            return;
                          }
                          if (await confirm(
                                context,
                                tr('移出'),
                                a.group,
                                danger: true,
                              ) &&
                              mounted) {
                            await change(
                              () async =>
                                  await c.editor.removeMember(a.id) == 1,
                            );
                          }
                        },
                        itemBuilder: (_) => [
                          if (c.supports('addition.add') &&
                              groups.any((g) => g != a.group))
                            PopupMenuItem(
                              value: 'move',
                              child: Text(tr('换一个组')),
                            ),
                          PopupMenuItem(value: 'remove', child: Text(tr('移出'))),
                        ],
                      ),
              );
            },
          ),
      ],
    );
  }

  Widget borrow() {
    final lender = sources[d.ruleSource?.replaceFirst(RegExp(r'^borrow:'), '')];
    final eligible = sources.values.where(
      (s) =>
          !s.profile.isLibrary && s.ruleSource == null && s.groups.isNotEmpty,
    );
    final modes = {
      'as_is': tr('原样保留'),
      'all_nodes': tr('我的全部节点'),
      'follow_main': tr('跟随主组'),
      'pick': tr('指定节点'),
      'auto': tr('恢复自动'),
    };
    Widget heading(String title) => Padding(
      padding: const EdgeInsets.fromLTRB(16, 18, 16, 6),
      child: Text(title, style: Theme.of(context).textTheme.titleSmall),
    );
    Widget choice(String key, String title, [String? desc]) =>
        RadioListTile<String>(
          value: key,
          enabled: c.supports('profile.update'),
          title: Text(title),
          subtitle: desc == null ? null : Text(desc),
        );
    return RadioGroup<String>(
      groupValue: d.ruleSource ?? '',
      onChanged: (s) {
        if (s != null && s != (d.ruleSource ?? '')) {
          change(() => c.editor.setRuleSource(id, s.isEmpty ? null : s));
        }
      },
      child: ListView(
        padding: const EdgeInsets.only(bottom: 32),
        children: [
          heading(tr('内置模板')),
          choice(
            'template:bypass_cn',
            tr('绕过大陆'),
            tr('内置官方 GeoSite/GeoIP 离线直连，零外部依赖，完整覆盖 Google / 翻译 / Play 商店'),
          ),
          choice(
            'template:fine',
            tr('精细分流（DustinWin）'),
            tr('每日更新 .mrs 规则集，独立分组控制 AI 服务、谷歌服务、国际流媒体、电报消息与国内直连'),
          ),
          choice('template:global', tr('全局代理'), tr('全部走「节点选择」')),
          heading(tr('套用机场规则')),
          if (eligible.isEmpty)
            ListTile(
              title: Text(tr('还没有可借用的订阅')),
              subtitle: Text(tr('先添加一份带规则的 Clash 订阅（机场订阅），这里就能借用它的分流规则')),
            ),
          for (final s in eligible)
            choice(
              'borrow:${s.profile.id}',
              tr('借用：{0}', [s.profile.name]),
              tr('用它的规则和策略组结构，里面只放你自己的节点'),
            ),
          if (!d.profile.isLibrary) ...[
            heading(tr('我自己的规则')),
            choice('', d.profile.name, tr('本地配置里的规则和策略组')),
          ],
          if (lender != null) ...[
            heading(tr('借用组映射')),
            if (d.nodes.isEmpty) Text(tr('\n⚠ 你还没有节点，连接会失败。')),
            for (final g in lender.groups)
              Builder(
                builder: (context) {
                  final current = d.borrow
                      .where(
                        (b) =>
                            b.group == g &&
                            b.sourceProfileId == lender.profile.id,
                      )
                      .firstOrNull;
                  return ListTile(
                    title: Text(g),
                    subtitle: Text(
                      [
                        if (current != null)
                          modes[current.mode] ?? current.mode,
                        if (current?.mode == 'pick')
                          for (final n in d.nodes)
                            if (current!.nodeIds.contains(n.id)) n.label,
                        (current?.userSet ?? false) ? tr('手动设置') : tr('自动'),
                      ].join(' · '),
                    ),
                    trailing: !c.supports('borrow.set')
                        ? null
                        : PopupMenuButton<String>(
                            itemBuilder: (_) => [
                              for (final m in modes.entries)
                                PopupMenuItem(
                                  value: m.key,
                                  child: Text(m.value),
                                ),
                            ],
                            onSelected: (mode) async {
                              List<String>? ids;
                              if (mode == 'pick') {
                                ids = await Navigator.push<List<String>>(
                                  context,
                                  MaterialPageRoute(
                                    builder: (_) => _NodePicker([
                                      d,
                                    ], initial: current?.nodeIds ?? []),
                                  ),
                                );
                                if (ids == null || !mounted) return;
                              }
                              await change(
                                () => c.editor.setBorrow(
                                  profileId: id,
                                  group: g,
                                  sourceProfileId: lender.profile.id,
                                  mode: mode == 'auto' ? null : mode,
                                  nodeIds: ids,
                                  userSet: true,
                                  remove: mode == 'auto',
                                ),
                              );
                            },
                          ),
                  );
                },
              ),
          ],
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(
      title: Text(
        widget.borrow
            ? tr('{0} · 规则来源', [d.profile.name])
            : tr('「{0}」的加入节点', [d.profile.name]),
      ),
    ),
    floatingActionButton:
        widget.borrow ||
            loading ||
            failed ||
            groups.isEmpty ||
            !c.supports('addition.add')
        ? null
        : FloatingActionButton.extended(
            onPressed: () => add(),
            icon: const Icon(Icons.add),
            label: Text(tr('从其他来源加入')),
          ),
    body: loading
        ? const Center(child: CircularProgressIndicator())
        : failed
        ? Center(
            child: TextButton(onPressed: load, child: Text(tr('重试'))),
          )
        : widget.borrow
        ? borrow()
        : additions(),
  );
}

class _NodePicker extends StatefulWidget {
  const _NodePicker(this.sources, {this.exclude = const {}, this.initial});
  final Iterable<ProfileDetail> sources;
  final Set<String> exclude;
  final List<String>? initial;
  @override
  State<_NodePicker> createState() => _PickState();
}

class _PickState extends State<_NodePicker> {
  String query = '';
  Iterable<CatalogNode> nodes(ProfileDetail p) =>
      (widget.initial == null && p.profile.isLibrary ? p.ownNodes : p.nodes)
          .where((n) => !widget.exclude.contains(n.id));
  late final selected = {
    for (final p in widget.sources)
      for (final n in nodes(p))
        if (widget.initial?.contains(n.id) ?? false) n.id,
  };
  @override
  Widget build(BuildContext context) => Scaffold(
    appBar: AppBar(
      title: Text(tr('选择节点')),
      actions: [
        TextButton(
          onPressed: selected.isEmpty
              ? null
              : () => Navigator.pop(context, selected.toList()),
          child: Text(tr('确定（{0}）', [selected.length])),
        ),
      ],
    ),
    body: Column(
      children: [
        Padding(
          padding: const EdgeInsets.all(16),
          child: TextField(
            decoration: InputDecoration(
              prefixIcon: const Icon(Icons.search),
              hintText: tr('搜索节点'),
            ),
            onChanged: (v) => setState(() => query = v.trim().toLowerCase()),
          ),
        ),
        Expanded(
          child: ListView(
            children: [
              for (final p in widget.sources) ...[
                ListTile(
                  title: Text(p.profile.isLibrary ? tr('节点库') : p.profile.name),
                ),
                for (final n in nodes(p))
                  if (n.label.toLowerCase().contains(query))
                    CheckboxListTile(
                      title: Text(n.label),
                      subtitle: Text(n.stale ? tr('已移除') : n.type),
                      value: selected.contains(n.id),
                      onChanged: (v) => setState(() {
                        if (v == true) {
                          selected.add(n.id);
                        } else {
                          selected.remove(n.id);
                        }
                      }),
                    ),
              ],
            ],
          ),
        ),
      ],
    ),
  );
}
