import 'dart:ui' show ImageFilter;

import 'package:material_ui/material_ui.dart';

import '../home/home_widgets.dart';
import '../home/status_widgets.dart' show sessionStatusLabel;
import '../home/takeover_modes.dart';
import '../l10n/l10n.dart';
import '../nodes/node_picker.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/earth/geo_region.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'earth_exit_probe.dart';
import 'earth_regions.dart';
import 'earth_stats.dart';

class EarthTopBar extends StatelessWidget {
  const EarthTopBar({
    super.key,
    required this.c,
    required this.region,
    required this.onBack,
  });
  final AppController c;
  final Region? region;
  final VoidCallback onBack;

  @override
  Widget build(BuildContext context) {
    return Row(
      children: [
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  StatusDot(on: c.running),
                  const SizedBox(width: 8),
                  Flexible(
                    child: Text(
                      sessionStatusLabel(c.sessionSnapshot?.status ?? 'Idle'),
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 24,
                        fontWeight: FontWeight.w800,
                        letterSpacing: -0.4,
                      ),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 2),
              Text(
                // Fixed line height: different glyphs must not move the
                // globe below by a pixel or two.
                strutStyle: const StrutStyle(
                  fontSize: 13,
                  height: 1.4,
                  forceStrutHeight: true,
                ),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                c.working
                    ? tr('正在应用配置…')
                    : c.running && region != null
                    ? tr('正在经由 {0}', [L10n.english ? region!.en : region!.zh])
                    : tr('拖动地球，点地标选择节点'),
                style: TextStyle(
                  color: Colors.white.withValues(alpha: 0.6),
                  fontSize: 13,
                ),
              ),
            ],
          ),
        ),
        if (c.supports('node.location') &&
            c.supports('compile.preview') &&
            c.homeLeaves.isNotEmpty)
          Builder(
            builder: (context) => IconButton(
              key: const Key('earth-locate'),
              tooltip: tr('真实落地地区检测'),
              icon: const Icon(Icons.travel_explore, color: Colors.white70),
              onPressed: () => showExitProbeSheet(context, c),
            ),
          ),
        IconButton(
          key: const Key('earth-back'),
          tooltip: tr('返回面板'),
          onPressed: onBack,
          icon: const Icon(Icons.dashboard_outlined, color: Colors.white70),
        ),
        const SizedBox(width: 4),
        Flexible(child: ProfileChip(c, onDark: true)),
      ],
    );
  }
}

/// Stacked layout: frosted panel with the current node, the connect orb,
/// the mode, the takeover and the region chips.
class EarthBottomPanel extends StatelessWidget {
  final bool dense;
  const EarthBottomPanel({
    super.key,
    required this.dense,
    required this.c,
    required this.regions,
    required this.leaf,
    required this.best,
    required this.onRegion,
  });
  final AppController c;
  final List<RegionNodes> regions;
  final String? leaf;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    const radius = BorderRadius.vertical(top: Radius.circular(28));
    return ClipRRect(
      borderRadius: radius,
      child: BackdropFilter(
        filter: ImageFilter.blur(sigmaX: 20, sigmaY: 20),
        child: Container(
          padding: dense
              ? EdgeInsets.fromLTRB(
                  14,
                  12,
                  14,
                  10 + MediaQuery.paddingOf(context).bottom,
                )
              : EdgeInsets.fromLTRB(
                  18,
                  16,
                  18,
                  14 + MediaQuery.paddingOf(context).bottom,
                ),
          decoration: BoxDecoration(
            color: const Color(0xFF0C0E15).withValues(alpha: 0.78),
            borderRadius: radius,
            border: Border(
              top: BorderSide(color: Colors.white.withValues(alpha: 0.10)),
            ),
          ),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              if (c.showsHomeGroup) ...[
                GroupTile(c, dense: true),
                const SizedBox(height: 10),
              ],
              Row(
                children: [
                  Expanded(
                    child: dense
                        ? Material(
                            color: Colors.white.withValues(alpha: 0.06),
                            shape: RoundedRectangleBorder(
                              borderRadius: BorderRadius.circular(12),
                              side: BorderSide(
                                color: Colors.white.withValues(alpha: 0.12),
                              ),
                            ),
                            child: InkWell(
                              key: const Key('earth-current-node'),
                              borderRadius: BorderRadius.circular(12),
                              onTap: c.canOpenHomePicker
                                  ? () => showNodePicker(context, c)
                                  : null,
                              child: Padding(
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 8,
                                  vertical: 4,
                                ),
                                child: Row(
                                  children: [
                                    Expanded(
                                      child: Text(
                                        leaf ?? c.homePlaceholder,
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: const TextStyle(
                                          fontWeight: FontWeight.bold,
                                        ),
                                      ),
                                    ),
                                    if (c.canOpenHomePicker) ...[
                                      const SizedBox(width: 6),
                                      Icon(
                                        Icons.unfold_more_rounded,
                                        size: 16,
                                        color: Colors.white.withValues(
                                          alpha: 0.72,
                                        ),
                                      ),
                                    ],
                                  ],
                                ),
                              ),
                            ),
                          )
                        : _CurrentNode(c: c, leaf: leaf),
                  ),
                  const SizedBox(width: 12),
                  Orb(c: c, size: dense ? 58 : 84),
                ],
              ),
              const SizedBox(height: 12),
              ModeSwitch(
                c,
                height: dense ? 34 : 40,
                radius: 14,
                fontSize: 13,
                onDark: true,
              ),
              if (TakeoverModes.available(c)) ...[
                const SizedBox(height: 10),
                TakeoverModes(c, dense: dense),
              ],
              const SizedBox(height: 12),
              _RegionChips(
                c: c,
                regions: regions,
                best: best,
                onRegion: onRegion,
              ),
            ],
          ),
        ),
      ),
    );
  }
}

class Orb extends StatelessWidget {
  const Orb({super.key, required this.c, required this.size});
  final AppController c;
  final double size;

  @override
  Widget build(BuildContext context) => PowerOrb(
    key: const Key('power'),
    on: c.running,
    busy: c.working,
    onTap: c.togglePower,
    size: size,
  );
}

class _CurrentNode extends StatelessWidget {
  const _CurrentNode({required this.c, required this.leaf});
  final AppController c;
  final String? leaf;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final r = leaf == null ? null : nodeRegion(c, leaf!);
    final count = c.homeMembers.length;
    final canPick = c.canOpenHomePicker;
    final heading = c.runMode == 'global'
        ? tr('全局出口（GLOBAL）')
        : c.showsHomeGroup && !c.isDirect && c.primaryGroup != null
        ? tr('这个分组的节点')
        : tr('当前节点');
    final primaryTag =
        c.runMode == 'global' ||
            c.isDirect ||
            c.showsHomeGroup ||
            c.primaryGroup == null
        ? null
        : c.primaryGroupStatus == 'auto'
        ? '${c.primaryGroup!.name} · ${tr('自动')}'
        : c.primaryGroup!.name;
    final content = Row(
      children: [
        CodeBadge(r?.code ?? '··'),
        const SizedBox(width: 12),
        Expanded(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Row(
                children: [
                  Text(heading, style: TextStyle(color: m.muted, fontSize: 12)),
                  if (primaryTag != null) ...[
                    const SizedBox(width: 4),
                    Flexible(
                      child: Text(
                        '· $primaryTag',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(color: m.muted, fontSize: 12),
                      ),
                    ),
                  ],
                ],
              ),
              Text(
                leaf ?? c.homePlaceholder,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  color: Colors.white,
                  fontSize: 16,
                  fontWeight: FontWeight.w700,
                ),
              ),
              const SizedBox(height: 4),
              // The delay line keeps its height while disconnected, so the
              // panel (and the globe above it) never changes size.
              SizedBox(
                height: 26,
                child: leaf == null
                    ? null
                    : Align(
                        alignment: Alignment.centerLeft,
                        child: DelayPill(
                          c.delayOf(leaf!),
                          testing: c.probes.testing.contains(leaf),
                          onTap: c.probes.available
                              ? () => c.probes.test(leaf!)
                              : null,
                        ),
                      ),
              ),
            ],
          ),
        ),
        if (canPick) ...[
          const SizedBox(width: 8),
          Container(
            key: const Key('earth-expand-nodes'),
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
            decoration: BoxDecoration(
              color: Colors.white.withValues(alpha: 0.08),
              borderRadius: BorderRadius.circular(10),
              border: Border.all(color: Colors.white.withValues(alpha: 0.14)),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(
                  count > 0 ? tr('{0} 节点', [count]) : tr('选择分组'),
                  style: TextStyle(
                    color: Colors.white.withValues(alpha: 0.82),
                    fontSize: 11.5,
                    fontWeight: FontWeight.w600,
                  ),
                ),
                const SizedBox(width: 2),
                Icon(
                  Icons.unfold_more_rounded,
                  size: 15,
                  color: Colors.white.withValues(alpha: 0.78),
                ),
              ],
            ),
          ),
        ],
      ],
    );
    return Material(
      color: canPick
          ? Colors.white.withValues(alpha: 0.04)
          : Colors.transparent,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(16),
        side: canPick
            ? BorderSide(color: Colors.white.withValues(alpha: 0.09))
            : BorderSide.none,
      ),
      child: InkWell(
        key: const Key('earth-current-node'),
        borderRadius: BorderRadius.circular(16),
        onTap: canPick ? () => showNodePicker(context, c) : null,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 4),
          child: content,
        ),
      ),
    );
  }
}

/// Two-letter region code in a gradient tile (flag emoji do not render on
/// Windows, so codes are used everywhere).
class CodeBadge extends StatelessWidget {
  const CodeBadge(this.code, {super.key, this.size = 44});
  final String code;
  final double size;

  @override
  Widget build(BuildContext context) => Container(
    width: size,
    height: size,
    alignment: Alignment.center,
    decoration: BoxDecoration(
      gradient: Mimo.of(context).accent,
      borderRadius: BorderRadius.circular(size * 0.3),
    ),
    child: Text(
      code,
      style: TextStyle(
        color: Colors.white,
        fontWeight: FontWeight.w800,
        fontSize: size * 0.32,
        letterSpacing: 0.5,
      ),
    ),
  );
}

class _RegionChips extends StatelessWidget {
  const _RegionChips({
    required this.c,
    required this.regions,
    required this.best,
    required this.onRegion,
  });
  final AppController c;
  final List<RegionNodes> regions;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    // Same height with and without chips, so connecting does not resize the
    // panel and shrink the globe.
    return SizedBox(
      height: 40,
      child: regions.isEmpty
          ? Align(
              alignment: Alignment.centerLeft,
              child: Text(
                _noRegions(c),
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: TextStyle(color: m.muted, fontSize: 13),
              ),
            )
          : ListView.separated(
              scrollDirection: Axis.horizontal,
              itemCount: regions.length,
              separatorBuilder: (_, _) => const SizedBox(width: 8),
              itemBuilder: (context, i) {
                final r = regions[i];
                final b = best(r.nodes);
                return Material(
                  color: Colors.white.withValues(alpha: 0.07),
                  shape: StadiumBorder(
                    side: BorderSide(
                      color: Colors.white.withValues(alpha: 0.12),
                    ),
                  ),
                  child: InkWell(
                    customBorder: const StadiumBorder(),
                    onTap: () => onRegion(r),
                    child: Padding(
                      padding: const EdgeInsets.symmetric(horizontal: 12),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Container(
                            width: 7,
                            height: 7,
                            decoration: BoxDecoration(
                              color: b == null ? m.muted : m.delay(b),
                              shape: BoxShape.circle,
                            ),
                          ),
                          const SizedBox(width: 7),
                          Text(
                            r.name,
                            style: const TextStyle(
                              color: Colors.white,
                              fontWeight: FontWeight.w600,
                              fontSize: 13,
                            ),
                          ),
                          const SizedBox(width: 6),
                          Text(
                            '${r.nodes.length}',
                            style: TextStyle(color: m.muted, fontSize: 12),
                          ),
                        ],
                      ),
                    ),
                  ),
                );
              },
            ),
    );
  }
}

/// Side by side: the connection card and the region list on the right.
class EarthSidePanel extends StatelessWidget {
  const EarthSidePanel({
    super.key,
    required this.c,
    required this.regions,
    required this.leaf,
    required this.best,
    required this.onRegion,
    this.compact = false,
  });

  /// A short screen (phone on its side): smaller orb and spacing.
  final bool compact;
  final AppController c;
  final List<RegionNodes> regions;
  final String? leaf;
  final int? Function(List<String>) best;
  final ValueChanged<RegionNodes> onRegion;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final pad = MediaQuery.paddingOf(context);
    final mode = ModeSwitch(
      c,
      height: 40,
      radius: 14,
      fontSize: 13,
      onDark: true,
    );
    final group = c.showsHomeGroup
        ? [GroupTile(c, dense: true), const SizedBox(height: 10)]
        : const <Widget>[];
    final takeover = TakeoverModes.available(c)
        ? [const SizedBox(height: 10), TakeoverModes(c)]
        : const <Widget>[];
    return Container(
      decoration: BoxDecoration(
        color: const Color(0xFF07080D),
        border: Border(left: BorderSide(color: m.border)),
      ),
      child: ListView(
        padding: EdgeInsets.fromLTRB(
          compact ? 12 : 20,
          (compact ? 12 : 20) + pad.top,
          compact ? 12 : 20,
          (compact ? 12 : 20) + pad.bottom,
        ),
        children: [
          Panel(
            padding: EdgeInsets.all(compact ? 14 : 20),
            child: compact
                ? Column(
                    children: [
                      ...group,
                      Row(
                        children: [
                          Expanded(
                            child: _CurrentNode(c: c, leaf: leaf),
                          ),
                          const SizedBox(width: 8),
                          Orb(c: c, size: 72),
                        ],
                      ),
                      const SizedBox(height: 10),
                      mode,
                      ...takeover,
                    ],
                  )
                : Column(
                    children: [
                      Orb(c: c, size: 120),
                      const SizedBox(height: 16),
                      ...group,
                      _CurrentNode(c: c, leaf: leaf),
                      const SizedBox(height: 16),
                      mode,
                      ...takeover,
                    ],
                  ),
          ),
          const SizedBox(height: 20),
          Row(
            children: [
              Text(
                tr('地区'),
                style: TextStyle(
                  color: m.muted,
                  fontWeight: FontWeight.w700,
                  fontSize: 12,
                  letterSpacing: 0.4,
                ),
              ),
              const Spacer(),
              if (regions.isNotEmpty && c.probes.available)
                TextButton.icon(
                  onPressed: () =>
                      c.testMany([for (final r in regions) ...r.nodes]),
                  icon: const Icon(Icons.bolt_rounded, size: 16),
                  label: Text(tr('全部测速')),
                ),
            ],
          ),
          const SizedBox(height: 4),
          if (regions.isEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 12),
              child: Text(_noRegions(c), style: TextStyle(color: m.muted)),
            ),
          for (final r in regions)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Panel(
                padding: const EdgeInsets.symmetric(
                  horizontal: 14,
                  vertical: 12,
                ),
                onTap: () => onRegion(r),
                gradient: leaf != null && r.nodes.contains(leaf)
                    ? m.accentSoft
                    : null,
                child: Row(
                  children: [
                    CodeBadge(r.region?.code ?? '?', size: 34),
                    const SizedBox(width: 12),
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          Text(
                            r.name,
                            style: const TextStyle(fontWeight: FontWeight.w700),
                          ),
                          Text(
                            tr('{0} 个节点', [r.nodes.length]),
                            style: TextStyle(color: m.muted, fontSize: 12),
                          ),
                        ],
                      ),
                    ),
                    DelayPill(
                      best(r.nodes),
                      key: Key('earth-region-probe-${r.id}'),
                      testing: r.nodes.any(c.probes.testing.contains),
                      onTap: c.probes.available
                          ? () => c.testMany(r.nodes)
                          : null,
                    ),
                  ],
                ),
              ),
            ),
          // Traffic last: the switch, the mode and the nodes come first.
          const SizedBox(height: 12),
          EarthStatsCard(c),
        ],
      ),
    );
  }
}

/// Nodes of one region; tap to use it as the exit.
class RegionSheet extends StatelessWidget {
  const RegionSheet({
    super.key,
    required this.c,
    required this.regionId,
    required this.onPick,
  });
  final AppController c;
  final String regionId;
  final ValueChanged<String> onPick;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final m = Mimo.of(context);
      final regions = groupByRegion(c.homeLeaves, c);
      final r = regions.where((x) => x.id == regionId).firstOrNull;
      if (r == null) return const SizedBox(height: 120);
      final leaf = c.chosenNode;

      return ConstrainedBox(
        // Leave most of the globe visible so its turn to the region shows.
        constraints: BoxConstraints(
          maxHeight: MediaQuery.sizeOf(context).height * 0.42,
        ),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 0, 12, 8),
              child: Row(
                children: [
                  CodeBadge(r.region?.code ?? '?', size: 40),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          r.name,
                          style: Theme.of(context).textTheme.titleLarge,
                        ),
                        Text(
                          tr('{0} 个节点', [r.nodes.length]),
                          style: TextStyle(color: m.muted, fontSize: 12),
                        ),
                      ],
                    ),
                  ),
                  if (c.probes.available)
                    TextButton.icon(
                      onPressed: () => c.testMany(r.nodes),
                      icon: const Icon(Icons.bolt_rounded, size: 18),
                      label: Text(tr('测速')),
                    ),
                ],
              ),
            ),
            Flexible(
              child: ListView.builder(
                shrinkWrap: true,
                padding: const EdgeInsets.fromLTRB(12, 0, 12, 20),
                itemCount: r.nodes.length,
                itemBuilder: (context, i) {
                  final n = r.nodes[i];
                  final sel = n == leaf;
                  return Padding(
                    padding: const EdgeInsets.only(bottom: 6),
                    child: Panel(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 14,
                        vertical: 12,
                      ),
                      gradient: sel ? m.accentSoft : null,
                      onTap: c.canSelectLeaf(n) ? () => onPick(n) : null,
                      child: Row(
                        children: [
                          Icon(
                            sel
                                ? Icons.radio_button_checked_rounded
                                : Icons.radio_button_off_rounded,
                            size: 20,
                            color: sel
                                ? Theme.of(context).colorScheme.primary
                                : m.muted,
                          ),
                          const SizedBox(width: 12),
                          Expanded(
                            child: Text(
                              n,
                              maxLines: 1,
                              overflow: TextOverflow.ellipsis,
                              style: TextStyle(
                                fontWeight: sel
                                    ? FontWeight.w700
                                    : FontWeight.w500,
                              ),
                            ),
                          ),
                          DelayPill(
                            c.delayOf(n),
                            testing: c.probes.testing.contains(n),
                            onTap: c.probes.available
                                ? () => c.probes.test(n)
                                : null,
                          ),
                        ],
                      ),
                    ),
                  );
                },
              ),
            ),
          ],
        ),
      );
    },
  );
}

/// Why the globe marks no region.
String _noRegions(AppController c) => c.showsHomeGroup && c.primaryGroup == null
    ? tr('选好分组后，节点会按地区出现在地球上')
    : c.running
    ? tr('这个分组里没有节点')
    : tr('连接后，节点会按地区出现在地球上');
