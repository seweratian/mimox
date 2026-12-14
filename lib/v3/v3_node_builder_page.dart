// 1.0.x's "fill in a node" page (F-PRX-7) on mimoxd: with no node it
// builds an own node (engine choice, library or not) through
// /v1/library/node; with one it edits that node's parameters, saved as the
// RFC 7386 userPatch over its upstream spec so an update keeps the edit.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show SettingsGroup;
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_node_draft.dart';
import 'v3_node_form.dart';

class V3NodeBuilderPage extends StatefulWidget {
  const V3NodeBuilderPage(this.c, {super.key, this.editing});

  final V3Controller c;

  /// The node whose parameters this edits; null builds a new own node.
  final V3NodeDetail? editing;

  @override
  State<V3NodeBuilderPage> createState() => _V3NodeBuilderPageState();
}

class _V3NodeBuilderPageState extends State<V3NodeBuilderPage> {
  late final V3NodeEdit? _edit = widget.editing == null
      ? null
      : V3NodeEdit(widget.editing!);
  late final V3NodeDraft d = _edit?.draft ?? V3NodeDraft();

  /// 'auto', 'mihomo' or 'xray' for a new node.
  String _engine = 'auto';
  bool _pick = false;

  /// An edit of a node waiting for review also confirms it.
  late bool _confirm = widget.editing?.node.needsReview ?? false;
  bool _showErrors = false;
  String? _refused;
  int _gen = 0;

  V3Controller get c => widget.c;

  bool get _canSave => _edit == null ? c.canCreateNodes : c.canEditNodes;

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
      final created = await c.createNode(
        d.toSpec(),
        engine: _engine == 'auto' ? null : _engine,
        pick: _pick,
      );
      ok = created != null;
    } else {
      ok = await c.updateNode(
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
          V3NodeFields(
            key: const Key('v3-node-fields'),
            d: d,
            onChange: _change,
            onFill: (f) => _change(() {
              f();
              _gen++;
            }),
            gen: _gen,
            lockProto: editing != null,
          ),
          if (editing == null) ...[
            _engines(context),
            SettingsGroup(
              title: tr('自建节点'),
              children: [
                SwitchListTile(
                  key: const Key('v3-node-pick'),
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
                  key: const Key('v3-node-confirm'),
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
                    key: const Key('v3-node-error'),
                    style: TextStyle(color: t.colorScheme.error),
                  ),
                ),
              SizedBox(
                width: double.infinity,
                child: FilledButton(
                  key: const Key('v3-node-save'),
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
      key: Key('v3-node-engine-$e'),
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
/// over the upstream spec that gives the edited node.
class V3NodeEdit {
  V3NodeEdit(this.detail)
    : _effective = mergePatch(detail.mihomoSpec!, detail.userPatch) {
    draft = V3NodeDraft.fromSpec(_effective);
  }

  final V3NodeDetail detail;
  final Map<String, Object?> _effective;
  late final V3NodeDraft draft;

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
      detail.mihomoSpec!,
      detail.userPatch,
      _effective,
      draft.applyTo(_effective),
    )..remove('type');
    return p.isEmpty ? null : p;
  }
}
