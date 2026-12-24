// The node a user fills in by hand, as a mihomo spec for
// mimoxd: which protocol, transport and security choices go together, the
// fields each needs, and the spec <-> form round trip that edits keep
// fields the form does not show. mimoxd checks the whole protocol matrix
// on save; [NodeDraft.problem] only catches what a form can see is
// missing, before a request.

import 'dart:convert';
import 'dart:io';

import '../l10n/l10n.dart';

enum NodeProto {
  vless('vless', 'VLESS'),
  vmess('vmess', 'VMess'),
  trojan('trojan', 'Trojan'),
  shadowsocks('ss', 'Shadowsocks'),
  hysteria2('hysteria2', 'Hysteria2'),
  tuic('tuic', 'TUIC v5'),
  anytls('anytls', 'AnyTLS'),
  wireguard('wireguard', 'WireGuard'),
  openvpn('openvpn', 'OpenVPN'),
  socks5('socks5', 'SOCKS5'),
  http('http', 'HTTP');

  const NodeProto(this.type, this.label);

  /// mihomo's `type`.
  final String type;
  final String label;

  static NodeProto? ofType(String type) =>
      values.where((p) => p.type == type).firstOrNull;
}

enum NodeNet { tcp, ws, httpupgrade, grpc, http, h2, xhttp }

enum NodeSec { none, tls, reality }

const ssCiphers = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
  '2022-blake3-chacha20-poly1305',
  'aes-128-gcm',
  'aes-192-gcm',
  'aes-256-gcm',
  'chacha20-ietf-poly1305',
  'xchacha20-ietf-poly1305',
  'none',
];
const vmessCiphers = ['auto', 'aes-128-gcm', 'chacha20-poly1305', 'none'];
const fingerprints = ['chrome', 'firefox', 'safari', 'ios', 'edge', 'random'];
const xhttpModes = ['auto', 'packet-up', 'stream-up', 'stream-one'];
const httpMethods = ['', 'GET', 'POST', 'HEAD', 'PUT'];
const tuicCongestion = ['bbr', 'cubic', 'new_reno'];
const tuicUdpModes = ['native', 'quic'];
const ovpnProtos = ['udp', 'tcp'];
const ovpnCiphers = [
  'AES-256-GCM',
  'AES-128-GCM',
  'AES-192-GCM',
  'CHACHA20-POLY1305',
  'AES-256-CBC',
  'AES-128-CBC',
  'AES-192-CBC',
];
const ovpnAuths = ['SHA256', 'SHA512', 'SHA384', 'SHA1', 'MD5'];
const ovpnControlKeyTypes = ['', 'tls-auth', 'tls-crypt', 'tls-crypt-v2'];

/// The WireGuard default: the whole tunnel.
const wgFullTunnel = '0.0.0.0/0, ::/0';

/// AmneziaWG number fields and their largest value, as mimoxd checks them.
const _awgLimits = {
  'jc': 128,
  'jmin': 1280,
  'jmax': 1280,
  's1': 1280,
  's2': 1280,
  's3': 1280,
  's4': 1280,
  'itime': _awgHeaderMax,
};
const _awgHeaderMax = 4294967295;

/// Message headers: a number, or from AmneziaWG 2 a range.
const _awgHeaders = ['h1', 'h2', 'h3', 'h4'];

/// Packets around a handshake, written as tags.
const _awgPackets = ['i1', 'i2', 'i3', 'i4', 'i5', 'j1', 'j2', 'j3'];
final _awgPacketTags = RegExp(r'^(<[^<>\x00-\x1f]+> *)+$');
final _awgKeys = [..._awgLimits.keys, ..._awgHeaders, ..._awgPackets];

/// Whether AmneziaWG field [key] takes only a number.
bool awgIsNumber(String key) => _awgLimits.containsKey(key);

bool _awgHeaderOk(String v) {
  final ends = [for (final end in v.split('-')) int.tryParse(end)];
  return ends.length <= 2 &&
      ends.every((n) => n != null && n >= 0 && n <= _awgHeaderMax) &&
      ends.first! <= ends.last!;
}

/// The Shadowsocks plugin choice that keeps a plugin the form does not
/// edit (v2ray-plugin, shadow-tls) as it is.
const ssKeepPlugin = 'keep';

/// Transports a protocol can use (empty: the protocol has its own).
List<NodeNet> netsOf(NodeProto p) => switch (p) {
  NodeProto.vless || NodeProto.vmess => NodeNet.values,
  NodeProto.trojan => const [
    NodeNet.tcp,
    NodeNet.ws,
    NodeNet.httpupgrade,
    NodeNet.grpc,
    NodeNet.xhttp,
  ],
  _ => const [],
};

/// Security layers for a protocol over a transport (empty: fixed by the
/// protocol). REALITY runs over tcp, grpc and xhttp only.
List<NodeSec> secsOf(NodeProto p, NodeNet n) {
  final reality = n == NodeNet.tcp || n == NodeNet.grpc || n == NodeNet.xhttp;
  return switch (p) {
    NodeProto.vless => [
      NodeSec.none,
      NodeSec.tls,
      if (reality) NodeSec.reality,
    ],
    NodeProto.vmess => const [NodeSec.none, NodeSec.tls],
    NodeProto.trojan => [NodeSec.tls, if (reality) NodeSec.reality],
    _ => const [],
  };
}

/// The node setting that resolves a chain's landing server names through
/// its front proxy (chain DNS design §3): {enabled, nameservers?: [{url,
/// tls-name?}]}. Only the node's userPatch holds it.
const chainDnsKey = 'x-mimox-chain-dns';

/// The DoH upstreams the compiler uses when a setting lists none; shown,
/// never written.
const chainDnsDefaults = [
  'https://1.1.1.1/dns-query',
  'https://8.8.8.8/dns-query',
];

/// At most this many upstreams in one setting.
const chainDnsMaxUpstreams = 4;

/// One DoH upstream of the chain DNS setting.
class ChainDnsUpstream {
  ChainDnsUpstream([this.url = '', this.tlsName = '']);

  String url;

  /// The certificate's name when it does not carry the IP; '' for none.
  String tlsName;
}

/// A chain DNS setting as stored: whether it is on, null when there is
/// none (off), and its own upstreams, null for [chainDnsDefaults].
({bool? enabled, List<ChainDnsUpstream>? upstreams}) readChainDns(Object? raw) {
  if (raw is! Map || raw['enabled'] is! bool) {
    return (enabled: null, upstreams: null);
  }
  final list = raw['nameservers'];
  return (
    enabled: raw['enabled'] as bool,
    upstreams: list is List
        ? [
            for (final u in list)
              ChainDnsUpstream(_str(_map(u)['url']), _str(_map(u)['tls-name'])),
          ]
        : null,
  );
}

/// [spec] without the chain DNS setting: a node's own spec may carry one
/// from a subscription or import, and only the userPatch is trusted.
Map<String, dynamic> withoutChainDns(Map<String, dynamic> spec) =>
    spec.containsKey(chainDnsKey)
    ? (Map<String, dynamic>.of(spec)..remove(chainDnsKey))
    : spec;

/// Protocols whose TLS is built in (SNI and certificate fields, no choice).
bool hasBuiltinTls(NodeProto p) =>
    p == NodeProto.hysteria2 || p == NodeProto.tuic || p == NodeProto.anytls;

class NodeDraft {
  NodeDraft();

  NodeProto proto = NodeProto.vless;
  String name = '', server = '', port = '443';

  // credentials
  String uuid = '', password = '', username = '';
  String ssCipher = ssCiphers.first, vmessCipher = 'auto', vmessAlterId = '';

  /// '' (no plugin), obfs 'http' / 'tls', or [ssKeepPlugin].
  String ssObfs = '', ssObfsHost = '';

  /// A plugin the form does not edit, kept as read.
  String ssOtherPlugin = '';
  Object? ssOtherOpts;
  bool vision = false;

  // transport
  NodeNet net = NodeNet.tcp;
  String path = '', host = '', serviceName = '', xhttpMode = 'auto';
  String httpMethod = '';

  /// HTTP and HTTP/2 paths and hosts after the first, which the form
  /// shows; kept as read.
  List<String> morePaths = const [], moreHosts = const [];

  // security
  NodeSec sec = NodeSec.reality;
  String sni = '', fingerprint = 'chrome', alpn = '', pinSha256 = '';
  bool insecure = false, echEnable = false;
  String echQueryServerName = '', echConfig = '';
  String realityPublicKey = '', realityShortId = '';

  // hysteria2
  String hopPorts = '', hopInterval = '', obfsPassword = '', up = '', down = '';

  // tuic
  /// The node signs in with a TUIC v4 token, which the form keeps as it is.
  bool tuicToken = false;
  String congestion = 'bbr', udpRelayMode = 'native';

  // wireguard (+ AmneziaWG)
  String wgPrivateKey = '', wgPeerPublicKey = '', wgPreSharedKey = '';
  String wgAddress4 = '', wgAddress6 = '', wgReserved = '', wgMtu = '';
  String wgKeepalive = '', wgAllowedIps = wgFullTunnel;
  final Map<String, String> awg = {for (final k in _awgKeys) k: ''};

  // openvpn
  String ovpnProto = 'udp', ovpnCipher = 'AES-256-GCM', ovpnAuth = 'SHA256';
  String ovpnCa = '', ovpnCert = '', ovpnKey = '';
  String ovpnControlKeyType = '', ovpnKeyDirection = '', ovpnControlKey = '';
  String ovpnMtu = '';

  // socks5 / http
  bool proxyTls = false;

  bool udp = true;

  // Chained front proxy (`dialer-proxy`: name of any existing node or policy group).
  String dialerProxy = '';

  /// VLESS's own encryption, which the form keeps as it is.
  String vlessEncryption = '';

  // Read-only preservation of legacy inline `x-front-proxy` on existing nodes
  // until the user clears it or switches to `dialer-proxy`.
  Map<String, Object?>? legacyFrontProxy;

  /// Chain DNS ([chainDnsKey]): null when the node has no setting, which
  /// reads as off. A chain the user makes turns it on (see [normalize]).
  bool? chainDns;

  /// The setting's own upstreams; null uses [chainDnsDefaults].
  List<ChainDnsUpstream>? chainDnsUpstreams;

  /// The front proxy as read: a different one is a chain the user made.
  String _readDialer = '';

  /// What the form wrote for the node as it was read; an edit changes
  /// only what differs from it (see [applyTo]).
  Map<String, Object?>? _origin;

  /// Every problem the node already had when it was read. An edit of an
  /// upstream node may keep these, but cannot introduce another.
  List<String> originProblems = const [];

  /// Reads a stored spec back into the form. Fields the form does not show
  /// stay in the spec and come back through [applyTo].
  factory NodeDraft.fromSpec(Map<String, dynamic> s) {
    final d = NodeDraft()
      ..proto = NodeProto.ofType(_str(s['type'])) ?? NodeProto.vless
      ..name = _str(s['name'])
      ..server = _str(s['server'])
      ..port = _str(s['port'])
      ..uuid = _str(s['uuid'])
      ..password = _str(s['password'])
      ..username = _str(s['username'])
      ..udp = s['udp'] == true
      ..vision = s['flow'] == 'xtls-rprx-vision'
      ..vlessEncryption = _str(s['encryption'])
      ..fingerprint = _str(s['client-fingerprint'])
      ..alpn = _list(s['alpn']).join(',')
      ..insecure = s['skip-cert-verify'] == true
      ..pinSha256 = _str(s['fingerprint']);
    switch (d.proto) {
      case NodeProto.shadowsocks:
        d.ssCipher = _str(s['cipher'], ssCiphers.first);
        final opts = _map(s['plugin-opts']);
        final plugin = _str(s['plugin']);
        if (plugin == 'obfs') {
          d.ssObfs = _str(opts['mode']);
          d.ssObfsHost = _str(opts['host']);
        } else if (plugin.isNotEmpty) {
          d
            ..ssObfs = ssKeepPlugin
            ..ssOtherPlugin = plugin
            ..ssOtherOpts = s['plugin-opts'];
        }
      case NodeProto.vmess:
        d
          ..vmessCipher = _str(s['cipher'], 'auto')
          ..vmessAlterId = _str(s['alterId']);
      case NodeProto.hysteria2:
        d
          ..hopPorts = _str(s['ports'])
          ..hopInterval = _str(s['hop-interval'])
          ..obfsPassword = _str(s['obfs-password'])
          ..up = _str(s['up'])
          ..down = _str(s['down']);
      case NodeProto.tuic:
        d
          ..tuicToken = _str(s['token']).isNotEmpty
          ..congestion = _str(s['congestion-controller'], 'bbr')
          ..udpRelayMode = _str(s['udp-relay-mode'], 'native');
      case NodeProto.wireguard:
        d
          ..wgPrivateKey = _str(s['private-key'])
          ..wgPeerPublicKey = _str(s['public-key'])
          ..wgPreSharedKey = _str(s['pre-shared-key'])
          ..wgAddress4 = _str(s['ip'])
          ..wgAddress6 = _str(s['ipv6'])
          ..wgAllowedIps = _list(s['allowed-ips']).join(', ')
          ..wgReserved = _list(s['reserved']).join(',')
          ..wgMtu = _str(s['mtu'])
          ..wgKeepalive = _str(s['persistent-keepalive']);
        final opts = _map(s['amnezia-wg-option']);
        for (final k in _awgKeys) {
          d.awg[k] = _str(opts[k]);
        }
      case NodeProto.openvpn:
        d
          ..ovpnProto = _str(s['proto'], 'udp')
          ..ovpnCipher = _str(s['cipher'], 'AES-256-GCM')
          ..ovpnAuth = _str(s['auth'], 'SHA256')
          ..ovpnCa = _str(s['ca'])
          ..ovpnCert = _str(s['cert'])
          ..ovpnKey = _str(s['key'])
          ..ovpnKeyDirection = _str(s['key-direction'])
          ..ovpnMtu = _str(s['mtu']);
        for (final k in ovpnControlKeyTypes.skip(1)) {
          if (s[k] != null) {
            d
              ..ovpnControlKeyType = k
              ..ovpnControlKey = _str(s[k]);
          }
        }
      case NodeProto.socks5 || NodeProto.http:
        d.proxyTls = s['tls'] == true;
      default:
    }
    if (netsOf(d.proto).isNotEmpty) {
      d.net = switch (_str(s['network'])) {
        'ws' when _map(s['ws-opts'])['v2ray-http-upgrade'] == true =>
          NodeNet.httpupgrade,
        'ws' => NodeNet.ws,
        'grpc' => NodeNet.grpc,
        'http' => NodeNet.http,
        'h2' => NodeNet.h2,
        'xhttp' => NodeNet.xhttp,
        _ => NodeNet.tcp,
      };
      final reality = _map(s['reality-opts']);
      d.sec = s['reality-opts'] != null
          ? NodeSec.reality
          : (s['tls'] == true || d.proto == NodeProto.trojan)
          ? NodeSec.tls
          : NodeSec.none;
      d
        ..realityPublicKey = _str(reality['public-key'])
        ..realityShortId = _str(reality['short-id']);
      switch (d.net) {
        case NodeNet.ws || NodeNet.httpupgrade:
          final o = _map(s['ws-opts']);
          d
            ..path = _str(o['path'])
            ..host = _str(_map(o['headers'])['Host']);
        case NodeNet.grpc:
          d.serviceName = _str(_map(s['grpc-opts'])['grpc-service-name']);
        case NodeNet.http:
          final o = _map(s['http-opts']);
          final paths = _list(o['path']);
          final hosts = _list(_map(o['headers'])['Host']);
          d
            ..httpMethod = _str(o['method'])
            ..path = paths.firstOrNull ?? ''
            ..morePaths = paths.skip(1).toList()
            ..host = hosts.firstOrNull ?? ''
            ..moreHosts = hosts.skip(1).toList();
        case NodeNet.h2:
          final o = _map(s['h2-opts']);
          final hosts = _list(o['host']);
          d
            ..path = _str(o['path'])
            ..host = hosts.firstOrNull ?? ''
            ..moreHosts = hosts.skip(1).toList();
        case NodeNet.xhttp:
          final o = _map(s['xhttp-opts']);
          d
            ..path = _str(o['path'])
            ..host = _str(o['host'])
            ..xhttpMode = _str(o['mode'], 'auto');
        case NodeNet.tcp:
      }
    }
    d.sni = _str(s[d._sniKey]);
    final ech = _map(s['ech-opts']);
    d
      ..echEnable = ech['enable'] == true
      ..echConfig = _str(ech['config'])
      ..echQueryServerName = _str(ech['query-server-name']);
    d
      ..dialerProxy = _str(s['dialer-proxy'])
      .._readDialer = d.dialerProxy.trim();
    final chainDns = readChainDns(s[chainDnsKey]);
    d
      ..chainDns = chainDns.enabled
      ..chainDnsUpstreams = chainDns.upstreams;
    if (d.dialerProxy.trim().isEmpty) {
      final front = _map(s['x-front-proxy']);
      if (front.isNotEmpty) {
        d.legacyFrontProxy = Map<String, Object?>.from(front);
      }
    }
    d.normalize();
    d
      .._origin = d.toSpec()
      ..originProblems = List.unmodifiable(d.problems);
    return d;
  }

  /// Keeps the choices consistent after [proto] or [net] changed.
  void normalize() {
    final nets = netsOf(proto);
    if (nets.isNotEmpty && !nets.contains(net)) net = NodeNet.tcp;
    final secs = secsOf(proto, net);
    if (secs.isNotEmpty && !secs.contains(sec)) {
      sec = secs.contains(NodeSec.tls) ? NodeSec.tls : secs.first;
    }
    if (!visionAllowed) vision = false;
    if (!usesTls) echEnable = false;
    if (usesReality) {
      echEnable = false;
      if (fingerprint.trim().isEmpty) fingerprint = 'chrome';
    }
    if (!mihomoOk) {
      dialerProxy = '';
      legacyFrontProxy = null;
    }
    if (hasDialerProxy) legacyFrontProxy = null;
    // A new chain resolves its landing names through the front by default
    // and says so in the patch; a chain as read keeps what it had.
    if (chainDns == null &&
        hasDialerProxy &&
        dialerProxy.trim() != _readDialer) {
      chainDns = true;
    }
    if (requiresUdpFront &&
        hasLegacyFrontProxy &&
        legacyFrontProxy!['type'] == 'http') {
      legacyFrontProxy = null;
    }
    if (!insecureAllowed) insecure = false;
    if (ovpnControlKeyType != 'tls-auth') ovpnKeyDirection = '';
    if (ovpnControlKeyType.isEmpty) ovpnControlKey = '';
  }

  bool get hasTransport => netsOf(proto).isNotEmpty;
  bool get usesTls =>
      hasBuiltinTls(proto) || (hasTransport && sec == NodeSec.tls);
  bool get usesReality => hasTransport && sec == NodeSec.reality;
  bool get hasDialerProxy => dialerProxy.trim().isNotEmpty;
  bool get hasLegacyFrontProxy =>
      legacyFrontProxy != null && legacyFrontProxy!.isNotEmpty;
  bool get hasFrontProxy => hasDialerProxy || hasLegacyFrontProxy;

  /// The upstreams the chain DNS section shows: the node's own, or the
  /// defaults.
  List<ChainDnsUpstream> get chainDnsShown =>
      chainDnsUpstreams ??
      [for (final u in chainDnsDefaults) ChainDnsUpstream(u)];

  /// The node's own upstreams for an edit, starting from the defaults; an
  /// edit of the list makes a setting, off unless it was on.
  List<ChainDnsUpstream> ownChainDnsUpstreams() {
    chainDns ??= false;
    return chainDnsUpstreams ??= chainDnsShown;
  }

  bool get hasAmneziaWg =>
      proto == NodeProto.wireguard &&
      awg.values.any((v) => v.trim().isNotEmpty);

  /// True when the outer handshake requires UDP (HTTP front proxy cannot relay it).
  bool get requiresUdpFront =>
      proto == NodeProto.wireguard ||
      proto == NodeProto.hysteria2 ||
      proto == NodeProto.tuic ||
      (proto == NodeProto.openvpn && ovpnProto != 'tcp');

  /// Skipping TLS certificate verification is only supported by mihomo (Xray
  /// removed allowInsecure and requires pinned SHA-256 instead). Hiding /
  /// clearing it whenever mihomo cannot run the node or a pin is set prevents
  /// zero-core dead ends.
  bool get insecureAllowed => usesTls && mihomoOk && pinSha256.trim().isEmpty;

  String get _echFallbackHost {
    if (sni.trim().isNotEmpty) return sni.trim();
    final s = server.trim();
    if (s.isNotEmpty && !_isAddress(s, v6: false) && !_isAddress(s, v6: true)) {
      return s;
    }
    return '';
  }

  bool get _hasXrayEchSource =>
      echConfig.trim().isNotEmpty ||
      echQueryServerName.trim().isNotEmpty ||
      _echFallbackHost.isNotEmpty;

  /// Why mihomo cannot run this draft, or null.
  String? get mihomoBlocker {
    if ((proto == NodeProto.vmess || proto == NodeProto.trojan) &&
        net == NodeNet.xhttp) {
      return tr('mihomo 的 {0} 不支持 XHTTP', [proto.label]);
    }
    return null;
  }

  bool get _plainVless =>
      proto == NodeProto.vless &&
      sec == NodeSec.none &&
      (vlessEncryption.isEmpty || vlessEncryption == 'none');

  /// Why Xray cannot run this draft, or null (as policy/node.go).
  String? get xrayBlocker {
    switch (proto) {
      case NodeProto.tuic || NodeProto.anytls || NodeProto.openvpn:
        return tr('Xray 没有 {0} 出站', [proto.label]);
      case NodeProto.socks5 || NodeProto.http:
        return tr('MimoX 只用 mihomo 运行 {0} 节点', [proto.label]);
      default:
    }
    if (hasTransport && net == NodeNet.h2) {
      return tr('Xray 不支持 HTTP/2 传输，请用 mihomo 运行');
    }
    if (proto == NodeProto.shadowsocks && ssObfs.isNotEmpty) {
      return tr('Xray 不支持 Shadowsocks 插件，请用 mihomo 运行');
    }
    if (hasAmneziaWg) {
      return tr('Xray 不支持 AmneziaWG 混淆参数，只能用 mihomo 运行');
    }
    if (hasFrontProxy) {
      return tr('链式代理只能由 mihomo 串联，Xray 运行时会绕过它');
    }
    if (proto == NodeProto.hysteria2) {
      for (final b in [up, down]) {
        final bps = _bandwidthBytesPerSec(b);
        if (bps != null && bps > 0 && bps < _xrayMinBrutalBytesPerSec) {
          return tr('Xray 要求带宽至少 0.5 Mbps');
        }
      }
    }
    if (insecure && pinSha256.trim().isEmpty && usesTls) {
      return tr('Xray 已不支持跳过证书验证，可以改填证书指纹');
    }
    if (proto == NodeProto.shadowsocks && ssCipher == 'none') {
      return tr('Xray 已不支持不加密的 Shadowsocks，请用 mihomo 运行');
    }
    if (_plainVless && server.isNotEmpty && !_isPrivateServer(server)) {
      return tr('Xray 不再连接公网上没有加密的 VLESS 服务器，请用 mihomo 运行');
    }
    if (usesTls && echEnable && !_hasXrayEchSource && mihomoOk) {
      return tr('Xray 启用 ECH 时需要填写 SNI、ECH 查询域名或静态配置');
    }
    return null;
  }

  bool get mihomoOk => mihomoBlocker == null;
  bool get xrayOk => xrayBlocker == null;

  /// The engine MimoX recommends (same rule as DecideEngine).
  String get recommended {
    if (!mihomoOk) return 'xray';
    if (!xrayOk) return 'mihomo';
    return net == NodeNet.xhttp && hasTransport ? 'xray' : 'mihomo';
  }

  /// xtls-rprx-vision: VLESS over raw TCP with TLS or REALITY.
  bool get visionAllowed =>
      proto == NodeProto.vless && net == NodeNet.tcp && sec != NodeSec.none;

  /// HTTP has no UDP; Hysteria2, TUIC and OpenVPN always carry it.
  bool get udpConfigurable =>
      proto != NodeProto.http &&
      proto != NodeProto.hysteria2 &&
      proto != NodeProto.tuic &&
      proto != NodeProto.openvpn;

  /// What an own OpenVPN node still needs before it can run.
  bool get ovpnHasAuth =>
      username.trim().isNotEmpty ||
      (ovpnCert.trim().isNotEmpty && ovpnKey.trim().isNotEmpty);

  String get _sniKey => proto == NodeProto.vless || proto == NodeProto.vmess
      ? 'servername'
      : 'sni';

  /// [wgReserved] as three bytes; null when it is not that.
  List<int>? get reserved {
    final parts = wgReserved.split(',').map((b) => int.tryParse(b.trim()));
    return parts.length == 3 &&
            parts.every((b) => b != null && b >= 0 && b <= 255)
        ? [for (final b in parts) b!]
        : null;
  }

  List<String> get allowedIps => [
    for (final e in wgAllowedIps.split(','))
      if (e.trim().isNotEmpty) e.trim(),
  ];

  /// The first field the form can see is missing or malformed, or null.
  /// Everything else mimoxd checks on save and explains in its answer.
  String? get problem => problems.firstOrNull;

  /// All errors the form can see, in display order. Comparing this list
  /// with [originProblems] lets an upstream edit keep old defects without
  /// masking a new one later in the form.
  List<String> get problems {
    final found = <String>[];
    void add(String message) => found.add(message);

    if (!mihomoOk && !xrayOk) add('$mihomoBlocker；$xrayBlocker');
    if (server.trim().isEmpty) add(tr('请填写服务器地址'));
    final p = int.tryParse(port.trim());
    if (p == null || p <= 0 || p > 65535) {
      add(tr('端口要在 1–65535 之间'));
    }

    final mtu = switch (proto) {
      NodeProto.wireguard => wgMtu.trim(),
      NodeProto.openvpn => ovpnMtu.trim(),
      _ => '',
    };
    if (mtu.isNotEmpty) {
      final n = int.tryParse(mtu);
      if (n == null || n < 576 || n > 9000) add(tr('MTU 要在 576–9000 之间'));
    }
    switch (proto) {
      case NodeProto.vless || NodeProto.vmess:
        if (!_uuid.hasMatch(uuid.trim())) add(tr('UUID 格式不对'));
      case NodeProto.tuic:
        if (tuicToken) break;
        if (!_uuid.hasMatch(uuid.trim())) add(tr('UUID 格式不对'));
        if (password.isEmpty) add(tr('请填写密码'));
      case NodeProto.shadowsocks:
        if (ssCipher != 'none' && password.isEmpty) add(tr('请填写密码'));
      case NodeProto.trojan || NodeProto.anytls:
        if (password.isEmpty) add(tr('请填写密码'));
      case NodeProto.hysteria2:
        if (password.isEmpty) add(tr('请填写密码'));
        final hop = hopInterval.trim();
        if (hop.isNotEmpty) {
          final m = RegExp(r'^(\d+)(?:-(\d+))?$').firstMatch(hop);
          final low = int.tryParse(m?.group(1) ?? '');
          final high = m == null || m.group(2) == null
              ? low
              : int.tryParse(m.group(2)!);
          if (low == null || low < 5 || high == null || high < low) {
            add(tr('跳跃间隔要写成至少 5 秒的整数或范围，例如 30 或 30-60'));
          } else if (hopPorts.trim().isEmpty) {
            add(tr('设置跳跃间隔时需要填写端口跳跃'));
          }
        }
      case NodeProto.wireguard:
        if (wgPrivateKey.trim().isEmpty) add(tr('请填写本机私钥'));
        if (wgPeerPublicKey.trim().isEmpty) add(tr('请填写对端公钥'));
        for (final key in [wgPrivateKey, wgPeerPublicKey, wgPreSharedKey]) {
          if (key.trim().isNotEmpty && !_wireGuardKey(key.trim())) {
            add(tr('WireGuard 密钥必须是 32 字节的 Base64 编码'));
            break;
          }
        }
        if (wgAddress4.trim().isEmpty && wgAddress6.trim().isEmpty) {
          add(tr('请填写本机 IPv4 或 IPv6 地址，例如 10.0.0.2'));
        }
        if (wgAddress4.trim().isNotEmpty &&
            !_interfaceAddress(wgAddress4.trim(), v6: false)) {
          add(tr('本机 IPv4 地址不对，例如 10.0.0.2'));
        }
        if (wgAddress6.trim().isNotEmpty &&
            !_interfaceAddress(wgAddress6.trim(), v6: true)) {
          add(tr('本机 IPv6 地址不对，例如 fd00::2'));
        }
        if (allowedIps.isEmpty) {
          add(tr('请填写允许的 IP，例如 0.0.0.0/0, ::/0'));
        } else if (!allowedIps.every(_isCidr)) {
          add(tr('允许的 IP 要写成 CIDR，例如 10.0.0.0/8'));
        }
        if (wgReserved.trim().isNotEmpty && reserved == null) {
          add(tr('Reserved 要写成 3 个 0–255 的整数，例如 1,2,3'));
        }
        for (final MapEntry(key: k, value: limit) in _awgLimits.entries) {
          final v = awg[k]!.trim();
          final n = int.tryParse(v);
          if (v.isNotEmpty && (n == null || n < 0 || n > limit)) {
            add(tr('AmneziaWG {0} 要填 0–{1} 的整数', [k.toUpperCase(), limit]));
          }
        }
        for (final k in _awgHeaders) {
          final v = awg[k]!.trim();
          if (v.isNotEmpty && !_awgHeaderOk(v)) {
            add(
              tr('AmneziaWG {0} 要填 0–{1} 的整数，或 100-200 这样的范围', [
                k.toUpperCase(),
                _awgHeaderMax,
              ]),
            );
          }
        }
        for (final k in _awgPackets) {
          final v = awg[k]!.trim();
          if (v.isNotEmpty && !_awgPacketTags.hasMatch(v)) {
            add(
              tr('AmneziaWG {0} 要写成标签，例如 <b 0x0a1b><r 16>', [k.toUpperCase()]),
            );
          }
        }
        final jmin = int.tryParse(awg['jmin']!.trim());
        final jmax = int.tryParse(awg['jmax']!.trim());
        if (jmin != null && jmax != null && jmin > jmax) {
          add(tr('AmneziaWG JMIN 不能大于 JMAX'));
        }
      case NodeProto.openvpn:
        if (ovpnControlKeyType.isNotEmpty && ovpnControlKey.trim().isEmpty) {
          add(tr('请填写控制通道密钥'));
        }
        if (!ovpnCa.contains('-----BEGIN CERTIFICATE-----') ||
            !ovpnCa.contains('-----END CERTIFICATE-----')) {
          add(tr('OpenVPN 需要填写有效的 CA 证书（PEM 格式）'));
        }
        if (ovpnCert.trim().isEmpty != ovpnKey.trim().isEmpty) {
          add(tr('客户端证书（cert）和私钥（key）必须同时提供'));
        }
        if (!ovpnHasAuth) {
          add(tr('OpenVPN 需要填写「用户名」或「客户端证书 + 私钥」'));
        }
      case NodeProto.socks5 || NodeProto.http:
    }

    if (usesTls && echEnable && !mihomoOk && !_hasXrayEchSource) {
      add(tr('Xray 启用 ECH 时需要填写 SNI、ECH 查询域名或静态配置'));
    }
    if (usesReality) {
      if (realityPublicKey.trim().isEmpty) add(tr('请填写 REALITY 公钥'));
      if (sni.trim().isEmpty) {
        add(tr('REALITY 需要填写 SNI（伪装的网站域名）'));
      }
    }
    if (hasDialerProxy &&
        name.trim().isNotEmpty &&
        dialerProxy.trim() == name.trim()) {
      add(tr('链式前置代理不能指向节点自身'));
    }
    if (chainDnsUpstreams case final list?) {
      if (list.isEmpty || list.length > chainDnsMaxUpstreams) {
        add(tr('落地域名解析需要 1 到 4 个 DoH 上游'));
      }
      for (var i = 0; i < list.length; i++) {
        if (_chainDnsProblem(list[i], i + 1) case final p?) add(p);
      }
    }
    return found;
  }

  /// The mihomo spec the form describes.
  Map<String, Object?> toSpec() {
    final s = <String, Object?>{
      'name': name.trim().isNotEmpty
          ? name.trim()
          : '${server.trim()}:${port.trim()}',
      'type': proto.type,
      'server': server.trim(),
      'port': int.tryParse(port.trim()),
      if (udpConfigurable && udp) 'udp': true,
    };
    void text(String key, String value) {
      if (value.trim().isNotEmpty) s[key] = value.trim();
    }

    void integer(String key, String value) {
      final v = int.tryParse(value.trim());
      if (v != null) s[key] = v;
    }

    switch (proto) {
      case NodeProto.vless:
        s['uuid'] = uuid.trim();
        if (vision) s['flow'] = 'xtls-rprx-vision';
      case NodeProto.vmess:
        s
          ..['uuid'] = uuid.trim()
          ..['cipher'] = vmessCipher;
        integer('alterId', vmessAlterId);
      case NodeProto.trojan || NodeProto.anytls || NodeProto.hysteria2:
        s['password'] = password;
      case NodeProto.tuic:
        s
          ..['uuid'] = uuid.trim()
          ..['password'] = password
          ..['congestion-controller'] = congestion
          ..['udp-relay-mode'] = udpRelayMode;
      case NodeProto.shadowsocks:
        s
          ..['cipher'] = ssCipher
          ..['password'] = password;
        if (ssObfs == ssKeepPlugin) {
          s['plugin'] = ssOtherPlugin;
          if (ssOtherOpts != null) s['plugin-opts'] = ssOtherOpts;
        } else if (ssObfs.isNotEmpty) {
          s
            ..['plugin'] = 'obfs'
            ..['plugin-opts'] = {
              'mode': ssObfs,
              if (ssObfsHost.trim().isNotEmpty) 'host': ssObfsHost.trim(),
            };
        }
      case NodeProto.wireguard:
        s
          ..['private-key'] = wgPrivateKey.trim()
          ..['public-key'] = wgPeerPublicKey.trim()
          ..['allowed-ips'] = allowedIps;
        text('pre-shared-key', wgPreSharedKey);
        text('ip', wgAddress4);
        text('ipv6', wgAddress6);
        integer('mtu', wgMtu);
        integer('persistent-keepalive', wgKeepalive);
        if (reserved case final r?) s['reserved'] = r;
        final opts = <String, Object>{
          for (final k in _awgKeys)
            if (awg[k]!.trim() case final v when v.isNotEmpty)
              k: int.tryParse(v) ?? v,
        };
        if (opts.isNotEmpty) s['amnezia-wg-option'] = opts;
      case NodeProto.openvpn:
        s
          ..['proto'] = ovpnProto
          ..['cipher'] = ovpnCipher
          ..['auth'] = ovpnAuth
          ..['ca'] = ovpnCa.trim();
        text('cert', ovpnCert);
        text('key', ovpnKey);
        text('username', username);
        if (password.isNotEmpty) s['password'] = password;
        if (ovpnControlKeyType.isNotEmpty) {
          s[ovpnControlKeyType] = ovpnControlKey.trim();
        }
        integer('key-direction', ovpnKeyDirection);
        integer('mtu', ovpnMtu);
      case NodeProto.socks5 || NodeProto.http:
        text('username', username);
        if (password.isNotEmpty) s['password'] = password;
        if (proxyTls) s['tls'] = true;
    }
    if (hasTransport) _transport(s);
    if (usesTls || usesReality) {
      text(_sniKey, sni);
      if (proto != NodeProto.hysteria2 && proto != NodeProto.tuic) {
        text('client-fingerprint', fingerprint);
      }
    }
    if (usesTls || (usesReality && alpn.trim().isNotEmpty)) {
      final alpns = [
        for (final a in alpn.split(','))
          if (a.trim().isNotEmpty) a.trim(),
      ];
      if (alpns.isNotEmpty) s['alpn'] = alpns;
    }
    if (usesTls) {
      text('fingerprint', pinSha256.replaceAll(':', ''));
      if (insecure && insecureAllowed) s['skip-cert-verify'] = true;
      if (echEnable) {
        s['ech-opts'] = {
          'enable': true,
          if (echConfig.trim().isNotEmpty) 'config': echConfig.trim(),
          if (echQueryServerName.trim().isNotEmpty)
            'query-server-name': echQueryServerName.trim(),
        };
      }
    }
    if (proto == NodeProto.hysteria2) {
      text('ports', hopPorts);
      // mimoxd takes it as text: "30" or a range "30-60".
      text('hop-interval', hopInterval);
      if (obfsPassword.isNotEmpty) {
        s
          ..['obfs'] = 'salamander'
          ..['obfs-password'] = obfsPassword;
      }
      text('up', up);
      text('down', down);
    }
    if (hasDialerProxy) {
      s['dialer-proxy'] = dialerProxy.trim();
    } else if (hasLegacyFrontProxy) {
      s['x-front-proxy'] = Map<String, Object?>.from(legacyFrontProxy!);
    }
    if (chainDns case final on?) {
      s[chainDnsKey] = {
        'enabled': on,
        if (chainDnsUpstreams case final list?)
          'nameservers': [
            for (final u in list)
              {
                'url': u.url.trim(),
                if (u.tlsName.trim().isNotEmpty) 'tls-name': u.tlsName.trim(),
              },
          ],
      };
    }
    return s;
  }

  void _transport(Map<String, Object?> s) {
    void opts(String key, Map<String, Object?> value) {
      if (value.isNotEmpty) s[key] = value;
    }

    switch (net) {
      case NodeNet.tcp:
        break;
      case NodeNet.ws || NodeNet.httpupgrade:
        s['network'] = 'ws';
        opts('ws-opts', {
          if (path.trim().isNotEmpty) 'path': path.trim(),
          if (host.trim().isNotEmpty) 'headers': {'Host': host.trim()},
          if (net == NodeNet.httpupgrade) 'v2ray-http-upgrade': true,
        });
      case NodeNet.grpc:
        s['network'] = 'grpc';
        opts('grpc-opts', {
          if (serviceName.trim().isNotEmpty)
            'grpc-service-name': serviceName.trim(),
        });
      case NodeNet.http:
        s
          ..['network'] = 'http'
          ..['http-opts'] = {
            if (httpMethod.isNotEmpty) 'method': httpMethod,
            'path': [path.trim().isEmpty ? '/' : path.trim(), ...morePaths],
            if (host.trim().isNotEmpty || moreHosts.isNotEmpty)
              'headers': {
                'Host': [if (host.trim().isNotEmpty) host.trim(), ...moreHosts],
              },
          };
      case NodeNet.h2:
        s['network'] = 'h2';
        opts('h2-opts', {
          if (host.trim().isNotEmpty || moreHosts.isNotEmpty)
            'host': [if (host.trim().isNotEmpty) host.trim(), ...moreHosts],
          if (path.trim().isNotEmpty) 'path': path.trim(),
        });
      case NodeNet.xhttp:
        s
          ..['network'] = 'xhttp'
          ..['xhttp-opts'] = <String, Object?>{
            if (path.trim().isNotEmpty) 'path': path.trim(),
            if (host.trim().isNotEmpty) 'host': host.trim(),
            'mode': xhttpMode,
          };
    }
    // Trojan's TLS is built in; VLESS and VMess turn it on.
    if (sec != NodeSec.none && proto != NodeProto.trojan) s['tls'] = true;
    if (sec == NodeSec.reality) {
      s['reality-opts'] = {
        'public-key': realityPublicKey.trim(),
        if (realityShortId.trim().isNotEmpty) 'short-id': realityShortId.trim(),
      };
    }
  }

  /// [effective] (the node as it runs) with what the form changed since
  /// it was read: a field the form writes as it read it keeps the node's
  /// own value (an explicit false, an omitted default, a header or plugin
  /// the form does not show), so an edit touches only what the user did.
  Map<String, Object?> applyTo(Map<String, dynamic> effective) {
    final origin = _origin ?? const <String, Object?>{};
    final next = toSpec();
    final out = _carry(effective, origin, next);

    // These mappings are single feature scopes, not independently useful
    // extension bags. Turning the feature off must remove the whole map;
    // otherwise hidden keys can leave an invalid partial feature behind.
    for (final key in const [
      'x-front-proxy',
      'plugin-opts',
      'reality-opts',
      'ech-opts',
      'xhttp-opts',
      'amnezia-wg-option',
    ]) {
      if (origin.containsKey(key) && !next.containsKey(key)) out.remove(key);
    }
    if (origin.containsKey('plugin') && !next.containsKey('plugin')) {
      out
        ..remove('plugin')
        ..remove('plugin-opts');
    }
    return out;
  }

  static final _uuid = RegExp(
    r'^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$',
  );
}

/// What is wrong with a chain DNS upstream, as catalog.CheckChainDNS sees
/// it, or null; [n] is the upstream's number. mimoxd checks again on save.
String? _chainDnsProblem(ChainDnsUpstream u, int n) {
  final raw = u.url.trim();
  final scheme = raw.indexOf('://');
  if (scheme < 0 || raw.substring(0, scheme).toLowerCase() != 'https') {
    return tr('DoH 上游 {0}：地址要以 https:// 开头', [n]);
  }
  if (raw.contains(RegExp(r'[#?\s]'))) {
    return tr('DoH 上游 {0}：地址不能带空格、查询串（?）或片段（#）', [n]);
  }
  final rest = raw.substring(scheme + 3);
  final slash = rest.indexOf('/');
  final authority = slash < 0 ? rest : rest.substring(0, slash);
  if (authority.contains('@')) return tr('DoH 上游 {0}：地址不能带用户名', [n]);
  final badHost = tr('DoH 上游 {0}：主机要写 IPv4 或 [IPv6] 地址，不能写域名', [n]);
  String? port;
  if (authority.startsWith('[')) {
    final close = authority.indexOf(']');
    if (close < 0 || !_ipv6Literal(authority.substring(1, close))) {
      return badHost;
    }
    final after = authority.substring(close + 1);
    if (after.isNotEmpty && !after.startsWith(':')) return badHost;
    if (after.isNotEmpty) port = after.substring(1);
  } else {
    final colon = authority.indexOf(':');
    if (!_ipv4.hasMatch(
      colon < 0 ? authority : authority.substring(0, colon),
    )) {
      return badHost;
    }
    if (colon >= 0) port = authority.substring(colon + 1);
  }
  if (port != null) {
    final p = RegExp(r'^\d{1,5}$').hasMatch(port) ? int.parse(port) : 0;
    if (p < 1 || p > 65535) return tr('DoH 上游 {0}：端口要在 1–65535 之间', [n]);
  }
  if (slash < 0 || rest.substring(slash) == '/') {
    return tr('DoH 上游 {0}：地址要带路径，例如 /dns-query', [n]);
  }
  final name = u.tlsName.trim();
  if (name.isNotEmpty && !_dnsHostName(name)) {
    return tr('DoH 上游 {0}：证书名称要写域名，不能是 IP 或通配符', [n]);
  }
  return null;
}

/// An IPv4 address as netip.ParseAddr reads it: no leading zeros.
final _ipv4 = RegExp(
  r'^((25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)$',
);

/// An IPv6 address without a zone.
bool _ipv6Literal(String s) {
  if (s.contains('%')) return false;
  try {
    Uri.parseIPv6Address(s);
    return true;
  } on FormatException {
    return false;
  }
}

/// A DNS host name as catalog.dnsHostName takes it: plain labels, no
/// wildcard, no trailing dot, never an IP, the last label not all digits.
bool _dnsHostName(String name) {
  if (name.length > 253 || _ipv4.hasMatch(name) || _ipv6Literal(name)) {
    return false;
  }
  final labels = name.toLowerCase().split('.');
  final label = RegExp(r'^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$');
  return labels.every(label.hasMatch) &&
      !RegExp(r'^\d+$').hasMatch(labels.last);
}

/// Xray's Hysteria2 Brutal minimum bandwidth (0.5 Mbps = 62,500 B/s).
const _xrayMinBrutalBytesPerSec = 62500.0;

double? _bandwidthBytesPerSec(String raw) {
  final t = raw.trim();
  if (t.isEmpty) return null;
  final m = RegExp(
    r'^([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?)(bps|b)?$',
    caseSensitive: false,
  ).firstMatch(t);
  if (m == null) return null;
  final n = double.tryParse(m.group(1)!);
  if (n == null) return null;
  final scale = switch ((m.group(2) ?? '').toLowerCase()) {
    'k' => 1e3,
    'm' => 1e6,
    'g' => 1e9,
    't' => 1e12,
    _ => (m.group(3) ?? '').isEmpty ? 1e6 : 1.0,
  };
  final unit = (m.group(3) ?? 'mbps').toLowerCase();
  final bytes = unit == 'b' ? n * scale : (n * scale) / 8.0;
  return bytes;
}

/// An IP address of its family; with [prefix], one with a prefix length.
bool _wireGuardKey(String key) {
  if (!RegExp(r'^[a-zA-Z0-9+/_-]{43}=?$').hasMatch(key)) return false;
  try {
    return base64.decode(key).length == 32;
  } on FormatException {
    return false;
  }
}

/// A server Xray still connects to without encryption (as
/// policy/xray_engine.go).
bool _isPrivateServer(String server) {
  final host = server
      .trim()
      .toLowerCase()
      .replaceAll(RegExp(r'^\[|\]$'), '')
      .replaceFirst(RegExp(r'\.$'), '');
  final ip = InternetAddress.tryParse(host);
  if (ip == null) {
    return RegExp(
      r'^([a-z]([a-z0-9-]{0,61}[a-z0-9])?|(.*\.)?(lan|localdomain|example|invalid|localhost|test|local|home\.arpa|internal))$',
    ).hasMatch(host);
  }
  final b = ip.rawAddress;
  if (b.length == 16) {
    return ip.isLoopback || ip.isLinkLocal || b[0] & 0xfe == 0xfc;
  }
  return ip.isLoopback ||
      ip.isLinkLocal ||
      b[0] == 10 ||
      b[0] == 172 && b[1] & 0xf0 == 16 ||
      b[0] == 192 && b[1] == 168;
}

bool _isAddress(String s, {required bool v6}) {
  try {
    if (!v6) {
      Uri.parseIPv4Address(s);
      return true;
    }
    final bytes = Uri.parseIPv6Address(s);
    // netip.Addr.Is4In6 is rejected by mimoxd for an IPv6 interface.
    return !(bytes.take(10).every((b) => b == 0) &&
        bytes[10] == 0xff &&
        bytes[11] == 0xff);
  } on FormatException {
    return false;
  }
}

/// A WireGuard interface address: a host of its family, with or without a
/// prefix length (mimoxd reads the address of a prefix).
bool _interfaceAddress(String s, {required bool v6}) {
  final slash = s.indexOf('/');
  if (slash < 0) return _isAddress(s, v6: v6);
  final bits = int.tryParse(s.substring(slash + 1));
  return bits != null &&
      bits >= 0 &&
      bits <= (v6 ? 128 : 32) &&
      _isAddress(s.substring(0, slash), v6: v6);
}

/// A CIDR prefix of either family.
bool _isCidr(String s) {
  final slash = s.indexOf('/');
  return slash > 0 &&
      _interfaceAddress(s, v6: s.contains(':')) &&
      s.substring(slash + 1).isNotEmpty;
}

/// [effective] with the changes from [origin] to [next]: a key the two
/// agree on keeps [effective]'s value; a changed mapping is merged key by
/// key, so keys the form never wrote survive.
Map<String, Object?> _carry(Map effective, Map origin, Map next) {
  final out = Map<String, Object?>.of(effective.cast<String, Object?>());
  for (final k in {...origin.keys, ...next.keys}) {
    final inOrigin = origin.containsKey(k), inNext = next.containsKey(k);
    final o = origin[k], n = next[k], e = out[k];
    if (inOrigin == inNext && _same(o, n)) continue;
    if (e is Map && (o is Map || !inOrigin) && (n is Map || !inNext)) {
      final merged = _carry(e, (o ?? const {}) as Map, (n ?? const {}) as Map);
      if (merged.isEmpty && !inNext) {
        out.remove(k);
      } else {
        out[k as String] = merged;
      }
    } else if (!inNext) {
      out.remove(k);
    } else {
      out[k as String] = n;
    }
  }
  return out;
}

String _str(Object? v, [String fallback = '']) =>
    v == null ? fallback : (v is String ? v : '$v');

List<String> _list(Object? v) => v is List
    ? [for (final e in v) '$e']
    : (v is String && v.isNotEmpty ? [v] : const []);

Map<String, dynamic> _map(Object? v) =>
    v is Map ? v.cast<String, dynamic>() : const {};

/// JSON values are equal: same scalars, lists in order, maps by key.
bool _same(Object? a, Object? b) {
  if (a is Map && b is Map) {
    return a.length == b.length &&
        a.entries.every(
          (e) => b.containsKey(e.key) && _same(e.value, b[e.key]),
        );
  }
  if (a is List && b is List) {
    if (a.length != b.length) return false;
    for (var i = 0; i < a.length; i++) {
      if (!_same(a[i], b[i])) return false;
    }
    return true;
  }
  return a == b;
}

/// RFC 7386: [base] with this patch applied.
Map<String, Object?> mergePatch(
  Map<String, dynamic> base,
  Map<String, dynamic>? patch,
) {
  final out = Map<String, Object?>.of(base);
  for (final e in (patch ?? const {}).entries) {
    final old = out[e.key];
    if (e.value == null) {
      out.remove(e.key);
    } else if (e.value is Map && old is Map) {
      out[e.key] = mergePatch(
        old.cast<String, dynamic>(),
        (e.value as Map).cast<String, dynamic>(),
      );
    } else {
      out[e.key] = e.value;
    }
  }
  return out;
}

/// Keep explicit overrides even if a later subscription refresh happens to
/// match them. Only replace fields whose effective value the user edited.
Map<String, Object?> editPatch(
  Map<String, dynamic> base,
  Map<String, dynamic>? existing,
  Map<String, dynamic> before,
  Map<String, dynamic> after,
) {
  final out = diffPatch(base, after);
  for (final entry in (existing ?? const <String, dynamic>{}).entries) {
    final k = entry.key;
    if (before.containsKey(k) == after.containsKey(k) &&
        _same(before[k], after[k])) {
      out[k] = entry.value;
    } else if (entry.value is Map &&
        base[k] is Map &&
        before[k] is Map &&
        after[k] is Map) {
      final sub = editPatch(
        _map(base[k]),
        _map(entry.value),
        _map(before[k]),
        _map(after[k]),
      );
      if (sub.isNotEmpty) out[k] = sub;
    }
  }
  return out;
}

/// RFC 7386: the merge patch that turns [base] into [target] (null removes
/// a field, mappings recurse, lists are replaced whole).
Map<String, Object?> diffPatch(
  Map<String, dynamic> base,
  Map<String, dynamic> target,
) {
  final out = <String, Object?>{
    for (final k in base.keys)
      if (!target.containsKey(k)) k: null,
  };
  for (final e in target.entries) {
    final old = base[e.key];
    if (old is Map && e.value is Map) {
      final sub = diffPatch(
        old.cast<String, dynamic>(),
        (e.value as Map).cast<String, dynamic>(),
      );
      if (sub.isNotEmpty) out[e.key] = sub;
    } else if (!base.containsKey(e.key) || !_same(old, e.value)) {
      out[e.key] = e.value;
    }
  }
  return out;
}

/// How a node's `engine` reads in a tag: who runs it, or 自动.
String engineLabel(String engine) => switch (engine) {
  'xray' || 'auto:xray' => 'Xray',
  'mihomo' => 'mihomo',
  _ => tr('自动'),
};
