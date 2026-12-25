// The "fill in a node" page: with no node it
// builds an own node (engine choice, library or not) through
// /v1/library/node; with one it edits that node's parameters, saved as the
// RFC 7386 userPatch over its upstream spec so an update keeps the edit.

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show SettingsGroup;
import 'node_draft.dart';
import 'node_form.dart';

class NodeBuilderPage extends StatefulWidget {
  const NodeBuilderPage(this.c, {super.key, this.editing});

  final AppController c;

  /// The node whose parameters this edits; null builds a new own node.
  final NodeDetail? editing;

  @override
  State<NodeBuilderPage> createState() => _NodeBuilderPageState();
}

class _NodeBuilderPageState extends State<NodeBuilderPage> {
  late final NodeEdit? _edit = widget.editing == null
      ? null
      : NodeEdit(widget.editing!);
  late final NodeDraft d = _edit?.draft ?? NodeDraft();

  /// 'auto', 'mihomo' or 'xray' for a new node.
  String _engine = 'auto';
  bool _pick = false;

  /// An edit of a node waiting for review also confirms it.
  late bool _confirm = widget.editing?.node.needsReview ?? false;
  bool _showErrors = false;
  String? _refused;
  int _gen = 0;

  AppController get c => widget.c;

  bool get _canSave =>
      _edit == null ? c.editor.canCreateNodes : c.editor.canEditNodes;

  String? get _problem => switch (_edit) {
    final e? => e.problem,
    null => d.problem,
  };

  void _change(void Function() f) => setState(() {
    f();
    d.normalize();
    if ((_engine == 'mihomo' && !d.mihomoOk) ||
        (_engine == 'xray' && !d.xrayOk)) {
      _engine = 'auto';
    }
    _refused = null;
  });

  Future<void> _pickChainTarget() async {
    final chosen = await showChainTargetPicker(
      context,
      controller: c,
      current: d.dialerProxy.trim(),
      requireUdp: d.requiresUdpFront,
      excludeNodeId: widget.editing?.node.id,
      ownerProfileId: widget.editing?.node.ownerProfileId,
    );
    if (chosen != null && mounted) {
      _change(() {
        d.dialerProxy = chosen;
        if (chosen.isNotEmpty) d.legacyFrontProxy = null;
        _gen++;
      });
    }
  }

  Future<void> _save() async {
    if (!_canSave) return;
    final problem = _problem;
    if (problem != null) {
      setState(() => _showErrors = true);
      snack(context, problem);
      return;
    }
    final edit = _edit;
    final bool ok;
    if (edit == null) {
      ok = await c.editor.createNode(
        d.toSpec(),
        engine: _engine == 'auto' ? null : _engine,
        pick: _pick,
      );
    } else {
      ok = await c.editor.updateNode(
        edit.detail.node.id,
        userPatch: (value: edit.patch()),
        needsReview: _confirm ? false : null,
      );
    }
    if (!mounted) return;
    if (!ok) {
      // mimoxd's reason: the field and the rule, never the value.
      setState(() => _refused = c.displayError);
      return;
    }
    Navigator.pop(context, true);
    snack(
      context,
      edit == null ? tr('已添加节点「{0}」', [d.toSpec()['name']]) : tr('已保存节点参数'),
    );
  }

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    final problem = _problem;
    final error = _refused ?? (_showErrors ? problem : null);
    final editing = widget.editing;
    return Scaffold(
      appBar: AppBar(title: Text(editing == null ? tr('新建自建节点') : tr('编辑参数'))),
      body: AdaptiveListView(
        padding: const EdgeInsets.only(top: 8, bottom: 16),
        children: [
          if (editing != null && editing.node.source != 'user')
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
              child: Text(
                tr('修改会单独保存，订阅更新后依然生效'),
                style: TextStyle(color: t.colorScheme.outline),
              ),
            ),
          NodeFields(
            key: const Key('node-fields'),
            d: d,
            onChange: _change,
            onFill: (f) => _change(() {
              f();
              _gen++;
            }),
            gen: _gen,
            lockProto: editing != null,
            onPickChainTarget: _pickChainTarget,
          ),
          if (editing == null) ...[
            _engines(context),
            SettingsGroup(
              title: tr('自建节点'),
              children: [
                SwitchListTile(
                  key: const Key('node-pick'),
                  value: _pick,
                  title: Text(tr('同时加入节点库')),
                  subtitle: Text(tr('和库里的其他节点一起按节点库的规则使用')),
                  onChanged: (v) => setState(() => _pick = v),
                ),
              ],
            ),
          ] else if (editing.node.needsReview)
            SettingsGroup(
              children: [
                SwitchListTile(
                  key: const Key('node-confirm'),
                  value: _confirm,
                  title: Text(tr('保存后标记为已确认')),
                  subtitle: Text(tr('清除「待确认」；节点要能运行才可以确认')),
                  onChanged: (v) => setState(() => _confirm = v),
                ),
              ],
            ),
        ],
      ),
      bottomNavigationBar: SafeArea(
        child: Padding(
          padding: const EdgeInsets.fromLTRB(16, 8, 16, 16),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (error != null)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: Text(
                    error,
                    key: const Key('node-error'),
                    style: TextStyle(color: t.colorScheme.error),
                  ),
                ),
              SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const Key('node-save'),
                  onPressed: c.busy || !_canSave ? null : _save,
                  child: Text(editing == null ? tr('添加节点') : tr('保存')),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _engines(BuildContext context) {
    final m = Mimo.of(context);
    final rec = d.recommended;
    final effectiveEngine =
        (_engine == 'mihomo' && !d.mihomoOk) || (_engine == 'xray' && !d.xrayOk)
        ? 'auto'
        : _engine;
    final why = rec == 'xray' && d.mihomoOk
        ? tr('XHTTP 是 Xray 自己的传输方式，用 Xray 运行更可靠')
        : rec == 'mihomo' && d.xrayOk
        ? tr('两个内核都能运行，mihomo 更省电')
        : null;
    Widget tile(
      String e,
      String title,
      String sub, {
      bool recommended = false,
    }) => RadioListTile<String>(
      key: Key('node-engine-$e'),
      value: e,
      title: Row(
        children: [
          Text(title),
          if (recommended) ...[
            const SizedBox(width: 8),
            Tag(tr('推荐'), color: Mimo.violet),
          ],
        ],
      ),
      subtitle: Text(sub),
    );
    return RadioGroup<String>(
      groupValue: effectiveEngine,
      onChanged: (v) => setState(() => _engine = v ?? 'auto'),
      child: SettingsGroup(
        title: tr('运行内核'),
        help: tr(
          '由哪个内核来连接这个节点。规则和 DNS 始终由 mihomo 处理，不受影响。\n\n一般选自动。连不上或不稳定时可以换另一个试试；有些协议只有其中一个支持。',
        ),
        children: [
          tile('auto', tr('自动'), tr('由 MimoX 按节点参数选择内核')),
          if (d.mihomoOk)
            tile(
              'mihomo',
              'mihomo',
              tr('内置内核，省电，支持的协议最多'),
              recommended: rec == 'mihomo',
            ),
          if (d.xrayOk)
            tile(
              'xray',
              'Xray',
              tr('由 Xray 插件运行，Xray 的新特性最全'),
              recommended: rec == 'xray',
            ),
          if (why != null || !d.mihomoOk || !d.xrayOk)
            Container(
              alignment: Alignment.centerLeft,
              padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
              child: Text(
                [
                  ?why,
                  if (!d.mihomoOk) d.mihomoBlocker!,
                  if (!d.xrayOk && d.mihomoOk) d.xrayBlocker!,
                ].join('\n'),
                style: TextStyle(color: m.muted, fontSize: 12.5),
              ),
            ),
        ],
      ),
    );
  }
}

/// A node's parameters under edit: the form starts from the node as it
/// runs (upstream spec with the user's patch), and saving yields the patch
/// over the upstream spec that gives the edited node. A chain DNS setting
/// in the upstream spec is not the user's and counts as absent.
class NodeEdit {
  NodeEdit(this.detail) : _base = withoutChainDns(detail.mihomoSpec!) {
    _effective = mergePatch(_base, detail.userPatch);
    draft = NodeDraft.fromSpec(_effective);
  }

  final NodeDetail detail;
  final Map<String, dynamic> _base;
  late final Map<String, Object?> _effective;
  late final NodeDraft draft;

  /// What blocks saving. A subscription node may carry a field the form
  /// would refuse (a malformed UUID upstream); left as it was, that is for
  /// mimoxd to judge, and only what the user broke blocks the save. A new
  /// or own node is checked whole.
  String? get problem {
    if (detail.node.source == 'user') return draft.problem;
    final original = draft.originProblems.toSet();
    return draft.problems.where((p) => !original.contains(p)).firstOrNull;
  }

  /// The new userPatch; null when the edit gives back the upstream spec.
  Map<String, Object?>? patch() {
    final p = editPatch(
      _base,
      detail.userPatch,
      _effective,
      draft.applyTo(_effective),
    )..remove('type');
    return p.isEmpty ? null : p;
  }
}

/// Opens the searchable node / policy-group picker for `dialer-proxy`.
/// Returns the chosen target name, `""` when cleared, or `null` when dismissed.
Future<String?> showChainTargetPicker(
  BuildContext context, {
  required AppController controller,
  required String current,
  required bool requireUdp,
  String? excludeNodeId,
  String? ownerProfileId,
}) async {
  final targets = await controller.editor.dialerTargets(
    excludeNodeId: excludeNodeId,
    ownerProfileId: ownerProfileId,
    requireUdp: requireUdp,
  );
  if (!context.mounted) return null;
  return showModalBottomSheet<String>(
    context: context,
    isScrollControlled: true,
    showDragHandle: true,
    builder: (ctx) => _ChainTargetSheet(
      current: current,
      groups: targets.groups,
      nodes: targets.nodes,
    ),
  );
}

class _ChainTargetSheet extends StatefulWidget {
  const _ChainTargetSheet({
    required this.current,
    required this.groups,
    required this.nodes,
  });

  final String current;
  final List<String> groups;
  final List<({String name, String type, String source})> nodes;

  @override
  State<_ChainTargetSheet> createState() => _ChainTargetSheetState();
}

class _ChainTargetSheetState extends State<_ChainTargetSheet> {
  String _query = '';

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    final q = _query.trim().toLowerCase();
    final groups = [
      for (final g in widget.groups)
        if (q.isEmpty || g.toLowerCase().contains(q)) g,
    ];
    final nodes = [
      for (final n in widget.nodes)
        if (q.isEmpty ||
            n.name.toLowerCase().contains(q) ||
            n.type.toLowerCase().contains(q) ||
            n.source.toLowerCase().contains(q))
          n,
    ];
    final total = widget.groups.length + widget.nodes.length;
    return SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.72,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
              child: Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('选择前置节点或策略组'),
                      style: t.textTheme.titleMedium,
                    ),
                  ),
                ],
              ),
            ),
            if (total > 6)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                child: TextField(
                  key: const Key('chain-target-search'),
                  decoration: InputDecoration(
                    prefixIcon: const Icon(Icons.search, size: 20),
                    hintText: tr('搜索节点或策略组'),
                    isDense: true,
                  ),
                  onChanged: (v) => setState(() => _query = v),
                ),
              ),
            Flexible(
              child: ListView(
                shrinkWrap: true,
                children: [
                  ListTile(
                    key: const Key('chain-target-none'),
                    leading: const Icon(Icons.close),
                    title: Text(tr('不使用链式代理')),
                    selected: widget.current.isEmpty,
                    onTap: () => Navigator.pop(context, ''),
                  ),
                  if (groups.isNotEmpty) ...[
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 10, 16, 4),
                      child: Text(tr('策略组'), style: t.textTheme.labelMedium),
                    ),
                    for (final g in groups)
                      ListTile(
                        leading: const Icon(Icons.layers_outlined),
                        title: Text(g),
                        selected: widget.current == g,
                        onTap: () => Navigator.pop(context, g),
                      ),
                  ],
                  if (nodes.isNotEmpty) ...[
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 10, 16, 4),
                      child: Text(tr('已有节点'), style: t.textTheme.labelMedium),
                    ),
                    for (final n in nodes)
                      ListTile(
                        leading: const Icon(Icons.dns_outlined),
                        title: Text(n.name),
                        subtitle: n.source.isNotEmpty ? Text(n.source) : null,
                        trailing: Tag(n.type),
                        selected: widget.current == n.name,
                        onTap: () => Navigator.pop(context, n.name),
                      ),
                  ],
                  if (groups.isEmpty && nodes.isEmpty)
                    Padding(
                      padding: const EdgeInsets.all(24),
                      child: Center(
                        child: Text(
                          tr('没有可选的前置节点或策略组'),
                          style: TextStyle(color: t.colorScheme.outline),
                        ),
                      ),
                    ),
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }
}
