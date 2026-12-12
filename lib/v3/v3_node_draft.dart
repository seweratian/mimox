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

enum NodeNet { tcp, ws, httpupgrade, grpc, http, xhttp }

enum NodeSec { none, tls, reality }

const ssCiphers = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
  '2022-blake3-chacha20-poly1305',
  'aes-128-gcm',
  'aes-256-gcm',
  'chacha20-ietf-poly1305',
  'xchacha20-ietf-poly1305',
];
const vmessCiphers = ['auto', 'aes-128-gcm', 'chacha20-poly1305', 'none'];
const fingerprints = ['chrome', 'firefox', 'safari', 'ios', 'edge', 'random'];
const xhttpModes = ['auto', 'packet-up', 'stream-up', 'stream-one'];
const httpMethods = ['', 'GET', 'POST', 'HEAD', 'PUT'];
const tuicCongestion = ['bbr', 'cubic', 'new_reno'];
const tuicUdpModes = ['native', 'quic'];
const ssObfsModes = ['', 'http', 'tls'];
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

const _awgKeys = ['jc', 'jmin', 'jmax', 's1', 's2', 'h1', 'h2', 'h3', 'h4'];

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

/// Nested mappings and the sub-fields the form writes; an edit keeps any
/// other sub-field the node had.
const _formSubFields = {
  'ws-opts': ['path', 'headers', 'v2ray-http-upgrade'],
  'grpc-opts': ['grpc-service-name'],
  'http-opts': ['method', 'path', 'headers'],
  'xhttp-opts': ['path', 'host', 'mode'],
  'reality-opts': ['public-key', 'short-id'],
  'ech-opts': ['enable', 'config', 'query-server-name'],
  'plugin-opts': ['mode', 'host'],
  'amnezia-wg-option': _awgKeys,
  'x-front-proxy': ['type', 'server', 'port', 'username', 'password', 'tls'],
};

/// Every top-level field the form writes for some protocol.
const _formFields = {
  'name', 'type', 'server', 'port', 'udp', 'uuid', 'flow', //
  'cipher', 'password', 'username', 'network', 'tls', 'servername', 'sni',
  'client-fingerprint', 'alpn', 'skip-cert-verify', 'fingerprint',
  'reality-opts', 'ech-opts', 'ws-opts', 'grpc-opts', 'http-opts',
  'xhttp-opts', 'plugin', 'plugin-opts', 'ports', 'hop-interval', 'obfs',
  'obfs-password', 'up', 'down', 'congestion-controller', 'udp-relay-mode',
  'private-key', 'public-key', 'pre-shared-key', 'ip', 'ipv6',
  'allowed-ips', 'reserved', 'mtu', 'persistent-keepalive',
  'amnezia-wg-option', 'proto', 'auth', 'ca', 'cert', 'key', 'tls-auth',
  'tls-crypt', 'tls-crypt-v2', 'key-direction', 'x-front-proxy',
};

class V3NodeDraft {
  V3NodeDraft();

  NodeProto proto = NodeProto.vless;
  String name = '', server = '', port = '443';

  // credentials
  String uuid = '', password = '', username = '';
  String ssCipher = ssCiphers.first, vmessCipher = 'auto';
  String ssObfs = '', ssObfsHost = '';
  bool vision = false;

  // transport
  NodeNet net = NodeNet.tcp;
  String path = '', host = '', serviceName = '', xhttpMode = 'auto';
  String httpMethod = '';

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
        if (s['plugin'] == 'obfs') {
          d.ssObfs = _str(opts['mode']);
          d.ssObfsHost = _str(opts['host']);
        }
      case NodeProto.vmess:
        d.vmessCipher = _str(s['cipher'], 'auto');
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
          d
            ..httpMethod = _str(o['method'])
            ..path = _list(o['path']).firstOrNull ?? ''
            ..host = _list(_map(o['headers'])['Host']).firstOrNull ?? '';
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

  List<String> get allowedIps => [
    for (final e in wgAllowedIps.split(','))
      if (e.trim().isNotEmpty) e.trim(),
  ];

  /// The first field the form can see is missing or malformed, or null.
  /// Everything else mimoxd checks on save and explains in its answer.
  String? get problem {
    if (server.trim().isEmpty) return tr('请填写服务器地址');
    final p = int.tryParse(port.trim());
    if (p == null || p <= 0 || p > 65535) return tr('端口要在 1–65535 之间');
    switch (proto) {
      case NodeProto.vless || NodeProto.vmess:
        if (!_uuid.hasMatch(uuid.trim())) return tr('UUID 格式不对');
      case NodeProto.tuic:
        if (!_uuid.hasMatch(uuid.trim())) return tr('UUID 格式不对');
        if (password.isEmpty) return tr('请填写密码');
      case NodeProto.trojan ||
          NodeProto.shadowsocks ||
          NodeProto.hysteria2 ||
          NodeProto.anytls:
        if (password.isEmpty) return tr('请填写密码');
      case NodeProto.wireguard:
        if (wgPrivateKey.trim().isEmpty) return tr('请填写本机私钥');
        if (wgPeerPublicKey.trim().isEmpty) return tr('请填写对端公钥');
        if (wgAddress4.trim().isEmpty && wgAddress6.trim().isEmpty) {
          return tr('请填写本机 IPv4 或 IPv6 地址，例如 10.0.0.2');
        }
        if (allowedIps.isEmpty) return tr('请填写允许的 IP，例如 0.0.0.0/0, ::/0');
        if (allowedIps.any((e) => !_cidr.hasMatch(e))) {
          return tr('允许的 IP 要写成 CIDR，例如 10.0.0.0/8');
        }
        for (final k in _awgKeys) {
          final v = awg[k]!.trim();
          if (v.isNotEmpty && int.tryParse(v) == null) {
            return tr('AmneziaWG {0} 必须填写整数', [k.toUpperCase()]);
          }
        }
      case NodeProto.openvpn:
        if (!ovpnCa.contains('-----BEGIN')) {
          return tr('OpenVPN 需要填写有效的 CA 证书（PEM 格式）');
        }
        if (ovpnCert.trim().isEmpty != ovpnKey.trim().isEmpty) {
          return tr('客户端证书（cert）和私钥（key）必须同时提供');
        }
        if (!ovpnHasAuth) return tr('OpenVPN 需要填写「用户名」或「客户端证书 + 私钥」');
      case NodeProto.socks5 || NodeProto.http:
    }
    if (usesReality) {
      if (realityPublicKey.trim().isEmpty) return tr('请填写 REALITY 公钥');
      if (sni.trim().isEmpty) return tr('REALITY 需要填写 SNI（伪装的网站域名）');
    }
    if (frontType.isNotEmpty) {
      final fp = int.tryParse(frontPort.trim());
      if (frontServer.trim().isEmpty || fp == null || fp <= 0 || fp > 65535) {
        return tr('前置代理需要服务器地址和 1–65535 的端口');
      }
    }
    return null;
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
        if (ssObfs.isNotEmpty) {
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
        final reserved = [
          for (final b in wgReserved.split(','))
            if (b.trim().isNotEmpty) int.tryParse(b.trim()) ?? b.trim(),
        ];
        if (reserved.isNotEmpty) s['reserved'] = reserved;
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
    if (usesTls) {
      final alpns = [
        for (final a in alpn.split(','))
          if (a.trim().isNotEmpty) a.trim(),
      ];
      if (alpns.isNotEmpty) s['alpn'] = alpns;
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
      integer('hop-interval', hopInterval);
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
            'path': [path.trim().isEmpty ? '/' : path.trim()],
            if (host.trim().isNotEmpty)
              'headers': {
                'Host': [host.trim()],
              },
          };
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

  /// [effective] (the node as it runs) with the form's fields replaced by
  /// [toSpec]: fields and sub-fields the form does not write are kept.
  Map<String, Object?> applyTo(Map<String, dynamic> effective) {
    final next = toSpec();
    final out = <String, Object?>{
      for (final e in effective.entries)
        if (!_formFields.contains(e.key) ||
            (e.key == 'udp' && !udpConfigurable) ||
            (e.key == 'tls' && proto == NodeProto.trojan))
          e.key: e.value,
    };
    for (final e in next.entries) {
      final keep = _formSubFields[e.key];
      final old = effective[e.key];
      out[e.key] = keep != null && old is Map && e.value is Map
          ? {
              for (final o in old.entries)
                if (!keep.contains(o.key)) o.key: o.value,
              ...e.value! as Map,
            }
          : e.value;
    }
    return out;
  }

  static final _uuid = RegExp(
    r'^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$',
  );
  static final _cidr = RegExp(r'^[0-9A-Fa-f:.]+/\d{1,3}$');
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
