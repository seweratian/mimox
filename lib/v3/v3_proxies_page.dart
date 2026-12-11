// The proxies page, as 1.0.x drew it: a search and test bar, then one
// card per policy group that unfolds into a grid of member tiles with
// their delay badges. Selections and probes go to the daemon.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show Empty, Tag, groupTypeLabel;
import '../ui/theme.dart';
import '../ui/widgets.dart' show DelayPill, IconBadge;
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_home_model.dart';

const _builtin = {'DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'COMPATIBLE'};

class V3ProxiesPage extends StatefulWidget {
  const V3ProxiesPage(this.c, {super.key, this.onOpenProfiles});

  final V3Controller c;

  /// Leads to the profiles page from the empty state.
  final VoidCallback? onOpenProfiles;

  @override
  State<V3ProxiesPage> createState() => _ProxiesPageState();
}

class _ProxiesPageState extends State<V3ProxiesPage> {
  final _open = <String>{};
  String? _seededFor;
  var _q = '';

  void _toggle(String group) => setState(
    () => _open.contains(group) ? _open.remove(group) : _open.add(group),
  );

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    if (!c.serving || c.proxyGroups.isEmpty) return _empty(c);
    // The default exit group opens once per deployment; after that the
    // user's choice stands.
    final deployment = c.sessionSnapshot?.active?.id;
    if (_seededFor != deployment) {
      _seededFor = deployment;
      _open
        ..clear()
        ..add(c.primaryGroup?.name ?? c.proxyGroups.first.name);
    }
    final q = _q.toLowerCase();
    final types = {
      for (final n in c.selectedProfileDetail?.nodes ?? const <V3Node>[])
        n.name: n.type,
    };
    final groupNames = {for (final g in c.proxyGroups) g.name};
    return ListView(
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 24),
      children: [
        _Toolbar(c: c, onQuery: (v) => setState(() => _q = v.trim())),
        const SizedBox(height: 12),
        for (final g in c.proxyGroups)
          Padding(
            padding: const EdgeInsets.only(bottom: 12),
            child: _GroupCard(
              c: c,
              g: g,
              members: [
                for (final m in g.options)
                  if (q.isEmpty ||
                      m == g.current ||
                      m.toLowerCase().contains(q))
                    m,
              ],
              typeOf: (m) => groupNames.contains(m)
                  ? tr('策略组')
                  : _builtin.contains(m)
                  ? tr('内置')
                  : types[m] ?? '',
              isGroup: groupNames.contains,
              open: _open.contains(g.name) || q.isNotEmpty,
              onToggle: () => _toggle(g.name),
            ),
          ),
      ],
    );
  }

  Widget _empty(V3Controller c) {
    final noProfile = !c.hasRunnableProfile;
    final power = c.togglePower;
    return Empty(
      Icons.hub_outlined,
      noProfile
          ? tr('还没有配置，先导入订阅或文件')
          : c.serving
          ? tr('没有策略组')
          : tr('连接后显示策略组'),
      action: noProfile
          ? (widget.onOpenProfiles == null
                ? null
                : FilledButton.icon(
                    key: const Key('v3-proxies-open-profiles'),
                    onPressed: widget.onOpenProfiles,
                    icon: const Icon(Icons.layers_rounded),
                    label: Text(tr('去导入配置')),
                  ))
          : c.serving
          ? null
          : FilledButton.icon(
              key: const Key('v3-proxies-connect'),
              onPressed: power,
              icon: const Icon(Icons.power_settings_new),
              label: Text(tr('连接')),
            ),
    );
  }
}

/// Search, the run mode, and one button that probes every node.
class _Toolbar extends StatelessWidget {
  const _Toolbar({required this.c, required this.onQuery});
  final V3Controller c;
  final ValueChanged<String> onQuery;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final mode = switch (c.managedSettings['mode']) {
      'global' => tr('全局'),
      'direct' => tr('直连'),
      _ => tr('规则'),
    };
    final names = {
      for (final g in c.proxyGroups)
        for (final m in g.options)
          if (!_builtin.contains(m)) m,
    }..removeAll(c.proxyGroups.map((g) => g.name));
    final testing = c.testing.isNotEmpty;
    return Row(
      children: [
        Expanded(
          child: TextField(
            key: const Key('v3-proxy-search'),
            decoration: InputDecoration(
              prefixIcon: const Icon(Icons.search_rounded),
              hintText: tr('搜索节点'),
              isDense: true,
            ),
            onChanged: onQuery,
          ),
        ),
        const SizedBox(width: 8),
        Tooltip(
          message: tr('出站模式'),
          child: Tag(mode, color: cs.primary),
        ),
        const SizedBox(width: 4),
        IconButton(
          key: const Key('v3-proxy-test-all'),
          tooltip: tr('全部测速'),
          onPressed: testing || !c.allows('session.delay')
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

class _GroupCard extends StatelessWidget {
  const _GroupCard({
    required this.c,
    required this.g,
    required this.members,
    required this.typeOf,
    required this.isGroup,
    required this.open,
    required this.onToggle,
  });
  final V3Controller c;
  final V3ProxyGroup g;
  final List<String> members;
  final String Function(String member) typeOf;
  final bool Function(String member) isGroup;
  final bool open;
  final VoidCallback onToggle;

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context);
    final m = Mimo.of(context);
    final testing = g.options.any(c.testing.contains);
    final canPick = g.selectable && !c.busy && c.allows('session.submit');
    return Container(
      key: Key('v3-proxy-group-${g.name}'),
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
                              if (g.fixed.isNotEmpty) ...[
                                const SizedBox(width: 4),
                                Tag(tr('已固定'), color: t.colorScheme.tertiary),
                              ],
                            ],
                          ),
                          const SizedBox(height: 3),
                          Text(
                            tr('{0} · 当前：{1}', [g.type, g.current]),
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: TextStyle(color: m.muted, fontSize: 12.5),
                          ),
                        ],
                      ),
                    ),
                    Text(
                      '${g.options.length}',
                      style: TextStyle(color: m.muted, fontSize: 12.5),
                    ),
                    IconButton(
                      key: Key('v3-proxy-test-${g.name}'),
                      tooltip: tr('测速'),
                      onPressed: testing || !c.allows('session.delay')
                          ? null
                          : () => c.testGroup(g),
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
                                    key: Key('v3-proxy-${g.name}-$mem'),
                                    name: mem,
                                    type: typeOf(mem),
                                    selected: mem == g.current,
                                    isGroup: isGroup(mem),
                                    delay: c.delayOf(mem),
                                    testing: c.testing.contains(mem),
                                    onTap: canPick && mem != g.current
                                        ? () => c.selectProxy(g.name, mem)
                                        : null,
                                    onTest: c.allows('session.delay')
                                        ? () => c.testDelay(mem)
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
    required this.selected,
    required this.isGroup,
    required this.delay,
    required this.testing,
    required this.onTap,
    required this.onTest,
  });
  final String name, type;
  final bool selected, isGroup, testing;
  final int? delay;
  final VoidCallback? onTap, onTest;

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
                        child: type.isEmpty
                            ? const SizedBox.shrink()
                            : FittedBox(
                                fit: BoxFit.scaleDown,
                                child: Tag(
                                  type,
                                  color: isGroup ? cs.tertiary : null,
                                ),
                              ),
                      ),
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
