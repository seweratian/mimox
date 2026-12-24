import 'package:material_ui/material_ui.dart';

import '../api/client.dart' show NodeLocation;
import '../l10n/l10n.dart';
import '../nodes/node_place.dart';
import '../session/controller.dart';
import '../session/exit_batch.dart';
import '../session/policy_view.dart';
import '../ui/common.dart' show fmtTime, snack;
import '../ui/earth/geo_region.dart';
import '../ui/theme.dart';
import 'earth_panels.dart';
import 'earth_regions.dart';

void showExitProbeSheet(BuildContext context, AppController c) {
  showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    backgroundColor: Colors.transparent,
    barrierColor: Colors.black.withValues(alpha: 0.25),
    constraints: const BoxConstraints(maxWidth: 560),
    builder: (_) => _ExitProbeSheet(c: c),
  );
}

/// Secondary node sheet opened by the Earth page's locate icon: lists
/// unrecognized nodes strictly first, then all remaining nodes. Tapping a node
/// sends a real exit-location probe through that node to verify its true
/// egress country & IP.
class _ExitProbeSheet extends StatefulWidget {
  const _ExitProbeSheet({required this.c});
  final AppController c;

  @override
  State<_ExitProbeSheet> createState() => _ExitProbeSheetState();
}

class _ExitProbeSheetState extends State<_ExitProbeSheet> {
  final Map<String, String> _rowError = {};

  Future<void> _probeOne(String name) async {
    if (widget.c.locations.isProbing(name)) return;
    setState(() => _rowError.remove(name));
    NodeLocation? loc;
    try {
      loc = await widget.c.locations.probeExit(name, refresh: true);
    } catch (_) {
      if (!mounted) return;
      setState(() => _rowError[name] = tr('落地探测失败，请检查节点连通性'));
      return;
    }
    if (!mounted) return;
    if (loc != null && loc.country.isNotEmpty) {
      final region = regionByCode[loc.country];
      final label = region == null
          ? loc.country
          : (L10n.english ? region.en : region.zh);
      final detail = loc.exitIp.isNotEmpty ? '$label (${loc.exitIp})' : label;
      if (ScaffoldMessenger.maybeOf(context) != null) {
        snack(context, tr('已识别落地：{0} → {1}', [name, detail]));
      }
    } else {
      setState(() => _rowError[name] = tr('未能识别落地地区'));
    }
  }

  /// Asks what to probe, then probes it; the header shows the progress.
  Future<void> _probeBatch() async {
    final c = widget.c;
    if (c.locations.batch != null) return;
    var scope = ExitProbeScope.unrecognized;
    var refresh = false;
    List<String> targets() => exitProbeTargets(
      c.homeLeaves,
      scope,
      refresh: refresh,
      regionOf: (n) => nodeRegion(c, n),
      locationOf: c.locations.of,
      isPlaced: (n) => c.locations.placeOf(n) != null,
    );
    final go = await showDialog<bool>(
      context: context,
      builder: (d) => StatefulBuilder(
        builder: (d, set) {
          final n = targets().length;
          return AlertDialog(
            title: Text(tr('批量检测落地')),
            content: SizedBox(
              width: 380,
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  ExitProbeScopePicker(
                    value: scope,
                    onChanged: (v) => set(() => scope = v),
                  ),
                  SwitchListTile(
                    key: const Key('exit-probe-refresh'),
                    dense: true,
                    value: refresh,
                    onChanged: (v) => set(() => refresh = v),
                    title: Text(tr('重新检测已有结果')),
                  ),
                  const SizedBox(height: 8),
                  Text(
                    key: const Key('exit-probe-estimate'),
                    exitProbeEstimate(n),
                    style: Theme.of(d).textTheme.bodySmall,
                  ),
                ],
              ),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(d, false),
                child: Text(tr('取消')),
              ),
              FilledButton(
                key: const Key('exit-probe-start'),
                onPressed: n == 0 ? null : () => Navigator.pop(d, true),
                child: Text(tr('开始')),
              ),
            ],
          );
        },
      ),
    );
    if (go != true || !mounted) return;
    final names = targets();
    setState(() => names.forEach(_rowError.remove));
    final done = await c.locations.probeExits(
      names,
      // A missing colo is never in a cached result.
      refresh: refresh || scope == ExitProbeScope.missingCity,
    );
    if (done != null && mounted) {
      snack(context, exitBatchSummary(done));
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final m = Mimo.of(context);
    return ListenableBuilder(
      listenable: c,
      builder: (context, _) {
        final leaves = c.homeLeaves;
        final unrecognized = <String>[];
        final recognized = <String>[];
        for (final n in leaves) {
          if (nodeRegion(c, n) == null) {
            unrecognized.add(n);
          } else {
            recognized.add(n);
          }
        }
        return DraggableScrollableSheet(
          initialChildSize: 0.62,
          minChildSize: 0.35,
          maxChildSize: 0.88,
          expand: false,
          builder: (_, sc) => Container(
            decoration: BoxDecoration(
              color: const Color(0xFF101322),
              borderRadius: const BorderRadius.vertical(
                top: Radius.circular(24),
              ),
              border: Border.all(color: Colors.white.withValues(alpha: 0.1)),
            ),
            child: Column(
              children: [
                const SizedBox(height: 10),
                Container(
                  width: 36,
                  height: 4,
                  decoration: BoxDecoration(
                    color: Colors.white.withValues(alpha: 0.2),
                    borderRadius: BorderRadius.circular(2),
                  ),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(20, 14, 16, 10),
                  child: Row(
                    children: [
                      Icon(Icons.travel_explore, color: Mimo.cyan, size: 22),
                      const SizedBox(width: 10),
                      Expanded(
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            Text(
                              tr('真实落地地区检测'),
                              style: const TextStyle(
                                color: Colors.white,
                                fontSize: 16,
                                fontWeight: FontWeight.w700,
                              ),
                            ),
                            const SizedBox(height: 2),
                            Text(
                              tr('点击节点经由该节点探测真实出口国家与 IP'),
                              style: TextStyle(
                                color: Colors.white.withValues(alpha: 0.6),
                                fontSize: 12,
                              ),
                            ),
                          ],
                        ),
                      ),
                      if (c.locations.batch case final batch?) ...[
                        const SizedBox.square(
                          dimension: 14,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        ),
                        const SizedBox(width: 8),
                        Text(
                          '${batch.done}/${batch.total}',
                          key: const Key('exit-probe-progress'),
                          style: const TextStyle(color: Colors.white),
                        ),
                        TextButton(
                          key: const Key('exit-probe-cancel'),
                          // Probes already running finish; no new one starts.
                          onPressed: batch.stopped
                              ? null
                              : c.locations.stopBatch,
                          child: Text(tr('停止')),
                        ),
                      ] else if (leaves.isNotEmpty)
                        TextButton.icon(
                          key: const Key('exit-probe-batch'),
                          onPressed: _probeBatch,
                          icon: const Icon(Icons.radar_rounded, size: 16),
                          label: Text(tr('批量检测')),
                        ),
                    ],
                  ),
                ),
                Divider(height: 1, color: Colors.white.withValues(alpha: 0.08)),
                Expanded(
                  child: ListView(
                    controller: sc,
                    padding: const EdgeInsets.fromLTRB(16, 10, 16, 20),
                    children: [
                      if (unrecognized.isNotEmpty) ...[
                        _sectionLabel(
                          tr('未识别地区 ({0})', [unrecognized.length]),
                          m.fair,
                        ),
                        for (final n in unrecognized) _tile(n, m),
                        const SizedBox(height: 10),
                      ],
                      if (recognized.isNotEmpty) ...[
                        _sectionLabel(
                          tr('已识别节点 ({0})', [recognized.length]),
                          Colors.white70,
                        ),
                        for (final n in recognized) _tile(n, m),
                      ],
                    ],
                  ),
                ),
              ],
            ),
          ),
        );
      },
    );
  }

  Widget _sectionLabel(String text, Color color) => Padding(
    padding: const EdgeInsets.fromLTRB(4, 4, 4, 8),
    child: Text(
      text,
      style: TextStyle(
        color: color,
        fontSize: 12,
        fontWeight: FontWeight.w700,
        letterSpacing: 0.3,
      ),
    ),
  );

  Widget _tile(String name, Mimo m) {
    final c = widget.c;
    final region = nodeRegion(c, name);
    final loc = c.locations.of(name);
    final busy = c.locations.isProbing(name);
    final err = _rowError[name];
    final flag = region == null ? '' : flagOf(region.code);
    final regionText = region == null
        ? tr('未识别地区')
        : (L10n.english ? region.en : region.zh);
    final place = region == null ? null : nodeCity(c, name, region);
    final subtitleParts = <String>[
      if (flag.isNotEmpty) '$flag $regionText' else regionText,
      if (loc != null && loc.isExit) ...[
        loc.exitIp.isNotEmpty ? tr('已验证落地 · {0}', [loc.exitIp]) : tr('已验证落地'),
        if (loc.checkedAt != null) fmtTime(loc.checkedAt),
        if (loc.stale) tr('建议重新检测'),
      ] else if (loc != null)
        tr('本地 GeoIP'),
      if (place != null) ...[
        place.city,
        place.basis,
        // The data centre the probe reached: near the exit, whatever city a
        // database files its IP under.
        if (loc != null &&
            loc.isExit &&
            loc.city.isNotEmpty &&
            loc.colo.isNotEmpty)
          tr('Cloudflare 机房 {0}', [loc.colo]),
      ] else if (c.locations.placeOf(name) != null)
        tr('手动设置'),
    ];
    return Padding(
      padding: const EdgeInsets.only(bottom: 8),
      child: Material(
        key: Key('exit-probe-node-$name'),
        color: region == null
            ? m.fair.withValues(alpha: 0.08)
            : Colors.white.withValues(alpha: 0.05),
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(14),
          side: BorderSide(
            color: region == null
                ? m.fair.withValues(alpha: 0.32)
                : Colors.white.withValues(alpha: 0.09),
          ),
        ),
        child: InkWell(
          borderRadius: BorderRadius.circular(14),
          onTap: busy ? null : () => _probeOne(name),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
            child: Row(
              children: [
                CodeBadge(region?.code ?? '??'),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        name,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 13.5,
                          fontWeight: FontWeight.w600,
                        ),
                      ),
                      const SizedBox(height: 2),
                      Text(
                        err ?? subtitleParts.join(' · '),
                        maxLines: 2,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(
                          color: err != null
                              ? m.bad
                              : (loc?.isExit == true
                                    ? Mimo.cyan
                                    : Colors.white.withValues(alpha: 0.6)),
                          fontSize: 11.5,
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(width: 8),
                if (c.supports('node.place'))
                  IconButton(
                    key: Key('node-place-$name'),
                    tooltip: tr('修改位置'),
                    visualDensity: VisualDensity.compact,
                    color: Colors.white70,
                    iconSize: 18,
                    onPressed: () => showNodePlaceDialog(context, c, name),
                    icon: const Icon(Icons.edit_location_alt_outlined),
                  ),
                if (busy)
                  const SizedBox.square(
                    dimension: 18,
                    child: CircularProgressIndicator(strokeWidth: 2),
                  )
                else
                  Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 10,
                      vertical: 5,
                    ),
                    decoration: BoxDecoration(
                      color: Mimo.violet.withValues(alpha: 0.2),
                      borderRadius: BorderRadius.circular(999),
                      border: Border.all(
                        color: Mimo.violet.withValues(alpha: 0.45),
                      ),
                    ),
                    child: Text(
                      tr('检测'),
                      style: const TextStyle(
                        color: Colors.white,
                        fontSize: 11.5,
                        fontWeight: FontWeight.w600,
                      ),
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
