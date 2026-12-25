import 'dart:convert' show JsonEncoder;

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show Panel;

/// Standalone overrides management page opened from 工具箱 → 覆写.
class OverridesPage extends StatelessWidget {
  const OverridesPage(this.c, {super.key});
  final AppController c;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final detail = c.selectedProfileDetail;
      final profile = detail?.profile;
      final overrides = detail?.overrides ?? const <ProfileOverride>[];
      final canEdit = !c.busy && c.allows('override.upsert');
      final canDelete = !c.busy && c.allows('override.delete');

      Future<void> edit({String? profileId, ProfileOverride? existing}) =>
          editOverride(context, c, profileId: profileId, existing: existing);

      return Scaffold(
        appBar: AppBar(
          title: Text(tr('覆写')),
          actions: [
            if (canEdit)
              TextButton.icon(
                onPressed: () => edit(profileId: null),
                icon: const Icon(Icons.public_rounded, size: 18),
                label: Text(tr('新增全局覆写')),
              ),
            if (canEdit && profile != null)
              IconButton(
                tooltip: tr('新增覆写'),
                icon: const Icon(Icons.add),
                onPressed: () => edit(profileId: profile.id),
              ),
          ],
        ),
        body: detail == null
            ? Center(child: Text(tr('请先在配置页选择或导入一个配置')))
            : ListView(
                padding: const EdgeInsets.all(16),
                children: [
                  Text(
                    tr('当前配置：{0}', [profile!.name]),
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 12),
                  if (overrides.isEmpty)
                    Center(
                      child: Padding(
                        padding: const EdgeInsets.symmetric(vertical: 48),
                        child: Text(tr('还没有覆写，点右上角添加 YAML 合并、JS 脚本或可视化覆写')),
                      ),
                    )
                  else
                    for (final o in overrides)
                      Card(
                        margin: const EdgeInsets.only(bottom: 8),
                        child: ListTile(
                          title: Text(o.name),
                          subtitle: Text(
                            '${o.kind} · ${o.scope == 'global' ? tr('全局') : tr('当前配置')} · #${o.priority}',
                          ),
                          trailing: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Switch(
                                value: o.enabled,
                                onChanged: canEdit
                                    ? (v) => c.editor.saveOverride(
                                        id: o.id,
                                        profileId: o.profileId,
                                        name: o.name,
                                        kind: o.kind,
                                        enabled: v,
                                        priority: o.priority,
                                      )
                                    : null,
                              ),
                              IconButton(
                                tooltip: tr('编辑'),
                                icon: const Icon(Icons.edit_outlined),
                                onPressed: canEdit
                                    ? () => edit(
                                        profileId: o.profileId,
                                        existing: o,
                                      )
                                    : null,
                              ),
                              IconButton(
                                tooltip: tr('删除'),
                                icon: const Icon(Icons.delete_outline),
                                onPressed: canDelete
                                    ? () => c.editor.deleteOverride(o.id)
                                    : null,
                              ),
                            ],
                          ),
                        ),
                      ),
                ],
              ),
      );
    },
  );
}

/// Asks for an override and saves it: a change to [existing], or a new one
/// of [profileId] (null: of every profile).
Future<void> editOverride(
  BuildContext context,
  AppController c, {
  String? profileId,
  ProfileOverride? existing,
}) async {
  // A script for every profile is tried on the one selected.
  final tried = existing?.profileId ?? profileId ?? c.selectedProfileId;
  // The daemon does not send the text of an override: empty keeps it.
  String? changed(_Draft draft) =>
      existing != null && draft.content.isEmpty ? null : draft.content;
  await showDialog<void>(
    context: context,
    builder: (_) => _OverrideEditorDialog(
      existing: existing,
      test: tried == null || !c.allows('override.test')
          ? null
          : (draft) => c.api.testOverride(
              profileId: tried,
              id: existing?.id,
              name: draft.name,
              content: changed(draft),
              priority: draft.priority,
            ),
      save: (draft) async {
        final saved = await c.editor.saveOverride(
          id: existing?.id,
          profileId: existing == null ? profileId : existing.profileId,
          name: draft.name,
          kind: draft.kind,
          content: changed(draft),
          enabled: draft.enabled,
          priority: draft.priority,
        );
        if (saved) return null;
        return c.displayError ?? tr('正在处理其他操作，请稍后再保存');
      },
    ),
  );
}

typedef _Draft = ({
  String name,
  String kind,
  String content,
  bool enabled,
  int priority,
});

class _OverrideEditorDialog extends StatefulWidget {
  const _OverrideEditorDialog({required this.save, this.test, this.existing});

  final ProfileOverride? existing;

  /// Runs a script draft without saving it; null when this client cannot.
  final Future<ScriptRun> Function(_Draft draft)? test;

  /// Saves the draft; answers why it could not. The dialog closes only on
  /// success, so a refused text is not lost.
  final Future<String?> Function(_Draft draft) save;

  @override
  State<_OverrideEditorDialog> createState() => _OverrideEditorDialogState();
}

class _OverrideEditorDialogState extends State<_OverrideEditorDialog> {
  late final TextEditingController _name;
  late final TextEditingController _content;
  late final TextEditingController _priority;
  final _prependRules = TextEditingController();
  final _appendRules = TextEditingController();
  final _deleteRules = TextEditingController();
  final _deleteProxies = TextEditingController();
  final _deleteGroups = TextEditingController();
  final _hosts = TextEditingController();
  bool _visualRaw = false;
  late String _kind;
  late bool _enabled;
  bool _saving = false;
  String? _error;
  bool _testing = false;
  ScriptRun? _tested;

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
    _prependRules.dispose();
    _appendRules.dispose();
    _deleteRules.dispose();
    _deleteProxies.dispose();
    _deleteGroups.dispose();
    _hosts.dispose();
    super.dispose();
  }

  static List<String> _lines(TextEditingController c) => [
    for (final line in c.text.split(RegExp(r'\r?\n')))
      if (line.trim().isNotEmpty) line.trim(),
  ];

  Future<void> _save() async {
    final name = _name.text.trim();
    if (name.isEmpty) {
      setState(() => _error = tr('名称不能为空'));
      return;
    }
    setState(() {
      _saving = true;
      _error = null;
    });
    final error = await widget.save(_draft());
    if (!mounted) return;
    if (error == null) return Navigator.pop(context);
    setState(() {
      _saving = false;
      _error = error;
    });
  }

  _Draft _draft() => (
    name: _name.text.trim(),
    kind: _kind,
    content: _kind == 'visual' ? _buildVisualContent() : _content.text,
    enabled: _enabled,
    priority: int.tryParse(_priority.text.trim()) ?? 0,
  );

  Future<void> _test() async {
    setState(() {
      _testing = true;
      _tested = null;
    });
    ScriptRun result;
    try {
      result = await widget.test!(_draft());
    } on Exception catch (e) {
      result = (output: const [], error: describeError('$e'));
    }
    if (!mounted) return;
    setState(() {
      _testing = false;
      _tested = result;
    });
  }

  /// What the last test run wrote to the console, and how it ended.
  Widget _console(ScriptRun run) {
    final m = Mimo.of(context);
    const mono = TextStyle(fontFamily: 'monospace', fontSize: 12);
    return Panel(
      key: const Key('override-console'),
      color: m.panelHigh,
      child: SelectableText.rich(
        TextSpan(
          style: mono,
          children: [
            for (final line in run.output) TextSpan(text: '$line\n'),
            if (run.error case final error?)
              TextSpan(
                text: error,
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              )
            else
              TextSpan(
                text: run.output.isEmpty ? tr('运行成功，没有输出') : tr('运行成功'),
                style: TextStyle(color: m.muted),
              ),
          ],
        ),
      ),
    );
  }

  String _buildVisualContent() {
    if (_visualRaw) return _content.text;
    final out = <String, Object?>{};
    final prepend = _lines(_prependRules);
    final append = _lines(_appendRules);
    final delRules = _lines(_deleteRules);
    final delProxies = _lines(_deleteProxies);
    final delGroups = _lines(_deleteGroups);
    final hostMap = <String, String>{};
    for (final line in _lines(_hosts)) {
      final sep = line.indexOf('=');
      final colon = line.indexOf(':');
      final i = sep > 0 ? sep : colon;
      if (i > 0) {
        final k = line.substring(0, i).trim();
        final v = line.substring(i + 1).trim();
        if (k.isNotEmpty && v.isNotEmpty) hostMap[k] = v;
      }
    }
    if (prepend.isNotEmpty) out['prependRules'] = prepend;
    if (append.isNotEmpty) out['appendRules'] = append;
    if (delRules.isNotEmpty) out['deleteRules'] = delRules;
    if (delProxies.isNotEmpty) out['deleteProxies'] = delProxies;
    if (delGroups.isNotEmpty) out['deleteGroups'] = delGroups;
    if (hostMap.isNotEmpty) out['hosts'] = hostMap;
    if (out.isEmpty) return '';
    return const JsonEncoder.withIndent('  ').convert(out);
  }

  @override
  Widget build(BuildContext context) {
    final existing = widget.existing;
    final isVisual = _kind == 'visual';
    return AlertDialog(
      title: Text(existing == null ? tr('新增覆写') : tr('编辑覆写')),
      content: SizedBox(
        width: 480,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('override-name-field'),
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
              if (isVisual) ...[
                Align(
                  alignment: Alignment.centerRight,
                  child: TextButton(
                    onPressed: () {
                      if (!_visualRaw) {
                        final built = _buildVisualContent();
                        if (built.isNotEmpty) _content.text = built;
                      }
                      setState(() => _visualRaw = !_visualRaw);
                    },
                    child: Text(_visualRaw ? tr('切换可视化表单') : tr('编辑原始 JSON')),
                  ),
                ),
                if (!_visualRaw) ...[
                  if (existing != null)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Text(
                        tr('留空全部字段则保留原内容；填写任意字段将生成新的可视化覆写'),
                        style: Theme.of(context).textTheme.bodySmall,
                      ),
                    ),
                  TextField(
                    controller: _prependRules,
                    maxLines: 3,
                    decoration: InputDecoration(
                      labelText: tr('前置规则（每行一条）'),
                      hintText: 'DOMAIN-SUFFIX,example.com,DIRECT',
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _appendRules,
                    maxLines: 3,
                    decoration: InputDecoration(
                      labelText: tr('后置规则（插在 MATCH 之前，每行一条）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteRules,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除规则（精确匹配，每行一条）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteProxies,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除节点名称（每行一个）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteGroups,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除策略组名称（每行一个）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _hosts,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('自定义 Hosts（每行一条：域名=IP）'),
                      hintText: 'router.lan=192.168.1.1',
                      alignLabelWithHint: true,
                    ),
                  ),
                ] else
                  TextField(
                    key: const Key('override-content-field'),
                    controller: _content,
                    maxLines: 8,
                    decoration: InputDecoration(
                      labelText: tr('可视化覆写 JSON'),
                      alignLabelWithHint: true,
                    ),
                  ),
              ] else
                TextField(
                  key: const Key('override-content-field'),
                  controller: _content,
                  maxLines: 6,
                  decoration: InputDecoration(
                    labelText: existing == null
                        ? tr('覆写内容（YAML / 脚本）')
                        : tr('新内容（留空则保留原内容）'),
                    alignLabelWithHint: true,
                  ),
                ),
              if (_kind == 'script' && widget.test != null) ...[
                const SizedBox(height: 8),
                Tooltip(
                  message: tr('用当前配置运行一次，不会保存'),
                  child: OutlinedButton.icon(
                    key: const Key('override-test'),
                    onPressed: _testing ? null : _test,
                    icon: const Icon(Icons.play_arrow_rounded, size: 18),
                    label: Text(tr('试运行')),
                  ),
                ),
                if (_tested case final run?) ...[
                  const SizedBox(height: 8),
                  _console(run),
                ],
              ],
              if (_error != null) ...[
                const SizedBox(height: 8),
                Text(
                  _error!,
                  style: TextStyle(
                    color: Theme.of(context).colorScheme.error,
                    fontSize: 12.5,
                  ),
                ),
              ],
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
          key: const Key('override-save'),
          onPressed: _saving ? null : _save,
          child: Text(tr('保存')),
        ),
      ],
    );
  }
}
