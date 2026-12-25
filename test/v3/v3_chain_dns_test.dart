// Chain DNS in the app (chain DNS design §5, D15): the editor's setting
// is read from the userPatch only, carried through every save, written
// explicitly for a new chain and when switched off; its upstreams are
// checked as catalog.CheckChainDNS checks them; the node page shows it and
// the compile preview lists what the compiler did with every domain.

import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/v3/v3_chain_dns_preview.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_node_builder_page.dart';
import 'package:mimox/v3/v3_node_detail_page.dart';
import 'package:mimox/v3/v3_node_draft.dart';

const _wg = <String, Object?>{
  'name': 'Landing',
  'type': 'wireguard',
  'server': 'land.example.invalid',
  'port': 51820,
  'private-key': 'eCtXsJZ27+4PbhDkHnB923tkUn2Gj59wZw5wFA75MnU=',
  'public-key': 'Cr8hWlKvtDt7nrvf+f0brNQQzabAqrjfBvas9pmowjo=',
  'ip': '10.0.0.2',
  'allowed-ips': ['0.0.0.0/0'],
  'udp': true,
};

V3NodeDetail _detail({
  Map<String, Object?> spec = _wg,
  Map<String, Object?>? patch,
  String source = 'subscription',
}) => V3NodeDetail.fromJson({
  'id': '1',
  'ownerProfileId': '42',
  'name': 'Landing',
  'type': 'wireguard',
  'source': source,
  'engine': 'mihomo',
  'mihomoSpec': spec,
  'userPatch': ?patch,
  'usableEngines': ['mihomo'],
});

class _Api implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  _Api(this.detail);

  V3NodeDetail detail;
  final patches = <Map<String, Object?>?>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'version': 'v1',
    'operations': ['node.detail', 'node.update', 'session.inspect'],
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': 'Idle',
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {'requested': false, 'observed': 'off'},
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  @override
  Future<List<V3Profile>> profiles() async => const [];

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<V3NodeDetail> nodeDetail(String nodeId) async => detail;

  @override
  Future<void> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    bool? favorite,
    bool? hidden,
    ({Map<String, Object?>? value})? userPatch,
    String? engine,
    bool? needsReview,
  }) async {
    if (userPatch == null) return;
    patches.add(userPatch.value);
    detail = _detail(
      spec: detail.mihomoSpec!.cast<String, Object?>(),
      patch: userPatch.value,
      source: detail.node.source,
    );
  }

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<V3Controller> _controller(_Api api) async {
  final c = V3Controller(api, refreshEvery: const Duration(hours: 1));
  addTearDown(c.dispose);
  await c.start();
  return c;
}

/// Opens [page] over an empty one, as the app pushes it, in a new app.
Future<void> _pump(WidgetTester tester, Widget page) async {
  tester.view
    ..physicalSize = const Size(1000, 3000)
    ..devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final navigator = GlobalKey<NavigatorState>();
  await tester.pumpWidget(
    MaterialApp(
      key: UniqueKey(),
      navigatorKey: navigator,
      theme: buildMimoTheme(Brightness.light),
      home: const Scaffold(),
    ),
  );
  navigator.currentState!.push(MaterialPageRoute<bool>(builder: (_) => page));
  await tester.pumpAndSettle();
}

bool _switchOn(WidgetTester tester) => tester
    .widget<SwitchListTile>(find.byKey(const Key('v3-node-switch-chain-dns')))
    .value;

void main() {
  group('the setting in the editor', () {
    const front = {
      'x-front-proxy': {'type': 'socks5', 'server': 'f.invalid', 'port': 1},
    };

    test('a subscription chain without a setting reads off and saves '
        'nothing', () {
      final edit = V3NodeEdit(_detail(spec: {..._wg, ...front}));
      expect(edit.draft.hasFrontProxy, isTrue);
      expect(edit.draft.chainDns, isNull);
      expect(edit.patch(), isNull);
      edit.draft
        ..server = 'land2.example.invalid'
        ..normalize();
      expect(edit.patch(), {'server': 'land2.example.invalid'});
    });

    test('a copy in the upstream spec is ignored and never cleared', () {
      final edit = V3NodeEdit(
        _detail(
          spec: {
            ..._wg,
            'dialer-proxy': 'HK',
            chainDnsKey: {'enabled': true},
          },
        ),
      );
      expect(edit.draft.chainDns, isNull);
      edit.draft
        ..port = '51821'
        ..normalize();
      expect(edit.patch(), {'port': 51821});
    });

    test('an unrelated edit carries the setting, false included', () {
      final setting = {
        'enabled': false,
        'nameservers': [
          {'url': 'https://203.0.113.7/dns-query', 'tls-name': 'doh.test'},
        ],
      };
      final edit = V3NodeEdit(
        _detail(patch: {'dialer-proxy': 'HK', chainDnsKey: setting}),
      );
      expect(edit.draft.chainDns, isFalse);
      expect(edit.draft.chainDnsUpstreams!.single.tlsName, 'doh.test');
      edit.draft
        ..server = 'land2.example.invalid'
        ..normalize();
      expect(edit.patch(), {
        'server': 'land2.example.invalid',
        'dialer-proxy': 'HK',
        chainDnsKey: setting,
      });
    });

    test('switching off stores false; switching on and editing upstreams '
        'writes the whole setting', () {
      final edit = V3NodeEdit(
        _detail(
          patch: {
            'dialer-proxy': 'HK',
            chainDnsKey: {'enabled': true},
          },
        ),
      );
      edit.draft.chainDns = false;
      expect(edit.patch(), {
        'dialer-proxy': 'HK',
        chainDnsKey: {'enabled': false},
      });

      edit.draft.chainDns = true;
      edit.draft.ownChainDnsUpstreams()
        ..removeAt(1)
        ..add(ChainDnsUpstream('https://[2606:4700::1111]:443/dns-query'));
      edit.draft.ownChainDnsUpstreams().first.tlsName = 'one.one.one.one';
      expect(edit.draft.problems, isEmpty);
      expect(edit.patch()![chainDnsKey], {
        'enabled': true,
        'nameservers': [
          {'url': 'https://1.1.1.1/dns-query', 'tls-name': 'one.one.one.one'},
          {'url': 'https://[2606:4700::1111]:443/dns-query'},
        ],
      });

      edit.draft.chainDnsUpstreams = null;
      expect(edit.patch()![chainDnsKey], {'enabled': true});
    });

    test('editing the upstreams of a node without a setting makes one, '
        'off', () {
      final edit = V3NodeEdit(_detail(spec: {..._wg, 'dialer-proxy': 'HK'}));
      edit.draft.ownChainDnsUpstreams().removeLast();
      expect(edit.patch(), {
        chainDnsKey: {
          'enabled': false,
          'nameservers': [
            {'url': 'https://1.1.1.1/dns-query'},
          ],
        },
      });
    });

    test('a chain the user makes is on and says so', () {
      final edit = V3NodeEdit(_detail());
      edit.draft
        ..dialerProxy = 'HK'
        ..normalize();
      expect(edit.patch(), {
        'dialer-proxy': 'HK',
        chainDnsKey: {'enabled': true},
      });

      final created = V3NodeDraft()
        ..proto = NodeProto.wireguard
        ..dialerProxy = 'HK'
        ..normalize();
      expect(created.toSpec()[chainDnsKey], {'enabled': true});
      expect(V3NodeDraft().toSpec().containsKey(chainDnsKey), isFalse);
    });

    test('a switched-off new chain stays off', () {
      final d = V3NodeDraft()
        ..dialerProxy = 'HK'
        ..normalize()
        ..chainDns = false
        ..dialerProxy = 'HK2'
        ..normalize();
      expect(d.toSpec()[chainDnsKey], {'enabled': false});
    });
  });

  group('upstream checks follow catalog.CheckChainDNS', () {
    String? problem(String url, [String tlsName = '']) {
      final d = V3NodeDraft()
        ..chainDnsUpstreams = [ChainDnsUpstream(url, tlsName)];
      return d.problems
          .where((p) => p.contains(tr('DoH 上游 {0}', [1])))
          .firstOrNull;
    }

    test('good upstreams pass', () {
      for (final (url, name) in [
        ('https://1.1.1.1/dns-query', ''),
        ('https://8.8.8.8:8443/resolve', ''),
        ('https://[2001:db8::1]/dns-query', ''),
        ('HTTPS://203.0.113.7/q', 'doh.example.net'),
      ]) {
        expect(problem(url, name), isNull, reason: url);
      }
    });

    test('bad upstreams are refused', () {
      for (final (url, name) in [
        ('http://1.1.1.1/dns-query', ''),
        ('https://dns.google/dns-query', ''),
        ('https://1.1.1.1', ''),
        ('https://1.1.1.1/', ''),
        ('https://1.1.1.1/dns-query?x=1', ''),
        ('https://1.1.1.1/dns-query#HK', ''),
        ('https://u@1.1.1.1/dns-query', ''),
        ('https://1.1.1.1:0/dns-query', ''),
        ('https://1.1.1.1:70000/dns-query', ''),
        ('https://1.1.1.1:/dns-query', ''),
        ('https://2001:db8::1/dns-query', ''),
        ('https://[fe80::1%eth0]/dns-query', ''),
        ('https://01.1.1.1/dns-query', ''),
        ('https://1.1.1.1/dns-query', '1.1.1.1'),
        ('https://1.1.1.1/dns-query', '*.example.net'),
        ('https://1.1.1.1/dns-query', 'example.123'),
        ('https://1.1.1.1/dns-query', 'bad_name.example'),
      ]) {
        expect(problem(url, name), isNotNull, reason: '$url $name');
      }
    });

    test('one to four upstreams', () {
      final d = V3NodeDraft()..chainDnsUpstreams = [];
      expect(d.problems, contains(tr('落地域名解析需要 1 到 4 个 DoH 上游')));
      d.chainDnsUpstreams = [
        for (var i = 1; i <= 5; i++) ChainDnsUpstream('https://1.1.1.$i/q'),
      ];
      expect(d.problems, contains(tr('落地域名解析需要 1 到 4 个 DoH 上游')));
    });
  });

  group('the editor page', () {
    testWidgets('a subscription node whose spec has x-front-proxy shows the '
        'section, switched off; turning it on saves it', (tester) async {
      final api = _Api(
        _detail(
          spec: {
            ..._wg,
            'x-front-proxy': {
              'type': 'socks5',
              'server': 'f.invalid',
              'port': 1,
            },
          },
        ),
      );
      final c = await _controller(api);
      await _pump(tester, V3NodeBuilderPage(c, editing: api.detail));

      expect(find.text(tr('落地域名解析')), findsOneWidget);
      expect(_switchOn(tester), isFalse);
      expect(find.text(tr('未开启')), findsOneWidget);
      // The defaults are shown, not written.
      String url(int i) => tester
          .widget<TextFormField>(
            find.byKey(ValueKey('v3-node-field-chain-dns-url-$i-wireguard-0')),
          )
          .initialValue!;
      expect([url(0), url(1)], chainDnsDefaults);
      expect(
        find.text(tr('这条设置按域名生效：其他节点如果用同一个服务器域名，也会经这个前置解析。')),
        findsOneWidget,
      );

      await tester.tap(find.byKey(const Key('v3-node-switch-chain-dns')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-node-save')));
      await tester.pumpAndSettle();
      expect(api.patches.single, {
        chainDnsKey: {'enabled': true},
      });
    });

    testWidgets('a node with no chain has no section', (tester) async {
      final api = _Api(_detail());
      final c = await _controller(api);
      await _pump(tester, V3NodeBuilderPage(c, editing: api.detail));
      expect(find.text(tr('落地域名解析')), findsNothing);
    });

    testWidgets('an upstream spec with enabled:true and no patch shows off; '
        'saved and reopened it stays off', (tester) async {
      final api = _Api(
        _detail(
          spec: {
            ..._wg,
            'dialer-proxy': 'HK',
            chainDnsKey: {'enabled': true},
          },
        ),
      );
      final c = await _controller(api);
      await _pump(tester, V3NodeBuilderPage(c, editing: api.detail));
      expect(_switchOn(tester), isFalse);

      await tester.enterText(
        find.byKey(const ValueKey('v3-node-field-port-wireguard-0')),
        '51821',
      );
      await tester.tap(find.byKey(const Key('v3-node-save')));
      await tester.pumpAndSettle();
      expect(api.patches.single, {'port': 51821});

      await _pump(tester, V3NodeBuilderPage(c, editing: api.detail));
      expect(_switchOn(tester), isFalse);
    });

    testWidgets('upstreams are added, checked and removed in the form', (
      tester,
    ) async {
      final api = _Api(
        _detail(
          patch: {
            'dialer-proxy': 'HK',
            chainDnsKey: {'enabled': true},
          },
        ),
      );
      final c = await _controller(api);
      await _pump(tester, V3NodeBuilderPage(c, editing: api.detail));
      expect(_switchOn(tester), isTrue);

      await tester.tap(find.byKey(const Key('v3-node-chain-dns-add')));
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey('v3-node-field-chain-dns-url-2-wireguard-1')),
        'https://dns.example/dns-query',
      );
      await tester.tap(find.byKey(const Key('v3-node-save')));
      await tester.pumpAndSettle();
      expect(api.patches, isEmpty);
      expect(
        find.text(tr('DoH 上游 {0}：主机要写 IPv4 或 [IPv6] 地址，不能写域名', [3])),
        findsWidgets,
      );

      await tester.tap(find.byKey(const Key('v3-node-chain-dns-remove-2')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('v3-node-save')));
      await tester.pumpAndSettle();
      expect(api.patches.single, {
        'dialer-proxy': 'HK',
        chainDnsKey: {
          'enabled': true,
          'nameservers': [
            {'url': 'https://1.1.1.1/dns-query'},
            {'url': 'https://8.8.8.8/dns-query'},
          ],
        },
      });
    });
  });

  group('the node page', () {
    testWidgets('shows the setting from the userPatch only', (tester) async {
      final api = _Api(
        _detail(
          spec: {
            ..._wg,
            'dialer-proxy': 'HK',
            chainDnsKey: {'enabled': true},
          },
        ),
      );
      final c = await _controller(api);
      await _pump(tester, V3NodeDetailPage(c, '1'));
      expect(find.text(tr('经前置代理解析落地域名：关')), findsOneWidget);
      expect(
        find.text(tr('默认上游：{0}', [chainDnsDefaults.join(tr('、'))])),
        findsOneWidget,
      );

      api.detail = _detail(
        patch: {
          'dialer-proxy': 'HK',
          chainDnsKey: {
            'enabled': true,
            'nameservers': [
              {'url': 'https://203.0.113.7/dns-query', 'tls-name': 'doh.test'},
            ],
          },
        },
      );
      await _pump(tester, V3NodeDetailPage(c, '1'));
      expect(find.text(tr('经前置代理解析落地域名：开')), findsOneWidget);
      expect(
        find.text(
          tr('{0}（证书名称 {1}）', ['https://203.0.113.7/dns-query', 'doh.test']),
        ),
        findsOneWidget,
      );
    });

    testWidgets('a node with no chain and no setting has no section', (
      tester,
    ) async {
      final c = await _controller(_Api(_detail()));
      await _pump(tester, V3NodeDetailPage(c, '1'));
      expect(find.byKey(const Key('v3-node-chain-dns')), findsNothing);
    });
  });

  group('the compile preview', () {
    final preview = V3Preview.fromJson({
      'profileId': '42',
      'catalogEpoch': '1',
      'planId': 'p',
      'chainDns': [
        {
          'domain': 'land.example',
          'front': 'HK',
          'nameservers': ['https://1.1.1.1/dns-query#HK'],
          'nodes': ['Landing'],
          'affected': ['Other'],
          'providers': ['airport'],
          'notes': ['影响范围可能还包括代理集合「airport」里的节点，无法静态列出'],
          'status': 'generated',
          'reason': '',
        },
        {
          'domain': 'shared.example',
          'front': '',
          'nameservers': [],
          'nodes': ['A', 'B'],
          'affected': [],
          'providers': [],
          'notes': [],
          'status': 'conflict',
          'reason': '同一域名的前置或上游不同：节点 A：前置 HK；节点 B：前置 JP',
        },
        {
          'domain': 'loop.example',
          'front': 'G',
          'nameservers': ['https://1.1.1.1/dns-query#G'],
          'nodes': ['C'],
          'status': 'cycle',
          'reason': '前置闭包里有节点要解析 loop.example',
        },
        {
          'domain': 'old.example',
          'front': 'HK',
          'nodes': ['D'],
          'status': 'covered',
          'reason': '已有策略覆盖该域名，保留不动：+.old.example',
        },
        {
          'front': 'HK',
          'nodes': ['IP-Only'],
          'status': 'no_domains',
          'reason': '落地地址都是 IP，无需解析',
        },
      ],
    });

    test('names every compiler status', () {
      for (final status in [
        'generated',
        'no_domains',
        'invalid',
        'covered',
        'conflict',
        'cycle',
        'front_unlisted',
        'unanalyzable',
        'dns_disabled',
        'no_proxy_server_nameserver',
        'opaque_policy',
        'front_not_proxy',
      ]) {
        expect(chainDnsStatusLabel(status), isNot(status), reason: status);
      }
    });

    test('reads every entry', () {
      expect(preview.chainDns, hasLength(5));
      final first = preview.chainDns.first;
      expect(first.domain, 'land.example');
      expect(first.affected, ['Other']);
      expect(first.providers, ['airport']);
      expect(preview.chainDns.last.domain, isEmpty);
      expect(
        V3Preview.fromJson({
          'profileId': '42',
          'catalogEpoch': '1',
          'planId': 'p',
        }).chainDns,
        isEmpty,
      );
    });

    testWidgets('shows status, front, upstreams, nodes, reach and reasons', (
      tester,
    ) async {
      await _pump(tester, Scaffold(body: V3ChainDnsPreview(preview.chainDns)));
      for (final text in [
        'land.example',
        tr('已生成'),
        tr('前置：{0}', ['HK']),
        tr('上游：{0}', ['https://1.1.1.1/dns-query#HK']),
        tr('开启的节点：{0}', ['Landing']),
        tr('也受影响的其他节点：{0}', ['Other']),
        tr('无法列出的代理集合：{0}', ['airport']),
        '影响范围可能还包括代理集合「airport」里的节点，无法静态列出',
        tr('冲突'),
        '同一域名的前置或上游不同：节点 A：前置 HK；节点 B：前置 JP',
        tr('开启的节点：{0}', ['A${tr('、')}B']),
        tr('死锁或成环'),
        tr('已有策略覆盖'),
        '已有策略覆盖该域名，保留不动：+.old.example',
        tr('节点 {0}', ['IP-Only']),
        tr('无需解析'),
        '落地地址都是 IP，无需解析',
      ]) {
        expect(find.text(text), findsWidgets, reason: text);
      }
    });
  });
}
