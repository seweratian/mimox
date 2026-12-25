import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart' show Empty, fmtTime, snack;

/// The rule sets the running core matches with; each can be fetched now
/// instead of at its next scheduled update.
class RuleSetsPage extends StatefulWidget {
  const RuleSetsPage(this.c, {super.key});
  final AppController c;

  @override
  State<RuleSetsPage> createState() => _RuleSetsPageState();
}

class _RuleSetsPageState extends State<RuleSetsPage> {
  List<RuleProvider>? _sets;
  bool _failed = false;

  /// The set being fetched; one at a time.
  String? _updating;

  @override
  void initState() {
    super.initState();
    if (widget.c.serving) _load();
  }

  Future<void> _load() async {
    setState(() => _failed = false);
    try {
      final sets = await widget.c.api.ruleProviders();
      if (mounted) setState(() => _sets = sets);
    } on Exception {
      if (mounted) setState(() => _failed = true);
    }
  }

  Future<void> _update(Iterable<String> names) async {
    final failed = <String>[];
    for (final name in names) {
      setState(() => _updating = name);
      try {
        await widget.c.api.updateRuleProvider(name);
      } on ApiException catch (e) {
        failed.add(
          e.code == 'ProviderUpdateRunning'
              ? tr('{0}：仍在后台更新，稍后刷新查看', [name])
              : tr('{0}：更新失败，仍使用原来的规则。请检查网络和规则集地址', [name]),
        );
      }
      if (!mounted) return;
    }
    setState(() => _updating = null);
    snack(context, failed.isEmpty ? tr('规则集已更新') : failed.join('\n'));
    await _load();
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final sets = _sets;
    final idle = _updating == null && c.allows('session.updateRuleProvider');
    // The core holds an inline set's rules itself: there is nothing to fetch.
    final fetched = [
      for (final s in sets ?? const <RuleProvider>[])
        if (s.vehicleType != 'inline') s.name,
    ];
    return Scaffold(
      appBar: AppBar(
        title: Text(tr('规则集')),
        actions: [
          if (fetched.length > 1)
            TextButton(
              key: const Key('rule-sets-update-all'),
              onPressed: idle ? () => _update(fetched) : null,
              child: Text(tr('全部更新')),
            ),
        ],
      ),
      body: !c.serving
          ? Empty(Icons.dataset_outlined, tr('连接后才能查看规则集'))
          : _failed
          ? Center(
              child: TextButton(onPressed: _load, child: Text(tr('读取失败，点击重试'))),
            )
          : sets == null
          ? const Center(child: CircularProgressIndicator())
          : sets.isEmpty
          ? Empty(Icons.dataset_outlined, tr('当前配置没有规则集'))
          : AdaptiveListView(
              padding: const EdgeInsets.symmetric(vertical: 8),
              children: [
                for (final s in sets)
                  ListTile(
                    title: Text(s.name),
                    subtitle: Text(
                      [
                        tr('{0} 条规则', [s.ruleCount]),
                        if (s.vehicleType == 'inline')
                          tr('写在配置里')
                        else if (s.updatedAt case final at?)
                          tr('更新于 {0}', [fmtTime(at.millisecondsSinceEpoch)])
                        else
                          tr('还没有加载成功'),
                      ].join(' · '),
                    ),
                    trailing: s.name == _updating
                        ? const SizedBox.square(
                            dimension: 24,
                            child: CircularProgressIndicator(strokeWidth: 2),
                          )
                        : s.vehicleType == 'inline'
                        ? null
                        : IconButton(
                            key: Key('rule-set-update-${s.name}'),
                            tooltip: tr('立即更新'),
                            icon: const Icon(Icons.sync_rounded),
                            onPressed: idle ? () => _update([s.name]) : null,
                          ),
                  ),
              ],
            ),
    );
  }
}
