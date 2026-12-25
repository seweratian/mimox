import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show snack;
import '../ui/earth/geo_region.dart';
import 'v3_client.dart' show V3NodeLocation, V3Preview;
import 'node_locations.dart';
import 'v3_controller.dart';

/// Which nodes a batch exit probe covers.
enum ExitProbeScope {
  /// No country from any source.
  unrecognized,

  /// A country, but no city known: neither set by the user nor seen for the
  /// exit IP. One in the name or a Cloudflare colo is only a guess.
  missingCity,
  all,
}

/// The nodes of [nodes] a batch probe of [scope] covers. Without [refresh],
/// nodes that already have an exit result that is not stale are left out
/// (for [ExitProbeScope.missingCity] they never have the city it is after).
List<String> exitProbeTargets(
  List<String> nodes,
  ExitProbeScope scope, {
  required bool refresh,
  required Region? Function(String) regionOf,
  required V3NodeLocation? Function(String) locationOf,
  required bool Function(String) isPlaced,
}) => [
  for (final n in nodes)
    if (switch (scope) {
          ExitProbeScope.unrecognized => regionOf(n) == null,
          ExitProbeScope.missingCity =>
            regionOf(n) != null &&
                !isPlaced(n) &&
                (locationOf(n)?.city ?? '').isEmpty,
          ExitProbeScope.all => true,
        } &&
        (refresh ||
            scope == ExitProbeScope.missingCity ||
            locationOf(n)?.isExit != true ||
            locationOf(n)!.stale))
      n,
];

/// The one-line note on what a probe does.
String exitProbeNote() => tr('每个节点经由它向 Cloudflare 发一次请求');

/// The node count and a rough time for [n] nodes (two at a time, up to
/// about 10 s each), then [exitProbeNote].
String exitProbeEstimate(int n) {
  final secs = (n + 1) ~/ 2 * 10;
  return tr('{0} 个节点，最多约 {1}；{2}', [
    n,
    secs < 60 ? tr('{0} 秒', [secs]) : tr('{0} 分钟', [(secs / 60).ceil()]),
    exitProbeNote(),
  ]);
}

/// How many nodes of [batch] got a location and how many failed.
String exitBatchSummary(ExitBatch batch) {
  final failed = batch.done - batch.found;
  return [
    tr('已识别落地 {0}/{1} 个节点', [batch.found, batch.done]),
    if (failed > 0) tr('{0} 个检测失败', [failed]),
  ].join(L10n.english ? ', ' : '，');
}

/// The three scopes as radio tiles.
class ExitProbeScopePicker extends StatelessWidget {
  const ExitProbeScopePicker({
    super.key,
    required this.value,
    required this.onChanged,
  });

  final ExitProbeScope value;
  final ValueChanged<ExitProbeScope> onChanged;

  @override
  Widget build(BuildContext context) => RadioGroup<ExitProbeScope>(
    groupValue: value,
    onChanged: (v) => onChanged(v ?? value),
    child: Column(
      children: [
        for (final (v, label) in [
          (ExitProbeScope.unrecognized, tr('未识别节点')),
          (ExitProbeScope.missingCity, tr('缺城市的节点')),
          (ExitProbeScope.all, tr('全部节点')),
        ])
          RadioListTile<ExitProbeScope>(
            key: Key('v3-exit-probe-scope-${v.name}'),
            value: v,
            dense: true,
            title: Text(label),
          ),
      ],
    ),
  );
}

/// Runs [run] with a snack bar that shows its progress and a stop, then
/// how many nodes got a location. Nothing shows when it did not start.
Future<void> showExitBatch(
  BuildContext context,
  V3Controller c,
  Future<ExitBatch?> Function() run,
) async {
  final messenger = ScaffoldMessenger.maybeOf(context);
  final started = run();
  // probeExitOf sets the batch before it first waits.
  final batch = c.locations.batch;
  if (messenger == null || batch == null) {
    await started;
    return;
  }
  messenger
    ..hideCurrentSnackBar()
    ..showSnackBar(
      SnackBar(
        key: const Key('v3-exit-batch-snack'),
        behavior: SnackBarBehavior.floating,
        duration: const Duration(days: 1),
        content: ListenableBuilder(
          listenable: c,
          builder: (_, _) =>
              Text(tr('正在检测落地 {0}/{1}', [batch.done, batch.total])),
        ),
        action: SnackBarAction(
          label: tr('停止'),
          onPressed: c.locations.stopBatch,
        ),
      ),
    );
  await started;
  messenger
    ..hideCurrentSnackBar()
    ..showSnackBar(
      SnackBar(
        behavior: SnackBarBehavior.floating,
        content: Text(exitBatchSummary(batch)),
      ),
    );
}

/// Probes the nodes of profile [profileId] that [scope] covers, as
/// [showExitBatch] shows. A profile just imported has no exit results, so
/// there is nothing to refresh.
Future<void> probeProfileExits(
  BuildContext context,
  V3Controller c,
  String profileId,
  ExitProbeScope scope,
) async {
  final V3Preview plan;
  try {
    plan = await c.api.preview(profileId);
  } catch (_) {
    if (context.mounted) snack(context, tr('无法检测落地：配置不可用'));
    return;
  }
  if (!context.mounted) return;
  final names = exitProbeTargets(
    plan.nodeIds.keys.toList(),
    scope,
    refresh: false,
    regionOf: regionOf,
    locationOf: (n) => null,
    isPlaced: (n) => false,
  );
  if (names.isEmpty) {
    snack(context, tr('没有需要检测落地的节点'));
    return;
  }
  await showExitBatch(
    context,
    c,
    () => c.locations.probeExitsOf(profileId, [
      for (final n in names) plan.nodeIds[n]!,
    ]),
  );
}

/// After own nodes [nodeIds] were imported into the library [libraryId]:
/// shows [message] (when given) and probes their exits in the background,
/// up to [autoProbeLimit] without asking and more only after a tap on the
/// snack bar. A node outside the library's picks is probed alone. A failed
/// probe shows nothing.
void probeImportedNodes(
  BuildContext context,
  V3Controller c,
  String libraryId,
  List<String> nodeIds, {
  String? message,
}) {
  final canProbe =
      nodeIds.isNotEmpty &&
      c.supports('node.location') &&
      c.supports('compile.preview');
  if (!canProbe || nodeIds.length <= autoProbeLimit) {
    if (message != null) snack(context, message);
    if (!canProbe) return;
    c.locations.probeExitsOf(libraryId, nodeIds).then((done) {
      if (done != null && done.found > 0 && context.mounted) {
        snack(context, exitBatchSummary(done));
      }
    });
    return;
  }
  ScaffoldMessenger.of(context)
    ..hideCurrentSnackBar()
    ..showSnackBar(
      SnackBar(
        key: const Key('v3-import-probe-offer'),
        behavior: SnackBarBehavior.floating,
        duration: const Duration(seconds: 10),
        content: Text([?message, exitProbeEstimate(nodeIds.length)].join('\n')),
        action: SnackBarAction(
          key: const Key('v3-import-probe-start'),
          label: tr('检测落地'),
          onPressed: () {
            if (context.mounted) {
              showExitBatch(
                context,
                c,
                () => c.locations.probeExitsOf(libraryId, nodeIds),
              );
            }
          },
        ),
      ),
    );
}

/// How many imported nodes are probed without asking.
const autoProbeLimit = 10;
