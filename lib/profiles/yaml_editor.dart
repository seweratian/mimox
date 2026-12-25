import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart' show confirm, snack;
import '../ui/theme.dart';

String _unreachableText(int rules) =>
    tr('MATCH 之后还有 {0} 条规则，它们永远不会命中', [rules]);

/// The source text of a local YAML profile. Saving imports it again: nodes
/// that stay keep the user's changes, and a running profile follows.
class YamlEditorPage extends StatefulWidget {
  const YamlEditorPage(this.c, this.profile, {super.key});
  final AppController c;
  final Profile profile;

  @override
  State<YamlEditorPage> createState() => _YamlEditorPageState();
}

class _YamlEditorPageState extends State<YamlEditorPage> {
  final _text = TextEditingController();

  /// As read; null until then.
  ({String text, String revision, int unreachableRules})? _source;
  String? _error;
  bool _saving = false;

  bool get _dirty => _source != null && _text.text != _source!.text;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final source = await widget.c.api.profileYaml(widget.profile.id);
      if (!mounted) return;
      _text.text = source.text;
      setState(() => _source = source);
    } on Exception catch (e) {
      if (mounted) {
        setState(() => _error = '${tr('源文件读取失败')}\n${describeError('$e')}');
      }
    }
  }

  Future<void> _save() async {
    final c = widget.c;
    setState(() => _saving = true);
    final unreachable = await c.editor.saveYaml(
      widget.profile.id,
      _source!.revision,
      _text.text,
    );
    if (!mounted) return;
    if (unreachable == null) {
      setState(() {
        _saving = false;
        _error = c.displayError ?? tr('正在处理其他操作，请稍后再保存');
      });
      return;
    }
    snack(
      context,
      c.displayError ??
          [
            tr('已保存源文件'),
            if (unreachable > 0) _unreachableText(unreachable),
          ].join('\n'),
    );
    Navigator.pop(context);
  }

  Future<void> _leave() async {
    final yes = await confirm(
      context,
      tr('放弃修改？'),
      tr('源文件的修改还没有保存。'),
      ok: tr('放弃'),
      danger: true,
    );
    if (yes && mounted) Navigator.pop(context);
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: _text,
    builder: (context, _) => PopScope(
      canPop: !_dirty,
      onPopInvokedWithResult: (popped, _) {
        if (!popped) _leave();
      },
      child: Scaffold(
        appBar: AppBar(
          title: Text(widget.profile.name),
          actions: [
            TextButton(
              key: const Key('yaml-save'),
              onPressed: _dirty && !_saving ? _save : null,
              child: Text(tr('保存')),
            ),
          ],
        ),
        body: Column(
          children: [
            if (_error case final error?)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                child: SelectableText(
                  error,
                  key: const Key('yaml-error'),
                  style: TextStyle(color: Theme.of(context).colorScheme.error),
                ),
              ),
            if (_source case final source? when source.unreachableRules > 0)
              Padding(
                key: const Key('yaml-unreachable'),
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                child: Text(
                  _unreachableText(source.unreachableRules),
                  style: TextStyle(color: Mimo.of(context).fair),
                ),
              ),
            Expanded(
              child: _source == null
                  ? Center(
                      child: _error == null
                          ? const CircularProgressIndicator()
                          : null,
                    )
                  : TextField(
                      key: const Key('yaml-text'),
                      controller: _text,
                      readOnly: _saving,
                      expands: true,
                      maxLines: null,
                      autocorrect: false,
                      enableSuggestions: false,
                      textAlignVertical: TextAlignVertical.top,
                      style: const TextStyle(
                        fontFamily: 'monospace',
                        fontSize: 13,
                      ),
                      decoration: const InputDecoration(
                        border: InputBorder.none,
                        enabledBorder: InputBorder.none,
                        focusedBorder: InputBorder.none,
                        contentPadding: EdgeInsets.all(16),
                      ),
                    ),
            ),
          ],
        ),
      ),
    ),
  );
}
