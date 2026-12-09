// The profiles page: import, list, detail, rule source and borrowing,
// overrides and node actions.

import 'package:file_picker/file_picker.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_widgets.dart';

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
    final preview = c.preview;
    // Busy, or an operation a remote role may not use.
    bool off(String operation) => c.busy || !c.allows(operation);
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        if (c.allows('profile.import'))
          V3Section(
            title: tr('导入'),
            children: [
              TextField(
                controller: _url,
                decoration: InputDecoration(
                  labelText: tr('订阅链接'),
                  hintText: 'https://',
                ),
                onSubmitted: (_) => _importUrl(),
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  FilledButton(
                    onPressed: off('profile.import') ? null : _importUrl,
                    child: Text(tr('导入订阅')),
                  ),
                  OutlinedButton(
                    onPressed: off('profile.import') ? null : _importFile,
                    child: Text(tr('导入本地文件')),
                  ),
                ],
              ),
            ],
          ),
        V3Section(
          title: tr('配置列表'),
          children: [
            if (c.profiles.isEmpty) Text(tr('还没有配置')),
            for (final p in c.profiles)
              ListTile(
                contentPadding: EdgeInsets.zero,
                selected: p.id == c.selectedProfileId,
                title: Text(p.name),
                subtitle: Text(
                  p.kind == 'subscription' ? tr('订阅') : tr('本地文件'),
                ),
                onTap: c.busy ? null : () => c.selectProfile(p.id),
                trailing: Wrap(
                  children: [
                    if (p.kind == 'subscription')
                      IconButton(
                        tooltip: tr('更新订阅'),
                        icon: const Icon(Icons.refresh),
                        onPressed: off('profile.refresh')
                            ? null
                            : () => c.refreshProfile(p.id),
                      ),
                    if (c.allows('profile.delete'))
                      IconButton(
                        tooltip: tr('删除'),
                        icon: const Icon(Icons.delete_outline),
                        onPressed: c.busy ? null : () => _delete(p),
                      ),
                  ],
                ),
              ),
          ],
        ),
        if (detail != null)
          V3Section(
            title: detail.profile.name,
            children: [
              if (detail.urlOrigin.isNotEmpty)
                Text(tr('来源：{0}', [detail.urlOrigin])),
              Text(
                tr('节点 {0} 个，策略组 {1} 个', [
                  detail.nodes.length,
                  detail.groups.length,
                ]),
              ),
              if (detail.lastError.isNotEmpty)
                Text(
                  tr('上次更新失败：{0}', [detail.lastError]),
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              const SizedBox(height: 8),
              OutlinedButton(
                onPressed: off('compile.preview') ? null : c.previewSelected,
                child: Text(tr('预览编译')),
              ),
              if (preview != null &&
                  preview.profileId == detail.profile.id) ...[
                const SizedBox(height: 8),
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
              const Divider(height: 24),
              Row(
                children: [
                  Text(tr('规则来源')),
                  const SizedBox(width: 12),
                  Expanded(
                    child: DropdownButton<String?>(
                      key: const Key('v3-rule-source-dropdown'),
                      isExpanded: true,
                      value: detail.ruleSource,
                      onChanged: off('profile.update')
                          ? null
                          : (v) => c.setProfileRuleSource(detail.profile.id, v),
                      items: _ruleSourceItems(c, detail),
                    ),
                  ),
                ],
              ),
              if (detail.borrow.isNotEmpty) ...[
                const SizedBox(height: 8),
                Text(
                  tr('借用组映射'),
                  style: Theme.of(context).textTheme.titleSmall,
                ),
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
              const Divider(height: 24),
              Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('覆写（{0}）', [detail.overrides.length]),
                      style: Theme.of(context).textTheme.titleSmall,
                    ),
                  ),
                  FilledButton.tonalIcon(
                    key: const Key('v3-override-add'),
                    icon: const Icon(Icons.add, size: 18),
                    label: Text(tr('新增覆写')),
                    onPressed: off('override.upsert')
                        ? null
                        : () => _editOverride(profileId: detail.profile.id),
                  ),
                ],
              ),
              if (detail.overrides.isEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Text(
                    tr('暂无覆写'),
                    style: Theme.of(context).textTheme.bodySmall,
                  ),
                ),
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
              if (detail.nodes.isNotEmpty) ...[
                const Divider(height: 24),
                Text(
                  tr('节点列表（{0}）', [detail.nodes.length]),
                  style: Theme.of(context).textTheme.titleSmall,
                ),
                for (final n in detail.nodes)
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    title: Text(
                      n.name,
                      style: n.hidden
                          ? TextStyle(
                              color: Theme.of(context)
                                  .colorScheme
                                  .onSurfaceVariant,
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
                            n.favorite ? Icons.star : Icons.star_border,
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
            ],
          ),
      ],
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
