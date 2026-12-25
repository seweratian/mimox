// The node parameter form: protocol, server and credentials, transport, security, the
// protocol's own section, UDP, and the node's own front proxy. The choices
// offered follow NodeDraft's rules; the builder and the editor share it.

import 'dart:convert';
import 'dart:math';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/earth/geo_region.dart';
import '../ui/mimo_dropdown.dart';
import '../ui/widgets.dart' show SettingTitle, SettingsGroup;
import 'node_draft.dart';

class NodeFields extends StatelessWidget {
  const NodeFields({
    super.key,
    required this.d,
    required this.onChange,
    required this.onFill,
    required this.gen,
    this.lockProto = false,
    this.onPickChainTarget,
  });

  final NodeDraft d;

  /// Applies a change to [d] and redraws; the draft normalizes after it.
  final void Function(void Function() change) onChange;

  /// Like [onChange] for a value a button filled in: text fields re-read it.
  final void Function(void Function() fill) onFill;

  /// Bumped when a field is filled by a button, so text fields re-read it.
  final int gen;

  /// An edit keeps the node's protocol (mimoxd refuses a type change).
  final bool lockProto;

  /// Opens the selector sheet to pick an existing node or policy group for
  /// `dialer-proxy` chaining.
  final VoidCallback? onPickChainTarget;

  @override
  Widget build(BuildContext context) {
    final nets = netsOf(d.proto);
    return Column(
      children: [
        _group(tr('协议'), [
          _drop('proto', tr('节点类型'), d.proto, [
            for (final p in NodeProto.values) (p, p.label),
          ], lockProto ? null : _setProto),
        ]),
        _group(tr('服务器'), [
          _nameWithCountry(context),
          _text(
            'server',
            tr('服务器地址'),
            d.server,
            (v) => d.server = v,
            hint: tr('域名或 IP'),
          ),
          _text('port', tr('端口'), d.port, (v) => d.port = v, number: true),
          ..._credentials(),
        ]),
        if (nets.isNotEmpty)
          _group(
            tr('传输'),
            _transport(nets),
            help: tr(
              '数据用什么形式传送，必须和服务器上的设置完全一致，否则连不上。\n\n不确定时照服务商给的填；自己搭建时 TCP 最简单。',
            ),
          ),
        if (d.proto == NodeProto.shadowsocks) _group(tr('伪装混淆'), _ssObfs()),
        if (nets.isNotEmpty || hasBuiltinTls(d.proto))
          _group(
            nets.isNotEmpty ? tr('安全') : 'TLS',
            _security(context),
            help: tr(
              '连接怎样加密和伪装，各项都要和服务器一致。\n\nTLS：和 HTTPS 网站一样的加密，需要域名和证书\nREALITY：借用别的网站的样子，不需要自己的域名；公钥和 Short ID 由服务器生成\nSNI：对外显示的网站域名\n浏览器指纹：让握手看起来像某个浏览器\n证书指纹：服务器使用自签证书时，用它确认没有连错',
            ),
          ),
        if (d.proto == NodeProto.hysteria2) _group('Hysteria2', _hysteria()),
        if (d.proto == NodeProto.tuic) _group('TUIC', _tuic()),
        if (d.proto == NodeProto.wireguard) _group('WireGuard', _wireguard()),
        if (d.proto == NodeProto.openvpn) _group('OpenVPN', _openvpn()),
        if (d.udpConfigurable)
          SettingsGroup(
            children: [
              _switch(
                'udp',
                tr('允许 UDP'),
                d.udp,
                (v) => d.udp = v,
                help: tr(
                  '游戏、语音通话和部分视频使用 UDP。开启后这些流量也能走这个节点，前提是服务器支持。\n\n关闭后，走到这个节点的 UDP 会失败。',
                ),
              ),
            ],
          ),
        if (d.mihomoOk)
          _group(
            tr('链式代理'),
            _chain(context),
            mihomoOnly: true,
            help: tr(
              '先连到前置节点，再由它连到这个节点，网站看到的是这个节点的地址。\n\n用在直接连这个节点很慢或连不上的时候；多走一段路，延迟会增加。',
            ),
          ),
        if (d.mihomoOk && d.hasFrontProxy)
          _group(
            tr('落地域名解析'),
            _chainDns(context),
            mihomoOnly: true,
            help: tr(
              '使用链式代理时，这个节点的域名由谁来查。开启后经过前置节点查询，本地网络看不到也改不了结果。\n\n节点地址直接写 IP 时用不到。',
            ),
          ),
      ],
    );
  }

  void _setProto(NodeProto v) {
    const defaults = {'443', '1194', '51820', ''};
    if (defaults.contains(d.port.trim())) {
      d.port = switch (v) {
        NodeProto.openvpn => '1194',
        NodeProto.wireguard => '51820',
        _ => '443',
      };
    }
    d.proto = v;
  }

  // ------------------------------------------------------------------ fields

  Widget _nameWithCountry(BuildContext context) {
    final current = regionOf(d.name);
    final cs = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.center,
        children: [
          Tooltip(
            message: tr('选择国家/地区'),
            child: Material(
              key: const Key('node-country-picker'),
              color: cs.surfaceContainerHighest.withValues(alpha: 0.45),
              shape: RoundedRectangleBorder(
                borderRadius: BorderRadius.circular(12),
                side: BorderSide(
                  color: current != null
                      ? cs.primary.withValues(alpha: 0.5)
                      : cs.outlineVariant,
                ),
              ),
              child: InkWell(
                borderRadius: BorderRadius.circular(12),
                onTap: () => _pickCountry(context, current),
                child: SizedBox(
                  height: 50,
                  child: Padding(
                    padding: const EdgeInsets.symmetric(horizontal: 10),
                    child: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (current != null)
                          Text(
                            flagOf(current.code),
                            style: const TextStyle(fontSize: 20),
                          )
                        else
                          Icon(
                            Icons.public_rounded,
                            size: 20,
                            color: cs.onSurfaceVariant,
                          ),
                        const SizedBox(width: 2),
                        Icon(
                          Icons.arrow_drop_down_rounded,
                          size: 18,
                          color: cs.onSurfaceVariant,
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: TextFormField(
              key: ValueKey('node-field-name-${d.proto.name}-$gen'),
              initialValue: d.name,
              autocorrect: false,
              decoration: InputDecoration(labelText: tr('名称（可不填）')),
              onChanged: (v) => onChange(() => d.name = v),
            ),
          ),
        ],
      ),
    );
  }

  Future<void> _pickCountry(BuildContext context, Region? current) async {
    final picked = await showModalBottomSheet<String>(
      context: context,
      isScrollControlled: true,
      useSafeArea: true,
      constraints: const BoxConstraints(maxWidth: 560),
      builder: (_) => _CountryPickerSheet(selectedCode: current?.code),
    );
    if (picked == null) return;
    if (picked.isEmpty) {
      onFill(() => d.name = stripLeadingFlag(d.name));
      return;
    }
    final next = regionByCode[picked];
    if (next == null) return;
    final rest = stripLeadingFlag(d.name).trim();
    final flag = flagOf(next.code);
    final label = L10n.english ? next.en : next.zh;
    final replacingDefault =
        current != null && (rest == current.zh || rest == current.en);
    final updated = (rest.isEmpty || replacingDefault)
        ? '$flag $label'
        : '$flag $rest';
    onFill(() => d.name = updated);
  }

  Widget _text(
    String key,
    String label,
    String value,
    ValueChanged<String> on, {
    String? hint,
    bool secret = false,
    bool number = false,
    bool multiline = false,
    Widget? suffix,
  }) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
    child: TextFormField(
      key: ValueKey('node-field-$key-${d.proto.name}-$gen'),
      initialValue: value,
      obscureText: secret,
      keyboardType: number
          ? TextInputType.number
          : (multiline ? TextInputType.multiline : null),
      minLines: multiline ? 3 : 1,
      maxLines: multiline ? 6 : 1,
      style: multiline
          ? const TextStyle(fontFamily: 'monospace', fontSize: 12)
          : null,
      autocorrect: false,
      decoration: InputDecoration(
        labelText: label,
        hintText: hint,
        suffixIcon: suffix,
      ),
      onChanged: (v) => onChange(() => on(v)),
    ),
  );

  Widget _drop<T>(
    String key,
    String label,
    T value,
    List<(T, String)> items,
    ValueChanged<T>? on,
  ) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
    child: MimoDropdownField<T>(
      key: ValueKey('node-drop-$key-$value'),
      initialValue: value,
      decoration: InputDecoration(labelText: label, enabled: on != null),
      items: [
        for (final (v, l) in items) DropdownMenuItem(value: v, child: Text(l)),
      ],
      onChanged: on == null
          ? null
          : (v) {
              if (v != null) onChange(() => on(v));
            },
    ),
  );

  Widget _switch(
    String key,
    String title,
    bool value,
    ValueChanged<bool> on, {
    String? subtitle,
    String? help,
  }) => SwitchListTile(
    key: Key('node-switch-$key'),
    value: value,
    title: SettingTitle(title, help: help),
    subtitle: subtitle == null ? null : Text(subtitle),
    onChanged: (v) => onChange(() => on(v)),
  );

  Widget _group(
    String title,
    List<Widget> fields, {
    String? help,
    bool mihomoOnly = false,
  }) => SettingsGroup(
    title: title,
    help: help,
    mihomoOnly: mihomoOnly,
    children: [
      Padding(
        padding: const EdgeInsets.symmetric(vertical: 6),
        child: Column(children: fields),
      ),
    ],
  );

  Widget _generate(String key, VoidCallback fill) => IconButton(
    key: Key('node-generate-$key'),
    tooltip: tr('随机生成'),
    icon: const Icon(Icons.casino_outlined),
    onPressed: () => onFill(fill),
  );

  static String _uuid4() {
    final r = Random.secure();
    final b = List<int>.generate(16, (_) => r.nextInt(256));
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    final h = b.map((x) => x.toRadixString(16).padLeft(2, '0')).join();
    return '${h.substring(0, 8)}-${h.substring(8, 12)}-${h.substring(12, 16)}-'
        '${h.substring(16, 20)}-${h.substring(20)}';
  }

  static String _key(int bytes) => base64.encode(
    List<int>.generate(bytes, (_) => Random.secure().nextInt(256)),
  );

  // ---------------------------------------------------------------- sections

  List<Widget> _credentials() {
    final p = d.proto;
    final ss2022 = p == NodeProto.shadowsocks && d.ssCipher.startsWith('2022-');
    final optional =
        p == NodeProto.socks5 || p == NodeProto.http || p == NodeProto.openvpn;
    return [
      if (p == NodeProto.vless || p == NodeProto.vmess || p == NodeProto.tuic)
        _text(
          'uuid',
          'UUID',
          d.uuid,
          (v) => d.uuid = v,
          suffix: _generate('uuid', () => d.uuid = _uuid4()),
        ),
      if (p == NodeProto.shadowsocks)
        _drop('ss-cipher', tr('加密方式'), d.ssCipher, [
          for (final c in ssCiphers) (c, c),
        ], (v) => d.ssCipher = v),
      if (p == NodeProto.vmess)
        _drop('vmess-cipher', tr('加密方式'), d.vmessCipher, [
          for (final c in vmessCiphers) (c, c),
        ], (v) => d.vmessCipher = v),
      if (p == NodeProto.vmess)
        _text(
          'alter-id',
          tr('alterId（可不填，默认 0）'),
          d.vmessAlterId,
          (v) => d.vmessAlterId = v,
          number: true,
        ),
      if (optional)
        _text(
          'username',
          p == NodeProto.openvpn ? tr('用户名') : tr('用户名（可不填）'),
          d.username,
          (v) => d.username = v,
        ),
      if (p != NodeProto.vless &&
          p != NodeProto.vmess &&
          p != NodeProto.wireguard)
        _text(
          'password',
          optional || (p == NodeProto.shadowsocks && d.ssCipher == 'none')
              ? tr('密码（可不填）')
              : tr('密码'),
          d.password,
          (v) => d.password = v,
          secret: true,
          hint: ss2022
              ? tr('Base64 密钥（{0} 字节）', [d.ssCipher.contains('128') ? 16 : 32])
              : null,
          suffix: ss2022
              ? _generate(
                  'password',
                  () => d.password = _key(d.ssCipher.contains('128') ? 16 : 32),
                )
              : null,
        ),
      if (d.visionAllowed)
        _switch(
          'vision',
          tr('XTLS Vision 流控'),
          d.vision,
          (v) => d.vision = v,
          subtitle: 'flow: xtls-rprx-vision',
          help: tr(
            'VLESS 的一种传输优化，减少重复加密，更快也更不容易被识别。\n\n必须和服务器一致：服务器开了这里也要开，没开就不要开。',
          ),
        ),
      if (p == NodeProto.socks5 || p == NodeProto.http)
        _switch('proxy-tls', 'TLS', d.proxyTls, (v) => d.proxyTls = v),
    ];
  }

  List<Widget> _transport(List<NodeNet> nets) => [
    _drop('net', tr('传输方式'), d.net, [
      for (final n in nets) (n, _netLabel(n)),
    ], (v) => d.net = v),
    if (d.net == NodeNet.ws || d.net == NodeNet.httpupgrade) ...[
      _text('path', tr('路径'), d.path, (v) => d.path = v, hint: '/'),
      _text('host', 'Host', d.host, (v) => d.host = v, hint: tr('可不填')),
    ],
    if (d.net == NodeNet.http) ...[
      _text('host', tr('HTTP 伪装 Host（如 apple.com）'), d.host, (v) => d.host = v),
      _text(
        'path',
        tr('HTTP 伪装路径（默认 /）'),
        d.path,
        (v) => d.path = v,
        hint: '/',
      ),
      _drop('http-method', tr('HTTP 请求方法'), d.httpMethod, [
        for (final m in httpMethods) (m, m.isEmpty ? tr('（不设置）') : m),
      ], (v) => d.httpMethod = v),
    ],
    if (d.net == NodeNet.grpc)
      _text('service', tr('gRPC 服务名'), d.serviceName, (v) => d.serviceName = v),
    if (d.net == NodeNet.xhttp) ...[
      _text('path', tr('路径'), d.path, (v) => d.path = v, hint: '/'),
      _text('host', 'Host', d.host, (v) => d.host = v, hint: tr('可不填')),
      _drop('xhttp-mode', tr('XHTTP 模式'), d.xhttpMode, [
        for (final m in xhttpModes) (m, m),
      ], (v) => d.xhttpMode = v),
    ],
    if (d.net == NodeNet.h2) ...[
      _text('path', tr('路径'), d.path, (v) => d.path = v, hint: '/'),
      _text('host', 'Host', d.host, (v) => d.host = v, hint: tr('可不填')),
    ],
    if (d.morePaths.isNotEmpty || d.moreHosts.isNotEmpty)
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 2, 16, 6),
        child: Text(
          tr('其余的路径和 Host 保持不变：{0}', [
            [...d.morePaths, ...d.moreHosts].join(tr('、')),
          ]),
          style: const TextStyle(fontSize: 12.5),
        ),
      ),
  ];

  static String _netLabel(NodeNet n) => switch (n) {
    NodeNet.tcp => 'TCP',
    NodeNet.ws => 'WebSocket',
    NodeNet.httpupgrade => 'HTTPUpgrade',
    NodeNet.grpc => 'gRPC',
    NodeNet.http => tr('HTTP 伪装'),
    NodeNet.h2 => 'HTTP/2',
    NodeNet.xhttp => 'XHTTP',
  };

  List<Widget> _security(BuildContext context) {
    final secs = secsOf(d.proto, d.net);
    return [
      if (secs.length > 1)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
          child: SegmentedButton<NodeSec>(
            key: const Key('node-sec'),
            segments: [
              for (final s in secs)
                ButtonSegment(
                  value: s,
                  label: Text(switch (s) {
                    NodeSec.none => tr('无'),
                    NodeSec.tls => 'TLS',
                    NodeSec.reality => 'REALITY',
                  }),
                ),
            ],
            selected: {d.sec},
            onSelectionChanged: (v) => onChange(() {
              d.sec = v.first;
              if (d.sec == NodeSec.reality) d.alpn = '';
            }),
          ),
        ),
      if (!hasBuiltinTls(d.proto) && secs.length == 1)
        ListTile(
          dense: true,
          title: Text(tr('{0} 节点固定使用 TLS', [d.proto.label])),
        ),
      if (d.usesTls || d.usesReality) ...[
        _text(
          'sni',
          d.usesReality ? tr('SNI（伪装的网站域名）') : 'SNI',
          d.sni,
          (v) => d.sni = v,
          hint: d.usesReality ? 'www.microsoft.com' : tr('可不填，默认服务器地址'),
        ),
        if (d.proto != NodeProto.hysteria2 && d.proto != NodeProto.tuic)
          _drop('fingerprint', tr('浏览器指纹'), d.fingerprint, [
            if (!d.usesReality) ('', tr('（不设置）')),
            for (final f in fingerprints) (f, f),
          ], (v) => d.fingerprint = v),
      ],
      if (d.usesReality) ...[
        _text(
          'reality-key',
          tr('REALITY 公钥'),
          d.realityPublicKey,
          (v) => d.realityPublicKey = v,
          hint: tr('服务端的 publicKey / pbk'),
        ),
        _text(
          'reality-sid',
          'Short ID',
          d.realityShortId,
          (v) => d.realityShortId = v,
          hint: tr('十六进制，可不填'),
        ),
      ],
      if (d.usesTls || (lockProto && d.usesReality && d.alpn.trim().isNotEmpty))
        _text(
          'alpn',
          'ALPN',
          d.alpn,
          (v) => d.alpn = v,
          hint: d.proto == NodeProto.hysteria2 || d.proto == NodeProto.tuic
              ? tr('可不填，默认 h3')
              : tr('可不填，如 h2,http/1.1'),
        ),
      if (d.usesTls) ...[
        _text(
          'pin',
          tr('证书指纹 SHA-256（自签证书用）'),
          d.pinSha256,
          (v) => d.pinSha256 = v,
          hint: tr('可不填'),
        ),
        if (d.insecureAllowed)
          _switch(
            'insecure',
            tr('跳过证书验证'),
            d.insecure,
            (v) => d.insecure = v,
            subtitle: d.insecure
                ? tr('不安全；Xray 已不支持，只能用 mihomo 运行。自签证书请改填证书指纹')
                : tr('不安全，只在自签证书又不知道指纹时用'),
          ),
        _switch(
          'ech',
          tr('启用 ECH（加密 SNI）'),
          d.echEnable,
          (v) => d.echEnable = v,
          subtitle: tr(
            '隐藏握手时的真实 SNI；支持动态 DNS 查询（如 Cloudflare ECH）或静态 Base64 配置',
          ),
        ),
        if (d.echEnable) ...[
          _text(
            'ech-qsn',
            tr('ECH 查询域名（可不填）'),
            d.echQueryServerName,
            (v) => d.echQueryServerName = v,
            hint: 'cloudflare-ech.com',
          ),
          _text(
            'ech-config',
            tr('ECH 静态配置 Base64（可不填）'),
            d.echConfig,
            (v) => d.echConfig = v,
            hint: tr('留空则通过 DNS 动态获取 ECH 配置'),
          ),
        ],
      ],
    ];
  }

  List<Widget> _ssObfs() => [
    _drop('ss-obfs', tr('插件'), d.ssObfs, [
      ('', tr('无插件')),
      ('http', tr('HTTP 伪装（obfs-local / simple-obfs）')),
      ('tls', tr('TLS 伪装（obfs-local / simple-obfs）')),
      if (d.ssOtherPlugin.isNotEmpty)
        (ssKeepPlugin, tr('保留 {0}（参数不变）', [d.ssOtherPlugin])),
    ], (v) => d.ssObfs = v),
    if (d.ssObfs.isNotEmpty && d.ssObfs != ssKeepPlugin)
      _text(
        'ss-obfs-host',
        tr('伪装域名'),
        d.ssObfsHost,
        (v) => d.ssObfsHost = v,
        hint: 'bing.com',
      ),
  ];

  List<Widget> _hysteria() => [
    _text('hop-ports', tr('端口跳跃（可不填）'), d.hopPorts, (v) {
      d.hopPorts = v;
      if (v.trim().isEmpty) d.hopInterval = '';
    }, hint: '20000-30000'),
    if (d.hopPorts.trim().isNotEmpty || d.hopInterval.trim().isNotEmpty)
      _text(
        'hop-interval',
        tr('跳跃间隔（秒，可不填）'),
        d.hopInterval,
        (v) => d.hopInterval = v,
        hint: tr('如 30 或 30-60；需要端口跳跃'),
      ),
    _text(
      'obfs-password',
      tr('混淆密码 salamander（可不填）'),
      d.obfsPassword,
      (v) => d.obfsPassword = v,
      secret: true,
    ),
    _text('up', tr('上行带宽（可不填）'), d.up, (v) => d.up = v, hint: '50 Mbps'),
    _text('down', tr('下行带宽（可不填）'), d.down, (v) => d.down = v, hint: '200 Mbps'),
  ];

  List<Widget> _tuic() => [
    _drop('congestion', tr('拥塞控制'), d.congestion, [
      for (final c in tuicCongestion) (c, c),
    ], (v) => d.congestion = v),
    _drop('udp-relay', tr('UDP 转发模式'), d.udpRelayMode, [
      for (final c in tuicUdpModes) (c, c),
    ], (v) => d.udpRelayMode = v),
  ];

  List<Widget> _wireguard() => [
    _text(
      'wg-private',
      tr('本机私钥'),
      d.wgPrivateKey,
      (v) => d.wgPrivateKey = v,
      secret: true,
      hint: tr('[Interface] PrivateKey'),
    ),
    _text(
      'wg-ip',
      tr('本机 IPv4 地址'),
      d.wgAddress4,
      (v) => d.wgAddress4 = v,
      hint: '10.0.0.2',
    ),
    _text(
      'wg-ipv6',
      tr('本机 IPv6 地址（可不填）'),
      d.wgAddress6,
      (v) => d.wgAddress6 = v,
    ),
    _text(
      'wg-public',
      tr('对端公钥'),
      d.wgPeerPublicKey,
      (v) => d.wgPeerPublicKey = v,
      hint: tr('[Peer] PublicKey'),
    ),
    _text(
      'wg-psk',
      tr('预共享密钥（可不填）'),
      d.wgPreSharedKey,
      (v) => d.wgPreSharedKey = v,
      secret: true,
    ),
    _text(
      'wg-allowed',
      tr('允许的 IP'),
      d.wgAllowedIps,
      (v) => d.wgAllowedIps = v,
      hint: wgFullTunnel,
    ),
    _text(
      'wg-reserved',
      tr('Reserved（可不填）'),
      d.wgReserved,
      (v) => d.wgReserved = v,
      hint: tr('如 Cloudflare WARP：1,2,3'),
    ),
    _text('wg-mtu', tr('MTU（可不填）'), d.wgMtu, (v) => d.wgMtu = v, number: true),
    _text(
      'wg-keepalive',
      tr('保活间隔（秒，可不填）'),
      d.wgKeepalive,
      (v) => d.wgKeepalive = v,
      number: true,
    ),
    ExpansionTile(
      key: const Key('node-awg'),
      title: Text(tr('AmneziaWG 混淆参数（可选，仅 mihomo）')),
      initiallyExpanded: d.awg.values.any((v) => v.trim().isNotEmpty),
      children: [
        for (final k in d.awg.keys)
          _text(
            'awg-$k',
            k.toUpperCase(),
            d.awg[k]!,
            (v) => d.awg[k] = v,
            number: awgIsNumber(k),
          ),
      ],
    ),
  ];

  List<Widget> _openvpn() => [
    _drop('ovpn-proto', tr('传输协议'), d.ovpnProto, [
      for (final p in ovpnProtos) (p, p.toUpperCase()),
    ], (v) => d.ovpnProto = v),
    _drop('ovpn-cipher', tr('加密方式'), d.ovpnCipher, [
      for (final c in ovpnCiphers) (c, c),
    ], (v) => d.ovpnCipher = v),
    _drop('ovpn-auth', tr('摘要算法'), d.ovpnAuth, [
      for (final a in ovpnAuths) (a, a),
    ], (v) => d.ovpnAuth = v),
    _text(
      'ovpn-ca',
      tr('CA 证书（PEM，必填）'),
      d.ovpnCa,
      (v) => d.ovpnCa = v,
      multiline: true,
    ),
    _text(
      'ovpn-cert',
      tr('客户端证书（PEM）'),
      d.ovpnCert,
      (v) => d.ovpnCert = v,
      multiline: true,
      hint: tr('仅证书认证需要；账号密码认证可留空'),
    ),
    _HiddenPem(
      key: ValueKey('node-field-ovpn-key-${d.proto.name}-$gen'),
      label: tr('客户端私钥（PEM）'),
      hint: tr('仅证书认证需要；账号密码认证可留空'),
      value: d.ovpnKey,
      onChanged: (v) => onChange(() => d.ovpnKey = v),
    ),
    Padding(
      padding: const EdgeInsets.fromLTRB(16, 2, 16, 6),
      child: Text(
        tr('认证需要「用户名」或「客户端证书 + 私钥」，二选一'),
        style: const TextStyle(fontSize: 12.5),
      ),
    ),
    _drop('ovpn-control', tr('控制通道预共享密钥'), d.ovpnControlKeyType, [
      for (final k in ovpnControlKeyTypes) (k, k.isEmpty ? tr('（不使用）') : k),
    ], (v) => d.ovpnControlKeyType = v),
    if (d.ovpnControlKeyType == 'tls-auth')
      _drop('ovpn-direction', 'key-direction', d.ovpnKeyDirection, [
        for (final k in const ['', '0', '1']) (k, k.isEmpty ? tr('（不设置）') : k),
      ], (v) => d.ovpnKeyDirection = v),
    if (d.ovpnControlKeyType.isNotEmpty)
      _text(
        'ovpn-control-key',
        tr('{0} 密钥内容', [d.ovpnControlKeyType]),
        d.ovpnControlKey,
        (v) => d.ovpnControlKey = v,
        multiline: true,
      ),
    _text(
      'ovpn-mtu',
      tr('MTU（可不填）'),
      d.ovpnMtu,
      (v) => d.ovpnMtu = v,
      number: true,
    ),
  ];

  List<Widget> _chain(BuildContext context) {
    final legacy = d.legacyFrontProxy;
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
        child: TextFormField(
          key: Key('node-field-dialer-proxy-$gen'),
          initialValue: d.dialerProxy,
          decoration: InputDecoration(
            labelText: tr('前置节点或策略组（可不填）'),
            hintText: tr('点右侧图标选择任意已有节点或策略组'),
            suffixIcon: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                if (d.hasDialerProxy)
                  IconButton(
                    key: const Key('node-clear-chain'),
                    tooltip: tr('不使用链式代理'),
                    icon: const Icon(Icons.close, size: 18),
                    onPressed: () => onFill(() => d.dialerProxy = ''),
                  ),
                if (onPickChainTarget != null)
                  IconButton(
                    key: const Key('node-pick-chain'),
                    tooltip: tr('选择前置节点或策略组'),
                    icon: const Icon(Icons.account_tree_outlined),
                    onPressed: onPickChainTarget,
                  ),
              ],
            ),
          ),
          onChanged: (v) => onChange(() => d.dialerProxy = v),
        ),
      ),
      if (legacy != null && legacy.isNotEmpty)
        ListTile(
          key: const Key('node-legacy-front'),
          dense: true,
          leading: const Icon(Icons.history_rounded, size: 20),
          title: Text(
            tr('旧版内嵌前置：{0}', [
              '${legacy['type']}${legacy['tls'] == true ? ' (TLS)' : ''} '
                  '${legacy['server']}:${legacy['port']}',
            ]),
          ),
          subtitle: Text(tr('填写上方链式代理或点击清除将移除此旧配置')),
          trailing: TextButton(
            key: const Key('node-clear-legacy-front'),
            onPressed: () => onChange(() => d.legacyFrontProxy = null),
            child: Text(tr('清除')),
          ),
        ),
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 2, 16, 10),
        child: Text(
          d.requiresUdpFront
              ? tr('此协议基于 UDP，请选择支持 UDP 的前置节点（已自动过滤 HTTP 节点）；只能由 mihomo 运行')
              : tr('支持选择任意协议的已有节点或策略组串联访问；只能由 mihomo 运行'),
          style: const TextStyle(fontSize: 12.5),
        ),
      ),
    ];
  }

  /// The chain DNS setting (chain DNS design §5): the switch, never greyed
  /// out, the DoH upstreams and what they mean. Whether a domain needs it
  /// at all is the compiler's call, shown in the compile preview.
  List<Widget> _chainDns(BuildContext context) {
    final note = TextStyle(
      fontSize: 12.5,
      color: Theme.of(context).colorScheme.onSurfaceVariant,
    );
    final shown = d.chainDnsShown;
    Widget text(String s) => Padding(
      padding: const EdgeInsets.fromLTRB(16, 2, 16, 6),
      child: Text(s, style: note),
    );
    return [
      _switch(
        'chain-dns',
        tr('经前置代理解析落地域名'),
        d.chainDns ?? false,
        (v) => d.chainDns = v,
        subtitle: d.chainDns == true ? null : tr('未开启'),
      ),
      for (var i = 0; i < shown.length; i++) ...[
        _text(
          'chain-dns-url-$i',
          tr('DoH 上游 {0}', [i + 1]),
          shown[i].url,
          (v) => d.ownChainDnsUpstreams()[i].url = v,
          hint: 'https://1.1.1.1/dns-query',
          suffix: shown.length > 1
              ? IconButton(
                  key: Key('node-chain-dns-remove-$i'),
                  tooltip: tr('删除这个上游'),
                  icon: const Icon(Icons.remove_circle_outline, size: 18),
                  onPressed: () =>
                      onFill(() => d.ownChainDnsUpstreams().removeAt(i)),
                )
              : null,
        ),
        _text(
          'chain-dns-tls-$i',
          tr('证书名称（可不填）'),
          shown[i].tlsName,
          (v) => d.ownChainDnsUpstreams()[i].tlsName = v,
        ),
      ],
      Padding(
        padding: const EdgeInsets.symmetric(horizontal: 8),
        child: Wrap(
          spacing: 8,
          children: [
            if (shown.length < chainDnsMaxUpstreams)
              TextButton.icon(
                key: const Key('node-chain-dns-add'),
                onPressed: () => onFill(
                  () => d.ownChainDnsUpstreams().add(ChainDnsUpstream()),
                ),
                icon: const Icon(Icons.add, size: 18),
                label: Text(tr('添加上游')),
              ),
            if (d.chainDnsUpstreams != null)
              TextButton(
                key: const Key('node-chain-dns-defaults'),
                onPressed: () => onFill(() => d.chainDnsUpstreams = null),
                child: Text(tr('恢复默认上游')),
              ),
          ],
        ),
      ),
      text(
        tr(
          '开启后，落地服务器的域名经前置代理向上述 DoH 查询。所有上游同时查询，采用第一个被接受的回答，"域名不存在"也算回答；不是主备切换，也不是多数表决。全部失败时连接失败，不会改用本地 DNS。',
        ),
      ),
      text(
        tr(
          '主要影响 WireGuard、Hysteria2、TUIC 等 UDP/QUIC 落地，以及节点的 UDP 转发；TCP 落地的域名本来就由前置代理解析。',
        ),
      ),
      text(tr('这条设置按域名生效：其他节点如果用同一个服务器域名，也会经这个前置解析。')),
      text(
        tr('关闭只是不生成这条策略，落地域名交给你现有的 proxy-server-nameserver 解析，并不是"强制用本地 DNS"。'),
      ),
      text(
        tr(
          '证书名称：只在服务商的证书不含这个 IP 时填写，填服务商证书上的域名；证书仍会完整校验。它只用于校验证书，不会作为 SNI 或 Host 发出，所以需要按域名区分服务的 DoH（只认 SNI 或 Host）不能用。',
        ),
      ),
    ];
  }
}

/// A private key in PEM: masked on one line until shown, then the whole
/// text.
class _HiddenPem extends StatefulWidget {
  const _HiddenPem({
    super.key,
    required this.label,
    required this.hint,
    required this.value,
    required this.onChanged,
  });

  final String label, hint, value;
  final ValueChanged<String> onChanged;

  @override
  State<_HiddenPem> createState() => _HiddenPemState();
}

class _HiddenPemState extends State<_HiddenPem> {
  late final _text = TextEditingController(text: widget.value);
  var _shown = false;

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
    child: TextField(
      key: const Key('node-ovpn-key-input'),
      controller: _text,
      obscureText: !_shown,
      keyboardType: _shown ? TextInputType.multiline : null,
      minLines: _shown ? 3 : 1,
      maxLines: _shown ? 6 : 1,
      autocorrect: false,
      enableSuggestions: false,
      style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
      decoration: InputDecoration(
        labelText: widget.label,
        hintText: widget.hint,
        suffixIcon: IconButton(
          key: const Key('node-ovpn-key-reveal'),
          tooltip: _shown ? tr('隐藏') : tr('显示'),
          icon: Icon(_shown ? Icons.visibility_off : Icons.visibility),
          onPressed: () => setState(() => _shown = !_shown),
        ),
      ),
      onChanged: widget.onChanged,
    ),
  );
}

class _CountryPickerSheet extends StatefulWidget {
  const _CountryPickerSheet({this.selectedCode});
  final String? selectedCode;

  @override
  State<_CountryPickerSheet> createState() => _CountryPickerSheetState();
}

class _CountryPickerSheetState extends State<_CountryPickerSheet> {
  String _query = '';

  bool _matches(Region r, String q) {
    if (q.isEmpty) return true;
    final lower = q.toLowerCase();
    return r.code.toLowerCase().contains(lower) ||
        r.zh.toLowerCase().contains(lower) ||
        r.en.toLowerCase().contains(lower) ||
        r.codes.any((c) => c.toLowerCase().contains(lower)) ||
        r.zhWords.any((w) => w.toLowerCase().contains(lower)) ||
        r.enWords.any((w) => w.toLowerCase().contains(lower));
  }

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final q = _query.trim();
    final filtered = q.isEmpty
        ? null
        : [
            for (final r in orderedPickerRegions)
              if (_matches(r, q)) r,
          ];
    return DraggableScrollableSheet(
      key: const Key('country-picker-sheet'),
      initialChildSize: 0.72,
      minChildSize: 0.45,
      maxChildSize: 0.92,
      expand: false,
      builder: (_, sc) => Column(
        children: [
          const SizedBox(height: 10),
          Container(
            width: 36,
            height: 4,
            decoration: BoxDecoration(
              color: cs.outlineVariant,
              borderRadius: BorderRadius.circular(2),
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 12, 8),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    tr('选择国家/地区'),
                    style: Theme.of(context).textTheme.titleMedium
                        ?.copyWith(fontWeight: FontWeight.w700),
                  ),
                ),
                if (widget.selectedCode != null)
                  TextButton(
                    key: const Key('country-pick-clear'),
                    onPressed: () => Navigator.pop(context, ''),
                    child: Text(tr('清除')),
                  ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 10),
            child: TextField(
              key: const Key('country-picker-search'),
              decoration: InputDecoration(
                prefixIcon: const Icon(Icons.search_rounded, size: 20),
                hintText: tr('搜索国家或地区代码'),
                isDense: true,
              ),
              onChanged: (v) => setState(() => _query = v),
            ),
          ),
          Expanded(
            child: ListView(
              controller: sc,
              padding: const EdgeInsets.fromLTRB(16, 4, 16, 20),
              children: [
                if (filtered != null)
                  Wrap(
                    spacing: 8,
                    runSpacing: 8,
                    children: [for (final r in filtered) _chip(context, r)],
                  )
                else
                  for (final group in nodeCountryGroups) ...[
                    Padding(
                      padding: const EdgeInsets.fromLTRB(4, 10, 4, 8),
                      child: Text(
                        L10n.english ? group.en : group.zh,
                        style: Theme.of(context).textTheme.labelMedium
                            ?.copyWith(
                              color: cs.onSurfaceVariant,
                              fontWeight: FontWeight.w700,
                            ),
                      ),
                    ),
                    Wrap(
                      spacing: 8,
                      runSpacing: 8,
                      children: [
                        for (final code in group.codes)
                          if (regionByCode[code] != null)
                            _chip(context, regionByCode[code]!),
                      ],
                    ),
                  ],
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _chip(BuildContext context, Region r) {
    final cs = Theme.of(context).colorScheme;
    final selected = widget.selectedCode == r.code;
    return Material(
      key: Key('country-pick-${r.code}'),
      color: selected
          ? cs.primaryContainer
          : cs.surfaceContainerHighest.withValues(alpha: 0.45),
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
        side: BorderSide(
          color: selected
              ? cs.primary
              : cs.outlineVariant.withValues(alpha: 0.6),
        ),
      ),
      child: InkWell(
        borderRadius: BorderRadius.circular(12),
        onTap: () => Navigator.pop(context, r.code),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 8),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(flagOf(r.code), style: const TextStyle(fontSize: 17)),
              const SizedBox(width: 6),
              Text(
                L10n.english ? r.en : r.zh,
                style: TextStyle(
                  fontSize: 13,
                  fontWeight: selected ? FontWeight.w700 : FontWeight.w500,
                  color: selected ? cs.onPrimaryContainer : cs.onSurface,
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
