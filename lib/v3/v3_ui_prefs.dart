// Appearance preferences of the workbench: theme mode, palette, language,
// which home the overview shows, and on Android light mode, background UI
// sleep and the dynamic accent. Kept in SharedPreferences under the 1.0.x
// keys where 1.0.x had them, so an earlier choice carries over.

import 'dart:async';
import 'dart:convert';

import 'package:material_ui/material_ui.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../ui/palettes.dart';

/// The overview page: one card, the dashboard, or the globe.
enum V3HomeView {
  simple('standard'),
  pro('advanced'),
  earth('earth');

  const V3HomeView(this.stored);

  /// The 1.0.x value of `ui.mode`.
  final String stored;

  static V3HomeView parse(String? v) => switch (v) {
    'standard' => simple,
    'earth' || 'simple' => earth,
    _ => pro,
  };
}

class V3UiPrefs extends ChangeNotifier {
  /// In memory only, unless [persist] (see [load]).
  V3UiPrefs({
    this._themeMode = ThemeMode.system,
    String palette = 'aurora',
    V3HomeView homeView = V3HomeView.pro,
    String language = 'system',
    this._lightMode = false,
    this._backgroundSleep = false,
    int backgroundSleepSeconds = 30,
    this._dynamicColor = false,
    Iterable<String> closedWarnings = const [],
    this.persist = false,
  }) : _closedWarnings = {...closedWarnings},
       _language = const ['zh', 'en'].contains(language) ? language : 'system',
       _backgroundSleepSeconds = _sleepChoice(backgroundSleepSeconds),
       _palette = paletteById(palette).id,
       _homeView = homeView,
       _panelView = homeView == V3HomeView.earth ? V3HomeView.pro : homeView;

  static const themeKey = 'ui.theme';
  static const paletteKey = 'ui.palette';
  static const homeKey = 'ui.mode';
  static const languageKey = 'ui.lang';
  static const lightModeKey = 'ui.lightMode';
  static const backgroundSleepKey = 'android.lightweight';
  static const backgroundSleepSecondsKey = 'android.lightweightDelay';
  static const dynamicColorKey = 'ui.dynamicColor';
  static const closedWarningsKey = 'ui.closedWarnings';

  /// How long the UI waits in the background before it sleeps.
  static const backgroundSleepChoices = [15, 30, 60];

  static int _sleepChoice(int v) => backgroundSleepChoices.contains(v) ? v : 30;

  /// Reads the saved choices; every later change is saved. An unreadable
  /// store leaves the defaults.
  static Future<V3UiPrefs> load() async {
    try {
      final p = await SharedPreferences.getInstance();
      return V3UiPrefs(
        themeMode:
            ThemeMode.values.asNameMap()[p.getString(themeKey)] ??
            ThemeMode.system,
        palette: p.getString(paletteKey) ?? 'aurora',
        // A first run opens on the globe, as 1.0.x did.
        homeView: switch (p.getString(homeKey)) {
          null => V3HomeView.earth,
          final v => V3HomeView.parse(v),
        },
        language: p.getString(languageKey) ?? 'system',
        // A value of another type (an old build) reads as the default.
        lightMode: p.get(lightModeKey) == true,
        backgroundSleep: p.get(backgroundSleepKey) == true,
        backgroundSleepSeconds: switch (p.get(backgroundSleepSecondsKey)) {
          final int v => v,
          _ => 30,
        },
        dynamicColor: p.get(dynamicColorKey) == true,
        closedWarnings: switch (p.get(closedWarningsKey)) {
          final String v => _decodeList(v),
          _ => const [],
        },
        persist: true,
      );
    } on Object {
      // Unreadable is not a first run: the plain defaults.
      return V3UiPrefs(persist: true);
    }
  }

  static Iterable<String> _decodeList(String v) {
    try {
      return (jsonDecode(v) as List).whereType<String>();
    } on Object {
      return const [];
    }
  }

  final bool persist;
  ThemeMode _themeMode;
  String _palette;
  V3HomeView _homeView;
  V3HomeView _panelView;
  String _language;
  bool _lightMode;
  bool _backgroundSleep;
  int _backgroundSleepSeconds;
  bool _dynamicColor;

  ThemeMode get themeMode => _themeMode;
  Palette get palette => paletteById(_palette);
  V3HomeView get homeView => _homeView;

  /// The panel the globe's back button returns to: the last one shown.
  V3HomeView get panelView => _panelView;

  /// The globe's dark space colours on every page.
  bool get space => _homeView == V3HomeView.earth;

  /// `system`, `zh` or `en`.
  String get language => _language;

  /// English text for [locale], unless a language was chosen.
  bool englishFor(Locale locale) => switch (_language) {
    'zh' => false,
    'en' => true,
    _ => locale.languageCode != 'zh',
  };

  set themeMode(ThemeMode v) => _set(() => _themeMode = v, themeKey, v.name);

  set palette(Palette v) => _set(() => _palette = v.id, paletteKey, v.id);

  set homeView(V3HomeView v) => _set(
    () {
      _homeView = v;
      if (v != V3HomeView.earth) _panelView = v;
    },
    homeKey,
    v.stored,
  );

  set language(String v) => _set(() => _language = v, languageKey, v);

  /// Light mode: no endless ambient motion (the globe's drift, the orb's
  /// breathing glow); everything is still drawn.
  bool _systemPowerSave = false;
  bool get systemPowerSave => _systemPowerSave;
  set systemPowerSave(bool value) {
    if (_systemPowerSave == value) return;
    _systemPowerSave = value;
    notifyListeners();
  }

  bool get lightMode => _lightMode || _systemPowerSave;
  set lightMode(bool v) => _set(() => _lightMode = v, lightModeKey, v);

  /// Android: while connected, the UI process closes after
  /// [backgroundSleepSeconds] in the background; `:core` keeps serving.
  bool get backgroundSleep => _backgroundSleep;
  set backgroundSleep(bool v) =>
      _set(() => _backgroundSleep = v, backgroundSleepKey, v);

  int get backgroundSleepSeconds => _backgroundSleepSeconds;
  set backgroundSleepSeconds(int v) => _set(
    () => _backgroundSleepSeconds = _sleepChoice(v),
    backgroundSleepSecondsKey,
    _sleepChoice(v),
  );

  /// Android 12+: the accent follows the wallpaper (Material You).
  bool get dynamicColor => _dynamicColor;
  set dynamicColor(bool v) => _set(() => _dynamicColor = v, dynamicColorKey, v);

  final Set<String> _closedWarnings;

  /// Whether the user closed the warning [key] names.
  bool warningClosed(String key) => _closedWarnings.contains(key);

  /// Remembers closed warnings, the last 200 of them.
  void closeWarnings(Iterable<String> keys) {
    _closedWarnings.addAll(keys);
    while (_closedWarnings.length > 200) {
      _closedWarnings.remove(_closedWarnings.first);
    }
    _set(() {}, closedWarningsKey, jsonEncode([..._closedWarnings]));
  }

  void _set(void Function() apply, String key, Object value) {
    apply();
    notifyListeners();
    if (persist) unawaited(_save(key, value));
  }

  static Future<void> _save(String key, Object value) async {
    try {
      final p = await SharedPreferences.getInstance();
      switch (value) {
        case bool b:
          await p.setBool(key, b);
        case int i:
          await p.setInt(key, i);
        default:
          await p.setString(key, '$value');
      }
    } on Object {
      // Only a preference: the choice still applies for this run.
    }
  }
}
