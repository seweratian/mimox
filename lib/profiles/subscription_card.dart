import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../nodes/node_actions.dart';
import '../nodes/node_list.dart';
import '../platform/open_link.dart';
import '../session/controller.dart';
import '../ui/common.dart' show Tag, fmtBytes, fmtTime, snack;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, menuEntry;
import 'profile_cards.dart';
import 'relay_migration.dart';
import 'yaml_editor.dart';

/// A subscription or local file: its usage, expiry and last update; tap
/// to use it, open to see its nodes and star them into the library.
class SubscriptionCard extends StatelessWidget {
  const SubscriptionCard({
    super.key,
    required this.c,
    required this.p,
    required this.nodes,
    required this.actions,
    required this.onDrag,
    required this.onEdit,
    required this.onDelete,
    required this.onRefresh,
  });
  final AppController c;
  final Profile p;

  /// Its nodes while they are shown.
  final List<CatalogNode>? nodes;
  final NodeActions actions;
  final ValueChanged<NodeDrag?> onDrag;
  final VoidCallback onEdit, onDelete, onRefresh;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final local = p.kind != 'subscription';
    final inUse = c.sessionSnapshot?.active?.profileId == p.id;
    final selected = p.id == c.selectedProfileId;
    final open = nodes != null;
    final removed = nodes?.where((n) => n.stale).length ?? 0;
    // A negative figure is unknown; a sum past the 64-bit range saturates.
    int? known(int? v) => v == null || v < 0 ? null : v;
    final up = known(p.infoUpload), down = known(p.infoDownload);
    final used = up == null && down == null
        ? null
        : _addSaturating(up ?? 0, down ?? 0);
    final total = known(p.infoTotal);
    final ratio = used != null && total != null && total > 0
        ? (used / total).clamp(0.0, 1.0)
        : null;
    final left = used != null && total != null && total > 0
        ? (total - used).clamp(0, total)
        : null;

    // Expiry: date and days left; never shown as 0 when unknown.
    String expireValue;
    String? expireSub;
    Color? expireColor;
    final e = p.infoExpire;
    // Seconds; beyond what a date can hold it is unknown, as is a negative.
    if (e == null || e < 0 || e > _maxExpireSeconds) {
      expireValue = tr('未提供');
    } else if (e == 0) {
      expireValue = tr('长期有效');
    } else {
      final d = DateTime.fromMillisecondsSinceEpoch(e * 1000).toLocal();
      final days = d.difference(DateTime.now()).inDays;
      expireValue = _date(d);
      expireSub = days < 0 ? tr('已过期') : tr('剩 {0} 天', [days]);
      if (days < 7) expireColor = days < 0 ? m.bad : m.fair;
    }
    final leftColor = ratio != null && ratio > 0.9 ? m.bad : null;

    return ActiveBorder(
      key: Key('profile-card-${p.id}'),
      active: inUse || selected,
      onTap:
          c.busy || (selected && (inUse || !c.live)) || !c.canActivateProfile(p)
          ? null
          : () => c.useProfile(p.id),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 4, 6),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Badge(
                  key: Key('profile-error-${p.id}'),
                  isLabelVisible: p.lastError.isNotEmpty,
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
                        [
                          if (local) tr('本地配置'),
                          tr('{0} 个节点', [p.nodeCount ?? '…']),
                        ].join(' · '),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: m.muted),
                      ),
                    ],
                  ),
                ),
                if (inUse) Tag(tr('当前')),
                if (!local && c.allows('profile.refresh'))
                  IconButton(
                    key: Key('profile-refresh-${p.id}'),
                    tooltip: tr('更新订阅'),
                    onPressed: c.busy ? null : onRefresh,
                    icon: Icon(Icons.refresh_rounded, color: m.muted, size: 20),
                  ),
                PopupMenuButton<VoidCallback>(
                  key: Key('profile-menu-${p.id}'),
                  icon: Icon(Icons.more_vert_rounded, color: m.muted),
                  enabled: !c.busy,
                  onSelected: (action) => action(),
                  itemBuilder: (_) => [
                    if (c.allows('profile.update'))
                      menuEntry(
                        key: Key('profile-edit-${p.id}'),
                        onEdit,
                        Icons.edit_outlined,
                        tr('编辑信息'),
                      ),
                    if (local && c.allows('profile.yaml'))
                      menuEntry(
                        key: Key('profile-yaml-${p.id}'),
                        () => Navigator.push(
                          context,
                          MaterialPageRoute<void>(
                            builder: (_) => YamlEditorPage(c, p),
                          ),
                        ),
                        Icons.code_rounded,
                        tr('编辑源文件'),
                      ),
                    if (p.webPage case final page?)
                      menuEntry(
                        key: Key('profile-website-${p.id}'),
                        () => _openWebsite(context, page),
                        Icons.open_in_new_rounded,
                        tr('打开官网'),
                      ),
                    if (!local && c.allows('profile.refresh'))
                      menuEntry(onRefresh, Icons.refresh_rounded, tr('立即更新')),
                    menuEntry(
                      () => c.selectProfile(p.id),
                      Icons.tune_rounded,
                      tr('规则与覆写'),
                    ),
                    if (c.editor.canMigrateRelay)
                      menuEntry(
                        key: Key('profile-migrate-relay-${p.id}'),
                        () => migrateRelay(context, c, p),
                        Icons.link_rounded,
                        tr('迁移 Relay'),
                      ),
                    if (c.allows('profile.delete')) ...[
                      const PopupMenuDivider(),
                      menuEntry(
                        onDelete,
                        Icons.delete_outline,
                        tr('删除'),
                        color: cs.error,
                      ),
                    ],
                  ],
                ),
              ],
            ),
            if (!local) ...[
              const SizedBox(height: 12),
              if (ratio != null) ...[
                Padding(
                  padding: const EdgeInsets.only(right: 12),
                  child: ClipRRect(
                    borderRadius: BorderRadius.circular(3),
                    child: SizedBox(
                      key: Key('profile-usage-${p.id}'),
                      height: 6,
                      child: Stack(
                        children: [
                          Container(color: m.panelHigh),
                          FractionallySizedBox(
                            widthFactor: ratio,
                            child: Container(
                              decoration: BoxDecoration(
                                gradient: ratio > 0.9 ? null : m.accent,
                                color: ratio > 0.9 ? m.bad : null,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
                const SizedBox(height: 10),
              ],
              Padding(
                padding: const EdgeInsets.only(right: 12),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Stat(
                      tr('剩余流量'),
                      fmtBytes(left),
                      sub: total == null
                          ? null
                          : tr('共 {0}', [fmtBytes(total)]),
                      color: leftColor,
                    ),
                    Stat(
                      tr('到期'),
                      expireValue,
                      sub: expireSub,
                      color: expireColor,
                    ),
                    Stat(tr('更新于'), fmtTime(p.lastUpdatedAt)),
                  ],
                ),
              ),
            ] else
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  tr('修改于 {0}', [fmtTime(p.lastUpdatedAt)]),
                  style: TextStyle(fontSize: 12, color: m.muted),
                ),
              ),
            if (p.lastError.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8, right: 12),
                child: Text(
                  tr('上次更新失败（仍在用旧数据）：{0}', [describeError(p.lastError)]),
                  style: TextStyle(color: cs.error, fontSize: 12),
                ),
              ),
            Row(
              children: [
                if (removed > 0 && c.editor.canCleanUpNodes)
                  TextButton.icon(
                    key: Key('profile-cleanup-${p.id}'),
                    onPressed: c.busy
                        ? null
                        : () => actions.cleanUp(p, removed),
                    icon: const Icon(
                      Icons.cleaning_services_outlined,
                      size: 18,
                    ),
                    label: Text(tr('清理已移除（{0}）', [removed])),
                  ),
                const Spacer(),
                TextButton.icon(
                  key: Key('profile-expand-${p.id}'),
                  onPressed: () => c.toggleNodeList(p.id),
                  icon: Icon(
                    open
                        ? Icons.expand_less_rounded
                        : Icons.expand_more_rounded,
                    size: 20,
                  ),
                  label: Text(open ? tr('收起') : tr('查看节点')),
                ),
              ],
            ),
            if (open)
              Padding(
                padding: const EdgeInsets.only(right: 12, bottom: 6),
                child: Container(
                  decoration: BoxDecoration(
                    color: m.panelHigh.withValues(alpha: 0.5),
                    borderRadius: BorderRadius.circular(kRadiusSmall),
                  ),
                  clipBehavior: Clip.antiAlias,
                  child: NodeList(
                    list: 'sub:${p.id}',
                    nodes: nodes!,
                    actions: actions,
                    canDrag: actions.canPick,
                    onDrag: onDrag,
                    star: true,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

Future<void> _openWebsite(BuildContext context, String page) async {
  if (await openLink(page) || !context.mounted) return;
  snack(context, tr('打不开浏览器，官网地址：{0}', [page]));
}

String _date(DateTime d) =>
    '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// The latest moment a [DateTime] can hold, in seconds since the epoch.
const _maxExpireSeconds = 8640000000000;

int _addSaturating(int a, int b) => a > (-1 >>> 1) - b ? -1 >>> 1 : a + b;
