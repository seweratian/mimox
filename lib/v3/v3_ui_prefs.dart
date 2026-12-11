// Appearance preferences of the workbench: theme mode, palette and which
// home the overview shows. Kept in SharedPreferences under the 1.0.x keys,
// so an earlier choice carries over.

import 'dart:async';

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
    this.persist = false,
  }) : _palette = paletteById(palette).id,
       _homeView = homeView,
       _panelView = homeView == V3HomeView.earth ? V3HomeView.pro : homeView;

  static const themeKey = 'ui.theme';
  static const paletteKey = 'ui.palette';
  static const homeKey = 'ui.mode';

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
        homeView: V3HomeView.parse(p.getString(homeKey)),
        persist: true,
      );
    } on Object {
      return V3UiPrefs(persist: true);
    }
  }

  final bool persist;
  ThemeMode _themeMode;
  String _palette;
  V3HomeView _homeView;
  V3HomeView _panelView;

  ThemeMode get themeMode => _themeMode;
  Palette get palette => paletteById(_palette);
  V3HomeView get homeView => _homeView;

  /// The panel the globe's back button returns to: the last one shown.
  V3HomeView get panelView => _panelView;

  /// The globe's dark space colours on every page.
  bool get space => _homeView == V3HomeView.earth;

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

  void _set(void Function() apply, String key, String value) {
    apply();
    notifyListeners();
    if (persist) unawaited(_save(key, value));
  }

  static Future<void> _save(String key, String value) async {
    try {
      final p = await SharedPreferences.getInstance();
      await p.setString(key, value);
    } on Object {
      // Only a preference: the choice still applies for this run.
    }
  }
}
