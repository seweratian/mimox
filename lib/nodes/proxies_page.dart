// The proxies page: a search, sort, filter and test bar,
// then one card per policy group that unfolds into a grid of member tiles
// with their protocol and engine tags and delay badges. Selections and
// probes go to the daemon.

import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/exit_batch.dart';
import '../session/policy_view.dart';
import '../session/ui_prefs.dart';
import '../ui/common.dart' show Empty, Tag, groupTypeLabel;
import '../ui/theme.dart';
import '../ui/widgets.dart' show DelayPill, IconBadge;
import 'node_draft.dart' show engineLabel;

class ProxiesPage extends StatefulWidget {
  const ProxiesPage(this.c, {super.key, this.onOpenProfiles, this.prefs});

  final AppController c;

  /// Remembers the warnings the user closed.
  final UiPrefs? prefs;

  /// Leads to the profiles page from the empty state.
  final VoidCallback? onOpenProfiles;

  @override
  State<ProxiesPage> createState() => _ProxiesPageState();
}

/// How a group's members are ordered.
enum ProxySort { byDefault, byDelay, byName }

class _ProxiesPageState extends State<ProxiesPage> {
  late final _prefs = widget.prefs ?? UiPrefs();

  /// What closing [w] is remembered under: a choice that no longer fits the
  /// profile stays closed, any other warning only for this connection.
  String _warningKey(Deployment d, SelectionWarning w) => jsonEncode([
    if (w.outdated) ...['profile', d.profileId] else ...['session', d.id],
    w.group,
    w.member,
    w.reason,
  ]);

  final _open = <String>{};
  String? _seededFor;
  var _q = '';
  var _sort = ProxySort.byDefault;
  var _hideTimeout = false;

  void _toggle(String group) => setState(
    () => _open.contains(group) ? _open.remove(group) : _open.add(group),
  );

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    if (c.proxyGroups.isEmpty) return _empty(c);
    // The default exit group opens once per deployment; after that the
    // user's choice stands.
    final deployment = c.sessionSnapshot?.active?.id ?? c.policy?.profileId;
    if (_seededFor != deployment) {
      _seededFor = deployment;
      _open
        ..clear()
        ..add(c.primaryGroup?.name ?? c.proxyGroups.first.name);
    }
    final q = _q.toLowerCase();
    final nodes = _nodesByName(c);
    final groupNames = {for (final g in c.proxyGroups) g.name};
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
      children: [
        _Toolbar(
          c: c,
          onQuery: (v) => setState(() => _q = v.trim()),
          sort: _sort,
          hideTimeout: _hideTimeout,
          onSort: (v) => setState(() => _sort = v),
          onHideTimeout: (v) => setState(() => _hideTimeout = v),
        ),
        const SizedBox(height: 12),
        if (c.sessionSnapshot?.active case final d?)
          if ([
                for (final w in d.selectionWarnings)
                  if (!_prefs.warningClosed(_warningKey(d, w))) w,
              ]
              case final warnings when warnings.isNotEmpty)
            _SelectionWarnings(
              c: c,
              warnings: warnings,
              onClose: () => setState(
                () => _prefs.closeWarnings([
                  for (final w in warnings) _warningKey(d, w),
                ]),
              ),
            ),
        for (final g in c.proxyGroups)
          Padding(
            padding: const EdgeInsets.only(bottom: 12),
            child: _GroupCard(
              c: c,
              g: g,
              members: _members(c, g, q, nodes),
              typeOf: (m) => groupNames.contains(m)
                  ? tr('策略组')
                  : builtinProxies.contains(m)
                  ? tr('内置')
                  : nodes[m]?.type ?? '',
              familyOf: (m) =>
                  groupNames.contains(m) || builtinProxies.contains(m)
                  ? ''
                  : nodes[m]?.ipFamily ?? '',
              engineOf: (m) => switch (nodes[m]?.engine) {
                null || '' => null,
                final e => engineLabel(e),
              },
              providerOf: (m) =>
                  groupNames.contains(m) ||
                      (c.policy?.nodeIds.containsKey(m) ?? false)
                  ? null
                  : c.liveGroups.providers[m],
              isGroup: groupNames.contains,
              open: _open.contains(g.name) || q.isNotEmpty,
              onToggle: () => _toggle(g.name),
            ),
          ),
      ],
    );
  }

  /// The nodes this client knows by the names the core shows: the profile
  /// in view, the library and the open node lists.
  static Map<String, CatalogNode> _nodesByName(AppController c) => {
    for (final d in [
      ...c.nodeLists.values,
      ?c.libraryDetail,
      ?c.selectedProfileDetail,
    ])
      for (final n in [...d.nodes, ...d.ownNodes]) ...{n.name: n, n.label: n},
  };

  /// [g]'s members to list: matching the search, without timed-out nodes
  /// when they are hidden, in the chosen order. The current member is
  /// always listed.
  List<String> _members(
    AppController c,
    ProxyGroup g,
    String q,
    Map<String, CatalogNode> nodes,
  ) {
    final out = [
      for (final m in g.options)
        if (m == g.current ||
            ((q.isEmpty || m.toLowerCase().contains(q)) &&
                !(_hideTimeout && (c.delayOf(m) ?? 0) < 0)))
          m,
    ];
    final pos = {for (final (i, m) in g.options.indexed) m: i};
    int byPos(String a, String b) => pos[a]!.compareTo(pos[b]!);
    // Untested after measured, timed out last.
    int delay(String m) => switch (c.delayOf(m)) {
      null => 1 << 29,
      final d when d < 0 => 1 << 30,
      final d => d,
    };
    int fav(String m) => (nodes[m]?.favorite ?? false) ? 0 : 1;
    switch (_sort) {
      case ProxySort.byDelay:
        out.sort(
          (a, b) =>
              delay(a) != delay(b) ? delay(a).compareTo(delay(b)) : byPos(a, b),
        );
      case ProxySort.byName:
        out.sort((a, b) => a.toLowerCase().compareTo(b.toLowerCase()));
      case ProxySort.byDefault:
        // Favourites first, otherwise the config's order.
        out.sort((a, b) => fav(a) != fav(b) ? fav(a) - fav(b) : byPos(a, b));
    }
    return out;
  }

  Widget _empty(AppController c) {
    final noProfile = !c.hasRunnableProfile;
    final power = c.togglePower;
    return Empty(
      Icons.hub_outlined,
      noProfile
          ? tr('还没有配置，先导入订阅或文件')
          : c.serving
          ? tr('没有策略组')
          : c.policy != null
          ? tr('没有策略组')
          : tr('连接后显示策略组'),
      action: noProfile
          ? (widget.onOpenProfiles == null
                ? null
                : FilledButton.icon(
                    key: const Key('proxies-open-profiles'),
                    onPressed: widget.onOpenProfiles,
                    icon: const Icon(Icons.layers_rounded),
                    label: Text(tr('去导入配置')),
                  ))
          : c.serving
          ? null
          : FilledButton.icon(
              key: const Key('proxies-connect'),
              onPressed: power,
              icon: const Icon(Icons.power_settings_new),
              label: Text(tr('连接')),
            ),
    );
  }
}

/// Search, sort and filter, the run mode, and one button that probes
/// every node.
class _Toolbar extends StatelessWidget {
  const _Toolbar({
    required this.c,
    required this.onQuery,
    required this.sort,
    required this.hideTimeout,
    required this.onSort,
    required this.onHideTimeout,
  });
  final AppController c;
  final ValueChanged<String> onQuery;
  final ProxySort sort;
  final bool hideTimeout;
  final ValueChanged<ProxySort> onSort;
  final ValueChanged<bool> onHideTimeout;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final mode = switch (c.settings.mode) {
      'global' => tr('全局'),
      'direct' => tr('直连'),
      _ => tr('规则'),
    };
    final names = {
      for (final g in c.proxyGroups)
        for (final m in g.options)
          if (!builtinProxies.contains(m)) m,
    }..removeAll(c.proxyGroups.map((g) => g.name));
    final testing = c.probes.testing.isNotEmpty;
    return Row(
      children: [
        Expanded(
          child: TextField(
            key: const Key('proxy-search'),
            decoration: InputDecoration(
              prefixIcon: const Icon(Icons.search_rounded),
              hintText: tr('搜索节点'),
              isDense: true,
            ),
            onChanged: onQuery,
          ),
        ),
        const SizedBox(width: 4),
        PopupMenuButton<Object>(
          key: const Key('proxy-sort'),
          tooltip: tr('排序和筛选'),
          icon: Icon(
            Icons.filter_list_rounded,
            color: sort != ProxySort.byDefault || hideTimeout
                ? cs.primary
                : null,
          ),
          onSelected: (v) =>
              v is ProxySort ? onSort(v) : onHideTimeout(!hideTimeout),
          itemBuilder: (_) => [
            for (final (v, label) in [
              (ProxySort.byDefault, tr('默认顺序')),
              (ProxySort.byDelay, tr('按延迟')),
              (ProxySort.byName, tr('按名称')),
            ])
              CheckedPopupMenuItem<Object>(
                key: Key('proxy-sort-${v.name}'),
                value: v,
                checked: sort == v,
                child: Text(label),
              ),
            const PopupMenuDivider(),
            CheckedPopupMenuItem<Object>(
              key: const Key('proxy-hide-timeout'),
              value: 'timeout',
              checked: hideTimeout,
              child: Text(tr('不显示超时的节点')),
            ),
          ],
        ),
        const SizedBox(width: 4),
        Tooltip(
          message: c.isLiveGroups ? tr('Mihomo 实时运行状态') : tr('离线静态配置预览'),
          child: Tag(
            c.isLiveGroups ? tr('运行中') : tr('离线预览'),
            color: c.isLiveGroups ? cs.primary : null,
          ),
        ),
        const SizedBox(width: 4),
        Tooltip(
          message: tr('出站模式'),
          child: Tag(mode, color: cs.primary),
        ),
        const SizedBox(width: 4),
        IconButton(
          key: const Key('proxy-test-all'),
          tooltip: tr('全部测速'),
          onPressed: testing || !c.probes.available
              ? null
              : () => c.testMany(names),
          icon: testing
              ? const SizedBox.square(
                  dimension: 18,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : Icon(Icons.bolt_rounded, color: cs.primary),
        ),
      ],
    );
  }
}

IconData _groupIcon(String type) => switch (type) {
  'Selector' => Icons.touch_app_rounded,
  'URLTest' => Icons.bolt_rounded,
  'Fallback' => Icons.shield_rounded,
  'LoadBalance' => Icons.balance_rounded,
  'Relay' => Icons.link_rounded,
  _ => Icons.hub_rounded,
};

/// What a group runs now. Offline, it says where the choice comes from and
/// never names a member an automatic group has not chosen yet.
String currentLabel(ProxyGroup g) => switch (g.currentSource) {
  'saved' => tr('{0}（已保存）', [g.current]),
  'fixed' => tr('{0}（已保存的固定）', [g.current]),
  'native_default' => tr('{0}（默认）', [g.current]),
  'provider_pending' => tr('等待订阅节点加载'),
  'auto_unknown' => tr('连接后由内核自动选择'),
  _ => g.current.isEmpty ? '-' : g.current,
};

String _warningReason(SelectionWarning w) => switch (w.reason) {
  'group_missing' => tr('策略组已不存在'),
  'node_deleted' => tr('节点已删除'),
  'member_missing' => tr('该组已没有这个成员'),
  'not_selectable' => tr('该组不能手动选择'),
  'fixed_unhealthy' => tr('固定的节点不可用，已恢复自动'),
  'runtime_changed' => tr('运行中的选择已被内核改变'),
  'provider_changed' => tr('策略组已不再使用该节点所属的订阅'),
  'provider_initial_failed' => tr('订阅节点首次加载失败'),
  'provider_update_failed' => tr('订阅节点更新失败'),
  'provider_update_in_flight' => tr('订阅节点仍在更新'),
  'primary_unbound' => tr('未绑定首页主组'),
  'not_direct_member' => tr('不是首页主组的直接成员'),
  _ => w.reason,
};

/// Saved choices the running engine could not apply. A choice waiting for
/// a provider can be retried by fetching it.
class _SelectionWarnings extends StatelessWidget {
  const _SelectionWarnings({
    required this.c,
    required this.warnings,
    required this.onClose,
  });
  final AppController c;
  final VoidCallback onClose;
  final List<SelectionWarning> warnings;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    final retry =
        warnings.any((w) => w.waitsForProvider) && c.allows('session.submit');
    return Padding(
      padding: const EdgeInsets.only(bottom: 12),
      child: Card(
        key: const Key('selection-warnings'),
        margin: EdgeInsets.zero,
        color: t.colorScheme.errorContainer,
        child: Padding(
          padding: const EdgeInsets.fromLTRB(14, 12, 8, 8),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('{0} 个已保存的选择未生效', [warnings.length]),
                      style: t.textTheme.titleSmall,
                    ),
                  ),
                  IconButton(
                    key: const Key('selection-warnings-close'),
                    tooltip: tr('关闭提示'),
                    visualDensity: VisualDensity.compact,
                    iconSize: 18,
                    onPressed: onClose,
                    icon: const Icon(Icons.close_rounded),
                  ),
                ],
              ),
              for (final w in warnings)
                Text(
                  w.group.isEmpty
                      ? _warningReason(w)
                      : tr('{0} → {1}：{2}', [
                          w.group,
                          w.member,
                          _warningReason(w),
                        ]),
                  style: t.textTheme.bodySmall,
                ),
              if (retry)
                Align(
                  alignment: Alignment.centerRight,
                  child: TextButton(
                    key: const Key('selection-reconcile'),
                    onPressed: c.busy ? null : c.reconcileProviders,
                    child: Text(tr('重新拉取订阅节点')),
                  ),
                ),
            ],
          ),
        ),
      ),
    );
  }
}

class _GroupCard extends StatelessWidget {
  const _GroupCard({
    required this.c,
    required this.g,
    required this.members,
    required this.typeOf,
    required this.engineOf,
    required this.providerOf,
    required this.familyOf,
    required this.isGroup,
    required this.open,
    required this.onToggle,
  });
  final AppController c;
  final ProxyGroup g;
  final List<String> members;
  final String Function(String member) typeOf, familyOf;

  /// Who runs a member node (its engine choice); null when unknown.
  final String? Function(String member) engineOf;

  /// The provider the running engine loaded a member from; null for a node
  /// of the configuration itself.
  final String? Function(String member) providerOf;
  final bool Function(String member) isGroup;
  final bool open;
  final VoidCallback onToggle;

  Future<void> copy(BuildContext context, String provider, String name) async {
    final node = await c.copyProviderNode(provider, name);
    if (node == null || !context.mounted) return;
    probeImportedNodes(context, c, node.libraryId, [
      node.nodeId,
    ], message: tr('已把「{0}」复制到节点库', [name]));
  }

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    final m = Mimo.of(context);
    final testing = g.options.any(c.probes.testing.contains);
    final canPick =
        !g.isLoadBalance &&
        !c.busy &&
        (g.selectable
            ? c.allows(c.live ? 'session.submit' : 'selection.set')
            : g.isAutoGroup && c.isLiveGroups && c.allows('session.submit'));
    final profile = c.currentProfile;
    final declaredGlobal = c.policy?.groups.contains('GLOBAL') ?? false;
    final canBindPrimary =
        profile != null &&
        g.selectable &&
        (g.name != 'GLOBAL' || declaredGlobal) &&
        !c.busy &&
        c.allows('profile.update');
    final isBoundPrimary =
        c.primaryGroupStatus == 'bound' && c.savedPrimaryGroupName == g.name;
    final isAutoPrimary =
        c.primaryGroupStatus == 'auto' && c.savedPrimaryGroupName == g.name;
    return Container(
      key: Key('proxy-group-${g.name}'),
      decoration: BoxDecoration(
        color: m.panel,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(color: m.border),
      ),
      clipBehavior: Clip.antiAlias,
      child: Material(
        type: MaterialType.transparency,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            InkWell(
              onTap: onToggle,
              child: Padding(
                padding: const EdgeInsets.fromLTRB(14, 14, 6, 14),
                child: Row(
                  children: [
                    IconBadge(_groupIcon(g.type), filled: open, size: 40),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Row(
                            children: [
                              Flexible(
                                child: Text(
                                  g.name,
                                  style: t.textTheme.titleMedium,
                                  overflow: TextOverflow.ellipsis,
                                ),
                              ),
                              const SizedBox(width: 8),
                              Tag(groupTypeLabel(g.type)),
                              if (isBoundPrimary) ...[
                                const SizedBox(width: 4),
                                Tag(tr('首页主组'), color: t.colorScheme.primary),
                              ],
                              if (isAutoPrimary) ...[
                                const SizedBox(width: 4),
                                Tag(
                                  tr('首页主组 · 自动'),
                                  color: t.colorScheme.primary,
                                ),
                              ],
                              if (g.fixed.isNotEmpty) ...[
                                const SizedBox(width: 4),
                                Tag(tr('已固定'), color: t.colorScheme.tertiary),
                                if (c.live &&
                                    c.supports('session.unpin') &&
                                    c.allows('session.unpin')) ...[
                                  const SizedBox(width: 4),
                                  TextButton(
                                    key: Key('proxy-unpin-${g.name}'),
                                    style: TextButton.styleFrom(
                                      visualDensity: VisualDensity.compact,
                                      padding: const EdgeInsets.symmetric(
                                        horizontal: 8,
                                      ),
                                      minimumSize: const Size(0, 26),
                                    ),
                                    onPressed: c.busy
                                        ? null
                                        : () => c.unpinProxy(g.name),
                                    child: Text(
                                      tr('恢复自动'),
                                      style: const TextStyle(fontSize: 12),
                                    ),
                                  ),
                                ],
                              ],
                            ],
                          ),
                          const SizedBox(height: 3),
                          Text(
                            g.isLoadBalance
                                ? tr('{0} · 负载均衡（只读）', [g.type])
                                : tr('{0} · 当前：{1}', [g.type, currentLabel(g)]),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(color: m.muted, fontSize: 12.5),
                          ),
                        ],
                      ),
                    ),
                    if (canBindPrimary)
                      IconButton(
                        key: Key('proxy-set-primary-${g.name}'),
                        tooltip: isBoundPrimary
                            ? tr('取消首页主组绑定')
                            : tr('设为首页控制组'),
                        onPressed: () => c.editor.setPrimaryGroup(
                          profile.id,
                          isBoundPrimary ? null : g.name,
                        ),
                        icon: Icon(
                          isBoundPrimary
                              ? Icons.home_rounded
                              : Icons.home_outlined,
                          size: 19,
                          color: isBoundPrimary
                              ? t.colorScheme.primary
                              : m.muted,
                        ),
                      ),
                    Text(
                      '${g.options.length}',
                      style: TextStyle(color: m.muted, fontSize: 12.5),
                    ),
                    IconButton(
                      key: Key('proxy-test-${g.name}'),
                      tooltip: tr('测速'),
                      onPressed: testing || !c.probes.available
                          ? null
                          : () => c.probes.testGroup(g),
                      icon: testing
                          ? const SizedBox.square(
                              dimension: 18,
                              child: CircularProgressIndicator(strokeWidth: 2),
                            )
                          : Icon(
                              Icons.bolt_rounded,
                              color: t.colorScheme.primary,
                            ),
                    ),
                    AnimatedRotation(
                      curve: Curves.easeOutCubic,
                      turns: open ? 0.5 : 0,
                      duration: const Duration(milliseconds: 200),
                      child: Icon(Icons.expand_more_rounded, color: m.muted),
                    ),
                    const SizedBox(width: 6),
                  ],
                ),
              ),
            ),
            AnimatedSize(
              duration: const Duration(milliseconds: 220),
              curve: Curves.easeOutCubic,
              alignment: Alignment.topCenter,
              child: !open
                  ? const SizedBox(width: double.infinity)
                  : Padding(
                      padding: const EdgeInsets.fromLTRB(12, 0, 12, 14),
                      child: LayoutBuilder(
                        builder: (context, box) {
                          // Phones two columns, desktops up to four.
                          final cols = (box.maxWidth / 220).floor().clamp(2, 4);
                          final w = (box.maxWidth - (cols - 1) * 8) / cols;
                          return Wrap(
                            spacing: 8,
                            runSpacing: 8,
                            children: [
                              for (final mem in members)
                                SizedBox(
                                  width: w,
                                  child: _MemberTile(
                                    key: Key('proxy-${g.name}-$mem'),
                                    name: mem,
                                    type: typeOf(mem),
                                    engine: engineOf(mem),
                                    family: familyOf(mem),
                                    selected:
                                        !g.isLoadBalance && mem == g.current,
                                    isGroup: isGroup(mem),
                                    delay: c.delayOf(mem),
                                    testing: c.probes.testing.contains(mem),
                                    onTap:
                                        canPick &&
                                            (g.isAutoGroup
                                                ? mem != g.fixed
                                                : mem != g.current)
                                        ? () => c.selectProxy(g.name, mem)
                                        : null,
                                    fromProvider: providerOf(mem) != null,
                                    onCopy: switch (providerOf(mem)) {
                                      final from?
                                          when !c.busy &&
                                              c.allows(
                                                'library.copyProviderNode',
                                              ) =>
                                        () => copy(context, from, mem),
                                      _ => null,
                                    },
                                    onTest:
                                        c.probes.available &&
                                            (c.live ||
                                                c.policy!.nodeIds.containsKey(
                                                  mem,
                                                ))
                                        ? () => c.probes.test(mem)
                                        : null,
                                  ),
                                ),
                            ],
                          );
                        },
                      ),
                    ),
            ),
          ],
        ),
      ),
    );
  }
}

class _MemberTile extends StatelessWidget {
  const _MemberTile({
    super.key,
    required this.name,
    required this.type,
    required this.engine,
    required this.family,
    required this.selected,
    required this.isGroup,
    required this.delay,
    required this.testing,
    required this.fromProvider,
    required this.onTap,
    required this.onCopy,
    required this.onTest,
  });
  final String name, type, family;
  final String? engine;
  final bool selected, isGroup, testing;

  /// The engine loaded this node from a provider.
  final bool fromProvider;
  final int? delay;
  final VoidCallback? onTap, onCopy, onTest;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final mm = Mimo.of(context);
    final r = BorderRadius.circular(kRadiusSmall);
    return AnimatedContainer(
      curve: Curves.easeOutCubic,
      duration: const Duration(milliseconds: 180),
      clipBehavior: Clip.antiAlias,
      decoration: BoxDecoration(
        gradient: selected ? mm.accentSoft : null,
        color: selected ? null : mm.panelHigh,
        borderRadius: r,
        border: Border.all(
          color: selected
              ? cs.primary.withValues(alpha: 0.8)
              : Colors.transparent,
          width: 1.2,
        ),
      ),
      child: Material(
        type: MaterialType.transparency,
        child: InkWell(
          borderRadius: r,
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(12, 10, 10, 10),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  name,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: TextStyle(
                    color: cs.onSurface,
                    fontSize: 13.5,
                    fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                  ),
                ),
                const SizedBox(height: 6),
                Row(
                  children: [
                    Expanded(
                      child: Align(
                        alignment: Alignment.centerLeft,
                        child: FittedBox(
                          fit: BoxFit.scaleDown,
                          child: Row(
                            children: [
                              if (type.isNotEmpty)
                                Tag(type, color: isGroup ? cs.tertiary : null),
                              if (fromProvider) Tag(tr('动态')),
                              if (family.isNotEmpty) ...[
                                const SizedBox(width: 4),
                                Tag(family, color: cs.primary),
                              ],
                              if (engine != null) ...[
                                const SizedBox(width: 4),
                                Tag(
                                  key: Key('proxy-engine-$name'),
                                  engine!,
                                  color: cs.secondary,
                                ),
                              ],
                            ],
                          ),
                        ),
                      ),
                    ),
                    if (onCopy != null)
                      IconButton(
                        key: Key('proxy-copy-$name'),
                        tooltip: tr('复制为本地节点'),
                        visualDensity: VisualDensity.compact,
                        iconSize: 16,
                        onPressed: onCopy,
                        icon: const Icon(Icons.copy_rounded),
                      ),
                    if (!isGroup) ...[
                      const SizedBox(width: 6),
                      DelayPill(delay, testing: testing, onTap: onTest),
                    ],
                  ],
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
