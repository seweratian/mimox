import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/settings/update_ui.dart';
import 'package:mimox/platform/updater.dart';

void main() {
  testWidgets(
    'cache inspection is on demand and cleanup requires confirmation',
    (tester) async {
      L10n.english = false;
      final calls = <String>[];
      final messenger = tester.binding.defaultBinaryMessenger;
      messenger.setMockMethodCallHandler(UpdateController.channel, (
        call,
      ) async {
        calls.add(call.method);
        final cleaned = call.method == 'cleanUpdateCache';
        return {
          'bytes': cleaned ? 4 : 20,
          'reclaimableBytes': cleaned ? 0 : 16,
          'deletedBytes': cleaned ? 16 : 0,
          'failures': 0,
        };
      });
      addTearDown(
        () =>
            messenger.setMockMethodCallHandler(UpdateController.channel, null),
      );
      Future<void> mount(bool installing) => tester.pumpWidget(
        MaterialApp(
          theme: ThemeData(splashFactory: NoSplash.splashFactory),
          home: Scaffold(
            body: UpdateCacheTile(
              icon: const Icon(Icons.storage),
              installing: installing,
            ),
          ),
        ),
      );
      await mount(true);
      await tester.tap(find.text('更新包缓存'));
      await tester.pumpAndSettle();
      expect(calls, isEmpty);
      await mount(false);
      await tester.tap(find.text('更新包缓存'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('取消'));
      await tester.pumpAndSettle();
      expect(calls, ['updateCacheStats']);
      await tester.tap(find.text('更新包缓存'));
      await tester.pumpAndSettle();
      await tester.tap(find.widgetWithText(FilledButton, '清理旧安装包'));
      await tester.pumpAndSettle();
      expect(calls, [
        'updateCacheStats',
        'updateCacheStats',
        'cleanUpdateCache',
      ]);
      expect(find.text('共 4 B，可清理 0 B'), findsOneWidget);
    },
  );
}
