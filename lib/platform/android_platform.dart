// The Android app's native features over MethodChannel("mimox/app"):
// VPN options and the per-app list, the quick settings tiles, the
// notification card, boot connect, background UI sleep and the system
// accent colour. The `:core` process reads what is saved here when it next
// builds the VPN; connecting stays with the control plane.

import 'dart:io' show Platform;

import 'package:flutter/services.dart';

/// Which apps the VPN takes.
enum PerAppMode {
  /// Every app (MimoX itself always stays outside).
  all,

  /// The chosen apps go direct; every other app through the VPN.
  bypass,

  /// Only the chosen apps go through the VPN.
  only;

  static PerAppMode parse(Object? v) => values.asNameMap()[v] ?? PerAppMode.all;
}

/// The VPN options, as `:core` keeps them (`<filesDir>/v3/android-vpn.json`).
class AndroidVpnPrefs {
  const AndroidVpnPrefs({
    this.perAppMode = PerAppMode.all,
    this.packages = const [],
    this.allowBypass = false,
    this.bypassLan = false,
    this.appendHttpProxy = false,
    this.ipv6 = true,
    this.startOnBoot = false,
  });

  factory AndroidVpnPrefs.fromMap(Map<Object?, Object?> m) => AndroidVpnPrefs(
    perAppMode: PerAppMode.parse(m['perAppMode']),
    packages: [
      for (final p in (m['packages'] as List?) ?? const [])
        if (p is String) p,
    ],
    allowBypass: m['allowBypass'] == true,
    bypassLan: m['bypassLan'] == true,
    appendHttpProxy: m['appendHttpProxy'] == true,
    ipv6: m['ipv6'] != false,
    startOnBoot: m['startOnBoot'] == true,
  );

  final PerAppMode perAppMode;
  final List<String> packages;
  final bool allowBypass;
  final bool bypassLan;

  /// Adds the local mixed port as the VPN's HTTP proxy (Android 10+).
  final bool appendHttpProxy;

  /// IPv6 in the TUN; only when the profile's config enables it too.
  final bool ipv6;

  /// Connects the last profile once the phone has started.
  final bool startOnBoot;

  Map<String, Object> toMap() => {
    'perAppMode': perAppMode.name,
    'packages': packages,
    'allowBypass': allowBypass,
    'bypassLan': bypassLan,
    'appendHttpProxy': appendHttpProxy,
    'ipv6': ipv6,
    'startOnBoot': startOnBoot,
  };

  AndroidVpnPrefs copyWith({
    PerAppMode? perAppMode,
    List<String>? packages,
    bool? allowBypass,
    bool? bypassLan,
    bool? appendHttpProxy,
    bool? ipv6,
    bool? startOnBoot,
  }) => AndroidVpnPrefs(
    perAppMode: perAppMode ?? this.perAppMode,
    packages: packages ?? this.packages,
    allowBypass: allowBypass ?? this.allowBypass,
    bypassLan: bypassLan ?? this.bypassLan,
    appendHttpProxy: appendHttpProxy ?? this.appendHttpProxy,
    ipv6: ipv6 ?? this.ipv6,
    startOnBoot: startOnBoot ?? this.startOnBoot,
  );
}

class InstalledApp {
  const InstalledApp(this.package, this.label, {this.system = false});
  final String package;
  final String label;
  final bool system;
}

/// The quick settings tiles and the phone's maker, for the guide.
class TileInfo {
  const TileInfo({
    this.added = false,
    this.nodeAdded = false,
    this.brand = 'other',
    this.sdk = 0,
  });
  final bool added;
  final bool nodeAdded;

  /// xiaomi | oppo | vivo | huawei | samsung | other.
  final String brand;
  final int sdk;
}

/// The notification while connected: plain speed only, the native control
/// card, or the media player card.
enum CardMode {
  plain,
  card,
  media;

  static CardMode parse(Object? v) => values.asNameMap()[v] ?? CardMode.card;
}

/// What the Android settings and the per-app page need from the native
/// side. [current] is null off Android; widget tests put a fake there.
abstract interface class AndroidPlatform {
  static AndroidPlatform? current = Platform.isAndroid
      ? const MethodChannelAndroidPlatform()
      : null;

  Stream<bool> get powerSaveChanges;
  Future<AndroidVpnPrefs> getVpnPrefs();
  Future<void> setVpnPrefs(AndroidVpnPrefs prefs);
  Future<List<InstalledApp>> listApps();

  /// A small PNG of the app's icon; null when it has none or is busy.
  Future<Uint8List?> appIcon(String package);

  Future<TileInfo> tileInfo();

  /// added | already | declined | manual (the system did not ask).
  Future<String> requestTile();
  Future<String> requestNodeTile();
  Future<bool> openNotificationSettings();
  Future<bool> openAutostart();
  Future<bool> openVpnSettings();

  /// Asks to put the widget on the home screen; false when the launcher
  /// cannot be asked. True does not mean that it showed anything.
  Future<bool> requestWidget();

  /// Opens the page where home screen shortcuts are allowed.
  Future<bool> openShortcutPermission();

  /// Opens an http(s) [url] in the browser; false when nothing can.
  Future<bool> openLink(String url);
  Future<CardMode> getCardMode();
  Future<void> setCardMode(CardMode mode);

  /// Profile used by the quick settings tile and notification.
  Future<void> rememberProfile(String profileId, String catalogEpoch);

  /// Closes the UI process and leaves `:core` serving; false when refused.
  Future<bool> exitUiKeepCore();

  /// Material You accent colours (Android 12+); null before.
  Future<({Color light, Color dark})?> systemAccent();
}

class MethodChannelAndroidPlatform implements AndroidPlatform {
  const MethodChannelAndroidPlatform([
    this._channel = const MethodChannel('mimox/app'),
  ]);

  final MethodChannel _channel;

  @override
  Stream<bool> get powerSaveChanges =>
      const EventChannel('mimox/power-save')
          .receiveBroadcastStream()
          .cast<bool>();

  @override
  Future<AndroidVpnPrefs> getVpnPrefs() async => AndroidVpnPrefs.fromMap(
    await _channel.invokeMapMethod<Object?, Object?>('getVpnPrefs') ?? {},
  );

  @override
  Future<void> setVpnPrefs(AndroidVpnPrefs prefs) =>
      _channel.invokeMethod<void>('setVpnPrefs', prefs.toMap());

  @override
  Future<List<InstalledApp>> listApps() async => [
    for (final a
        in await _channel.invokeListMethod<Map<Object?, Object?>>('listApps') ??
            const <Map<Object?, Object?>>[])
      if (a['package'] case final String package)
        InstalledApp(
          package,
          a['label'] is String ? a['label'] as String : package,
          system: a['system'] == true,
        ),
  ];

  @override
  Future<Uint8List?> appIcon(String package) =>
      _channel.invokeMethod<Uint8List>('appIcon', {'package': package});

  @override
  Future<TileInfo> tileInfo() async {
    final m =
        await _channel.invokeMapMethod<Object?, Object?>('tileInfo') ?? {};
    return TileInfo(
      added: m['added'] == true,
      nodeAdded: m['nodeAdded'] == true,
      brand: m['brand'] is String ? m['brand'] as String : 'other',
      sdk: m['sdk'] is int ? m['sdk'] as int : 0,
    );
  }

  @override
  Future<String> requestTile() async =>
      await _channel.invokeMethod<String>('requestTile') ?? 'manual';

  @override
  Future<String> requestNodeTile() async =>
      await _channel.invokeMethod<String>('requestNodeTile') ?? 'manual';

  @override
  Future<bool> openNotificationSettings() => _bool('openNotificationSettings');

  @override
  Future<bool> openAutostart() => _bool('openAutostart');

  @override
  Future<bool> openVpnSettings() => _bool('vpnSettings');

  @override
  Future<bool> requestWidget() => _bool('requestWidget');

  @override
  Future<bool> openShortcutPermission() => _bool('openShortcutPermission');

  @override
  Future<bool> openLink(String url) async =>
      await _channel.invokeMethod<bool>('openLink', url) ?? false;

  @override
  Future<CardMode> getCardMode() async =>
      CardMode.parse(await _channel.invokeMethod<String>('getCardMode'));

  @override
  Future<void> setCardMode(CardMode mode) =>
      _channel.invokeMethod<void>('setCardMode', {'mode': mode.name});

  @override
  Future<void> rememberProfile(String profileId, String catalogEpoch) =>
      _channel.invokeMethod<void>('rememberProfile', {
        'profileId': profileId,
        'catalogEpoch': catalogEpoch,
      });

  @override
  Future<bool> exitUiKeepCore() => _bool('exitUiKeepCore');

  @override
  Future<({Color light, Color dark})?> systemAccent() async {
    final m = await _channel.invokeMapMethod<Object?, Object?>('systemAccent');
    return switch (m) {
      {'light': final int light, 'dark': final int dark} => (
        light: Color(light),
        dark: Color(dark),
      ),
      _ => null,
    };
  }

  Future<bool> _bool(String method) async =>
      await _channel.invokeMethod<bool>(method) == true;
}
