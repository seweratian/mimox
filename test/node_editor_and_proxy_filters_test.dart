// The own-node builder, the node detail page (parameters as a
// userPatch, front proxy, engine, review, export, delete), the review after
// a subscription update, the proxies page's sort and filter, and the
// permissions that hide all of it from a lesser remote role, over a fake
// daemon.

import 'dart:convert';

import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/l10n/l10n.dart';
import 'package:mimox/ui/theme.dart';
import 'package:mimox/app.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/nodes/node_builder_page.dart';
import 'package:mimox/nodes/node_detail_page.dart';
import 'package:mimox/nodes/node_draft.dart';
import 'package:mimox/nodes/patch_review.dart';
import 'package:mimox/session/ui_prefs.dart';
import 'package:shared_preferences/shared_preferences.dart';

const _sub = '42';
const _lib = '900';

const _pem = '-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----';

const _allOps = [
  'profile.import',
  'profile.refresh',
  'node.update',
  'node.detail',
  'node.archive',
  'node.delete',
  'node.export',
  'library.ensure',
  'library.import',
  'library.pick',
  'library.unpick',
  'library.reorder',
  'library.node',
];

/// A daemon with one subscription (1 Tokyo, 2 Osaka) and the library with
/// own nodes 7 (Home VPS) and 9 (an .ovpn imported without credentials).
class _Api implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  _Api({this.operations = _allOps});

  final List<String> operations;
  final calls = <String>[];
  final updates = <Map<String, Object?>>[];
  final created = <(Map<String, Object?>, String?, bool)>[];

  final review = <String>{'9'};
  final engines = <String, String>{'1': 'auto', '2': 'mihomo', '7': 'mihomo'};
  final patches = <String, Map<String, Object?>?>{};
  final own = ['7', '9'];
  final remarks = <String, String>{};
  var reviewOnRefresh = <String>[];
  String? failProfileDetail;
  var active = false;

  /// Thrown by the next create, delete or export.
  ApiException? createError, deleteError, exportError;

  static const _names = {
    '1': 'Tokyo',
    '2': 'Osaka',
    '7': 'Home VPS',
    '9': 'Office',
  };
  static const _types = {
    '1': 'vless',
    '2': 'trojan',
    '7': 'ss',
    '9': 'openvpn',
  };

  static const Map<String, Map<String, Object?>> _specs = {
    '1': {
      'name': 'Tokyo',
      'type': 'vless',
      'server': 'tokyo.invalid',
      'port': 443,
      'uuid': '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60',
      'tls': true,
      'servername': 'www.microsoft.com',
      'reality-opts': {'public-key': 'PBK', 'short-id': 'ab'},
      'client-fingerprint': 'chrome',
      'flow': 'xtls-rprx-vision',
      'udp': true,
      // Not on the form: kept through an edit.
      'ip-version': 'ipv4-prefer',
    },
    '2': {
      'name': 'Osaka',
      'type': 'trojan',
      'server': 'osaka.invalid',
      'port': 443,
      'password': 'pw',
    },
    '7': {
      'name': 'Home VPS',
      'type': 'ss',
      'server': 'home.invalid',
      'port': 8388,
      'cipher': 'aes-128-gcm',
      'password': 'x',
    },
    '9': {
      'name': 'Office',
      'type': 'openvpn',
      'server': 'vpn.invalid',
      'port': 1194,
      'proto': 'udp',
      'cipher': 'AES-256-GCM',
      'auth': 'SHA256',
      'ca': _pem,
    },
  };

  final stale = <String>{};
  Map<String, dynamic> _node(String id) => {
    'id': id,
    'ownerProfileId': own.contains(id) ? _lib : _sub,
    'source': own.contains(id) ? 'user' : 'subscription',
    'stale': stale.contains(id),
    'inLibrary': false,
    'name': _names[id],
    'type': _types[id],
    'engine': engines[id] ?? 'auto',
    'needsReview': review.contains(id),
    'remark': ?remarks[id],
    'hasUserPatch': patches[id] != null,
  };

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
    'version': 'v1',
    'operations': operations,
    'capabilities': {'systemProxySupported': true},
  });

  @override
  Future<List<Profile>> profiles() async => [
    Profile.fromJson({
      'id': _lib,
      'name': '节点库',
      'kind': 'library',
      'nodeCount': '0',
    }),
    Profile.fromJson({
      'id': _sub,
      'name': 'Airport',
      'kind': 'subscription',
      'nodeCount': '2',
    }),
  ];

  @override
  Future<ProfileDetail> profileDetail(String profileId) async {
    if (profileId == failProfileDetail) {
      throw ApiException(503, 'Unavailable', 'test profile detail failure');
    }
    return ProfileDetail.fromJson({
      'profile': {
        'id': profileId,
        'name': profileId == _lib ? '节点库' : 'Airport',
        'kind': profileId == _lib ? 'library' : 'subscription',
      },
      'nodes': [
        if (profileId == _sub) ...[_node('1'), _node('2')],
      ],
      if (profileId == _lib) 'ownNodes': [for (final id in own) _node(id)],
    });
  }

  @override
  Future<NodeDetail> nodeDetail(String nodeId) async {
    calls.add('detail $nodeId');
    return NodeDetail.fromJson({
      ..._node(nodeId),
      'mihomoSpec': _specs[nodeId],
      'userPatch': patches[nodeId],
      'usableEngines': nodeId == '1' ? ['mihomo', 'xray'] : ['mihomo'],
    });
  }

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
    updates.add({
      'nodeId': nodeId,
      'remark': ?remark,
      if (userPatch != null) 'userPatch': userPatch.value,
      'engine': ?engine,
      'needsReview': ?needsReview,
    });
    if (userPatch != null) patches[nodeId] = userPatch.value;
    if (engine != null) engines[nodeId] = engine;
    if (needsReview == false) review.remove(nodeId);
    if (remark != null) remarks[nodeId] = remark;
  }

  @override
  Future<void> createLibraryNode(
    Map<String, Object?> mihomoSpec, {
    String? engine,
    required bool pick,
  }) async {
    if (createError case final e?) throw e;
    created.add((mihomoSpec, engine, pick));
    own.add('10');
  }

  @override
  Future<void> archiveNode(String nodeId) async {
    calls.add('archive $nodeId');
    stale.remove(nodeId);
    own.add(nodeId);
  }

  @override
  Future<void> deleteNode(String nodeId) async {
    calls.add('delete $nodeId');
    if (deleteError case final e?) throw e;
    own.remove(nodeId);
  }

  @override
  Future<NodeExport> exportNode(String nodeId) async {
    calls.add('export $nodeId');
    if (exportError case final e?) throw e;
    return NodeExport.fromJson({
      'link': 'vless://redacted@tokyo.invalid:443#Tokyo',
      'yaml': 'name: Tokyo\ntype: vless\n',
      'lostFields': ['ip-version'],
    });
  }

  @override
  Future<RefreshResult> refreshProfile(String profileId) async {
    calls.add('refresh $profileId');
    review.addAll(reviewOnRefresh);
    return RefreshResult.fromJson({
      'matched': 2,
      'reviewCount': reviewOnRefresh.length,
      'reviewNodeIds': reviewOnRefresh,
    });
  }

  @override
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'instanceId': 'i',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
    'status': active ? 'Active' : 'Idle',
    if (active)
      'active': {
        'deploymentId': 'd1',
        'planId': 'p1',
        'profileId': _sub,
        'mixedPort': 43001,
      },
    'capabilities': {'systemProxySupported': true},
    'resources': {
      'core': {'requested': active, 'observed': active ? 'on' : 'off'},
      'systemProxy': {'requested': false, 'observed': 'off'},
    },
  });

  @override
  Future<LiveGroups> proxies() async => LiveGroups([
    if (active)
      ProxyGroup.fromJson({
        'name': 'Proxy',
        'type': 'Selector',
        'current': 'Osaka',
        'options': ['Tokyo', 'Osaka', 'Paris', 'Berlin'],
      }),
  ], providers: providers);

  @override
  Future<CompilePreview> preview(String profileId) async =>
      CompilePreview.fromJson({
        'profileId': profileId,
        'nodes': [
          {'id': '1', 'name': 'Tokyo'},
        ],
      });

  /// The provider of each live node that came from one.
  var providers = <String, String>{};

  @override
  Future<({String libraryId, String nodeId})> copyProviderNode(
    String provider,
    String name,
  ) async {
    if (name == 'Berlin') {
      throw ApiException(422, 'ProviderNodeRefused', 'it has a front');
    }
    calls.add('copy $provider/$name');
    return (libraryId: _lib, nodeId: '7');
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<TrafficSnapshot> traffic() async =>
      const TrafficSnapshot(up: '0', down: '0');

  @override
  Future<ConnectionsSnapshot> connections() async =>
      ConnectionsSnapshot.fromJson({'deploymentId': 'd1'});

  @override
  dynamic noSuchMethod(Invocation invocation) =>
      throw UnimplementedError('${invocation.memberName}');
}

Future<AppController> _start(_Api api, {bool remote = false}) async {
  final c = AppController(
    api,
    refreshEvery: const Duration(hours: 1),
    remote: remote,
  );
  addTearDown(c.dispose);
  await c.start();
  return c;
}

Future<void> _pump(WidgetTester tester, AppController c) async {
  tester.view
    ..physicalSize = const Size(1280, 1000)
    ..devicePixelRatio = 1;
  addTearDown(tester.view.reset);
  final p = UiPrefs();
  await tester.pumpWidget(
    MaterialApp(
      theme: buildMimoTheme(Brightness.light, palette: p.palette),
      home: HomeShell(controller: c, prefs: p),
    ),
  );
  await tester.pumpAndSettle();
}

Future<void> _open(WidgetTester tester, String page) async {
  await tester.tap(find.byKey(Key('nav-$page')));
  await tester.pumpAndSettle();
}

/// Scrolls [f] into view, building it first if the page's list is lazy.
Future<void> _reveal(WidgetTester tester, Finder f) async {
  if (f.evaluate().isEmpty) {
    final page = [
      find.byType(NodeBuilderPage),
      find.byType(NodeDetailPage),
    ].firstWhere((p) => p.evaluate().isNotEmpty);
    await tester.scrollUntilVisible(
      f,
      200,
      scrollable: find
          .descendant(of: page, matching: find.byType(Scrollable))
          .first,
    );
  }
  await tester.ensureVisible(f);
  await tester.pumpAndSettle();
}

Future<void> _tap(WidgetTester tester, Finder f) async {
  await _reveal(tester, f);
  await tester.tap(f);
  await tester.pumpAndSettle();
}

Future<void> _enter(WidgetTester tester, String field, String text) async {
  final f = find.byWidgetPredicate(
    (w) =>
        w is TextFormField &&
        w.key is ValueKey<String> &&
        (w.key! as ValueKey<String>).value.startsWith('node-field-$field-'),
  );
  await _reveal(tester, f);
  await tester.enterText(f, text);
  await tester.pumpAndSettle();
}

/// Opens own node [id]'s detail page from the node library.
Future<void> _openNode(WidgetTester tester, String id) async {
  await _tap(tester, find.byKey(Key('node-menu-own-$id')));
  await _tap(tester, find.byKey(Key('node-open-own-$id')));
  expect(find.byKey(const Key('node-detail')), findsOneWidget);
}

void main() {
  setUp(() => SharedPreferences.setMockInitialValues({}));

  group('the node draft', () {
    test('WireGuard fills in a full tunnel and checks allowed IPs', () {
      final d = NodeDraft()
        ..proto = NodeProto.wireguard
        ..server = 'wg.invalid'
        ..port = '51820'
        ..wgPrivateKey = base64Encode(List.filled(32, 1))
        ..wgPeerPublicKey = base64Encode(List.filled(32, 2))
        ..wgAddress4 = '10.0.0.2';
      d.normalize();
      expect(d.problem, isNull);
      expect(d.toSpec()['allowed-ips'], ['0.0.0.0/0', '::/0']);
      d.wgAllowedIps = '10.0.0.0';
      expect(d.problem, tr('允许的 IP 要写成 CIDR，例如 10.0.0.0/8'));
      d.wgAllowedIps = '';
      expect(d.problem, tr('请填写允许的 IP，例如 0.0.0.0/0, ::/0'));
    });

    test('OpenVPN needs a CA and a username or a certificate with its key', () {
      final d = NodeDraft()
        ..proto = NodeProto.openvpn
        ..server = 'vpn.invalid'
        ..port = '1194';
      d.normalize();
      expect(d.problem, tr('OpenVPN 需要填写有效的 CA 证书（PEM 格式）'));
      d.ovpnCa = _pem;
      expect(d.problem, tr('OpenVPN 需要填写「用户名」或「客户端证书 + 私钥」'));
      d.ovpnCert = _pem;
      expect(d.problem, tr('客户端证书（cert）和私钥（key）必须同时提供'));
      d
        ..ovpnCert = ''
        ..username = 'me';
      expect(d.problem, isNull);
      expect(d.toSpec(), containsPair('ca', _pem));
      expect(d.toSpec(), containsPair('username', 'me'));
      d.ovpnMtu = '9001';
      expect(d.problem, isNotNull);
      d.ovpnMtu = '';
      d.ovpnControlKeyType = 'tls-auth';
      expect(d.problem, isNotNull);
    });

    test('chained dialer-proxy accepts any existing node or group and rejects self-reference', () {
      final d = NodeDraft()
        ..proto = NodeProto.trojan
        ..name = 'Landing-US'
        ..server = 't.invalid'
        ..port = '443'
        ..password = 'pw'
        ..sec = NodeSec.tls
        ..dialerProxy = 'Landing-US';
      d.normalize();
      expect(d.problem, tr('链式前置代理不能指向节点自身'));
      d.dialerProxy = 'Transit-VLESS';
      expect(d.problem, isNull);
      expect(d.toSpec()['dialer-proxy'], 'Transit-VLESS');
      expect(d.toSpec().containsKey('x-front-proxy'), isFalse);
      expect(d.xrayOk, isFalse);
      expect(d.mihomoOk, isTrue);
    });

    test('VLESS REALITY with Vision writes the REALITY options', () {
      final d = NodeDraft()
        ..proto = NodeProto.vless
        ..server = 'r.invalid'
        ..port = '443'
        ..uuid = '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60'
        ..sec = NodeSec.reality
        ..vision = true;
      d.normalize();
      expect(d.problem, tr('请填写 REALITY 公钥'));
      d.realityPublicKey = 'PBK';
      expect(d.problem, tr('REALITY 需要填写 SNI（伪装的网站域名）'));
      d.sni = 'www.microsoft.com';
      final s = d.toSpec();
      expect(s['flow'], 'xtls-rprx-vision');
      expect(s['servername'], 'www.microsoft.com');
      expect(s['reality-opts'], {'public-key': 'PBK'});
      expect(s['tls'], isTrue);
    });

    test('RFC 7386 merge and diff', () {
      final base = {
        'a': 1,
        'm': {'x': 1, 'y': 2},
        'l': [1, 2],
      };
      final target = {
        'm': {'x': 1, 'z': 3},
        'l': [1, 2, 3],
        'n': 'new',
      };
      final patch = diffPatch(base, target);
      expect(patch, {
        'a': null,
        'm': {'y': null, 'z': 3},
        'l': [1, 2, 3],
        'n': 'new',
      });
      expect(mergePatch(base, patch), target);
      expect(diffPatch(base, base), isEmpty);
    });

    test('an edit yields the patch over the upstream spec: nothing for no '
        'change, and fields the form does not show stay', () async {
      final api = _Api();
      final edit = NodeEdit(await api.nodeDetail('1'));
      expect(edit.patch(), isNull);
      edit.draft.server = 'tokyo2.invalid';
      expect(edit.patch(), {'server': 'tokyo2.invalid'});
      edit.draft.dialerProxy = 'Osaka';
      expect(edit.patch(), {
        'server': 'tokyo2.invalid',
        'dialer-proxy': 'Osaka',
      });
      // The type is never part of a patch.
      expect(edit.patch()!.containsKey('type'), isFalse);
    });

    test(
      'editing preserves matching overrides and deletion markers, never type',
      () {
        final edit = NodeEdit(
          NodeDetail.fromJson({
            'id': '1',
            'name': 'n',
            'type': 'vless',
            'source': 'subscription',
            'engine': 'auto',
            'mihomoSpec': {
              'type': 'vless',
              'server': 'a.invalid',
              'port': 443,
              'network': 'ws',
              'ws-opts': {'path': '/a', 'extra': 1},
            },
            'userPatch': {
              'type': 'vless',
              'port': 443,
              'removed': null,
              'ws-opts': {'extra': 1, 'gone': null},
            },
          }),
        );
        edit.draft.path = '/b';
        expect(edit.patch(), {
          'port': 443,
          'removed': null,
          'ws-opts': {'path': '/b', 'extra': 1, 'gone': null},
        });
      },
    );

    test('clearing a legacy front proxy or switching to dialer-proxy removes x-front-proxy', () async {
      final api = _Api()
        ..patches['2'] = {
          'x-front-proxy': {'type': 'http', 'server': 'f.invalid', 'port': 1},
        };
      final edit = NodeEdit(await api.nodeDetail('2'));
      expect(edit.draft.hasLegacyFrontProxy, isTrue);
      edit.draft.legacyFrontProxy = null;
      expect(edit.patch(), isNull);

      final edit2 = NodeEdit(await api.nodeDetail('2'));
      edit2.draft
        ..dialerProxy = 'Tokyo'
        ..normalize();
      expect(edit2.draft.hasLegacyFrontProxy, isFalse);
      // A chain the user makes resolves its landing names through the
      // front, written explicitly (chain DNS design §3.3).
      expect(edit2.patch(), {
        'dialer-proxy': 'Tokyo',
        chainDnsKey: {'enabled': true},
      });
    });
  });

  group('editing keeps what the form does not show', () {
    /// The patch an edit of [spec] makes after [change].
    Map<String, Object?>? patchOf(
      Map<String, Object?> spec, [
      void Function(NodeDraft d)? change,
      String source = 'subscription',
    ]) {
      final edit = NodeEdit(
        NodeDetail.fromJson({
          'id': '1',
          'name': 'n',
          'type': spec['type'],
          'source': source,
          'engine': 'auto',
          'mihomoSpec': spec,
        }),
      );
      change?.call(edit.draft);
      return edit.patch();
    }

    const vless = {
      'name': 'n',
      'type': 'vless',
      'server': 'a.invalid',
      'port': 443,
      'uuid': '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60',
    };

    test('HTTP/2 is read as HTTP/2 and kept with its options', () {
      const h2 = {
        ...vless,
        'tls': true,
        'network': 'h2',
        'h2-opts': {
          'host': ['a.example', 'b.example'],
          'path': '/h2',
        },
      };
      expect(NodeDraft.fromSpec(h2).net, NodeNet.h2);
      expect(patchOf(h2), isNull);
      expect(patchOf(h2, (d) => d.server = 'b.invalid'), {
        'server': 'b.invalid',
      });
      expect(patchOf(h2, (d) => d.path = '/new'), {
        'h2-opts': {'path': '/new'},
      });
      expect(patchOf(h2, (d) => d.host = ''), {
        'h2-opts': {
          'host': ['b.example'],
        },
      });
    });

    test('a network the form does not know stays as it is', () {
      const quic = {
        ...vless,
        'network': 'quic',
        'quic-opts': {'key': 'k'},
      };
      expect(patchOf(quic), isNull);
      expect(patchOf(quic, (d) => d.server = 'b.invalid'), {
        'server': 'b.invalid',
      });
    });

    test('v2ray-plugin and shadow-tls survive an edit and go only when the '
        'user removes the plugin', () {
      for (final (plugin, opts) in [
        ('v2ray-plugin', {'mode': 'websocket', 'host': 'w.example'}),
        ('shadow-tls', {'host': 's.example', 'password': 'p', 'version': 3}),
      ]) {
        final ss = {
          'name': 'n',
          'type': 'ss',
          'server': 'a.invalid',
          'port': 8388,
          'cipher': 'aes-256-gcm',
          'password': 'x',
          'plugin': plugin,
          'plugin-opts': opts,
        };
        expect(NodeDraft.fromSpec(ss).ssObfs, ssKeepPlugin, reason: plugin);
        expect(patchOf(ss), isNull, reason: plugin);
        expect(patchOf(ss, (d) => d.password = 'y'), {
          'password': 'y',
        }, reason: plugin);
        expect(patchOf(ss, (d) => d.ssObfs = ''), {
          'plugin': null,
          'plugin-opts': null,
        }, reason: plugin);
      }
    });

    test('clearing feature maps uses whole-value RFC 7386 nulls', () {
      const obfs = {
        'name': 'n',
        'type': 'ss',
        'server': 'a.invalid',
        'port': 8388,
        'cipher': 'aes-256-gcm',
        'password': 'x',
        'plugin': 'obfs',
        'plugin-opts': {
          'mode': 'http',
          'host': 'a.example',
          'future-option': true,
        },
      };
      expect(patchOf(obfs, (d) => d.ssObfs = ''), {
        'plugin': null,
        'plugin-opts': null,
      });

      const front = {
        ...vless,
        'x-front-proxy': {
          'type': 'http',
          'server': 'front.invalid',
          'port': 1080,
          'tls': false,
          'username': '',
          'password': '',
        },
      };
      expect(patchOf(front, (d) => d.legacyFrontProxy = null), {
        'x-front-proxy': null,
      });
      expect(
        patchOf(
          front,
          (d) => d
            ..dialerProxy = 'Transit-VLESS'
            ..normalize(),
        ),
        {
          'x-front-proxy': null,
          'dialer-proxy': 'Transit-VLESS',
          chainDnsKey: {'enabled': true},
        },
      );

      const reality = {
        ...vless,
        'tls': true,
        'servername': 'www.example.com',
        'reality-opts': {'public-key': 'PBK', 'future-option': true},
      };
      expect(patchOf(reality, (d) => d.sec = NodeSec.tls), {
        'reality-opts': null,
      });

      const ech = {
        ...vless,
        'tls': true,
        'ech-opts': {'enable': true, 'config': 'abc', 'future-option': true},
      };
      expect(patchOf(ech, (d) => d.echEnable = false), {'ech-opts': null});

      const xhttp = {
        ...vless,
        'network': 'xhttp',
        'xhttp-opts': {'path': '/x', 'mode': 'auto', 'future-option': true},
      };
      expect(patchOf(xhttp, (d) => d.net = NodeNet.tcp), {
        'network': null,
        'xhttp-opts': null,
      });

      const wg = {
        'name': 'wg',
        'type': 'wireguard',
        'server': 'wg.invalid',
        'port': 51820,
        'private-key': 'x',
        'public-key': 'y',
        'ip': '10.0.0.2',
        'allowed-ips': ['0.0.0.0/0'],
        'amnezia-wg-option': {'jc': 1, 'future-option': true},
      };
      expect(patchOf(wg, (d) => d.awg['jc'] = ''), {'amnezia-wg-option': null});
    });

    test('a Host edit keeps the other headers; HTTP keeps its other paths', () {
      const ws = {
        ...vless,
        'network': 'ws',
        'ws-opts': {
          'path': '/ws',
          'headers': {'Host': 'a.example', 'User-Agent': 'UA', 'X-Token': 't'},
        },
      };
      expect(patchOf(ws), isNull);
      expect(patchOf(ws, (d) => d.host = 'b.example'), {
        'ws-opts': {
          'headers': {'Host': 'b.example'},
        },
      });
      expect(patchOf(ws, (d) => d.host = ''), {
        'ws-opts': {
          'headers': {'Host': null},
        },
      });

      const http = {
        ...vless,
        'network': 'http',
        'http-opts': {
          'method': 'GET',
          'path': ['/a', '/b'],
          'headers': {
            'Host': ['h1.example', 'h2.example'],
            'X-Token': ['t'],
          },
        },
      };
      expect(patchOf(http), isNull);
      expect(patchOf(http, (d) => d.path = '/c'), {
        'http-opts': {
          'path': ['/c', '/b'],
        },
      });
      expect(patchOf(http, (d) => d.host = 'h3.example'), {
        'http-opts': {
          'headers': {
            'Host': ['h3.example', 'h2.example'],
          },
        },
      });
      expect(patchOf(http, (d) => d.host = ''), {
        'http-opts': {
          'headers': {
            'Host': ['h2.example'],
          },
        },
      });
    });

    test('explicit false and omitted defaults make no patch', () {
      for (final spec in <Map<String, Object?>>[
        {...vless, 'udp': false, 'tls': false, 'skip-cert-verify': false},
        {
          ...vless,
          'tls': true,
          'skip-cert-verify': false,
          'alpn': ['h2'],
        },
        {
          'name': 'n',
          'type': 'vmess',
          'server': 'a.invalid',
          'port': 443,
          'uuid': '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60',
        },
        {
          'name': 'n',
          'type': 'tuic',
          'server': 'a.invalid',
          'port': 443,
          'uuid': '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60',
          'password': 'p',
        },
        {
          'name': 'n',
          'type': 'openvpn',
          'server': 'a.invalid',
          'port': 1194,
          'ca': _pem,
          'username': 'u',
        },
        {
          'name': 'n',
          'type': 'ss',
          'server': 'a.invalid',
          'port': 8388,
          'cipher': 'none',
        },
        {
          'name': 'n',
          'type': 'hysteria2',
          'server': 'a.invalid',
          'port': 443,
          'password': 'p',
          'ports': '20000-30000',
          'hop-interval': '30-60',
          'udp': true,
        },
        {
          'name': 'n',
          'type': 'trojan',
          'server': 'a.invalid',
          'port': 443,
          'password': 'p',
          'tls': true,
        },
      ]) {
        expect(patchOf(spec), isNull, reason: '${spec['type']} $spec');
      }
    });

    test('REALITY keeps and writes its ALPN', () {
      const reality = {
        ...vless,
        'tls': true,
        'servername': 'www.microsoft.com',
        'reality-opts': {'public-key': 'PBK'},
        'alpn': ['h2', 'http/1.1'],
      };
      expect(patchOf(reality), isNull);
      expect(patchOf(reality, (d) => d.server = 'b.invalid'), {
        'server': 'b.invalid',
      });
      expect(patchOf(reality, (d) => d.alpn = 'h2'), {
        'alpn': ['h2'],
      });
      final d = NodeDraft.fromSpec(reality);
      expect(d.toSpec()['alpn'], ['h2', 'http/1.1']);
    });

    test('VMess alterId is edited, and left out when it was', () {
      const vmess = {
        'name': 'n',
        'type': 'vmess',
        'server': 'a.invalid',
        'port': 443,
        'uuid': '3f6c2f6e-7b1a-4c6e-9d2a-1b2c3d4e5f60',
        'cipher': 'auto',
      };
      expect(patchOf(vmess), isNull);
      expect(patchOf(vmess, (d) => d.vmessAlterId = '2'), {'alterId': 2});
      expect(patchOf({...vmess, 'alterId': 0}), isNull);
    });

    test('a subscription node with a malformed field saves an unrelated '
        'edit; an own node is checked whole', () {
      final bad = {...vless, 'uuid': 'upstream-id-not-a-uuid'};
      NodeEdit edit(String source) => NodeEdit(
        NodeDetail.fromJson({
          'id': '1',
          'name': 'n',
          'type': 'vless',
          'source': source,
          'engine': 'auto',
          'mihomoSpec': bad,
        }),
      );
      final sub = edit('subscription')..draft.server = 'b.invalid';
      expect(sub.problem, isNull);
      expect(sub.patch(), {'server': 'b.invalid'});
      // Something the user broke still blocks.
      sub.draft.server = '';
      expect(sub.problem, tr('请填写服务器地址'));
      final own = edit('user')..draft.server = 'b.invalid';
      expect(own.problem, tr('UUID 格式不对'));

      final badReality = {
        ...bad,
        'tls': true,
        'servername': 'www.example.com',
        'reality-opts': {'public-key': 'PBK'},
      };
      final realityEdit = NodeEdit(
        NodeDetail.fromJson({
          'id': '2',
          'name': 'n',
          'type': 'vless',
          'source': 'subscription',
          'engine': 'auto',
          'mihomoSpec': badReality,
        }),
      );
      realityEdit.draft.sni = '';
      expect(realityEdit.problem, tr('REALITY 需要填写 SNI（伪装的网站域名）'));
    });
  });

  group('the node draft checks', () {
    test('Hysteria2 hop-interval is text: a number or a range, with ports', () {
      final d = NodeDraft()
        ..proto = NodeProto.hysteria2
        ..server = 'h.invalid'
        ..port = '443'
        ..password = 'p'
        ..hopInterval = '30';
      d.normalize();
      expect(d.problem, tr('设置跳跃间隔时需要填写端口跳跃'));
      d.hopPorts = '20000-30000';
      expect(d.problem, isNull);
      expect(d.toSpec()['hop-interval'], '30');
      d.hopInterval = '30-60';
      expect(d.problem, isNull);
      expect(d.toSpec()['hop-interval'], '30-60');
      d.hopInterval = '30-999999999999999999999999';
      expect(d.problem, tr('跳跃间隔要写成至少 5 秒的整数或范围，例如 30 或 30-60'));
      for (final bad in ['3', '60-30', 'x', '30s', '-5']) {
        d.hopInterval = bad;
        expect(d.problem, tr('跳跃间隔要写成至少 5 秒的整数或范围，例如 30 或 30-60'), reason: bad);
      }
    });

    test('Shadowsocks offers every cipher mimoxd takes; none needs no '
        'password', () {
      expect(ssCiphers, containsAll(['aes-192-gcm', 'none']));
      final d = NodeDraft()
        ..proto = NodeProto.shadowsocks
        ..server = 's.invalid'
        ..port = '8388'
        ..ssCipher = 'aes-128-gcm';
      expect(d.problem, tr('请填写密码'));
      d.ssCipher = 'none';
      expect(d.problem, isNull);
    });

    test('WireGuard addresses, allowed IPs, reserved and AmneziaWG follow '
        'mimoxd', () {
      NodeDraft wg() => NodeDraft()
        ..proto = NodeProto.wireguard
        ..server = 'wg.invalid'
        ..port = '51820'
        ..wgPrivateKey = base64Encode(List.filled(32, 1))
        ..wgPeerPublicKey = base64Encode(List.filled(32, 2))
        ..wgAddress4 = '10.0.0.2';
      expect(wg().problem, isNull);
      expect((wg()..wgPrivateKey = 'bad').problem, isNotNull);
      expect((wg()..wgPreSharedKey = 'bad').problem, isNotNull);
      expect((wg()..wgMtu = '575').problem, isNotNull);
      expect((wg()..wgMtu = '9000').problem, isNull);
      // mimoxd reads the address of a prefix, as .conf files write it.
      expect((wg()..wgAddress4 = '10.0.0.2/32').problem, isNull);
      for (final bad in ['10.0.0.300', 'fd00::2', '10.0.0.2/33', 'host']) {
        expect(
          (wg()..wgAddress4 = bad).problem,
          tr('本机 IPv4 地址不对，例如 10.0.0.2'),
          reason: bad,
        );
      }
      expect((wg()..wgAddress6 = 'fd00::2').problem, isNull);
      expect(
        (wg()..wgAddress6 = '::ffff:192.0.2.1').problem,
        tr('本机 IPv6 地址不对，例如 fd00::2'),
      );
      expect(
        (wg()..wgAddress6 = '10.0.0.3').problem,
        tr('本机 IPv6 地址不对，例如 fd00::2'),
      );
      for (final bad in ['10.0.0.0/33', '10.0.0.0', '::/129', '300.0.0.0/8']) {
        expect(
          (wg()..wgAllowedIps = bad).problem,
          tr('允许的 IP 要写成 CIDR，例如 10.0.0.0/8'),
          reason: bad,
        );
      }
      for (final bad in ['1,2', '1,2,256', '1,2,x', '1,2,3,4']) {
        expect(
          (wg()..wgReserved = bad).problem,
          tr('Reserved 要写成 3 个 0–255 的整数，例如 1,2,3'),
          reason: bad,
        );
      }
      expect((wg()..wgReserved = '1, 2, 3').toSpec()['reserved'], [1, 2, 3]);
      expect(
        (wg()..awg['jc'] = '129').problem,
        tr('AmneziaWG {0} 要填 0–{1} 的整数', ['JC', 128]),
      );
      expect(
        (wg()..awg['s1'] = '1281').problem,
        tr('AmneziaWG {0} 要填 0–{1} 的整数', ['S1', 1280]),
      );
      expect(
        (wg()
              ..awg['jmin'] = '10'
              ..awg['jmax'] = '5')
            .problem,
        tr('AmneziaWG JMIN 不能大于 JMAX'),
      );
      expect((wg()..awg['h1'] = '4294967295').problem, isNull);
      expect(
        (wg()..awg['h1'] = '4294967296').problem,
        tr('AmneziaWG {0} 要填 0–{1} 的整数，或 100-200 这样的范围', ['H1', 4294967295]),
      );
      for (final bad in ['200-100', '1-', '-5', '1-2-3']) {
        expect((wg()..awg['h1'] = bad).problem, isNotNull, reason: bad);
      }
      expect(
        (wg()..awg['i1'] = 'plain').problem,
        tr('AmneziaWG {0} 要写成标签，例如 <b 0x0a1b><r 16>', ['I1']),
      );
      final v2 = {
        's4': 8,
        'h1': '100-200',
        'h2': 300,
        'i1': '<b 0x0a1b><r 16><t>',
      };
      final spec = {...wg().toSpec(), 'amnezia-wg-option': v2};
      final again = NodeDraft.fromSpec(spec);
      expect(again.problem, isNull);
      expect(again.toSpec()['amnezia-wg-option'], v2);
    });
  });

  test(
    'a committed node update stays successful when a cache refresh fails',
    () async {
      final api = _Api();
      final c = await _start(api);
      api.failProfileDetail = _lib;
      expect(await c.editor.updateNode('1', remark: 'Saved'), isTrue);
      expect(api.updates.single['remark'], 'Saved');
      expect(c.lastErrorCode, 'RefreshFailed');
    },
  );

  test(
    'a remark or favourite reaches every list that shows the node',
    () async {
      final api = _Api();
      final c = await _start(api);
      await c.toggleNodeList(_sub);
      await c.selectProfile(_sub);
      expect(await c.editor.updateNode('7', remark: 'Mine'), isTrue);
      expect(
        c.libraryDetail!.ownNodes.firstWhere((n) => n.id == '7').remark,
        'Mine',
      );
      expect(await c.editor.updateNode('1', remark: 'Sub'), isTrue);
      expect(c.nodeLists[_sub]!.nodes.first.remark, 'Sub');
      expect(c.selectedProfileDetail!.nodes.first.remark, 'Sub');
    },
  );

  testWidgets('a remote operator\'s refresh that leaves nodes to review '
      'only says so, and sends no node request', (tester) async {
    final api = _Api(operations: const ['profile.import', 'profile.refresh'])
      ..reviewOnRefresh = ['1'];
    final c = await _start(api, remote: true);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(Key('profile-refresh-$_sub')));
    expect(api.calls, contains('refresh $_sub'));
    expect(find.byKey(const Key('patch-review')), findsNothing);
    expect(
      find.text(tr('这次更新有 {0} 个节点待确认，需要管理员在节点编辑器里确认', [1])),
      findsOneWidget,
    );
    expect(api.calls.where((c) => c.startsWith('detail')), isEmpty);
    expect(api.updates, isEmpty);

    // The dialog itself offers nothing to such a client either.
    await tester.pumpWidget(
      MaterialApp(
        theme: buildMimoTheme(Brightness.light, palette: UiPrefs().palette),
        home: Builder(
          builder: (context) => PatchReviewDialog(
            c: c,
            nodes: [
              CatalogNode.fromJson({
                'id': '1',
                'name': 'Tokyo',
                'type': 'vless',
              }),
            ],
          ),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.byKey(const Key('patch-review-readonly')), findsOneWidget);
    expect(find.byKey(const Key('review-confirm-1')), findsNothing);
    expect(find.byKey(const Key('review-edit-1')), findsNothing);
  });

  group('permissions', () {
    test('remote readonly and operator roles cannot call node admin APIs through the controller', () async {
      for (final operations in [
        ['profile.refresh', 'profile.import'],
        ['profile.list'],
      ]) {
        final api = _Api(operations: operations);
        final c = await _start(api, remote: true);
        await expectLater(
          c.editor.nodeDetail('1'),
          throwsA(
            isA<ApiException>().having((e) => e.code, 'code', 'Forbidden'),
          ),
        );
        expect(await c.editor.updateNode('1', needsReview: false), isFalse);
        expect(
          await c.editor.createNode(const {'type': 'ss'}, pick: false),
          isFalse,
        );
        expect(await c.editor.deleteNode('7'), isFalse);
        await expectLater(
          c.editor.exportNode('7'),
          throwsA(
            isA<ApiException>().having((e) => e.code, 'code', 'Forbidden'),
          ),
        );
        expect(api.updates, isEmpty);
        expect(api.created, isEmpty);
        expect(
          api.calls.where(
            (call) =>
                call.startsWith('detail ') ||
                call.startsWith('delete ') ||
                call.startsWith('export '),
          ),
          isEmpty,
        );
      }
    });

    test('every node entry follows what hello offers', () async {
      final c = await _start(_Api());
      expect(c.editor.canEditNodes, isTrue);
      expect(c.editor.canCreateNodes, isTrue);
      expect(c.editor.canDeleteNodes, isTrue);
      expect(c.editor.canExportNodes, isTrue);
      final r = await _start(
        _Api(operations: const ['profile.import', 'node.update']),
        remote: true,
      );
      expect(r.editor.canEditNodes, isFalse);
      expect(r.editor.canCreateNodes, isFalse);
      expect(r.editor.canDeleteNodes, isFalse);
      expect(r.editor.canExportNodes, isFalse);
    });

    testWidgets('a remote operator sees no builder, detail or delete entry '
        'and sends no node request', (tester) async {
      final api = _Api(
        operations: const [
          'profile.import',
          'profile.refresh',
          'node.update',
          'library.import',
        ],
      );
      final c = await _start(api, remote: true);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      expect(find.byKey(const Key('library-new-node')), findsNothing);
      expect(find.byKey(const Key('node-open-own-7')), findsNothing);
      expect(find.byKey(const Key('node-fav-1')), findsNothing);
      expect(find.byKey(const Key('node-hide-1')), findsNothing);
      await tester.tap(find.byKey(const Key('import-dial')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('import-builder')), findsNothing);
      expect(api.calls.where((c) => !c.startsWith('refresh')), isEmpty);
      expect(tester.takeException(), isNull);
    });
  });

  group('the builder', () {
    testWidgets('opens from the import menu and the library, and stores the '
        'node with the engine and library choice', (tester) async {
      final api = _Api();
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      expect(find.byKey(const Key('library-new-node')), findsOneWidget);
      await tester.tap(find.byKey(const Key('import-dial')));
      await tester.pumpAndSettle();
      expect(find.text(tr('新建自建节点')), findsWidgets);
      await tester.tap(find.byKey(const Key('import-builder')));
      await tester.pumpAndSettle();
      expect(find.byType(NodeBuilderPage), findsOneWidget);

      // Nothing filled in: the first problem, and no request.
      await _tap(tester, find.byKey(const Key('node-save')));
      expect(find.byKey(const Key('node-error')), findsOneWidget);
      expect(api.created, isEmpty);

      await _enter(tester, 'server', 'new.invalid');
      await _tap(tester, find.byKey(const Key('node-generate-uuid')));
      await _enter(tester, 'reality-key', 'PBK');
      await _enter(tester, 'sni', 'www.microsoft.com');
      await _tap(tester, find.byKey(const Key('node-engine-xray')));
      await _tap(tester, find.byKey(const Key('node-pick')));
      await _tap(tester, find.byKey(const Key('node-save')));

      expect(api.created, hasLength(1));
      final (spec, engine, pick) = api.created.single;
      expect(spec['type'], 'vless');
      expect(spec['server'], 'new.invalid');
      expect(spec['uuid'], matches(RegExp(r'^[0-9a-f-]{36}$')));
      expect(spec['reality-opts'], {'public-key': 'PBK'});
      expect(engine, 'xray');
      expect(pick, isTrue);
      expect(find.byType(NodeBuilderPage), findsNothing);
      expect(tester.takeException(), isNull);
    });

    testWidgets('mimoxd\'s refusal is shown on the page', (tester) async {
      final api = _Api()
        ..createError = ApiException(
          400,
          'invalidEdit',
          'reality-opts.public-key is not valid',
        );
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _tap(tester, find.byKey(const Key('library-new-node')));
      await _enter(tester, 'server', 'new.invalid');
      await _tap(tester, find.byKey(const Key('node-generate-uuid')));
      await _enter(tester, 'reality-key', 'bad');
      await _enter(tester, 'sni', 'www.microsoft.com');
      await _tap(tester, find.byKey(const Key('node-save')));
      expect(find.byType(NodeBuilderPage), findsOneWidget);
      final error = tester.widget<Text>(find.byKey(const Key('node-error')));
      expect(error.data, tr('Reality 公钥格式无效，请检查 reality-opts.public-key。'));
      expect(c.lastErrorCode, 'invalidEdit');
    });
  });

  group('the node page', () {
    testWidgets('edits the remark, the parameters as a patch, the front '
        'proxy and the engine', (tester) async {
      final api = _Api()..own.add('1');
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _openNode(tester, '1');
      expect(api.calls, contains('detail 1'));

      // Engine: automatic plus what the daemon says can run it.
      expect(find.byKey(const Key('node-engine-auto')), findsOneWidget);
      expect(find.byKey(const Key('node-engine-mihomo')), findsOneWidget);
      await _tap(tester, find.byKey(const Key('node-engine-xray')));
      expect(api.updates.last, {'nodeId': '1', 'engine': 'xray'});

      // Remark.
      await _tap(tester, find.byKey(const Key('node-remark')));
      await tester.enterText(find.byType(TextField).last, 'Mine');
      await tester.tap(find.text(tr('保存')).last);
      await tester.pumpAndSettle();
      expect(api.updates.last, {'nodeId': '1', 'remark': 'Mine'});

      // Parameters and chained dialer-proxy (picked from existing nodes), through the editor.
      await _tap(tester, find.byKey(const Key('node-edit-params')));
      expect(find.byType(NodeBuilderPage), findsOneWidget);
      await _enter(tester, 'port', '8443');
      await _tap(tester, find.byKey(const Key('node-pick-chain')));
      expect(find.text('Osaka'), findsOneWidget);
      await tester.tap(find.text('Osaka').last);
      await tester.pumpAndSettle();
      await _tap(tester, find.byKey(const Key('node-save')));
      expect(api.updates.last, {
        'nodeId': '1',
        'userPatch': {
          'port': 8443,
          'dialer-proxy': 'Osaka',
          chainDnsKey: {'enabled': true},
        },
      });
      expect(find.byKey(const Key('node-revert')), findsOneWidget);
      expect(find.text('Osaka'), findsOneWidget);

      // Back to the upstream values.
      await _tap(tester, find.byKey(const Key('node-revert')));
      expect(api.updates.last, {'nodeId': '1', 'userPatch': null});
      expect(tester.takeException(), isNull);
    });

    testWidgets('an .ovpn waiting for credentials is sent to the editor, and '
        'saving confirms it', (tester) async {
      final api = _Api();
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      expect(find.byKey(const Key('node-review-9')), findsOneWidget);
      expect(find.text(tr('待补凭证')), findsOneWidget);
      await _openNode(tester, '9');
      expect(find.byKey(const Key('node-review-confirm')), findsNothing);
      await _tap(tester, find.byKey(const Key('node-review-edit')));
      await _reveal(tester, find.byKey(const Key('node-confirm')));
      // The private key is masked until shown.
      final key = find.byKey(const Key('node-ovpn-key-input'));
      await _reveal(tester, key);
      expect(tester.widget<TextField>(key).obscureText, isTrue);
      await _tap(tester, find.byKey(const Key('node-ovpn-key-reveal')));
      expect(tester.widget<TextField>(key).obscureText, isFalse);
      await _tap(tester, find.byKey(const Key('node-save')));
      expect(find.byKey(const Key('node-error')), findsOneWidget);
      expect(api.updates, isEmpty);
      await _enter(tester, 'username', 'me');
      await _tap(tester, find.byKey(const Key('node-save')));
      expect(api.updates.single, {
        'nodeId': '9',
        'userPatch': {'username': 'me'},
        'needsReview': false,
      });
      expect(find.byKey(const Key('node-review-edit')), findsNothing);
    });

    testWidgets('a node to review is confirmed as it is', (tester) async {
      final api = _Api()..review.add('7');
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      expect(find.byKey(const Key('node-review-7')), findsOneWidget);
      await _openNode(tester, '7');
      await _tap(tester, find.byKey(const Key('node-review-confirm')));
      expect(api.updates.single, {'nodeId': '7', 'needsReview': false});
      expect(find.byKey(const Key('node-review-confirm')), findsNothing);
    });

    testWidgets('exports a link, the YAML and what the link loses; an '
        'Xray-only node is explained', (tester) async {
      final api = _Api();
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _openNode(tester, '7');
      await _tap(tester, find.byKey(const Key('node-export')));
      expect(find.byKey(const Key('node-export-link')), findsOneWidget);
      expect(find.byKey(const Key('node-export-yaml')), findsOneWidget);
      expect(find.byKey(const Key('node-export-lost')), findsOneWidget);
      expect(find.textContaining('ip-version'), findsOneWidget);

      String? copied;
      tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        (call) async {
          if (call.method == 'Clipboard.setData') {
            copied = (call.arguments as Map)['text'] as String;
          }
          return null;
        },
      );
      addTearDown(
        () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
          SystemChannels.platform,
          null,
        ),
      );
      await _tap(tester, find.byKey(const Key('node-export-link')));
      expect(copied, 'vless://redacted@tokyo.invalid:443#Tokyo');
      await _tap(tester, find.byKey(const Key('node-export-qr')));
      expect(find.byKey(const Key('node-qr')), findsOneWidget);
      expect(find.byType(CustomPaint), findsWidgets);
      await _tap(tester, find.text('关闭'));
      await _tap(tester, find.byKey(const Key('node-export-yaml-copy')));
      expect(copied, 'name: Tokyo\ntype: vless\n');

      // Another node the daemon cannot export.
      Navigator.of(tester.element(find.byKey(const Key('node-detail')))).pop();
      await tester.pumpAndSettle();
      api.exportError = ApiException(409, 'NotExportable', 'x');
      await _openNode(tester, '9');
      await _tap(tester, find.byKey(const Key('node-export')));
      expect(
        find.text(tr('这个节点只有 Xray 出站，没有 mihomo 参数，不能导出为分享链接或 YAML')),
        findsOneWidget,
      );
    });

    testWidgets('deletes an own node after asking; in use it explains why '
        'not', (tester) async {
      final api = _Api()
        ..deleteError = ApiException(409, 'ProfileInUse', 'in use');
      final c = await _start(api);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _openNode(tester, '7');
      await _tap(tester, find.byKey(const Key('node-delete')));
      await tester.tap(find.text(tr('取消')).last);
      await tester.pumpAndSettle();
      expect(api.calls, isNot(contains('delete 7')));

      await _tap(tester, find.byKey(const Key('node-delete')));
      await tester.tap(find.text(tr('删除')).last);
      await tester.pumpAndSettle();
      expect(api.calls, contains('delete 7'));
      expect(
        find.text(tr('这个节点正被连接使用，或当前部署还没重新加载：先断开连接，或重新应用配置后再删除。')),
        findsOneWidget,
      );

      api.deleteError = null;
      await _tap(tester, find.byKey(const Key('node-delete')));
      await tester.tap(find.text(tr('删除')).last);
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('node-detail')), findsNothing);
      expect(api.own, ['9']);
    });

    testWidgets('archive a stale subscription node from its detail', (
      tester,
    ) async {
      final api = _Api()..stale.add('2');
      final c = await _start(api);
      await c.toggleNodeList(_sub);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _tap(tester, find.byKey(const Key('node-menu-sub:42-2')));
      await _tap(tester, find.byKey(const Key('node-open-sub:42-2')));
      expect(find.byKey(const Key('node-delete')), findsOneWidget);
      await _tap(tester, find.byKey(const Key('node-archive')));
      expect(api.calls, contains('archive 2'));
      expect(find.byKey(const Key('node-detail')), findsNothing);
    });

    testWidgets('a subscription node cannot be deleted', (tester) async {
      final api = _Api();
      final c = await _start(api);
      await c.toggleNodeList(_sub);
      await _pump(tester, c);
      await _open(tester, 'profiles');
      await _tap(tester, find.byKey(const Key('node-menu-sub:42-2')));
      await _tap(tester, find.byKey(const Key('node-open-sub:42-2')));
      expect(find.byKey(const Key('node-detail')), findsOneWidget);
      expect(find.byKey(const Key('node-delete')), findsNothing);
      expect(find.byKey(const Key('node-edit-params')), findsOneWidget);
    });
  });

  testWidgets('an update that changed edited nodes asks for review at once', (
    tester,
  ) async {
    final api = _Api()..reviewOnRefresh = ['1', '2'];
    final c = await _start(api);
    await _pump(tester, c);
    await _open(tester, 'profiles');
    await _tap(tester, find.byKey(Key('profile-refresh-$_sub')));
    expect(api.calls, contains('refresh $_sub'));
    expect(find.byKey(const Key('patch-review')), findsOneWidget);
    expect(find.byKey(const Key('review-node-1')), findsOneWidget);
    expect(find.byKey(const Key('review-node-2')), findsOneWidget);

    await _tap(tester, find.byKey(const Key('review-confirm-1')));
    expect(api.updates.single, {'nodeId': '1', 'needsReview': false});
    expect(find.text(tr('已确认')), findsOneWidget);

    // The other goes to its page to be looked at.
    await _tap(tester, find.byKey(const Key('review-edit-2')));
    expect(find.byKey(const Key('node-detail')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('node-review-confirm')));
    Navigator.of(tester.element(find.byKey(const Key('node-detail')))).pop();
    await tester.pumpAndSettle();
    // Confirmed there: the dialog says so, and there is nothing left.
    expect(find.text(tr('已确认')), findsNWidgets(2));
    expect(find.text(tr('完成')), findsOneWidget);
    await _tap(tester, find.byKey(const Key('patch-review-close')));
    expect(find.byKey(const Key('patch-review')), findsNothing);

    // No review left: no dialog.
    api.reviewOnRefresh = [];
    await _tap(tester, find.byKey(Key('profile-refresh-$_sub')));
    expect(find.byKey(const Key('patch-review')), findsNothing);
    expect(tester.takeException(), isNull);
  });

  testWidgets('a pasted WireGuard .conf or .ovpn is imported as own nodes', (
    tester,
  ) async {
    var clip = '[Interface]\nPrivateKey = x\n[Peer]\nPublicKey = y\n';
    tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
      SystemChannels.platform,
      (call) async =>
          call.method == 'Clipboard.getData' ? {'text': clip} : null,
    );
    addTearDown(
      () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(
        SystemChannels.platform,
        null,
      ),
    );
    final c = await _start(_Api());
    await _pump(tester, c);
    await _open(tester, 'profiles');
    for (final text in [clip, 'client\ndev tun\nremote vpn.invalid 1194\n']) {
      clip = text;
      await tester.tap(find.byKey(const Key('import-dial')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const Key('import-clipboard')));
      await tester.pumpAndSettle();
      expect(find.byKey(const Key('import-links-dialog')), findsOneWidget);
      await tester.tap(find.text(tr('取消')).last);
      await tester.pumpAndSettle();
    }
  });

  testWidgets('a dynamic node is marked and copied into the library', (
    tester,
  ) async {
    final api =
        _Api(
            operations: [
              ..._allOps,
              'compile.preview',
              'library.copyProviderNode',
            ],
          )
          ..active = true
          ..providers = {'Paris': 'air', 'Berlin': 'air', 'Tokyo': 'air'};
    final c = await _start(api);
    await c.selectProfile(_sub);
    await _pump(tester, c);
    await _open(tester, 'proxies');
    expect(find.text('动态'), findsNWidgets(2));
    // The configuration has a node of that name itself.
    expect(find.byKey(const Key('proxy-copy-Tokyo')), findsNothing);
    await tester.tap(find.byKey(const Key('proxy-copy-Paris')));
    await tester.pumpAndSettle();
    expect(api.calls, contains('copy air/Paris'));
    expect(find.text('已把「Paris」复制到节点库'), findsOneWidget);
    await tester.tap(find.byKey(const Key('proxy-copy-Berlin')));
    await tester.pumpAndSettle();
    expect(find.textContaining('不能单独复制'), findsOneWidget);
  });

  testWidgets('the proxies page sorts by delay or name, hides timed-out '
      'nodes with the search, and tags protocol and engine', (tester) async {
    final api = _Api()..active = true;
    final c = await _start(api);
    await c.selectProfile(_sub);
    c.probes.delays
      ..['Tokyo'] = 300
      ..['Osaka'] =
          null // timed out
      ..['Paris'] = 80;
    await _pump(tester, c);
    await _open(tester, 'proxies');

    /// The member tiles in reading order (rows, then columns). The bar at
    /// the bottom also names the current node: each name's topmost text is
    /// its tile.
    List<String> order() {
      final shown = [
        for (final n in ['Tokyo', 'Osaka', 'Paris', 'Berlin'])
          if (find.text(n).evaluate().isNotEmpty)
            (
              n,
              [
                for (final e in find.text(n).evaluate())
                  (e.renderObject! as RenderBox).localToGlobal(Offset.zero),
              ].reduce((a, b) => a.dy <= b.dy ? a : b),
            ),
      ];
      // A selected tile draws its name a little lower in the same row.
      int row(Offset o) => (o.dy / 40).round();
      shown.sort(
        (a, b) => row(a.$2) != row(b.$2)
            ? row(a.$2).compareTo(row(b.$2))
            : a.$2.dx.compareTo(b.$2.dx),
      );
      return [for (final (n, _) in shown) n];
    }

    expect(order(), ['Tokyo', 'Osaka', 'Paris', 'Berlin']);
    expect(find.byKey(const Key('proxy-engine-Tokyo')), findsOneWidget);
    expect(find.text('vless'), findsOneWidget);
    expect(find.text('trojan'), findsOneWidget);

    Future<void> menu(String key) async {
      await tester.tap(find.byKey(const Key('proxy-sort')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(Key(key)));
      await tester.pumpAndSettle();
    }

    // Measured first, untested after them, timed out last.
    await menu('proxy-sort-byDelay');
    expect(order(), ['Paris', 'Tokyo', 'Berlin', 'Osaka']);
    await menu('proxy-sort-byName');
    expect(order(), ['Berlin', 'Osaka', 'Paris', 'Tokyo']);

    // Berlin and Osaka timed out; Osaka is the current choice and stays.
    c.probes.delays['Berlin'] = null;
    await menu('proxy-hide-timeout');
    expect(order(), ['Osaka', 'Paris', 'Tokyo']);

    // With the search.
    await tester.enterText(find.byKey(const Key('proxy-search')), 'o');
    await tester.pumpAndSettle();
    expect(order(), ['Osaka', 'Tokyo']);
    expect(tester.takeException(), isNull);
  });
}
