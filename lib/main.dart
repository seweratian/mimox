import 'dart:async';
import 'dart:io' show Platform;
import 'dart:ui' show AppExitResponse;

import 'package:dynamic_color/dynamic_color.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import 'package:shared_preferences/shared_preferences.dart';

import 'app/app_state.dart';
import 'app/deep_links.dart';
import 'app/demo.dart';
import 'app/desktop_shell.dart';
import 'app/providers.dart';
import 'app/settings.dart';
import 'l10n/l10n.dart';
import 'ui/compact_home.dart';
import 'ui/desktop_frame.dart';
import 'ui/shell.dart';
import 'ui/palettes.dart';
import 'ui/theme.dart';
import 'v3/v3_app.dart';

/// Kept alive for the whole run: restores the system proxy when the window
/// is closed (SPEC §6.2).
// ignore: unused_element
AppLifecycleListener? _exitListener;

/// The tray and window handling on desktop (null elsewhere).
DesktopShell? desktopShell;

/// The V3 workbench over mimoxd is the default app. Building with
/// --dart-define=MIMOX_V3_DAEMON=false keeps the old app as an emergency
/// fallback until V3-E device acceptance. --demo always runs the old demo,
/// whose seeded data and tours live in the old state.
/// Android attaches to the control plane its :core process serves.
const v3Daemon = bool.fromEnvironment('MIMOX_V3_DAEMON', defaultValue: true);

Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  if (v3Daemon &&
      !args.contains('--demo') &&
      (Platform.isWindows ||
          Platform.isLinux ||
          Platform.isMacOS ||
          Platform.isAndroid)) {
    // Its own data directory: never the old app's SQLite.
    final named = Platform.environment['MIMOX_V3_DATA_DIR'];
    final dataDir = named != null && named.isNotEmpty
        ? named
        : '${(await getApplicationSupportDirectory()).path}${Platform.pathSeparator}v3';
    // <filesDir>/v3 on Android: where V3ControlPlaneBridge serves mimoxd.sock.
    runApp(
      V3DesktopApp(
        dataDir: dataDir,
        attachOnly: Platform.isAndroid,
        startHidden: args.contains('--minimized'),
        args: args,
      ),
    );
    return;
  }
  demoMode = args.contains('--demo');
  if (demoMode) {
    // Settings in memory only: the user's settings file is never written.
    // ignore: invalid_use_of_visible_for_testing_member
    SharedPreferences.setMockInitialValues(demoPrefs);
  }
  final state = await AppState.open();
  if (demoMode) unawaited(seedDemo(state));
  _exitListener = AppLifecycleListener(
    onHide: () => state.setUiBackground(true),
    onPause: () => state.setUiBackground(true),
    onShow: () => state.setUiBackground(false),
    onResume: () => state.setUiBackground(false),
    onExitRequested: () async {
      await state.shutdown();
      return AppExitResponse.exit;
    },
  );
  // Desktop (M5): tray, close to tray, start hidden from the login entry.
  if (DesktopShell.supported) {
    desktopShell = DesktopShell(state);
    await desktopShell!.init(
      startHidden: args.contains(DesktopShell.minimizedFlag),
    );
    unawaited(state.refreshTunStatus());
  }
  if (!demoMode) {
    if (DesktopShell.supported) unawaited(UrlSchemes.ensureRegistered());
    await DeepLinks.instance.init(
      args: args,
      onActivate: () async {
        await desktopShell?.show();
      },
    );
  }
  runApp(
    ProviderScope(
      overrides: [appStateProvider.overrideWith((ref) => state)],
      child: const MimoXApp(),
    ),
  );
  final tour = args.indexOf('--tour');
  if (demoMode && tour >= 0 && tour + 1 < args.length) {
    unawaited(runTour(state, args[tour + 1]));
  }
}

class MimoXApp extends ConsumerWidget {
  const MimoXApp({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final s = ref.watch(settingsProvider);
    // F-SET-6: "system" means English unless the system language is Chinese.
    final lang = s.language == 'system'
        ? (WidgetsBinding.instance.platformDispatcher.locale.languageCode ==
                  'zh'
              ? 'zh'
              : 'en')
        : s.language;
    L10n.english = lang == 'en';
    return DynamicColorBuilder(
      builder: (light, dark) {
        // "动态取色" only swaps the accent; the rest of the palette stays MimoX.
        // Android only (Material You); desktop keeps the MimoX palette.
        final dynamic = s.dynamicColor && Platform.isAndroid;
        final accent = dynamic ? light?.primary : null;
        final palette = paletteById(s.palette);
        final earth = s.uiMode == UiMode.earth;
        return AnnotatedRegion<SystemUiOverlayStyle>(
          value: const SystemUiOverlayStyle(statusBarColor: Colors.transparent),
          child: MaterialApp(
            // A new key rebuilds every page in the new language.
            key: ValueKey(lang),
            title: 'MimoX',
            locale: Locale(lang),
            debugShowCheckedModeBanner: false,
            // Earth mode: every page in the globe's space colours (dark), so
            // the pages behind it match; standard and advanced follow the
            // chosen theme.
            themeMode: earth ? ThemeMode.dark : s.themeMode,
            theme: buildMimoTheme(
              Brightness.light,
              accent: accent,
              palette: palette,
            ),
            darkTheme: buildMimoTheme(
              Brightness.dark,
              accent: dynamic ? dark?.primary : null,
              palette: palette,
              space: earth,
            ),
            // Windows: MimoX's own title bar over the pages.
            // Small windows: the compact panel over every page.
            builder: (context, child) => RepaintBoundary(
              key: demoBoundary,
              child: DesktopFrame(
                child: CompactSwitch(child: child ?? const SizedBox.shrink()),
              ),
            ),
            navigatorKey: demoNavigator,
            home: const HomeShell(),
          ),
        );
      },
    );
  }
}
