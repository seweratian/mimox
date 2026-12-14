import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import '../ui/adaptive.dart';
import 'v3_dns_page.dart';
import 'v3_controller.dart';

class _Prefs {
  _Prefs(this.c);
  final V3Controller c;
  Map<String, dynamic> get data => c.managedSettings;
  Map<String, dynamic> get advanced =>
      data['advanced'] as Map<String, dynamic>? ?? const {};
  int get mixedPort => data['mixedPort'] ?? 7890;
  bool get ipv6 => data['ipv6'] != false;
  int get testConcurrency => data['delayConcurrency'] ?? 8;
  Object? advancedAt(String path) {
    Object? cur = advanced;
    for (final k in path.split('.')) {
      if (cur is! Map) return null;
      cur = cur[k];
    }
    return cur;
  }

  /// Sets (or, with null, removes) a value at a dotted path.
  Map<String, Object?> updated(String path, Object? value) {
    final root = Map<String, Object?>.from(advanced);
    final keys = path.split('.');
    final chain = <Map<String, Object?>>[root];
    for (final k in keys.take(keys.length - 1)) {
      final next = chain.last[k];
      final m = next is Map
          ? Map<String, Object?>.from(next)
          : <String, Object?>{};
      chain.last[k] = m;
      chain.add(m);
    }
    if (value == null) {
      chain.last.remove(keys.last);
      for (var i = keys.length - 2; i >= 0; i--) {
        if (chain[i + 1].isEmpty) chain[i].remove(keys[i]);
      }
    } else {
      chain.last[keys.last] = value;
    }
    return root;
  }
}

enum _K { flag, choice, number, text, list }

/// One mihomo key in 高级设置: a dotted path into the config.
class _Item {
  const _Item(
    this.path,
    this.label,
    this.hint,
    this.kind, {
    this.choices = const [],
    this.defaultLabel,
    this.reconnect = false,
  });
  final String path, label, hint;
  final _K kind;
  final List<String> choices;

  /// What mihomo (or the source) does when the item is left unset.
  final String? defaultLabel;

  /// Takes effect only after reconnecting.
  final bool reconnect;
}

/// docs/M3.3.md R7: advanced settings in the spirit of NekoBox, mapped to
/// the mihomo keys they control. Unset = the subscription's (or mihomo's)
/// own value; a set value is merged over it before overrides run.
class AdvancedSettingsPage extends StatelessWidget {
  const AdvancedSettingsPage(this.c, {super.key});
  final V3Controller c;

  // A getter, so the labels follow a language switch.
  List<(String, IconData, List<_Item>)> get _sections => [
    (
      tr('连接'),
      Icons.cable_rounded,
      [
        _Item(
          'unified-delay',
          tr('统一延迟'),
          tr('测速时扣除握手往返，各协议的延迟可以直接比较'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'tcp-concurrent',
          tr('TCP 并发连接'),
          tr('域名解析出多个 IP 时同时连接，用最快的那个'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'global-client-fingerprint',
          tr('全局 TLS 指纹'),
          tr('没有单独设置指纹的节点使用它（uTLS）'),
          _K.choice,
          choices: [
            'chrome',
            'firefox',
            'safari',
            'ios',
            'android',
            'edge',
            '360',
            'qq',
            'random',
          ],
          defaultLabel: tr('不伪装'),
        ),
        _Item(
          'keep-alive-interval',
          tr('Keep-Alive 间隔（秒）'),
          tr('TCP 保活探测的间隔'),
          _K.number,
          defaultLabel: '15',
        ),
        _Item(
          'keep-alive-idle',
          tr('Keep-Alive 空闲（秒）'),
          tr('连接空闲多久后开始保活探测'),
          _K.number,
          defaultLabel: '15',
        ),
        _Item(
          'disable-keep-alive',
          tr('关闭 TCP Keep-Alive'),
          tr('省电，但部分网络下长连接可能被中断'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        if (!c.remote && c.hostBridge == null)
          _Item(
            'find-process-mode',
            tr('进程匹配'),
            tr('PROCESS-NAME 规则需要；strict 只在有进程规则时查找'),
            _K.choice,
            choices: ['off', 'strict', 'always'],
            defaultLabel: 'strict',
          ),
        if (c.hostBridge == null)
          _Item(
            'interface-name',
            tr('出口网卡'),
            tr('所有出站连接绑定到这块网卡（如 eth0、WLAN）'),
            _K.text,
            defaultLabel: tr('自动'),
          ),
        if (c.supports('settings.routingMark'))
          _Item(
            'routing-mark',
            tr('Routing Mark'),
            tr('Linux 出站连接打的 fwmark'),
            _K.number,
            defaultLabel: tr('无'),
          ),
      ],
    ),
    (
      tr('DNS'),
      Icons.dns_rounded,
      [
        _Item(
          'dns.enable',
          tr('启用内置 DNS'),
          tr('关闭后使用系统 DNS（不建议，分流可能失效）'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'dns.enhanced-mode',
          tr('增强模式'),
          tr('fake-ip 更快、防污染；redir-host 返回真实 IP，兼容性更好'),
          _K.choice,
          choices: ['fake-ip', 'redir-host'],
          defaultLabel: 'fake-ip',
        ),
        _Item(
          'dns.fake-ip-range',
          tr('Fake-IP 网段'),
          tr('分配给 fake-ip 的地址段'),
          _K.text,
          defaultLabel: '198.18.0.1/16',
        ),
        _Item(
          'dns.ipv6',
          tr('DNS 返回 IPv6'),
          tr('关闭后只返回 IPv4 地址'),
          _K.flag,
          defaultLabel: tr('跟随 IPv6 设置'),
        ),
        _Item(
          'dns.default-nameserver',
          tr('默认 DNS'),
          tr('只用来解析其他 DNS 服务器的域名，必须是 IP'),
          _K.list,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.nameserver',
          tr('远程 DNS'),
          tr('主要的 DNS 服务器，可写 https:// tls:// 等'),
          _K.list,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.direct-nameserver',
          tr('直连 DNS'),
          tr('直连出站的域名用它解析（国内 DNS）'),
          _K.list,
          defaultLabel: tr('无'),
        ),
        _Item(
          'dns.proxy-server-nameserver',
          tr('节点域名 DNS'),
          tr('专门解析节点服务器的域名'),
          _K.list,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.respect-rules',
          tr('DNS 查询遵循规则'),
          tr('DNS 请求也按分流规则走代理或直连（需同时设置节点域名 DNS）'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'dns.use-system-hosts',
          tr('使用系统 hosts'),
          tr('解析时先查系统的 hosts 文件'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'dns.prefer-h3',
          tr('DoH 优先 HTTP/3'),
          tr('DoH 服务器支持时用 HTTP/3'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
      ],
    ),
    (
      tr('嗅探'),
      Icons.travel_explore_rounded,
      [
        _Item(
          'sniffer.enable',
          tr('域名嗅探'),
          tr('从 TLS / HTTP / QUIC 里读出真实域名，让域名规则对 IP 连接也生效'),
          _K.flag,
          defaultLabel: c.localCapture != null
              ? tr('跟随「DNS 与 TUN」')
              : tr('跟随「DNS」'),
        ),
        _Item(
          'sniffer.override-destination',
          tr('用嗅探结果覆盖目标'),
          tr('出站连接使用嗅探到的域名'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.parse-pure-ip',
          tr('嗅探纯 IP 连接'),
          tr('没有域名的连接也尝试嗅探'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.force-dns-mapping',
          tr('强制 DNS 映射'),
          tr('对 redir-host 的结果也做嗅探'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.sniff.HTTP.ports',
          tr('HTTP 嗅探端口'),
          tr('端口或范围，如 80、8080-8880'),
          _K.list,
          defaultLabel: '80, 8080-8880',
        ),
        _Item(
          'sniffer.sniff.TLS.ports',
          tr('TLS 嗅探端口'),
          tr('端口或范围'),
          _K.list,
          defaultLabel: '443, 8443',
        ),
        _Item(
          'sniffer.sniff.QUIC.ports',
          tr('QUIC 嗅探端口'),
          tr('端口或范围'),
          _K.list,
          defaultLabel: '443, 8443',
        ),
      ],
    ),
    (
      tr('入站'),
      Icons.input_rounded,
      [
        _Item(
          'port',
          tr('单独的 HTTP 端口'),
          tr('1 到 65535，不能与其他端口重复，留空关闭'),
          _K.number,
          defaultLabel: tr('不开'),
          reconnect: true,
        ),
        _Item(
          'socks-port',
          tr('单独的 SOCKS5 端口'),
          tr('1 到 65535，不能与其他端口重复，留空关闭'),
          _K.number,
          defaultLabel: tr('不开'),
          reconnect: true,
        ),
      ],
    ),
    if (c.hostBridge != null)
      (
        tr('TUN'),
        Icons.vpn_lock_rounded,
        [
          _Item(
            'tun.endpoint-independent-nat',
            tr('端点无关 NAT'),
            tr('改善部分游戏和 P2P 的 UDP 连通性，略增开销'),
            _K.flag,
            defaultLabel: tr('关'),
            reconnect: true,
          ),
          _Item(
            'tun.udp-timeout',
            tr('UDP 会话超时（秒）'),
            tr('UDP 会话多久没有数据就关闭'),
            _K.number,
            defaultLabel: '300',
            reconnect: true,
          ),
        ],
      ),
    (
      tr('GEO 数据'),
      Icons.public_rounded,
      [
        _Item(
          'geodata-mode',
          tr('GeoIP 使用 dat 格式'),
          tr('关闭时用 mmdb（更小）'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'geo-auto-update',
          tr('自动更新 GEO 数据'),
          tr('由内核定期下载 GeoIP / GeoSite'),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'geo-update-interval',
          tr('GEO 更新间隔（小时）'),
          tr('自动更新的间隔'),
          _K.number,
          defaultLabel: '24',
        ),
        _Item(
          'geox-url.geoip',
          tr('GeoIP 下载地址'),
          tr('dat 格式'),
          _K.text,
          defaultLabel: tr('内核默认'),
        ),
        _Item(
          'geox-url.geosite',
          tr('GeoSite 下载地址'),
          tr('dat 格式'),
          _K.text,
          defaultLabel: tr('内核默认'),
        ),
        _Item(
          'geox-url.mmdb',
          tr('MMDB 下载地址'),
          tr('mmdb 格式'),
          _K.text,
          defaultLabel: tr('内核默认'),
        ),
      ],
    ),
    (
      tr('日志与存储'),
      Icons.receipt_long_rounded,
      [
        _Item(
          'log-level',
          tr('内核日志级别'),
          tr('debug 会产生大量日志'),
          _K.choice,
          choices: ['silent', 'error', 'warning', 'info', 'debug'],
          defaultLabel: 'info',
        ),
        _Item(
          'profile.store-selected',
          tr('保存策略组选择'),
          tr('内核自己记住选择（App 也会记住）'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'profile.store-fake-ip',
          tr('保存 Fake-IP 映射'),
          tr('重启后 fake-ip 地址不变'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
      ],
    ),
  ];

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final st = _Prefs(c);
      final m = Mimo.of(context);
      Future<void> save(
        Map<String, Object?> patch, {
        bool reconnect = false,
        bool probe = false,
      }) async {
        if (c.busy || !c.supports('settings.set')) return;
        await c.saveSettings(patch);
        if (!context.mounted) return;
        if (c.displayError != null) {
          snack(context, c.displayError!);
          return;
        }
        if (!c.live || probe) return;
        if (reconnect || !c.allows('session.submit')) {
          snack(context, tr('重新连接后生效'));
          return;
        }
        await c.applyPending();
        if (context.mounted && c.displayError != null) {
          snack(context, c.displayError!);
        }
      }

      Widget icon(IconData i, [Color? c]) => IconBadge(i, size: 32, color: c);

      return Scaffold(
        appBar: AppBar(
          title: Text(tr('高级设置')),
          actions: [
            TextButton(
              onPressed: () async {
                if (await confirm(
                  context,
                  tr('全部恢复默认？'),
                  tr('这里的设置全部清除，改用订阅或内核自己的值。'),
                  ok: tr('恢复'),
                )) {
                  await save({'advanced': <String, Object?>{}});
                }
              },
              child: Text(tr('全部恢复默认')),
            ),
          ],
        ),
        body: AdaptiveListView(
          padding: const EdgeInsets.only(top: 8, bottom: 32),
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(22, 0, 22, 12),
              child: Text(
                tr('未设置的项使用订阅或内核自己的值；设置后在覆写之前生效，覆写仍可修改它们。长按一项恢复默认。'),
                style: TextStyle(color: m.muted, fontSize: 12.5),
              ),
            ),
            SettingsGroup(
              title: tr('网络'),
              children: [
                ListTile(
                  leading: icon(Icons.lan_rounded, Mimo.indigo),
                  title: Text(tr('本地端口（HTTP + SOCKS）')),
                  subtitle: Text(
                    st.mixedPort == 0 ? tr('自动分配') : '${st.mixedPort}',
                  ),
                  onTap: () async {
                    final v = await promptText(
                      context,
                      tr('本地端口'),
                      initial: st.mixedPort == 0 ? '' : '${st.mixedPort}',
                      hint: tr('留空自动分配'),
                    );
                    if (v == null || !context.mounted) return;
                    final n = v.trim().isEmpty ? 0 : int.tryParse(v);
                    if (!validProxyPort(context, st.data, 'mixedPort', n)) {
                      return;
                    }
                    await save({'mixedPort': n});
                  },
                ),
                SwitchListTile(
                  secondary: icon(Icons.six_k_rounded, Mimo.indigo),
                  title: const Text('IPv6'),
                  subtitle: Text(tr('允许通过 IPv6 连接')),
                  value: st.ipv6,
                  onChanged: (v) async {
                    await save({'ipv6': v}, reconnect: true);
                  },
                ),
                LanSharingTile(c),
                ListTile(
                  leading: icon(Icons.dns_rounded, Mimo.indigo),
                  title: Text(
                    c.localCapture != null ? tr('DNS 与 TUN') : tr('DNS'),
                  ),
                  subtitle: c.localCapture != null
                      ? Text(tr('整段 DNS 配置、域名嗅探模板、TUN 协议栈和 MTU'))
                      : null,
                  trailing: const Icon(Icons.chevron_right_rounded),
                  onTap: () => push(context, DnsPage(c)),
                ),
              ],
            ),
            for (final (title, ic, items) in _sections)
              SettingsGroup(
                title: title,
                children: [
                  for (final it in items) _tile(context, st, it, ic, save),
                ],
              ),
            if (st.data.containsKey('delayConcurrency'))
              SettingsGroup(
                title: tr('测速'),
                children: [
                  for (final key in ['delayTestUrl', 'delayTimeoutMs'])
                    Builder(
                      builder: (context) {
                        final url = key == 'delayTestUrl';
                        final title = url ? tr('测速地址') : tr('超时（毫秒）');
                        final value = st.data[key].toString();
                        return ListTile(
                          leading: icon(
                            url ? Icons.link : Icons.timer_outlined,
                            Mimo.cyan,
                          ),
                          title: Text(title),
                          subtitle: Text(value),
                          onTap: () async {
                            final input = (await promptText(
                              context,
                              title,
                              initial: value,
                            ))?.trim();
                            if (input == null) return;
                            final u = Uri.tryParse(input);
                            final n = int.tryParse(input);
                            if (url
                                ? (u == null ||
                                      !['https', 'http'].contains(u.scheme) ||
                                      u.host.isEmpty ||
                                      u.userInfo.isNotEmpty ||
                                      u.hasFragment)
                                : (n == null || n < 1 || n > 15000)) {
                              if (context.mounted) {
                                snack(
                                  context,
                                  url
                                      ? tr('请输入不含账号密码的 HTTP 或 HTTPS 地址')
                                      : tr('超时范围为 1–15000 毫秒'),
                                );
                              }
                              return;
                            }
                            await save({key: url ? input : n}, probe: true);
                          },
                        );
                      },
                    ),

                  ListTile(
                    leading: icon(Icons.speed_rounded, Mimo.cyan),
                    title: Text(tr('同时测速的节点数')),
                    subtitle: Text(tr('地区和全部测速时同时进行的数量')),
                    trailing: Text(
                      '${st.testConcurrency}',
                      style: const TextStyle(fontWeight: FontWeight.w700),
                    ),
                    onTap: () async {
                      final v = await promptText(
                        context,
                        tr('同时测速的节点数'),
                        initial: '${st.testConcurrency}',
                      );
                      final n = int.tryParse(v ?? '');
                      if (n != null && n >= 1 && n <= 64) {
                        await save({'delayConcurrency': n}, probe: true);
                      } else if (v != null && context.mounted) {
                        snack(context, tr('请输入 1 到 64 之间的整数'));
                      }
                    },
                  ),
                ],
              ),
          ],
        ),
      );
    },
  );
  Widget _tile(
    BuildContext context,
    _Prefs st,
    _Item it,
    IconData ic,
    Future<void> Function(Map<String, Object?>, {bool reconnect, bool probe})
    apply,
  ) {
    final m = Mimo.of(context);
    final v = st.advancedAt(it.path);
    final set = v != null;
    final valueText = switch (v) {
      null => it.defaultLabel ?? tr('默认'),
      bool b => b ? tr('开') : tr('关'),
      List l => l.join(', '),
      _ => '$v',
    };
    Future<void> save(Object? nv) async {
      await apply({
        'advanced': st.updated(it.path, nv),
      }, reconnect: it.reconnect);
    }

    Future<void> edit() async {
      switch (it.kind) {
        case _K.flag:
          // unset → on → off → unset
          await save(switch (v) {
            null => true,
            true => false,
            _ => null,
          });
        case _K.choice:
          final pick = await showModalBottomSheet<String>(
            context: context,
            builder: (c) => SafeArea(
              child: ListView(
                shrinkWrap: true,
                children: [
                  ListTile(
                    title: Text(
                      it.label,
                      style: Theme.of(c).textTheme.titleMedium,
                    ),
                    subtitle: Text(it.hint),
                  ),
                  ListTile(
                    leading: Icon(
                      v == null
                          ? Icons.radio_button_checked
                          : Icons.radio_button_off,
                    ),
                    title: Text(tr('默认（{0}）', [it.defaultLabel ?? '-'])),
                    onTap: () => Navigator.pop(c, '\u0000'),
                  ),
                  for (final ch in it.choices)
                    ListTile(
                      leading: Icon(
                        v == ch
                            ? Icons.radio_button_checked
                            : Icons.radio_button_off,
                      ),
                      title: Text(ch),
                      onTap: () => Navigator.pop(c, ch),
                    ),
                ],
              ),
            ),
          );
          if (pick != null) await save(pick == '\u0000' ? null : pick);
        case _K.number:
          final t = await promptText(
            context,
            it.label,
            initial: v == null ? '' : '$v',
            hint: tr('留空 = 默认'),
          );
          if (t == null) return;
          final n = int.tryParse(t.trim());
          if (t.trim().isNotEmpty && n == null) {
            if (context.mounted) snack(context, tr('请输入整数'));
            return;
          }
          if (t.trim().isNotEmpty &&
              (it.path == 'port' || it.path == 'socks-port') &&
              (!context.mounted ||
                  !validProxyPort(context, st.data, it.path, n))) {
            return;
          }
          await save(n);
        case _K.text:
          final t = await promptText(
            context,
            it.label,
            initial: v == null ? '' : '$v',
            hint: tr('留空 = 默认'),
          );
          if (t == null) return;
          await save(t.trim().isEmpty ? null : t.trim());
        case _K.list:
          final t = await promptText(
            context,
            it.label,
            initial: v is List ? v.join('\n') : '',
            hint: tr('每行一个，留空 = 默认'),
          );
          if (t == null) return;
          final items = [
            for (final l in t.split(RegExp(r'[\n,]')))
              if (l.trim().isNotEmpty) l.trim(),
          ];
          await save(items.isEmpty ? null : items);
      }
    }

    return ListTile(
      leading: IconBadge(
        ic,
        size: 32,
        color: set ? Theme.of(context).colorScheme.primary : m.muted,
      ),
      title: Text(it.label),
      subtitle: Text(it.hint, maxLines: 2, overflow: TextOverflow.ellipsis),
      trailing: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 130),
        child: Text(
          valueText,
          textAlign: TextAlign.end,
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontWeight: set ? FontWeight.w700 : FontWeight.w400,
            color: set ? Theme.of(context).colorScheme.primary : m.muted,
            fontSize: 13,
          ),
        ),
      ),
      onTap: edit,
      onLongPress: set ? () => save(null) : null,
    );
  }
}

bool validProxyPort(
  BuildContext context,
  Map<String, dynamic> data,
  String key,
  int? port,
) {
  if (key == 'mixedPort' && port == 0) return true;
  if (port == null || port < 1 || port > 65535) {
    snack(context, tr('端口应为 1 到 65535'));
    return false;
  }
  final advanced = data['advanced'] as Map?;
  for (final k in ['mixedPort', 'port', 'socks-port']) {
    if (k != key && port == (k == 'mixedPort' ? data[k] : advanced?[k])) {
      snack(context, tr('端口不能重复'));
      return false;
    }
  }
  return true;
}

class LanSharingTile extends StatelessWidget {
  const LanSharingTile(this.c, {super.key});
  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final s = c.managedSettings;
    final enabled = s['allowLan'] == true;
    return SwitchListTile(
      secondary: IconBadge(
        Icons.wifi_tethering_rounded,
        size: 32,
        color: Mimo.indigo,
      ),
      title: Text(tr('允许局域网连接')),
      subtitle: Text(
        enabled
            ? '${s['lanAddress']} · ${s['lanUser']}'
            : tr('仅在可信网络开启，局域网 TCP 连接必须认证'),
      ),
      value: enabled,
      onChanged: c.busy || !c.allows('settings.set')
          ? null
          : (on) async {
              final patch = on
                  ? await _credentials(context, s)
                  : {'allowLan': false, 'lanPassword': null};
              if (patch == null || !context.mounted) return;
              await c.saveSettings(patch);
              if (!context.mounted) return;
              if (c.displayError != null) {
                snack(context, c.displayError!);
                return;
              }
              if (!c.live) return;
              if (!c.allows('session.submit')) {
                snack(context, tr('重新连接后生效'));
                return;
              }
              await c.applyPending();
              if (context.mounted && c.displayError != null) {
                snack(context, tr('应用失败，请断开连接并检查监听地址和端口'));
              }
            },
    );
  }

  Future<Map<String, Object?>?> _credentials(
    BuildContext context,
    Map<String, dynamic> s,
  ) {
    final ips = (s['lanAddresses'] as List? ?? []).whereType<String>().toList();
    final saved = s['lanAddress'] as String?;
    final form = GlobalKey<FormState>();
    final patch = <String, Object?>{'allowLan': true};
    String? credential(String? value) =>
        value == null || value.trim().isEmpty || utf8.encode(value).length > 255
        ? tr('不能为空或超过 255 字节')
        : null;
    return showDialog<Map<String, Object?>>(
      context: context,
      builder: (ctx) => AlertDialog(
        scrollable: true,
        title: Text(tr('局域网认证')),
        content: Form(
          key: form,
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextFormField(
                initialValue: ips.contains(saved)
                    ? saved
                    : ips.length == 1
                    ? ips.single
                    : '',
                decoration: InputDecoration(
                  labelText: tr('局域网 IPv4 地址'),
                  helperText: ips.isEmpty ? null : ips.join(' · '),
                  helperMaxLines: 3,
                ),
                validator: (value) {
                  final parts = value!
                      .trim()
                      .split('.')
                      .map(int.tryParse)
                      .toList();
                  if (parts.length == 4 &&
                      parts.every((n) => n != null && n >= 0 && n <= 255) &&
                      (parts[0] == 10 ||
                          parts[0] == 192 && parts[1] == 168 ||
                          parts[0] == 172 &&
                              parts[1]! >= 16 &&
                              parts[1]! <= 31)) {
                    return null;
                  }
                  return tr('请输入本机的私有 IPv4 地址');
                },
                onSaved: (v) => patch['lanAddress'] = v!.trim(),
              ),
              TextFormField(
                initialValue: s['lanUser'] as String?,
                decoration: InputDecoration(labelText: tr('用户名')),
                validator: (v) =>
                    v!.contains(':') ? tr('用户名不能包含冒号') : credential(v),
                onSaved: (v) => patch['lanUser'] = v!.trim(),
              ),
              TextFormField(
                obscureText: true,
                decoration: InputDecoration(labelText: tr('密码')),
                validator: credential,
                onSaved: (v) => patch['lanPassword'] = v,
              ),
            ],
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () {
              if (!form.currentState!.validate()) return;
              form.currentState!.save();
              Navigator.pop(ctx, patch);
            },
            child: Text(tr('开启')),
          ),
        ],
      ),
    );
  }
}
