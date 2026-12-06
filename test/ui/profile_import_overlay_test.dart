// Regression for #17: ProfilesPage's import speed-dial must not call
// OverlayPortalController.show() during build (which triggers a build-phase
// assertion and a follow-up InheritedElement._dependents.isEmpty crash), and
// importing & saving a local Clash YAML profile must pop cleanly back to
// ProfilesPage without deactivated-element or Hero errors.
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/app/providers.dart';
import 'package:mimox/ui/import_page.dart';
import 'package:mimox/ui/profiles_page.dart';
import 'package:mimox/ui/theme.dart';

import '../app/support/m1_fakes.dart';

const _syntheticClashYaml = '''
mixed-port: 7890
mode: rule
proxies:
  - name: synthetic-socks
    type: socks5
    server: 127.0.0.1
    port: 1080
proxy-groups:
  - name: Proxy
    type: select
    proxies:
      - synthetic-socks
      - DIRECT
rules:
  - MATCH,Proxy
''';

Future<(M1Fixture, ProviderContainer)> _mountProfiles(WidgetTester t) async {
  final f = (await t.runAsync(() async {
    final f = await openM1();
    await f.state.refreshProfiles();
    return f;
  }))!;
  t.view.physicalSize = const Size(412, 915);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);

  final container = ProviderContainer(
    overrides: [appStateProvider.overrideWith((ref) => f.state)],
  );
  addTearDown(container.dispose);

  await t.pumpWidget(
    UncontrolledProviderScope(
      container: container,
      child: MaterialApp(
        theme: buildMimoTheme(Brightness.light),
        home: const ProfilesPage(),
      ),
    ),
  );
  await t.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 50)));
  await t.pumpAndSettle();
  return (f, container);
}

void main() {
  testWidgets('import dial opens, closes, and reopens without Overlay build or _dependents assertions', (t) async {
    await _mountProfiles(t);

    // 1. Open import menu.
    await t.tap(find.text('导入'));
    await t.pump();
    await t.pumpAndSettle();
    expect(find.text('从文件导入'), findsOneWidget);
    expect(find.text('手动输入'), findsOneWidget);

    // 2. Close import menu via the toggle button ("关闭").
    await t.tap(find.text('关闭').last);
    await t.pumpAndSettle();
    expect(find.text('从文件导入'), findsNothing);

    // 3. Reopen import menu.
    await t.tap(find.text('导入'));
    await t.pump();
    await t.pumpAndSettle();
    expect(find.text('从文件导入'), findsOneWidget);

    // 4. Close by tapping the scrim (top-left of screen).
    await t.tapAt(const Offset(20, 20));
    await t.pumpAndSettle();
    expect(find.text('从文件导入'), findsNothing);

    // 5. Rapid open then immediate close before the animation settles.
    await t.tap(find.text('导入'));
    await t.pump();
    await t.tap(find.text('关闭').last);
    await t.pumpAndSettle();
    expect(find.text('从文件导入'), findsNothing);
  });

  testWidgets('picking an import entry, cancelling, and saving synthetic Clash YAML return cleanly to ProfilesPage',
      (t) async {
    final (f, _) = await _mountProfiles(t);
    final beforeCount = f.state.profiles.length;

    // Open dial -> pick "手动输入" -> cancel back to ProfilesPage.
    await t.tap(find.text('导入'));
    await t.pumpAndSettle();
    await t.tap(find.byIcon(Icons.edit_note_rounded));
    await t.pumpAndSettle();
    expect(find.byType(ImportPage), findsOneWidget);

    await t.pageBack();
    await t.pumpAndSettle();
    expect(find.byType(ImportPage), findsNothing);
    expect(find.byType(ProfilesPage), findsOneWidget);

    // Reopen dial -> pick "手动输入" -> paste synthetic Clash YAML -> save as local profile.
    await t.tap(find.text('导入'));
    await t.pumpAndSettle();
    await t.tap(find.byIcon(Icons.edit_note_rounded));
    await t.pumpAndSettle();

    await t.enterText(find.byType(TextField), _syntheticClashYaml);
    await t.pumpAndSettle();
    expect(find.text('保存为本地配置'), findsOneWidget);

    await t.tap(find.text('保存为本地配置'));
    await t.pumpAndSettle();
    expect(find.byType(AlertDialog), findsOneWidget);

    // Cancel the name prompt first, confirm we stay on ImportPage without saving.
    await t.tap(find.text('取消'));
    await t.pumpAndSettle();
    expect(find.byType(ImportPage), findsOneWidget);
    expect(f.state.profiles.length, beforeCount);

    // Save for real.
    await t.tap(find.text('保存为本地配置'));
    await t.pumpAndSettle();
    await t.enterText(
      find.descendant(of: find.byType(AlertDialog), matching: find.byType(TextField)),
      'Synthetic Local',
    );
    await t.tap(find.widgetWithText(FilledButton, '保存'));
    for (var i = 0; i < 50 && find.byType(ImportPage).evaluate().isNotEmpty; i++) {
      await t.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 20)));
      await t.pump();
    }
    await t.pumpAndSettle();

    // Back on ProfilesPage, new local profile created and visible, no assertions.
    expect(f.state.lastError, isNull);
    expect(f.state.profiles.length, beforeCount + 1);
    expect(find.byType(ImportPage), findsNothing);
    expect(find.byType(ProfilesPage), findsOneWidget);
    expect(find.text('Synthetic Local'), findsOneWidget);
  });
}
