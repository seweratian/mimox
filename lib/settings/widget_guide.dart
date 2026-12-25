// 设置 → Android → 桌面小组件: a button that asks the launcher to add the
// widget, and what to do when the launcher shows nothing. Those of Chinese
// phone makers take the request and drop it, so the steps are always there.

import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../platform/android_platform.dart';
import '../ui/common.dart' show snack;
import '../ui/theme.dart';

Future<void> showWidgetGuide(
  BuildContext context,
  AndroidPlatform platform,
) async {
  final TileInfo info;
  try {
    info = await platform.tileInfo();
  } on Object catch (e) {
    if (context.mounted) snack(context, tr('读取失败：{0}', ['$e']));
    return;
  }
  if (!context.mounted) return;
  await showModalBottomSheet<void>(
    context: context,
    isScrollControlled: true,
    constraints: const BoxConstraints(maxWidth: 560),
    builder: (_) => WidgetGuide(platform: platform, brand: info.brand),
  );
}

class WidgetGuide extends StatefulWidget {
  const WidgetGuide({super.key, required this.platform, required this.brand});
  final AndroidPlatform platform;
  final String brand;

  @override
  State<WidgetGuide> createState() => _WidgetGuideState();
}

class _WidgetGuideState extends State<WidgetGuide> {
  String? _note;

  bool get _needsPermission =>
      const {'xiaomi', 'oppo', 'vivo', 'huawei'}.contains(widget.brand);

  Future<void> _add() async {
    final asked = await widget.platform.requestWidget();
    if (!mounted) return;
    setState(
      () => _note = !asked
          ? tr('这个桌面不支持直接添加，请按下面的步骤手动添加')
          : _needsPermission
          ? tr('已请桌面添加。如果没有弹出确认框，请先允许「桌面快捷方式」再点一次，或按下面的步骤手动添加')
          : tr('已请桌面添加。如果没有弹出确认框，请按下面的步骤手动添加'),
    );
  }

  List<String> get _steps => switch (widget.brand) {
    'xiaomi' => [
      tr('在桌面双指捏合，或长按空白处'),
      tr('点「小部件」或「添加小组件」'),
      tr('搜索 MimoX；找不到时，在「安卓小部件」里找'),
    ],
    'oppo' => [
      tr('在桌面双指捏合，或长按空白处'),
      tr('点「卡片」或「插件」；在「卡片」里要划到底部再点「插件」'),
      tr('找到 MimoX，点它或拖到桌面'),
    ],
    'vivo' => [
      tr('在桌面双指捏合，或长按空白处'),
      tr('点「组件」或「原子组件」'),
      tr('找到 MimoX，点它或拖到桌面'),
    ],
    'huawei' => [
      tr('在桌面双指捏合，或长按空白处'),
      tr('点「服务卡片」，划到底部，点「窗口小工具」或「经典小工具」'),
      tr('找到 MimoX，点它或拖到桌面'),
    ],
    _ => [tr('长按桌面空白处'), tr('点「小部件」或「小组件」'), tr('找到 MimoX，点它或拖到桌面')],
  };

  @override
  Widget build(BuildContext context) {
    final t = Theme.of(context).textTheme;
    final muted = TextStyle(color: Mimo.of(context).muted, fontSize: 13);
    return SafeArea(
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(20, 4, 20, 20),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(tr('桌面小组件'), style: t.titleLarge),
            const SizedBox(height: 6),
            Text(tr('在桌面上看连接状态和当前节点，点一下就能连接或断开'), style: muted),
            const SizedBox(height: 14),
            FilledButton.icon(
              key: const Key('widget-add'),
              onPressed: _add,
              icon: const Icon(Icons.add_rounded),
              label: Text(tr('添加到桌面')),
            ),
            if (_note case final note?) ...[
              const SizedBox(height: 8),
              Text(note, style: muted),
            ],
            if (_needsPermission) ...[
              const SizedBox(height: 16),
              Text(tr('点了没反应？'), style: t.titleSmall),
              const SizedBox(height: 6),
              Text(
                tr(
                  '这类系统要先允许 MimoX 的「桌面快捷方式」权限，否则桌面会忽略添加请求。它在应用设置的权限管理里，有的系统放在「其他权限」下。',
                ),
                style: muted,
              ),
              const SizedBox(height: 10),
              OutlinedButton.icon(
                key: const Key('widget-permission'),
                onPressed: () =>
                    unawaited(widget.platform.openShortcutPermission()),
                icon: const Icon(Icons.open_in_new_rounded),
                label: Text(tr('打开权限设置')),
              ),
            ],
            const SizedBox(height: 16),
            Text(tr('手动添加'), style: t.titleSmall),
            const SizedBox(height: 8),
            GuideSteps(_steps),
          ],
        ),
      ),
    );
  }
}

/// Numbered steps the user follows outside the app.
class GuideSteps extends StatelessWidget {
  const GuideSteps(this.steps, {super.key});
  final List<String> steps;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Column(
      children: [
        for (final (i, step) in steps.indexed)
          Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  width: 22,
                  child: Text('${i + 1}.', style: TextStyle(color: m.muted)),
                ),
                Expanded(child: Text(step)),
              ],
            ),
          ),
      ],
    );
  }
}
