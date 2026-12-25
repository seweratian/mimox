import 'package:mimox/ui/desktop_visibility.dart';

import 'dart:ui' show SemanticsAction, SemanticsActionEvent;

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/ui/widgets.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/session/ui_prefs.dart';
import 'package:mimox/settings/advanced_settings_page.dart';
import 'package:mimox/settings/dns_page.dart';
import 'package:mimox/settings/settings_page.dart';
import 'package:mimox/settings/tools_page.dart';
import 'package:mimox/settings/logs_page.dart';

class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final calls = <String>[];
  final settingsMap = <String, dynamic>{
    'delayConcurrency': 2,
    'delayTestUrl': 'https://example.org/',
    'delayTimeoutMs': 1250,
    'mixedPort': 7890,
    'advanced': <String, dynamic>{'unknown': 1},
  };
  int running = 0, peak = 0;
  bool retry = true, refuseDns = false;
  Object? lastDns;
  @override
  Future<int> delay(String name, {String url = '', int timeoutMs = 0}) async {
    running++;
    if (running > peak) peak = running;
    calls.add('$name $url $timeoutMs');
    await Future<void>.delayed(const Duration(milliseconds: 3));
    running--;
    if (retry) {
      retry = false;
      throw ApiException(429, 'ProbeBusy', '');
    }
    return 11;
  }

  @override
  Future<ManagedSettings> updateSettings(Map<String, Object?> patch) async {
    calls.add(patch.keys.join(','));
    if (patch.containsKey('dns')) lastDns = patch['dns'];
    if (refuseDns) throw ApiException(400, 'InvalidDNS', '');
    final advanced = settingsMap['advanced'] = <String, dynamic>{
      ...settingsMap['advanced'] as Map<String, dynamic>,
    };
    for (final MapEntry(:key, :value) in patch.entries) {
      if (!key.startsWith('advanced.')) {
        settingsMap[key] = value;
      } else if (value == null) {
        advanced.remove(key.substring(9));
      } else {
        advanced[key.substring(9)] = value;
      }
    }
    return ManagedSettings({...settingsMap});
  }

  @override
  Future<CompilePreview> preview(String id) async => CompilePreview.fromJson({
    'profileId': id,
    'catalogEpoch': '1',
    'planId': 'plan',
    'nodes': [
      {'name': 'opaque', 'id': '9007199254740993'},
    ],
  });
  @override
  Future<DnsSettings> dnsSettings() async {
    const system = {
      'proxy-server-nameserver': ['system'],
    };
    return DnsSettings.fromJson({
      'current': settingsMap['dns'] == null ? 'system' : '',
      'config': settingsMap['dns'] ?? system,
      'presets': [
        {'id': 'system', 'config': system},
        {
          'id': 'cnDoh',
          'config': {
            'proxy-server-nameserver': ['https://doh.pub/dns-query'],
          },
        },
      ],
    });
  }

  @override
  Future<String> dnsStatus({String? nodeId}) async {
    calls.add('dns $nodeId');
    return nodeId == null ? 'not_probed' : 'suspected_hijack';
  }

  @override
  Future<ProfileDetail> profileDetail(String id) async =>
      ProfileDetail.fromJson({
        'profile': {'id': id},
        'nodes': [
          {'id': '5', 'name': 'My node'},
          {'id': '6', 'name': 'IP node', 'ipFamily': 'v6'},
        ],
      });
  String firstLog = 'sample';
  @override
  Future<LogPage> logs(String after) async {
    calls.add('log $after');
    return LogPage.fromJson({
      'deploymentId': 'D',
      'next': after == '0' ? '1' : '2',
      'reset': after != '0',
      'entries': [
        {
          'level': 'info',
          'timeMs': '1',
          'message': after == '0' ? firstLog : 'replacement',
        },
      ],
    });
  }

  @override
  Future<String> rawConfig(String id, {bool redact = true}) async {
    calls.add('raw $redact');
    return redact ? 'hidden' : 'sensitive';
  }

  @override
  Future<ToolVersions> versions() async => ToolVersions.fromJson({
    'engines': {'mihomo': 'v1'},
    'installed': {'mihomo': 'unverified'},
  });
  @override
  Future<GeoStatus> geoStatus() async => GeoStatus.fromJson({
    'files': [
      {'name': 'GeoSite.dat', 'size': '0', 'modifiedMs': '0'},
    ],
  });
  @override
  Future<GeoStatus> updateGeo({String? name}) async {
    calls.add('update');
    return geoStatus();
  }

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

Widget app(Widget page) => MaterialApp(
  theme: buildMimoTheme(Brightness.light, palette: UiPrefs().palette),
  home: page,
);
SessionSnapshot snapshot() => SessionSnapshot.fromJson({
  'status': 'Active',
  'eventSeq': '0',
  'generation': '1',
  'catalogEpoch': '1',
  'active': {'profileId': '1', 'deploymentId': 'D', 'planId': 'plan'},
});
void main() {
  late _Api api;
  late AppController c;
  setUp(() {
    api = _Api();
    c = AppController(api)
      ..hello = DaemonHello.fromJson({
        'operations': [
          'settings.set',
          'node.location',
          'compile.preview',
          'session.logs',
          'dns_guard.status',
          'settings.dns',
          'session.delay',
          'system.versions',
          'geodata.status',
          'geodata.update',
        ],
      })
      ..settings = ManagedSettings(api.settingsMap)
      ..selectedProfileId = '1'
      ..profiles = [
        const Profile(id: '1', name: 'Sample', kind: 'subscription'),
      ];
  });
  tearDown(() => c.dispose());

  test('probe concurrency, busy retries and defaults', () async {
    await c.probes.testAll(['A', 'B', 'C', 'B', 'D']);
    expect(api.peak, 2);
    expect(api.calls, hasLength(5));
    expect(
      api.calls.every((s) => s.endsWith('https://example.org/ 1250')),
      isTrue,
    );
    expect(c.probes.delays.length, 4);
    expect(c.probes.testing, isEmpty);
  });
  testWidgets('advanced flag clears without dropping unrelated keys', (
    t,
  ) async {
    await t.pumpWidget(app(AdvancedSettingsPage(c)));
    await t.pumpAndSettle();
    final flag = find.text('统一延迟');
    await t.ensureVisible(flag);
    await t.pumpAndSettle();
    await t.tap(flag);
    await t.pumpAndSettle();
    expect(c.settings.advanced['unified-delay'], true);
    // Alone, so that a value another client changed meanwhile stays.
    expect(api.calls.last, 'advanced.unified-delay');
    await t.longPress(flag);
    await t.pumpAndSettle();
    expect(c.settings.advanced, {'unknown': 1});
  });
  testWidgets('a setting on the settings page is on no page under it', (
    t,
  ) async {
    t.view.physicalSize = const Size(1000, 8000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.reset);
    c.hello = DaemonHello.fromJson({
      'operations': [
        ...c.hello!.operations,
        'rule.list',
        'override.upsert',
        'session.ruleProviders',
      ],
    });
    Future<List<ListTile>> tiles(Widget page) async {
      await t.pumpWidget(app(Scaffold(body: page)));
      await t.pumpAndSettle();
      return t.widgetList<ListTile>(find.byType(ListTile)).toList();
    }

    Set<String> texts(Iterable<Widget?> widgets) => {
      for (final w in widgets)
        if (w is Text) ?w.data else if (w is SettingTitle) w.label,
    };

    final top = texts([
      for (final tile in await tiles(SettingsPage(c, showCloseToTray: false)))
        tile.title,
    ]);
    expect(
      top,
      containsAll(['混合端口', '允许局域网连接', 'IPv6', '域名嗅探', 'DNS', '自定义规则']),
    );
    for (final page in [AdvancedSettingsPage(c), DnsPage(c), ToolsPage(c)]) {
      final below = texts([
        for (final tile in await tiles(page)) ...[tile.title, tile.subtitle],
      ]);
      expect(below, isNotEmpty, reason: '$page');
      expect(below.intersection(top), isEmpty, reason: '$page');
    }
  });
  testWidgets('settings Xray nodes ignore are marked mihomo, and ? explains', (
    t,
  ) async {
    t.view.physicalSize = const Size(360, 8000);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.reset);
    await t.pumpWidget(app(AdvancedSettingsPage(c)));
    await t.pumpAndSettle();
    final titles = t.widgetList<SettingTitle>(find.byType(SettingTitle));
    expect(
      {
        for (final title in titles)
          if (title.mihomoOnly) title.label,
      },
      {
        'TCP 并发连接',
        '保活间隔（秒）',
        '保活空闲（秒）',
        '关闭 TCP 保活',
        '出口网卡',
        '节点域名 DNS',
        '内核日志级别',
      },
    );
    final before = {...c.settings.advanced};
    await t.tap(
      find.descendant(
        of: find.widgetWithText(SettingTitle, 'TCP 并发连接'),
        matching: find.byType(HelpButton),
      ),
    );
    await t.pumpAndSettle();
    expect(find.textContaining('用 Xray 内核连接的节点不受影响'), findsOneWidget);
    await t.tap(find.text('知道了'));
    await t.pumpAndSettle();
    expect(find.byType(AlertDialog), findsNothing);
    expect(c.settings.advanced, before, reason: 'only the row changes it');
  });
  testWidgets('a screen reader still switches a row that has a ?', (t) async {
    final semantics = t.ensureSemantics();
    var on = false;
    await t.pumpWidget(
      app(
        Scaffold(
          body: StatefulBuilder(
            builder: (context, set) => SwitchListTile(
              title: const SettingTitle('IPv6', help: 'why'),
              value: on,
              onChanged: (v) => set(() => on = v),
            ),
          ),
        ),
      ),
    );
    final node = t.getSemantics(find.byType(SwitchListTile));
    t.binding.performSemanticsAction(
      SemanticsActionEvent(
        type: SemanticsAction.tap,
        nodeId: node.id,
        viewId: t.view.viewId,
      ),
    );
    await t.pumpAndSettle();
    expect(on, isTrue);
    expect(find.byType(AlertDialog), findsNothing);
    semantics.dispose();
  });
  testWidgets('a list setting takes one entry per line', (t) async {
    await t.pumpWidget(app(AdvancedSettingsPage(c)));
    await t.pumpAndSettle();
    final servers = find.text('远程 DNS');
    await t.scrollUntilVisible(
      servers,
      300,
      scrollable: find.byType(Scrollable).first,
    );
    await t.pumpAndSettle();
    await t.tap(servers);
    await t.pumpAndSettle();
    await t.enterText(find.byType(TextField).last, '1.1.1.1\n8.8.8.8');
    await t.tap(find.text('保存'));
    await t.pumpAndSettle();
    expect(c.settings.advanced['dns.nameserver'], ['1.1.1.1', '8.8.8.8']);
  });
  testWidgets('DNS guard asks before probing, repair stays a draft', (t) async {
    await t.pumpWidget(app(DnsPage(c)));
    await t.pumpAndSettle();
    await t.tap(find.text('检测'));
    await t.pumpAndSettle();
    expect(find.text('IP node'), findsNothing);
    await t.tap(find.text('My node'));
    await t.pumpAndSettle();
    expect(api.calls, ['dns null']);
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();
    expect(api.calls.last, 'dns 5');
    await t.tap(find.text('仅替换节点解析为国内 DoH'));
    await t.pumpAndSettle();
    expect(api.calls, hasLength(2));
    await t.scrollUntilVisible(
      find.text('保存 DNS'),
      300,
      scrollable: find.byType(Scrollable).first,
    );
    await t.pumpAndSettle();
    await t.tap(find.text('保存 DNS'));
    await t.pumpAndSettle();
    expect(
      c.settings.dns!['proxy-server-nameserver'],
      contains('https://doh.pub/dns-query'),
    );
  });
  testWidgets('DNS presets come from the daemon, YAML goes to it', (t) async {
    bool chosen(String label) =>
        t.widget<ChoiceChip>(find.widgetWithText(ChoiceChip, label)).selected;
    await t.pumpWidget(app(DnsPage(c)));
    await t.pumpAndSettle();
    expect(find.byType(ChoiceChip), findsNWidgets(2));
    expect(chosen('跟随系统 / 路由器（默认）'), isTrue);
    await t.tap(find.text('国内防劫持 DoH'));
    await t.pumpAndSettle();
    expect(chosen('国内防劫持 DoH'), isTrue);
    expect(find.textContaining('doh.pub'), findsOneWidget);

    api.refuseDns = true;
    final text = find.byWidgetPredicate(
      (w) => w is TextField && w.maxLines == 15,
    );
    await t.enterText(text, 'enable: false');
    await t.pumpAndSettle();
    expect(chosen('国内防劫持 DoH'), isFalse);
    await t.ensureVisible(find.text('保存 DNS'));
    await t.pumpAndSettle();
    await t.tap(find.text('保存 DNS'));
    await t.pumpAndSettle();
    expect(api.lastDns, 'enable: false');
    expect(find.text('请检查 DNS 格式，必须为键值对且不能禁用 DNS'), findsWidgets);
    expect(find.text('enable: false'), findsOneWidget);
  });
  testWidgets('logs stop in tray and resume at the saved cursor', (t) async {
    addTearDown(() => desktopWindowHidden.value = false);
    c.sessionSnapshot = snapshot();
    await t.pumpWidget(app(LogsPage(c)));
    await t.pump();
    expect(api.calls, ['log 0']);
    desktopWindowHidden.value = true;
    await t.pump(const Duration(seconds: 10));
    expect(api.calls, ['log 0']);
    desktopWindowHidden.value = false;
    await t.pump(const Duration(seconds: 1));
    expect(api.calls, ['log 0', 'log 1']);
    await t.pumpWidget(const SizedBox.shrink());
  });

  testWidgets('logs pause and resume after the last cursor', (t) async {
    c.sessionSnapshot = snapshot();
    await t.pumpWidget(app(LogsPage(c)));
    await t.pump();
    expect(api.calls, ['log 0']);
    expect(find.textContaining('sample'), findsOneWidget);
    await t.tap(find.byTooltip('暂停'));
    await t.pump(const Duration(seconds: 2));
    expect(api.calls, hasLength(1));
    await t.tap(find.byTooltip('继续'));
    await t.pump(const Duration(seconds: 1));
    expect(api.calls.last, 'log 1');
    await t.pump();
    expect(find.textContaining('sample'), findsNothing);
    expect(find.textContaining('replacement'), findsOneWidget);
    await t.pumpWidget(const SizedBox.shrink());
  });
  testWidgets('a copied log hides what a 3.0.x router leaves in', (t) async {
    String? copied;
    t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async {
        if (call.method == 'Clipboard.setData') {
          copied = (call.arguments as Map)['text'] as String;
        }
        return null;
      },
    );
    addTearDown(
      () => t.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );
    const secret = 'c3ludGhldGljLXNlY3JldA==';
    api.firstLog = [
      'dial vmess://$secret failed',
      'dial ss://$secret#name failed',
      'dial ssr://$secret failed',
      'pwd=$secret',
      '"api-key": "$secret"',
      'presharedkey: $secret',
      'Cookie: a=1; sid=$secret',
      'dial example.com:443 timeout',
    ].join('\n');
    c.sessionSnapshot = snapshot();
    await t.pumpWidget(app(LogsPage(c)));
    await t.pump();
    await t.tap(find.byTooltip('复制（已脱敏）'));
    await t.pump();
    expect(copied, isNot(contains(secret)));
    expect(copied, contains('dial vmess://<redacted> failed'));
    expect(copied, contains('dial example.com:443 timeout'));
    await t.pumpWidget(const SizedBox.shrink());
  });
  testWidgets('raw config starts masked and remasks on demand', (t) async {
    await t.pumpWidget(app(RunningConfigPage(c)));
    await t.pumpAndSettle();
    expect(api.calls, ['raw true']);
    await t.tap(find.byTooltip('显示敏感字段'));
    await t.pumpAndSettle();
    expect(api.calls, hasLength(1));
    await t.tap(find.text('确定'));
    await t.pumpAndSettle();
    expect(api.calls.last, 'raw false');
    await t.tap(find.byTooltip('打码'));
    await t.pumpAndSettle();
    expect(api.calls.last, 'raw true');
    expect(find.text('sensitive'), findsNothing);
  });
  testWidgets('readonly remote sees status without admin controls', (t) async {
    final remote = AppController(api, remote: true)
      ..hello = DaemonHello.fromJson({
        'operations': ['geodata.status', 'system.versions'],
      });
    addTearDown(remote.dispose);
    await t.pumpWidget(app(ToolsPage(remote)));
    await t.pumpAndSettle();
    expect(find.text('GeoSite.dat'), findsOneWidget);
    expect(find.text('未核验'), findsOneWidget);
    for (final s in ['更新 GeoData', '日志', '诊断', '查看编译配置']) {
      expect(find.text(s), findsNothing);
    }
  });
}
