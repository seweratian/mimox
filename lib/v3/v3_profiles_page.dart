// The profiles page, as 1.0.x drew it: an import bar, one card per
// profile (the one in use outlined, the selected one with its numbers),
// and the selected profile's rule source, overrides and nodes beside the
// list on wide screens, below it on phones.

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag, fmtTime;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, Panel;
import 'v3_client.dart';
import 'v3_controller.dart';

class V3ProfilesPage extends StatefulWidget {
  const V3ProfilesPage(this.c, {super.key});

  final V3Controller c;

  @override
  State<V3ProfilesPage> createState() => _ProfilesPageState();
}

class _ProfilesPageState extends State<V3ProfilesPage> {
  final _url = TextEditingController();

  @override
  void dispose() {
    _url.dispose();
    super.dispose();
  }

  Future<void> _importUrl() async {
    final url = _url.text.trim();
    if (url.isEmpty) return;
    await widget.c.importUrl(url);
    if (mounted && widget.c.lastError == null) _url.clear();
  }

  Future<void> _importFile() async {
    final file = await FilePicker.pickFile(dialogTitle: tr('选择 Clash YAML 文件'));
    if (file == null) return;
    final bytes = await file.readAsBytes();
    if (!mounted) return;
    await widget.c.importFile(bytes, name: file.name);
  }

  Future<void> _refreshAll() async {
    for (final p in widget.c.profiles.where((p) => p.kind == 'subscription')) {
      if (!mounted) return;
      await widget.c.refreshProfile(p.id);
    }
  }

  Future<void> _delete(V3Profile p) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('删除配置')),
        content: Text(tr('删除“{0}”？', [p.name])),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('删除')),
          ),
        ],
      ),
    );
    if (ok == true && mounted) await widget.c.deleteProfile(p.id);
  }

  Future<void> _editOverride({
    required String profileId,
    V3Override? existing,
  }) async {
    final result = await showDialog<_OverrideDraft>(
      context: context,
      builder: (_) => _OverrideEditorDialog(existing: existing),
    );
    if (result == null || !mounted || result.name.isEmpty) return;
    await widget.c.upsertOverride(
      id: existing?.id,
      profileId: existing == null ? profileId : existing.profileId,
      name: result.name,
      kind: result.kind,
      content: existing != null && result.content.isEmpty
          ? null
          : result.content,
      enabled: result.enabled,
      priority: result.priority,
    );
  }

  List<DropdownMenuItem<String?>> _ruleSourceItems(
    V3Controller c,
    V3ProfileDetail detail,
  ) {
    final items = <DropdownMenuItem<String?>>[
      DropdownMenuItem(value: null, child: Text(tr('使用配置自身规则'))),
      DropdownMenuItem(
        value: 'template:bypass_cn',
        child: Text(tr('内置模板：绕过中国大陆')),
      ),
      DropdownMenuItem(value: 'template:global', child: Text(tr('内置模板：全局代理'))),
      for (final other in c.profiles)
        if (other.id != detail.profile.id)
          DropdownMenuItem(
            value: 'borrow:${other.id}',
            child: Text(tr('借用：{0}', [other.name])),
          ),
    ];
    final current = detail.ruleSource;
    if (current != null && !items.any((e) => e.value == current)) {
      items.add(DropdownMenuItem(value: current, child: Text(current)));
    }
    return items;
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final detail = c.selectedProfileDetail;
    final list = <Widget>[
      if (c.allows('profile.import')) _importBar(c),
      _Section(
        tr('订阅与配置'),
        hint: tr('机场订阅和本地 Clash 配置，点卡片查看详情'),
        action:
            c.allows('profile.refresh') &&
                c.profiles.any((p) => p.kind == 'subscription')
            ? TextButton.icon(
                key: const Key('v3-profiles-refresh-all'),
                onPressed: c.busy ? null : _refreshAll,
                icon: const Icon(Icons.refresh_rounded, size: 18),
                label: Text(tr('全部更新')),
              )
            : null,
      ),
      if (c.profiles.isEmpty)
        Panel(
          child: Text(
            tr('还没有配置'),
            style: TextStyle(color: Mimo.of(context).muted),
          ),
        ),
      for (final p in c.profiles)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: _ProfileCard(
            c: c,
            p: p,
            detail: detail?.profile.id == p.id ? detail : null,
            onDelete: () => _delete(p),
          ),
        ),
    ];
    final details = detail == null ? const <Widget>[] : _details(c, detail);
    // Every part is built at once (no lazy list), so a scroll to any card
    // finds it.
    return LayoutBuilder(
      builder: (context, box) {
        final two = twoColumns(box.maxWidth) && details.isNotEmpty;
        Widget col(List<Widget> w) =>
            Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: w);
        return LayoutSwitchFade(
          layout: two,
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(16, 4, 16, 24),
            child: two
                ? Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: col(list)),
                      const SizedBox(width: 20),
                      Expanded(child: col(details)),
                    ],
                  )
                : col([...list, ...details]),
          ),
        );
      },
    );
  }

  Widget _importBar(V3Controller c) {
    final off = c.busy || !c.allows('profile.import');
    return Padding(
      padding: const EdgeInsets.only(top: 8),
      child: Panel(
        key: const Key('v3-import-bar'),
        padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                const IconBadge(Icons.add_link_rounded, size: 34),
                const SizedBox(width: 12),
                Expanded(
                  child: TextField(
                    controller: _url,
                    decoration: InputDecoration(
                      labelText: tr('订阅链接'),
                      hintText: 'https://',
                      isDense: true,
                    ),
                    onSubmitted: (_) => _importUrl(),
                  ),
                ),
              ],
            ),
            const SizedBox(height: 10),
            Wrap(
              alignment: WrapAlignment.end,
              spacing: 8,
              runSpacing: 8,
              children: [
                OutlinedButton.icon(
                  onPressed: off ? null : _importFile,
                  icon: const Icon(Icons.description_outlined, size: 18),
                  label: Text(tr('导入本地文件')),
                ),
                FilledButton.icon(
                  onPressed: off ? null : _importUrl,
                  icon: const Icon(Icons.cloud_download_outlined, size: 18),
                  label: Text(tr('导入订阅')),
                ),
              ],
            ),
          ],
        ),
      ),
    );
  }

  /// The selected profile: compile preview, rule source and borrowing,
  /// overrides, nodes.
  List<Widget> _details(V3Controller c, V3ProfileDetail detail) {
    final cs = Theme.of(context).colorScheme;
    final m = Mimo.of(context);
    final preview = c.preview;
    bool off(String operation) => c.busy || !c.allows(operation);
    return [
      _Section(
        detail.profile.name,
        hint: detail.urlOrigin.isEmpty
            ? null
            : tr('来源：{0}', [detail.urlOrigin]),
        action: TextButton.icon(
          onPressed: off('compile.preview') ? null : c.previewSelected,
          icon: const Icon(Icons.fact_check_outlined, size: 18),
          label: Text(tr('预览编译')),
        ),
      ),
      if (preview != null && preview.profileId == detail.profile.id)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: Panel(
            color: m.panelHigh,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SelectableText(tr('计划：{0}', [preview.planId])),
                Text(
                  tr('{0} 个节点，{1} 个策略组，{2} 条规则', [
                    preview.nodeCount,
                    preview.groups.length,
                    preview.ruleCount,
                  ]),
                ),
                if (preview.xrayRequired) Text(tr('需要 Xray 引擎')),
              ],
            ),
          ),
        ),
      _Group(
        icon: Icons.alt_route_rounded,
        title: tr('规则来源'),
        children: [
          DropdownButton<String?>(
            key: const Key('v3-rule-source-dropdown'),
            isExpanded: true,
            underline: const SizedBox.shrink(),
            value: detail.ruleSource,
            onChanged: off('profile.update')
                ? null
                : (v) => c.setProfileRuleSource(detail.profile.id, v),
            items: _ruleSourceItems(c, detail),
          ),
          if (detail.borrow.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(tr('借用组映射'), style: TextStyle(fontSize: 12, color: m.muted)),
            for (final b in detail.borrow)
              ListTile(
                dense: true,
                contentPadding: EdgeInsets.zero,
                title: Text('${b.group} · ${b.mode}'),
                trailing: IconButton(
                  tooltip: tr('重置借用映射'),
                  icon: const Icon(Icons.undo),
                  onPressed: off('borrow.set')
                      ? null
                      : () => c.setBorrow(
                          profileId: detail.profile.id,
                          group: b.group,
                          remove: true,
                        ),
                ),
              ),
          ],
        ],
      ),
      _Group(
        icon: Icons.edit_note_rounded,
        title: tr('覆写（{0}）', [detail.overrides.length]),
        action: FilledButton.tonalIcon(
          key: const Key('v3-override-add'),
          icon: const Icon(Icons.add, size: 18),
          label: Text(tr('新增覆写')),
          onPressed: off('override.upsert')
              ? null
              : () => _editOverride(profileId: detail.profile.id),
        ),
        children: [
          if (detail.overrides.isEmpty)
            Text(tr('暂无覆写'), style: TextStyle(fontSize: 12, color: m.muted)),
          for (final o in detail.overrides)
            ListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: Text(o.name),
              subtitle: Text('${o.kind} · ${o.scope} · #${o.priority}'),
              trailing: Wrap(
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Switch(
                    key: Key('v3-override-toggle-${o.id}'),
                    value: o.enabled,
                    onChanged: off('override.upsert')
                        ? null
                        : (v) => c.upsertOverride(
                            id: o.id,
                            profileId: o.profileId,
                            name: o.name,
                            kind: o.kind,
                            enabled: v,
                            priority: o.priority,
                          ),
                  ),
                  IconButton(
                    key: Key('v3-override-edit-${o.id}'),
                    tooltip: tr('编辑覆写'),
                    icon: const Icon(Icons.edit_outlined),
                    onPressed: off('override.upsert')
                        ? null
                        : () => _editOverride(
                            profileId: detail.profile.id,
                            existing: o,
                          ),
                  ),
                  IconButton(
                    key: Key('v3-override-delete-${o.id}'),
                    tooltip: tr('删除覆写'),
                    icon: const Icon(Icons.delete_outline),
                    onPressed: off('override.delete')
                        ? null
                        : () => c.deleteOverride(o.id),
                  ),
                ],
              ),
            ),
        ],
      ),
      if (detail.nodes.isNotEmpty)
        _Group(
          icon: Icons.dns_rounded,
          title: tr('节点列表（{0}）', [detail.nodes.length]),
          children: [
            for (final n in detail.nodes)
              ListTile(
                dense: true,
                contentPadding: EdgeInsets.zero,
                title: Text(
                  n.name,
                  style: n.hidden
                      ? TextStyle(
                          color: cs.onSurfaceVariant,
                          decoration: TextDecoration.lineThrough,
                        )
                      : null,
                ),
                subtitle: Text(
                  '${n.type} · ${n.engine}${n.remark != null && n.remark!.isNotEmpty ? ' · ${n.remark}' : ''}',
                ),
                trailing: Wrap(
                  children: [
                    IconButton(
                      key: Key('v3-node-fav-${n.id}'),
                      tooltip: n.favorite ? tr('取消收藏') : tr('收藏节点'),
                      icon: Icon(
                        n.favorite ? Icons.star_rounded : Icons.star_border,
                        color: n.favorite ? cs.tertiary : null,
                      ),
                      onPressed: off('node.update')
                          ? null
                          : () => c.updateNode(n.id, favorite: !n.favorite),
                    ),
                    IconButton(
                      key: Key('v3-node-hide-${n.id}'),
                      tooltip: n.hidden ? tr('显示节点') : tr('隐藏节点'),
                      icon: Icon(
                        n.hidden
                            ? Icons.visibility_off_outlined
                            : Icons.visibility_outlined,
                      ),
                      onPressed: off('node.update')
                          ? null
                          : () => c.updateNode(n.id, hidden: !n.hidden),
                    ),
                  ],
                ),
              ),
          ],
        ),
    ];
  }
}

/// A heading with an optional hint and action, as 1.0.x's sections.
class _Section extends StatelessWidget {
  const _Section(this.title, {this.hint, this.action});
  final String title;
  final String? hint;
  final Widget? action;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 18, 0, 8),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontSize: 17,
                    fontWeight: FontWeight.w800,
                  ),
                ),
                if (hint != null)
                  Text(
                    hint!,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: m.muted),
                  ),
              ],
            ),
          ),
          ?action,
        ],
      ),
    );
  }
}

/// One part of the selected profile: an icon and a title over its rows.
class _Group extends StatelessWidget {
  const _Group({
    required this.icon,
    required this.title,
    required this.children,
    this.action,
  });
  final IconData icon;
  final String title;
  final List<Widget> children;
  final Widget? action;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(bottom: 10),
    child: Panel(
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              IconBadge(icon, size: 30),
              const SizedBox(width: 10),
              Expanded(
                child: Text(
                  title,
                  style: const TextStyle(
                    fontSize: 14.5,
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ),
              ?action,
            ],
          ),
          const SizedBox(height: 8),
          ...children,
        ],
      ),
    ),
  );
}

/// A profile: outlined while in use, tinted while selected; the selected
/// one shows its numbers.
class _ProfileCard extends StatelessWidget {
  const _ProfileCard({
    required this.c,
    required this.p,
    required this.detail,
    required this.onDelete,
  });
  final V3Controller c;
  final V3Profile p;
  final V3ProfileDetail? detail;
  final VoidCallback onDelete;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final local = p.kind != 'subscription';
    final inUse = c.sessionSnapshot?.active?.profileId == p.id;
    final selected = p.id == c.selectedProfileId;
    final d = detail;
    final updated = int.tryParse(d?.lastUpdatedAt ?? '');
    return AnimatedContainer(
      key: Key('v3-profile-card-${p.id}'),
      curve: Curves.easeOutCubic,
      duration: const Duration(milliseconds: 150),
      decoration: BoxDecoration(
        color: m.panel,
        gradient: inUse || selected ? m.accentSoft : null,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(
          color: inUse
              ? cs.primary
              : (selected ? cs.primary.withValues(alpha: 0.5) : m.border),
          width: inUse ? 1.5 : 1,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: Material(
        type: MaterialType.transparency,
        child: InkWell(
          onTap: c.busy || selected ? null : () => c.selectProfile(p.id),
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 12, 4, 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Row(
                  children: [
                    Badge(
                      isLabelVisible: d != null && d.lastError.isNotEmpty,
                      child: IconBadge(
                        local ? Icons.description_rounded : Icons.cloud_rounded,
                        size: 34,
                        color: local ? Mimo.cyan : null,
                      ),
                    ),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            p.name,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: const TextStyle(
                              fontSize: 15.5,
                              fontWeight: FontWeight.w700,
                            ),
                          ),
                          Text(
                            local ? tr('本地文件') : tr('订阅'),
                            style: TextStyle(fontSize: 12, color: m.muted),
                          ),
                        ],
                      ),
                    ),
                    if (inUse) Tag(tr('当前')),
                    if (!local && c.allows('profile.refresh'))
                      IconButton(
                        tooltip: tr('更新订阅'),
                        onPressed: c.busy ? null : () => c.refreshProfile(p.id),
                        icon: Icon(
                          Icons.refresh_rounded,
                          color: m.muted,
                          size: 20,
                        ),
                      ),
                    _menu(context, inUse),
                  ],
                ),
                if (d != null) ...[
                  const SizedBox(height: 10),
                  Padding(
                    padding: const EdgeInsets.only(right: 12),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        _Stat(tr('节点'), '${d.nodes.length}'),
                        _Stat(tr('策略组'), '${d.groups.length}'),
                        _Stat(
                          local ? tr('修改于') : tr('更新于'),
                          fmtTime(updated),
                          sub: local
                              ? null
                              : (d.autoUpdate ? tr('自动更新') : tr('手动更新')),
                        ),
                      ],
                    ),
                  ),
                  if (d.lastError.isNotEmpty)
                    Padding(
                      padding: const EdgeInsets.only(top: 8, right: 12),
                      child: Text(
                        tr('上次更新失败：{0}', [d.lastError]),
                        style: TextStyle(color: cs.error, fontSize: 12),
                      ),
                    ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }

  Widget _menu(BuildContext context, bool inUse) {
    final m = Mimo.of(context);
    final canUse = !inUse && c.allows('session.submit');
    final canDelete = c.allows('profile.delete');
    if (!canUse && !canDelete) return const SizedBox(width: 8);
    return PopupMenuButton<String>(
      key: Key('v3-profile-menu-${p.id}'),
      icon: Icon(Icons.more_vert_rounded, color: m.muted),
      enabled: !c.busy,
      onSelected: (v) {
        if (v == 'delete') return onDelete();
        // Connected: switch over now; otherwise it is used next connect.
        c.serving ? c.connect(p.id) : c.selectProfile(p.id);
      },
      itemBuilder: (_) => [
        if (canUse)
          PopupMenuItem(
            value: 'use',
            child: Text(c.serving ? tr('切换到此配置') : tr('设为当前')),
          ),
        if (canDelete) PopupMenuItem(value: 'delete', child: Text(tr('删除'))),
      ],
    );
  }
}

class _Stat extends StatelessWidget {
  const _Stat(this.label, this.value, {this.sub});
  final String label, value;
  final String? sub;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Expanded(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(label, style: TextStyle(fontSize: 11, color: m.muted)),
          const SizedBox(height: 2),
          Text(
            value,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: const TextStyle(fontSize: 14.5, fontWeight: FontWeight.w700),
          ),
          if (sub != null)
            Text(
              sub!,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: m.muted),
            ),
        ],
      ),
    );
  }
}

class _OverrideDraft {
  const _OverrideDraft({
    required this.name,
    required this.kind,
    required this.content,
    required this.enabled,
    required this.priority,
  });

  final String name;
  final String kind;
  final String content;
  final bool enabled;
  final int priority;
}

class _OverrideEditorDialog extends StatefulWidget {
  const _OverrideEditorDialog({this.existing});

  final V3Override? existing;

  @override
  State<_OverrideEditorDialog> createState() => _OverrideEditorDialogState();
}

class _OverrideEditorDialogState extends State<_OverrideEditorDialog> {
  late final TextEditingController _name;
  late final TextEditingController _content;
  late final TextEditingController _priority;
  late String _kind;
  late bool _enabled;

  @override
  void initState() {
    super.initState();
    _name = TextEditingController(text: widget.existing?.name ?? '');
    _content = TextEditingController();
    _priority = TextEditingController(
      text: '${widget.existing?.priority ?? 0}',
    );
    _kind = widget.existing?.kind ?? 'yaml_merge';
    _enabled = widget.existing?.enabled ?? true;
  }

  @override
  void dispose() {
    _name.dispose();
    _content.dispose();
    _priority.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final existing = widget.existing;
    return AlertDialog(
      title: Text(existing == null ? tr('新增覆写') : tr('编辑覆写')),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('v3-override-name-field'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('名称')),
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Text(tr('类型')),
                  const SizedBox(width: 12),
                  DropdownButton<String>(
                    value:
                        const ['yaml_merge', 'script', 'visual'].contains(_kind)
                        ? _kind
                        : 'yaml_merge',
                    onChanged: (v) => setState(() => _kind = v ?? 'yaml_merge'),
                    items: [
                      DropdownMenuItem(
                        value: 'yaml_merge',
                        child: Text(tr('YAML 合并')),
                      ),
                      DropdownMenuItem(value: 'script', child: Text(tr('脚本'))),
                      DropdownMenuItem(value: 'visual', child: Text(tr('可视化'))),
                    ],
                  ),
                  const SizedBox(width: 16),
                  Expanded(
                    child: TextField(
                      controller: _priority,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: tr('优先级')),
                    ),
                  ),
                ],
              ),
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text(tr('启用')),
                value: _enabled,
                onChanged: (v) => setState(() => _enabled = v),
              ),
              TextField(
                key: const Key('v3-override-content-field'),
                controller: _content,
                maxLines: 6,
                decoration: InputDecoration(
                  labelText: existing == null
                      ? tr('覆写内容（YAML / 脚本）')
                      : tr('新内容（留空则保留原内容）'),
                  alignLabelWithHint: true,
                ),
              ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-override-save'),
          onPressed: () => Navigator.pop(
            context,
            _OverrideDraft(
              name: _name.text.trim(),
              kind: _kind,
              content: _content.text,
              enabled: _enabled,
              priority: int.tryParse(_priority.text.trim()) ?? 0,
            ),
          ),
          child: Text(tr('保存')),
        ),
      ],
    );
  }
}
