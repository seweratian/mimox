import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart' show snack;

/// Previews migrating [p]'s relay groups to dialer-proxy chains and, on
/// the user's word, saves the result as a new profile. [p] is not
/// changed; the daemon keeps the new profile only once the engine's own
/// check passes.
Future<void> migrateRelay(
  BuildContext context,
  AppController c,
  Profile p,
) async {
  final preview = await c.editor.previewRelayMigration(p.id);
  if (!context.mounted) return;
  if (preview == null) {
    snack(context, c.displayError ?? tr('无法预览 Relay 迁移'));
    return;
  }
  final name = TextEditingController(text: tr('{0}（Relay 迁移）', [p.name]));
  final ok = await showDialog<bool>(
    context: context,
    builder: (context) => AlertDialog(
      key: const Key('relay-migration-dialog'),
      title: Text(tr('迁移 Relay')),
      content: SizedBox(
        width: 460,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(tr('原配置不会改动。迁移结果另存为新配置，通过内核校验后才保存。')),
              if (preview.migrated.isEmpty && preview.refused.isEmpty)
                Padding(
                  padding: const EdgeInsets.only(top: 12),
                  child: Text(tr('这个配置的源文件中没有 relay 策略组。')),
                ),
              for (final m in preview.migrated)
                ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.check_circle_outline, size: 18),
                  title: Text(m.group),
                  subtitle: Text(m.hops.join(' → ')),
                ),
              for (final r in preview.refused)
                ListTile(
                  dense: true,
                  contentPadding: EdgeInsets.zero,
                  leading: Icon(
                    Icons.error_outline,
                    size: 18,
                    color: Theme.of(context).colorScheme.error,
                  ),
                  title: Text(r.group),
                  subtitle: Text(_relayRefusal(r)),
                ),
              if (preview.savable)
                TextField(
                  key: const Key('relay-migration-name'),
                  controller: name,
                  decoration: InputDecoration(labelText: tr('新配置名称')),
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context, false),
          child: Text(tr('取消')),
        ),
        if (preview.savable)
          FilledButton(
            key: const Key('relay-migration-save'),
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('另存为新配置')),
          ),
      ],
    ),
  );
  final chosen = name.text.trim();
  name.dispose();
  if (ok != true) return;
  final saved = await c.editor.saveRelayMigration(p.id, chosen);
  if (!context.mounted) return;
  snack(
    context,
    saved != null
        ? tr('已另存为新配置「{0}」', [saved.name])
        : (c.displayError ?? tr('Relay 迁移失败')),
  );
}

/// Why a relay group has no exact dialer-proxy equivalent.
String _relayRefusal(RefusedRelay r) => switch (r.reason) {
  'dynamic-members' => tr('成员来自 Provider 或筛选（{0}），无法等价迁移', [r.member]),
  'shared-member-list' => tr('成员列表与其他策略组共用，无法单独迁移'),
  'empty' => tr('没有成员'),
  'group-member' => tr('成员「{0}」是策略组，只能迁移固定节点链', [r.member]),
  'builtin-member' => tr('成员「{0}」是内置策略，只能迁移固定节点链', [r.member]),
  'missing-member' => tr('成员「{0}」不存在', [r.member]),
  'repeated-hop' => tr('节点「{0}」在链中重复出现', [r.member]),
  'has-dialer-proxy' => tr('节点「{0}」已有 dialer-proxy', [r.member]),
  'name-conflict' => tr('名称「{0}」已被占用', [r.member]),
  _ => r.reason,
};
