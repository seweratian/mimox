// Shared cards, banners and formatting of the V3 workbench pages.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show Panel;
import 'v3_client.dart';
import 'v3_controller.dart';

class V3ErrorBanner extends StatelessWidget {
  const V3ErrorBanner(this.c, {super.key});

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Material(
      color: scheme.errorContainer,
      child: ListTile(
        dense: true,
        leading: Icon(Icons.warning_amber, color: scheme.onErrorContainer),
        title: Text(
          c.lastError!,
          style: TextStyle(color: scheme.onErrorContainer),
          maxLines: 3,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: IconButton(
          tooltip: tr('刷新'),
          icon: const Icon(Icons.refresh),
          onPressed: c.refreshSession,
        ),
      ),
    );
  }
}

String v3StatusLabel(String status) => switch (status) {
  'Active' => tr('已连接'),
  'Degraded' => tr('部分可用'),
  'Recovering' => tr('处理中'),
  'Idle' => tr('未连接'),
  _ => status,
};

String v3ObservedLabel(String observed) => switch (observed) {
  'on' => tr('开启'),
  'off' => tr('关闭'),
  'starting' => tr('启动中'),
  'stopping' => tr('停止中'),
  'unavailable' => tr('不支持'),
  _ => tr('未知'),
};

String v3OwnerLabel(String owner) => switch (owner) {
  'mimox' => 'MimoX',
  'external' => tr('其他程序'),
  'mixed' => tr('混合（冲突）'),
  'none' => tr('无'),
  _ => tr('无法确认'),
};

String v3FormatBytes(int bytes) {
  if (bytes < 0) bytes = 0;
  if (bytes < 1024) return '$bytes B';
  if (bytes < 1024 * 1024) return '${(bytes / 1024).toStringAsFixed(1)} KB';
  if (bytes < 1024 * 1024 * 1024) {
    return '${(bytes / (1024 * 1024)).toStringAsFixed(1)} MB';
  }
  return '${(bytes / (1024 * 1024 * 1024)).toStringAsFixed(2)} GB';
}

String v3FormatRate(int bytesPerSec) => '${v3FormatBytes(bytesPerSec)}/s';

/// A titled group of controls, drawn like the 1.0.x setting groups: a
/// small muted caption over a rounded panel.
class V3Section extends StatelessWidget {
  const V3Section({
    super.key,
    required this.title,
    required this.children,
    this.trailing,
  });

  final String title;
  final List<Widget> children;

  /// Beside the caption (a header action).
  final Widget? trailing;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Padding(
      padding: const EdgeInsets.only(bottom: 16),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(6, 4, 6, 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    title.toUpperCase(),
                    style: TextStyle(
                      fontSize: 12,
                      fontWeight: FontWeight.w700,
                      letterSpacing: 0.6,
                      color: m.muted,
                    ),
                  ),
                ),
                ?trailing,
              ],
            ),
          ),
          Panel(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: children,
            ),
          ),
        ],
      ),
    );
  }
}

class V3ResourceCard extends StatelessWidget {
  const V3ResourceCard({
    super.key,
    required this.title,
    required this.resource,
  });

  final String title;
  final V3Resource resource;

  @override
  Widget build(BuildContext context) {
    final r = resource;
    final scheme = Theme.of(context).colorScheme;
    final ok = r.observed == 'on' && r.owner == 'mimox' && r.reason == null;
    return ConstrainedBox(
      constraints: const BoxConstraints(minWidth: 240, maxWidth: 360),
      child: Panel(
        color: Mimo.of(context).panelHigh,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Icon(
                  ok ? Icons.check_circle : Icons.circle_outlined,
                  size: 18,
                  color: ok ? scheme.primary : scheme.onSurfaceVariant,
                ),
                const SizedBox(width: 8),
                Flexible(
                  child: Text(
                    title,
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                ),
              ],
            ),
            const SizedBox(height: 8),
            Text(tr('状态：{0}', [v3ObservedLabel(r.observed)])),
            Text(tr('归属：{0}', [v3OwnerLabel(r.owner)])),
            if (r.target.isNotEmpty) Text(tr('指向：{0}', [r.target])),
            if (r.reason != null)
              Text(
                '${r.reason!.code}: ${r.reason!.message}',
                style: TextStyle(color: scheme.error),
              ),
          ],
        ),
      ),
    );
  }
}
