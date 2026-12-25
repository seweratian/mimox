// The Android native features over a fake `mimox/app` platform, so
// they run on every desktop: the per-app page, the settings section, the
// tile guide per maker, light mode and the background UI sleep.

import 'dart:async';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart' show ambientMotionEnabled;
import 'package:mimox/platform/android_platform.dart';
import 'package:mimox/platform/open_link.dart';
import 'package:mimox/settings/android_settings.dart';
import 'package:mimox/platform/android_ui_host.dart';
import 'package:mimox/settings/android_vpn_page.dart' show looksChinese;
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/ui_prefs.dart';
import 'package:shared_preferences/shared_preferences.dart';

class _Platform implements AndroidPlatform {
  _Platform({
    this.vpn = const AndroidVpnPrefs(),
    this.brand = 'other',
    this.accent = true,
  });

  @override
  Stream<bool> powerSaveChanges = const Stream.empty();
  AndroidVpnPrefs vpn;
  CardMode card = CardMode.card;
  final String brand;
  final bool accent;
  final calls = <String>[];

  /// Holds back saves until it completes.
  Completer<void>? saving;
  final remembered = <String>[];
  var exits = 0;

  final apps = const [
    InstalledApp('com.tencent.mm', '微信'),
    InstalledApp('com.taobao.taobao', '淘宝'),
    InstalledApp('org.telegram.messenger', 'Telegram'),
    InstalledApp('com.google.android.youtube', 'YouTube'),
    InstalledApp('com.android.settings', 'Settings', system: true),
  ];

  @override
  Future<AndroidVpnPrefs> getVpnPrefs() async => vpn;
  @override
  Future<void> setVpnPrefs(AndroidVpnPrefs prefs) async {
    calls.add('setVpnPrefs');
    await saving?.future;
    vpn = prefs;
  }

  @override
  Future<List<InstalledApp>> listApps() async => [...apps];
  @override
  Future<Uint8List?> appIcon(String package) async => null;
  @override
  Future<TileInfo> tileInfo() async => TileInfo(brand: brand, sdk: 34);
  @override
  Future<String> requestTile() async {
    calls.add('requestTile');
    return 'added';
  }

  @override
  Future<String> requestNodeTile() async {
    calls.add('requestNodeTile');
    return 'manual';
  }

  @override
  Future<bool> openNotificationSettings() async {
    calls.add('openNotificationSettings');
    return true;
  }

  @override
  Future<bool> openAutostart() async {
    calls.add('openAutostart');
    return true;
  }

  @override
  Future<bool> openVpnSettings() async {
    calls.add('openVpnSettings');
    return true;
  }

  var pins = true;
  @override
  Future<bool> requestWidget() async {
    calls.add('requestWidget');
    return pins;
  }

  @override
  Future<bool> openShortcutPermission() async {
    calls.add('openShortcutPermission');
    return true;
  }

  @override
  Future<bool> openLink(String url) async {
    calls.add(url);
    return true;
  }

  @override
  Future<CardMode> getCardMode() async => card;
  @override
  Future<void> setCardMode(CardMode mode) async => card = mode;
  @override
  Future<void> rememberProfile(String profileId, String catalogEpoch) async =>
      remembered.add(profileId);
  @override
  Future<bool> exitUiKeepCore() async {
    exits++;
    return true;
  }

  @override
  Future<({Color light, Color dark})?> systemAccent() async => accent
      ? (light: const Color(0xFF3355AA), dark: const Color(0xFF99BBFF))
      : null;
}

/// The section never calls the daemon; a call is a test failure.
class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnsupportedError('${invocation.memberName}');
}

/// A daemon whose `hello` waits for [gate]; every call is counted and
/// refused the way an unreachable daemon is.
class _BlockingApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final gate = Completer<void>();
  var calls = 0;

  @override
  dynamic noSuchMethod(Invocation invocation) {
    calls++;
    if (invocation.memberName == #hello) {
      return gate.future.then<DaemonHello>(
        (_) => throw ApiException(0, 'Transport', 'down'),
      );
    }
    return Future<Never>.error(ApiException(0, 'Transport', 'down'));
  }
}

SessionSnapshot _serving() => SessionSnapshot.fromJson({
  'instanceId': 'i',
  'eventSeq': '1',
  'generation': '1',
  'catalogEpoch': '1',
  'status': 'Active',
  'active': {
    'deploymentId': 'd1',
    'planId': 'p1',
    'profileId': '42',
    'mixedPort': 43001,
  },
  'resources': {
    'core': {'observed': 'on', 'owner': 'mimox'},
    'systemProxy': {'observed': 'off', 'owner': 'none'},
  },
});

AppController _controller({bool serving = false, bool remote = false}) {
  final c = AppController(_Api(), remote: remote)
    ..settings = ManagedSettings({'mixedPort': 43001});
  if (serving) c.sessionSnapshot = _serving();
  return c;
}

Future<void> _pump(
  WidgetTester tester,
  AppController c,
  AndroidPlatform? platform, {
  UiPrefs? prefs,
}) async {
  tester.view.physicalSize = const Size(900, 3200);
  tester.view.devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light),
      home: Scaffold(
        body: SingleChildScrollView(
          child: AndroidSettingsSection(
            controller: c,
            prefs: prefs,
            platform: platform,
          ),
        ),
      ),
    ),
  );
  await tester.pumpAndSettle();
}

bool _switch(WidgetTester tester, String key) =>
    tester.widget<SwitchListTile>(find.byKey(Key(key))).value;

void main() {
  tearDown(() => ambientMotionEnabled.value = true);

  test('looksChinese goes by package name', () {
    expect(looksChinese('com.tencent.mm'), isTrue);
    expect(looksChinese('COM.TAOBAO.taobao'), isTrue);
    expect(looksChinese('org.telegram.messenger'), isFalse);
  });

  group('settings section', () {
    testWidgets('hidden off Android and for a router', (tester) async {
      final c = _controller();
      addTearDown(c.dispose);
      // Desktop: AndroidPlatform.current is null.
      expect(AndroidPlatform.current, isNull);
      await _pump(tester, c, null);
      expect(find.byKey(const Key('android-perapp')), findsNothing);

      final r = _controller(remote: true);
      addTearDown(r.dispose);
      await _pump(tester, r, _Platform());
      expect(find.byKey(const Key('android-perapp')), findsNothing);
    });

    testWidgets('reads and writes every VPN switch', (tester) async {
      final p = _Platform(
        vpn: const AndroidVpnPrefs(
          perAppMode: PerAppMode.bypass,
          packages: ['com.tencent.mm', 'com.taobao.taobao'],
          bypassLan: true,
        ),
      );
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p);

      expect(find.text(tr('黑名单：{0} 个应用不走代理', [2])), findsOneWidget);
      expect(_switch(tester, 'android-allow-bypass'), isFalse);
      expect(_switch(tester, 'android-bypass-lan'), isTrue);
      expect(_switch(tester, 'android-http-proxy'), isFalse);
      expect(_switch(tester, 'android-ipv6'), isTrue);
      expect(
        find.textContaining('127.0.0.1:43001', findRichText: true),
        findsOneWidget,
      );

      for (final k in [
        'android-allow-bypass',
        'android-bypass-lan',
        'android-http-proxy',
        'android-ipv6',
      ]) {
        await tester.tap(find.byKey(Key(k)));
        await tester.pumpAndSettle();
      }
      expect(p.vpn.allowBypass, isTrue);
      expect(p.vpn.bypassLan, isFalse);
      expect(p.vpn.appendHttpProxy, isTrue);
      expect(p.vpn.ipv6, isFalse);
      // The per-app choice is kept across the switches.
      expect(p.vpn.perAppMode, PerAppMode.bypass);
      expect(p.vpn.packages, hasLength(2));
      // Not serving: nothing to reconnect.
      expect(find.byType(SnackBarAction), findsNothing);

      await tester.tap(find.byKey(const Key('android-vpn-settings')));
      expect(p.calls, contains('openVpnSettings'));
    });

    testWidgets('the app list opens on the switches just flipped', (
      tester,
    ) async {
      final p = _Platform()..saving = Completer();
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      await tester.tap(find.byKey(const Key('android-bypass-lan')));
      await tester.tap(find.byKey(const Key('android-http-proxy')));
      await tester.tap(find.text(tr('分应用代理')));
      await tester.pump();
      p.saving!.complete();
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('perapp-save')));
      await tester.pumpAndSettle();
      expect((p.vpn.bypassLan, p.vpn.appendHttpProxy), (true, true));
    });

    testWidgets('switches flipped while one is being saved all stay', (
      tester,
    ) async {
      final p = _Platform()..saving = Completer();
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      await tester.tap(find.byKey(const Key('android-bypass-lan')));
      await tester.tap(find.byKey(const Key('android-http-proxy')));
      await tester.pump();
      p.saving!.complete();
      await tester.pumpAndSettle();
      expect((p.vpn.bypassLan, p.vpn.appendHttpProxy), (true, true));
    });

    testWidgets('switches flipped before leaving the page are all saved', (
      tester,
    ) async {
      final p = _Platform()..saving = Completer();
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      await tester.tap(find.byKey(const Key('android-bypass-lan')));
      await tester.tap(find.byKey(const Key('android-http-proxy')));
      await tester.pumpWidget(const SizedBox());
      p.saving!.complete();
      await tester.pumpAndSettle();
      expect((p.vpn.bypassLan, p.vpn.appendHttpProxy), (true, true));
    });

    testWidgets('a VPN change while serving offers a reconnect', (
      tester,
    ) async {
      final p = _Platform();
      final c = _controller(serving: true);
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      await tester.tap(find.byKey(const Key('android-bypass-lan')));
      await tester.pump();
      expect(find.text(tr('这个设置在下次连接时生效')), findsOneWidget);
      expect(find.widgetWithText(SnackBarAction, tr('重新连接')), findsOneWidget);
    });

    for (final (brand, step) in [
      ('xiaomi', '搜索 MimoX；找不到时，在「安卓小部件」里找'),
      ('oppo', '点「卡片」或「插件」；在「卡片」里要划到底部再点「插件」'),
      ('vivo', '点「组件」或「原子组件」'),
      ('huawei', '点「服务卡片」，划到底部，点「窗口小工具」或「经典小工具」'),
      ('other', '点「小部件」或「小组件」'),
    ]) {
      testWidgets('widget guide for $brand', (tester) async {
        final p = _Platform(brand: brand);
        final c = _controller();
        addTearDown(c.dispose);
        await _pump(tester, c, p);
        await tester.ensureVisible(find.byKey(const Key('android-widget')));
        await tester.tap(find.byKey(const Key('android-widget')));
        await tester.pumpAndSettle();
        expect(find.text(tr(step)), findsOneWidget);

        // A launcher that took the request may still have shown nothing.
        await tester.tap(find.byKey(const Key('widget-add')));
        await tester.pumpAndSettle();
        expect(find.textContaining('如果没有弹出确认框'), findsOneWidget);
        p.pins = false;
        await tester.tap(find.byKey(const Key('widget-add')));
        await tester.pumpAndSettle();
        expect(find.text(tr('这个桌面不支持直接添加，请按下面的步骤手动添加')), findsOneWidget);

        final permission = find.byKey(const Key('widget-permission'));
        final vendor = brand != 'other';
        expect(permission, vendor ? findsOne : findsNothing);
        if (vendor) await tester.tap(permission);
        expect(p.calls, [
          'requestWidget',
          'requestWidget',
          if (vendor) 'openShortcutPermission',
        ]);
      });
    }

    test('only web pages are opened', () async {
      final p = _Platform();
      AndroidPlatform.current = p;
      addTearDown(() => AndroidPlatform.current = null);
      expect(await openLink('https://panel.invalid/user'), isTrue);
      for (final bad in [
        'javascript:alert(1)',
        'file:///x',
        'intent://x',
        '',
      ]) {
        expect(await openLink(bad), isFalse, reason: bad);
      }
      expect(p.calls, ['https://panel.invalid/user']);
    });

    testWidgets('connecting at boot is a choice that needs no reconnect', (
      tester,
    ) async {
      final p = _Platform();
      final c = _controller(serving: true);
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      expect(_switch(tester, 'android-boot'), isFalse);
      expect(find.textContaining('允许 MimoX「自启动」'), findsOneWidget);
      await tester.ensureVisible(find.byKey(const Key('android-boot')));
      await tester.tap(find.byKey(const Key('android-boot')));
      await tester.pump();
      expect(p.vpn.startOnBoot, isTrue);
      expect(find.byType(SnackBarAction), findsNothing);
    });

    testWidgets('notification card mode', (tester) async {
      final p = _Platform();
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p);
      // The native card has the anti-fold entry.
      expect(find.byKey(const Key('android-notify-settings')), findsOne);
      await tester.tap(find.byKey(const Key('android-notify-settings')));
      expect(p.calls, contains('openNotificationSettings'));

      await tester.tap(find.text(tr('媒体卡片')));
      await tester.pumpAndSettle();
      expect(p.card, CardMode.media);
      expect(find.byKey(const Key('android-notify-settings')), findsNothing);
      await tester.tap(find.text(tr('普通通知')));
      await tester.pumpAndSettle();
      expect(p.card, CardMode.plain);
    });

    for (final (brand, step) in [
      ('xiaomi', '在下方「更多开关」里找到 MimoX，点它或拖到上方'),
      ('oppo', '从屏幕顶部下拉两次，展开控制中心'),
      ('vivo', '点右上角的编辑图标（部分版本在设置 → 控制中心 → 编辑开关）'),
      ('huawei', '找到 MimoX，拖到上方'),
      ('other', '下拉通知栏两次，展开快捷设置'),
    ]) {
      testWidgets('tile guide for $brand', (tester) async {
        final p = _Platform(brand: brand);
        final c = _controller();
        addTearDown(c.dispose);
        await _pump(tester, c, p);
        await tester.tap(find.byKey(const Key('android-tiles')));
        await tester.pumpAndSettle();
        expect(find.text(tr(step)), findsOneWidget);
        final vendor = brand != 'other';
        expect(find.text(tr('打开自启动设置')), vendor ? findsOne : findsNothing);
        expect(find.text(tr('打开应用设置')), vendor ? findsNothing : findsOne);

        await tester.tap(find.text(tr('添加开关磁贴')));
        await tester.pumpAndSettle();
        expect(find.text(tr('已添加到快捷开关')), findsOneWidget);
        await tester.tap(find.text(tr('添加切节点磁贴')));
        await tester.pumpAndSettle();
        expect(find.text(tr('系统没有弹出添加提示，请按下面的步骤手动添加')), findsOneWidget);

        await tester.tap(find.byKey(const Key('tile-autostart')));
        await tester.tap(find.byKey(const Key('tile-notify-settings')));
        expect(p.calls, [
          'requestTile',
          'requestNodeTile',
          'openAutostart',
          'openNotificationSettings',
        ]);
      });
    }

    testWidgets('light mode, background sleep and dynamic colour persist', (
      tester,
    ) async {
      SharedPreferences.setMockInitialValues({});
      final prefs = await UiPrefs.load();
      final p = _Platform();
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p, prefs: prefs);

      expect(_switch(tester, 'android-light-mode'), isFalse);
      expect(find.byKey(const Key('android-sleep-delay')), findsNothing);
      await tester.tap(find.byKey(const Key('android-light-mode')));
      await tester.tap(find.byKey(const Key('android-sleep')));
      await tester.pumpAndSettle();
      await tester.tap(find.text(tr('60 秒')));
      await tester.tap(find.byKey(const Key('android-dynamic-color')));
      await tester.pumpAndSettle();

      final again = await UiPrefs.load();
      expect(again.lightMode, isTrue);
      expect(again.backgroundSleep, isTrue);
      expect(again.backgroundSleepSeconds, 60);
      expect(again.dynamicColor, isTrue);
    });

    testWidgets('dynamic colour is off without a system accent', (
      tester,
    ) async {
      final p = _Platform(accent: false);
      final c = _controller();
      addTearDown(c.dispose);
      await _pump(tester, c, p, prefs: UiPrefs(dynamicColor: true));
      final s = tester.widget<SwitchListTile>(
        find.byKey(const Key('android-dynamic-color')),
      );
      expect(s.value, isFalse);
      expect(s.onChanged, isNull);
      expect(find.text(tr('需要 Android 12 及以上，当前使用所选配色')), findsOneWidget);
    });
  });

  group('per-app page', () {
    late String clipboard;

    setUp(() {
      clipboard = '';
      TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, (call) async {
            switch (call.method) {
              case 'Clipboard.setData':
                clipboard = (call.arguments as Map)['text'] as String;
              case 'Clipboard.getData':
                return {'text': clipboard};
            }
            return null;
          });
    });
    tearDown(
      () => TestDefaultBinaryMessengerBinding.instance.defaultBinaryMessenger
          .setMockMethodCallHandler(SystemChannels.platform, null),
    );

    Future<void> open(
      WidgetTester tester,
      AndroidPlatform p,
      AppController c,
    ) async {
      await _pump(tester, c, p);
      await tester.tap(find.byKey(const Key('android-perapp')));
      await tester.pumpAndSettle();
    }

    Future<void> menu(WidgetTester tester, String label) async {
      await tester.tap(find.byKey(const Key('perapp-menu')));
      await tester.pumpAndSettle();
      await tester.tap(find.text(tr(label)).last);
      await tester.pumpAndSettle();
    }

    Finder app(String pkg) => find.byKey(Key('app-$pkg'));
    bool on(WidgetTester tester, String pkg) =>
        tester.widget<CheckboxListTile>(app(pkg)).value ?? false;

    testWidgets('search, system apps, bulk choices and save', (tester) async {
      final p = _Platform();
      final c = _controller();
      addTearDown(c.dispose);
      await open(tester, p, c);

      // Every app: no list, no menu.
      expect(find.text(tr('所有应用都走代理（MimoX 自身除外）')), findsOneWidget);
      expect(find.byKey(const Key('perapp-menu')), findsNothing);
      await tester.tap(find.text(tr('黑名单')));
      await tester.pumpAndSettle();

      // System apps stay hidden until asked for.
      expect(app('com.android.settings'), findsNothing);
      await tester.tap(find.byKey(const Key('perapp-system')));
      await tester.pumpAndSettle();
      expect(app('com.android.settings'), findsOneWidget);
      await tester.tap(find.byKey(const Key('perapp-system')));
      await tester.pumpAndSettle();

      await menu(tester, '选中国内应用');
      expect(on(tester, 'com.tencent.mm'), isTrue);
      expect(on(tester, 'com.taobao.taobao'), isTrue);
      expect(on(tester, 'org.telegram.messenger'), isFalse);
      expect(find.text(tr('已选 {0} 个', [2])), findsOneWidget);

      // Search narrows what select all and invert touch.
      await tester.enterText(find.byKey(const Key('perapp-search')), 'tele');
      await tester.pumpAndSettle();
      expect(app('com.tencent.mm'), findsNothing);
      expect(app('org.telegram.messenger'), findsOneWidget);
      await menu(tester, '全选（当前列表）');
      expect(find.text(tr('已选 {0} 个', [3])), findsOneWidget);
      await menu(tester, '反选（当前列表）');
      expect(find.text(tr('已选 {0} 个', [2])), findsOneWidget);
      await tester.enterText(find.byKey(const Key('perapp-search')), '');
      await tester.pumpAndSettle();
      await menu(tester, '反选（当前列表）');
      // Only the two non-Chinese user apps are left.
      expect(on(tester, 'org.telegram.messenger'), isTrue);
      expect(on(tester, 'com.google.android.youtube'), isTrue);
      expect(on(tester, 'com.tencent.mm'), isFalse);

      await tester.tap(find.byKey(const Key('perapp-save')));
      await tester.pumpAndSettle();
      expect(p.vpn.perAppMode, PerAppMode.bypass);
      expect(p.vpn.packages, [
        'com.google.android.youtube',
        'org.telegram.messenger',
      ]);
      // Back in settings, which reads the saved choice.
      expect(find.text(tr('黑名单：{0} 个应用不走代理', [2])), findsOneWidget);
    });

    testWidgets('clipboard export and import', (tester) async {
      final p = _Platform(
        vpn: const AndroidVpnPrefs(
          perAppMode: PerAppMode.only,
          packages: ['org.telegram.messenger', 'com.tencent.mm'],
        ),
      );
      final c = _controller();
      addTearDown(c.dispose);
      await open(tester, p, c);

      await menu(tester, '导出到剪贴板');
      expect(clipboard, 'com.tencent.mm\norg.telegram.messenger');

      await menu(tester, '全部取消');
      expect(find.text(tr('已选 {0} 个', [0])), findsOneWidget);
      // An allow list needs one app.
      await tester.tap(find.byKey(const Key('perapp-save')));
      await tester.pumpAndSettle();
      expect(find.text(tr('白名单至少要选一个应用')), findsOneWidget);
      expect(p.calls, isNot(contains('setVpnPrefs')));

      // Unknown packages are dropped.
      clipboard = 'com.google.android.youtube, not.installed;com.tencent.mm';
      await menu(tester, '从剪贴板导入');
      expect(find.text(tr('从剪贴板导入了 {0} 个已安装的应用', [2])), findsOneWidget);
      expect(on(tester, 'com.google.android.youtube'), isTrue);
      expect(on(tester, 'com.tencent.mm'), isTrue);
    });

    testWidgets('saving while serving asks before reconnecting', (
      tester,
    ) async {
      final p = _Platform();
      final c = _controller(serving: true);
      addTearDown(c.dispose);
      await open(tester, p, c);
      await tester.tap(find.text(tr('白名单')));
      await tester.pumpAndSettle();
      await tester.tap(app('org.telegram.messenger'));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('perapp-save')));
      await tester.pumpAndSettle();
      expect(p.vpn.perAppMode, PerAppMode.only);
      expect(find.text(tr('分应用设置在下次连接时生效。现在重新连接会断开几秒。')), findsOneWidget);
      // Later: saved, no reconnect (the fake daemon would throw).
      await tester.tap(find.text(tr('取消')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('perapp-save')), findsNothing);
    });
  });

  group('UI host', () {
    test(
      'system battery saver follows broadcasts without changing manual choice',
      () async {
        final events = StreamController<bool>(sync: true);
        final prefs = UiPrefs();
        final host = AndroidUiHost(
          _Platform()..powerSaveChanges = events.stream,
          prefs,
        );
        events.add(true);
        expect(prefs.lightMode, isTrue);
        expect(ambientMotionEnabled.value, isFalse);
        events.add(false);
        expect(prefs.lightMode, isFalse);
        expect(ambientMotionEnabled.value, isTrue);
        prefs.lightMode = true;
        events.add(true);
        events.add(false);
        expect(prefs.lightMode, isTrue);
        host.dispose();
        expect(events.hasListener, isFalse);
        await events.close();
      },
    );
    testWidgets('light mode stops ambient motion', (tester) async {
      final prefs = UiPrefs();
      final host = AndroidUiHost(_Platform(), prefs);
      addTearDown(host.dispose);
      expect(ambientMotionEnabled.value, isTrue);
      prefs.lightMode = true;
      expect(ambientMotionEnabled.value, isFalse);
      prefs.lightMode = false;
      expect(ambientMotionEnabled.value, isTrue);
      host.onLifecycle(AppLifecycleState.paused);
      expect(ambientMotionEnabled.value, isFalse);
      host.onLifecycle(AppLifecycleState.resumed);
      expect(ambientMotionEnabled.value, isTrue);
    });

    testWidgets('remembers the profile and sleeps in the background', (
      tester,
    ) async {
      final p = _Platform();
      final prefs = UiPrefs(backgroundSleep: true, backgroundSleepSeconds: 15);
      final host = AndroidUiHost(p, prefs);
      addTearDown(host.dispose);
      final c = _controller(serving: true);
      addTearDown(c.dispose);
      host.controller = c;
      await tester.pump();
      expect(p.remembered, ['42']);

      // Back in front before the delay: no sleep.
      host.onLifecycle(AppLifecycleState.paused);
      expect(host.sleepPending, isTrue);
      await tester.pump(const Duration(seconds: 10));
      host.onLifecycle(AppLifecycleState.resumed);
      expect(host.sleepPending, isFalse);
      await tester.pump(const Duration(seconds: 10));
      expect(p.exits, 0);

      // The notification shade is not the background.
      host.onLifecycle(AppLifecycleState.inactive);
      expect(host.sleepPending, isFalse);

      host.onLifecycle(AppLifecycleState.hidden);
      expect(c.hasRefreshTimer, isFalse);
      await tester.pump(const Duration(seconds: 15));
      expect(p.exits, 1);
    });

    testWidgets('no sleep when off or not serving', (tester) async {
      final p = _Platform();
      final prefs = UiPrefs(backgroundSleepSeconds: 15);
      final host = AndroidUiHost(p, prefs);
      addTearDown(host.dispose);
      final c = _controller();
      addTearDown(c.dispose);
      host.controller = c;
      host.onLifecycle(AppLifecycleState.paused);
      expect(host.sleepPending, isFalse);
      prefs.backgroundSleep = true;
      // Still not serving.
      expect(host.sleepPending, isFalse);
      await tester.pump(const Duration(seconds: 30));
      expect(p.exits, 0);
      // A controller never started does not begin refreshing on resume.
      host.onLifecycle(AppLifecycleState.resumed);
      expect(c.hasRefreshTimer, isFalse);
    });
  });

  group('controller in the background', () {
    testWidgets('a start that ends while paused refreshes only on resume', (
      tester,
    ) async {
      final api = _BlockingApi();
      final c = AppController(api, refreshEvery: const Duration(seconds: 3));
      addTearDown(c.dispose);
      final started = c.start();
      c.setPaused(true);
      api.gate.complete();
      await started;
      expect(c.hasRefreshTimer, isFalse);
      final after = api.calls;
      await tester.pump(const Duration(seconds: 30));
      expect(api.calls, after);

      c.setPaused(false);
      expect(c.hasRefreshTimer, isTrue);
      await tester.pump();
      expect(api.calls, greaterThan(after));
      final resumed = api.calls;
      await tester.pump(const Duration(seconds: 3));
      expect(api.calls, greaterThan(resumed));
    });

    testWidgets('a start that ends after dispose leaves no timer', (
      tester,
    ) async {
      final api = _BlockingApi();
      final c = AppController(api, refreshEvery: const Duration(seconds: 3));
      final started = c.start();
      c.dispose();
      api.gate.complete();
      await started;
      expect(c.hasRefreshTimer, isFalse);
      final after = api.calls;
      await tester.pump(const Duration(seconds: 30));
      expect(api.calls, after);
      // Resuming a disposed controller does nothing either.
      c.setPaused(true);
      c.setPaused(false);
      expect(c.hasRefreshTimer, isFalse);
    });
  });
}
