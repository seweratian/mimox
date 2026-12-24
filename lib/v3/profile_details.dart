import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, Panel;
import 'overrides.dart';
import 'profile_cards.dart';
import 'v3_chain_dns_preview.dart';
import 'v3_client.dart';
import 'v3_composition_page.dart';
import 'v3_controller.dart';
import 'v3_rules_page.dart';

/// The built-in rule templates a profile or the library can use instead of
/// its own rules.
List<(String, String)> ruleTemplates() => [
  ('template:bypass_cn', tr('内置模板：绕过中国大陆')),
  ('template:fine', tr('精细分流（DustinWin）')),
  ('template:global', tr('内置模板：全局代理')),
];

/// How the rule source [source] reads to the user.
String ruleSourceLabel(V3Controller c, String? source) {
  if (source == null) return tr('使用配置自身规则');
  for (final (value, label) in ruleTemplates()) {
    if (value == source) return label;
  }
  if (source.startsWith('borrow:')) {
    final id = source.substring('borrow:'.length);
    final p = c.profiles.where((p) => p.id == id).firstOrNull;
    return tr('借用：{0}', [p?.name ?? id]);
  }
  return source;
}

/// The profile whose settings are open: compile preview, rule source and
/// borrowing, overrides, nodes.
class ProfileDetails extends StatelessWidget {
  const ProfileDetails(this.c, this.detail, {super.key});
  final V3Controller c;
  final V3ProfileDetail detail;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final m = Mimo.of(context);
    final preview = c.preview;
    bool off(String operation) => c.busy || !c.allows(operation);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        PageSection(
          detail.profile.isLibrary ? tr('节点库设置') : detail.profile.name,
          hint: detail.urlOrigin.isEmpty
              ? null
              : tr('来源：{0}', [detail.urlOrigin]),
          action: TextButton.icon(
            onPressed: off('compile.preview')
                ? null
                : () => c.previewSelected(detail.profile.id),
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
                  Text(
                    tr('{0} 个节点，{1} 个策略组，{2} 条规则', [
                      preview.nodeCount,
                      preview.groups.length,
                      preview.ruleCount,
                    ]),
                  ),
                  if (preview.xrayRequired) Text(tr('需要 Xray 引擎')),
                  for (final w in preview.warnings)
                    Padding(
                      padding: const EdgeInsets.only(top: 4),
                      child: Text(w, style: TextStyle(color: cs.error)),
                    ),
                  if (preview.chainDns.isNotEmpty)
                    V3ChainDnsPreview(preview.chainDns),
                ],
              ),
            ),
          ),
        Wrap(
          spacing: 8,
          children: [
            if (c.supports('rule.list'))
              TextButton.icon(
                onPressed: () => Navigator.push(
                  context,
                  MaterialPageRoute(
                    builder: (_) => RulesPage(c, profile: detail.profile),
                  ),
                ),
                icon: const Icon(Icons.rule),
                label: Text(tr('自定义规则')),
              ),
            if (c.supports('addition.list'))
              TextButton.icon(
                onPressed: () => Navigator.push(
                  context,
                  MaterialPageRoute(builder: (_) => CompositionPage(c, detail)),
                ),
                icon: const Icon(Icons.playlist_add),
                label: Text(tr('从其他来源加入')),
              ),
            if (c.supports('borrow.set') || detail.borrow.isNotEmpty)
              TextButton.icon(
                onPressed: () => Navigator.push(
                  context,
                  MaterialPageRoute(
                    builder: (_) => CompositionPage(c, detail, borrow: true),
                  ),
                ),
                icon: const Icon(Icons.alt_route),
                label: Text(tr('借用组映射')),
              ),
          ],
        ),
        _Group(
          icon: Icons.alt_route_rounded,
          title: tr('规则来源'),
          children: [
            DropdownButton<String?>(
              key:
                  detail.profile.isLibrary &&
                      c.selectedProfileDetail?.profile.isLibrary == false
                  ? const Key('v3-library-rule-source')
                  : const Key('v3-rule-source-dropdown'),
              isExpanded: true,
              underline: const SizedBox.shrink(),
              value: detail.ruleSource,
              onChanged: off('profile.update')
                  ? null
                  : (v) => c.editor.setRuleSource(detail.profile.id, v),
              items: _ruleSourceItems(),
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
                        : () => c.editor.setBorrow(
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
                : () => editOverride(context, c, profileId: detail.profile.id),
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
                          : (v) => c.editor.saveOverride(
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
                          : () => editOverride(context, c, existing: o),
                    ),
                    IconButton(
                      key: Key('v3-override-delete-${o.id}'),
                      tooltip: tr('删除覆写'),
                      icon: const Icon(Icons.delete_outline),
                      onPressed: off('override.delete')
                          ? null
                          : () => c.editor.deleteOverride(o.id),
                    ),
                  ],
                ),
              ),
          ],
        ),
        if (detail.nodes.isNotEmpty)
          ExpansionTile(
            initiallyExpanded: !detail.profile.isLibrary,
            title: Text(tr('节点列表（{0}）', [detail.nodes.length])),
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
                    '${n.type}${n.ipFamily.isEmpty ? '' : ' · ${n.ipFamily}'} · ${n.engine}${n.remark != null && n.remark!.isNotEmpty ? ' · ${n.remark}' : ''}',
                  ),
                  trailing: c.remote && !c.editor.canEditNodes
                      ? null
                      : Wrap(
                          children: [
                            IconButton(
                              key: Key('v3-node-fav-${n.id}'),
                              tooltip: n.favorite ? tr('取消收藏') : tr('收藏节点'),
                              icon: Icon(
                                n.favorite
                                    ? Icons.star_rounded
                                    : Icons.star_border,
                                color: n.favorite ? cs.tertiary : null,
                              ),
                              onPressed: off('node.update')
                                  ? null
                                  : () => c.editor.updateNode(
                                      n.id,
                                      favorite: !n.favorite,
                                    ),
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
                                  : () => c.editor.updateNode(
                                      n.id,
                                      hidden: !n.hidden,
                                    ),
                            ),
                          ],
                        ),
                ),
            ],
          ),
      ],
    );
  }

  List<DropdownMenuItem<String?>> _ruleSourceItems() {
    final items = <DropdownMenuItem<String?>>[
      if (!detail.profile.isLibrary)
        DropdownMenuItem(value: null, child: Text(tr('使用配置自身规则'))),
      for (final (value, label) in ruleTemplates())
        DropdownMenuItem(value: value, child: Text(label)),
      for (final other in c.profiles)
        if (other.id != detail.profile.id && !other.isLibrary)
          DropdownMenuItem(
            value: 'borrow:${other.id}',
            child: Text(tr('借用：{0}', [other.name])),
          ),
    ];
    final current = detail.ruleSource;
    if (!items.any((e) => e.value == current)) {
      items.add(DropdownMenuItem(value: current, child: Text(current ?? '')));
    }
    return items;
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
