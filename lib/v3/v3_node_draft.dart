// The node a user fills in by hand (1.0.x F-PRX-7), as a mihomo spec for
// mimoxd: which protocol, transport and security choices go together, the
// fields each needs, and the spec <-> form round trip that edits keep
// fields the form does not show. mimoxd checks the whole protocol matrix
// on save; [V3NodeDraft.problem] only catches what a form can see is
// missing, before a request.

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

/// Front proxies a node can dial through (`x-front-proxy`): '' for none.
const frontProxyTypes = ['', 'http', 'https', 'socks5'];

/// The WireGuard default: the whole tunnel.
const wgFullTunnel = '0.0.0.0/0, ::/0';

/// AmneziaWG fields and their largest value, as mimoxd checks them.
const _awgLimits = {
  'jc': 128,
  'jmin': 1280,
  'jmax': 1280,
  's1': 1280,
  's2': 1280,
  'h1': 4294967295,
  'h2': 4294967295,
  'h3': 4294967295,
  'h4': 4294967295,
};
final _awgKeys = _awgLimits.keys.toList();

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

/// Protocols whose TLS is built in (SNI and certificate fields, no choice).
bool hasBuiltinTls(NodeProto p) =>
    p == NodeProto.hysteria2 || p == NodeProto.tuic || p == NodeProto.anytls;

class V3NodeDraft {
  V3NodeDraft();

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

  // front proxy (x-front-proxy)
  String frontType = '', frontServer = '', frontPort = '';
  String frontUser = '', frontPassword = '';

  /// What the form wrote for the node as it was read; an edit changes
  /// only what differs from it (see [applyTo]).
  Map<String, Object?>? _origin;

  /// Every problem the node already had when it was read. An edit of an
  /// upstream node may keep these, but cannot introduce another.
  List<String> originProblems = const [];

  /// Reads a stored spec back into the form. Fields the form does not show
  /// stay in the spec and come back through [applyTo].
  factory V3NodeDraft.fromSpec(Map<String, dynamic> s) {
    final d = V3NodeDraft()
      ..proto = NodeProto.ofType(_str(s['type'])) ?? NodeProto.vless
      ..name = _str(s['name'])
      ..server = _str(s['server'])
      ..port = _str(s['port'])
      ..uuid = _str(s['uuid'])
      ..password = _str(s['password'])
      ..username = _str(s['username'])
      ..udp = s['udp'] == true
      ..vision = s['flow'] == 'xtls-rprx-vision'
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
    final front = _map(s['x-front-proxy']);
    if (front.isNotEmpty) {
      final type = _str(front['type']);
      d
        ..frontType = type == 'http' && front['tls'] == true ? 'https' : type
        ..frontServer = _str(front['server'])
        ..frontPort = _str(front['port'])
        ..frontUser = _str(front['username'])
        ..frontPassword = _str(front['password']);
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
    if (usesReality) echEnable = false;
    if (ovpnControlKeyType != 'tls-auth') ovpnKeyDirection = '';
    if (ovpnControlKeyType.isEmpty) ovpnControlKey = '';
  }

  bool get hasTransport => netsOf(proto).isNotEmpty;
  bool get usesTls =>
      hasBuiltinTls(proto) || (hasTransport && sec == NodeSec.tls);
  bool get usesReality => hasTransport && sec == NodeSec.reality;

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

    if (server.trim().isEmpty) add(tr('请填写服务器地址'));
    final p = int.tryParse(port.trim());
    if (p == null || p <= 0 || p > 65535) {
      add(tr('端口要在 1–65535 之间'));
    }

    switch (proto) {
      case NodeProto.vless || NodeProto.vmess:
        if (!_uuid.hasMatch(uuid.trim())) add(tr('UUID 格式不对'));
      case NodeProto.tuic:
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
        final jmin = int.tryParse(awg['jmin']!.trim());
        final jmax = int.tryParse(awg['jmax']!.trim());
        if (jmin != null && jmax != null && jmin > jmax) {
          add(tr('AmneziaWG JMIN 不能大于 JMAX'));
        }
      case NodeProto.openvpn:
        if (!ovpnCa.contains('-----BEGIN')) {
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

    if (usesReality) {
      if (realityPublicKey.trim().isEmpty) add(tr('请填写 REALITY 公钥'));
      if (sni.trim().isEmpty) {
        add(tr('REALITY 需要填写 SNI（伪装的网站域名）'));
      }
    }
    if (frontType.isNotEmpty) {
      final fp = int.tryParse(frontPort.trim());
      if (frontServer.trim().isEmpty || fp == null || fp <= 0 || fp > 65535) {
        add(tr('前置代理需要服务器地址和 1–65535 的端口'));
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
        final opts = {
          for (final k in _awgKeys) k: ?int.tryParse(awg[k]!.trim()),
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
    if (usesTls || usesReality) {
      final alpns = [
        for (final a in alpn.split(','))
          if (a.trim().isNotEmpty) a.trim(),
      ];
      if (alpns.isNotEmpty) s['alpn'] = alpns;
    }
    if (usesTls) {
      text('fingerprint', pinSha256.replaceAll(':', ''));
      if (insecure) s['skip-cert-verify'] = true;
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
    if (frontType.isNotEmpty) {
      s['x-front-proxy'] = {
        'type': frontType == 'socks5' ? 'socks5' : 'http',
        'server': frontServer.trim(),
        'port': int.tryParse(frontPort.trim()),
        if (frontUser.trim().isNotEmpty) 'username': frontUser.trim(),
        if (frontPassword.isNotEmpty) 'password': frontPassword,
        if (frontType == 'https') 'tls': true,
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
                'Host': [
                  if (host.trim().isNotEmpty) host.trim(),
                  ...moreHosts,
                ],
              },
          };
      case NodeNet.h2:
        s['network'] = 'h2';
        opts('h2-opts', {
          if (host.trim().isNotEmpty || moreHosts.isNotEmpty)
            'host': [
              if (host.trim().isNotEmpty) host.trim(),
              ...moreHosts,
            ],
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

/// An IP address of its family; with [prefix], one with a prefix length.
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
).firstMatch(hop);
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
        final jmin = int.tryParse(awg['jmin']!.trim());
        final jmax = int.tryParse(awg['jmax']!.trim());
        if (jmin != null && jmax != null && jmin > jmax) {
          add(tr('AmneziaWG JMIN 不能大于 JMAX'));
        }
      case NodeProto.openvpn:
        if (!ovpnCa.contains('-----BEGIN')) {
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

    if (usesReality) {
      if (realityPublicKey.trim().isEmpty) add(tr('请填写 REALITY 公钥'));
      if (sni.trim().isEmpty) {
        add(tr('REALITY 需要填写 SNI（伪装的网站域名）'));
      }
    }
    if (frontType.isNotEmpty) {
      final fp = int.tryParse(frontPort.trim());
      if (frontServer.trim().isEmpty || fp == null || fp <= 0 || fp > 65535) {
        add(tr('前置代理需要服务器地址和 1–65535 的端口'));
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
        final opts = {
          for (final k in _awgKeys) k: ?int.tryParse(awg[k]!.trim()),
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
    if (usesTls || usesReality) {
      final alpns = [
        for (final a in alpn.split(','))
          if (a.trim().isNotEmpty) a.trim(),
      ];
      if (alpns.isNotEmpty) s['alpn'] = alpns;
    }
    if (usesTls) {
      text('fingerprint', pinSha256.replaceAll(':', ''));
      if (insecure) s['skip-cert-verify'] = true;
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
    if (frontType.isNotEmpty) {
      s['x-front-proxy'] = {
        'type': frontType == 'socks5' ? 'socks5' : 'http',
        'server': frontServer.trim(),
        'port': int.tryParse(frontPort.trim()),
        if (frontUser.trim().isNotEmpty) 'username': frontUser.trim(),
        if (frontPassword.isNotEmpty) 'password': frontPassword,
        if (frontType == 'https') 'tls': true,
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
                'Host': [
                  if (host.trim().isNotEmpty) host.trim(),
                  ...moreHosts,
                ],
              },
          };
      case NodeNet.h2:
        s['network'] = 'h2';
        opts('h2-opts', {
          if (host.trim().isNotEmpty || moreHosts.isNotEmpty)
            'host': [
              if (host.trim().isNotEmpty) host.trim(),
              ...moreHosts,
            ],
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

/// An IP address of its family; with [prefix], one with a prefix length.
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
