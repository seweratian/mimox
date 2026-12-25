import 'dart:convert';

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';

enum _K { flag, choice, number, text, list }

/// One mihomo key in 高级设置: a dotted path into the config.
class _Item {
  const _Item(
    this.path,
    this.label,
    this.hint,
    this.help,
    this.kind, {
    this.choices = const [],
    this.defaultLabel,
    this.reconnect = false,
    this.mihomoOnly = false,
  });
  final String path, label, hint, help;
  final _K kind;
  final List<String> choices;

  /// What mihomo (or the source) does when the item is left unset.
  final String? defaultLabel;

  /// Takes effect only after reconnecting.
  final bool reconnect;

  /// No part in how a node on the Xray engine connects.
  final bool mihomoOnly;
}

/// Advanced settings, mapped to
/// the mihomo keys they control. Unset = the subscription's (or mihomo's)
/// own value; a set value is merged over it before overrides run.
class AdvancedSettingsPage extends StatelessWidget {
  const AdvancedSettingsPage(this.c, {super.key});
  final AppController c;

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
          tr(
            '测速默认把建立连接的时间也算进去，协议握手次数多的节点会显得更慢。开启后只算一次数据往返，不同协议的节点可以公平比较。\n\n只改变显示的延迟数字，不会让网络变快或变慢。',
          ),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'tcp-concurrent',
          tr('TCP 并发连接'),
          tr('域名解析出多个 IP 时同时连接，用最快的那个'),
          tr(
            '一个域名常对应多个 IP。开启后同时连接这些 IP，谁先连上就用谁，某个 IP 不通时不用等它超时。\n\n适合直连网站或节点域名有多个 IP 的情况；会多建立几个连接。',
          ),
          _K.flag,
          mihomoOnly: true,
          defaultLabel: tr('关'),
        ),
        // On Android mihomo keeps TCP keep-alive off whatever these say.
        if (c.hostBridge == null) ...[
          _Item(
            'keep-alive-interval',
            tr('保活间隔（秒）'),
            tr('TCP Keep-Alive 探测的间隔'),
            tr(
              '长时间没有数据的连接会定期发一个很小的探测包，防止被路由器或运营商断开。这里是两次探测之间的间隔。\n\n值越小越不容易断，但更耗电；一般不用改。',
            ),
            _K.number,
            mihomoOnly: true,
            defaultLabel: '15',
          ),
          _Item(
            'keep-alive-idle',
            tr('保活空闲（秒）'),
            tr('连接空闲多久后开始保活探测'),
            tr('连接没有数据多久之后，开始发送保活探测包。\n\n如果聊天、远程桌面等长连接放着不动就会断，可以改小一些。'),
            _K.number,
            mihomoOnly: true,
            defaultLabel: '15',
          ),
          _Item(
            'disable-keep-alive',
            tr('关闭 TCP 保活'),
            tr('省电，但部分网络下长连接可能被中断'),
            tr(
              '开启后不再发送保活探测包，上面两项也随之失效。\n\n能省一点电和流量，但空闲的连接更容易被中途断开。没有特别需要请保持关闭。',
            ),
            _K.flag,
            mihomoOnly: true,
            defaultLabel: tr('关'),
          ),
        ],
        if (!c.remote && c.hostBridge == null)
          _Item(
            'find-process-mode',
            tr('进程匹配'),
            tr('PROCESS-NAME 规则需要；strict 只在有进程规则时查找'),
            tr(
              '决定要不要查出每个连接来自哪个程序，「按程序名分流」的规则靠它工作。\n\noff：不查，这类规则失效\nstrict：只有规则需要时才查\nalways：每个连接都查，连接列表能一直显示程序名，稍多占用一些 CPU',
            ),
            _K.choice,
            choices: ['off', 'strict', 'always'],
            defaultLabel: 'strict',
          ),
        if (c.hostBridge == null)
          _Item(
            'interface-name',
            tr('出口网卡'),
            tr('所有出站连接绑定到这块网卡（如 eth0、WLAN）'),
            tr(
              '电脑或路由器有多张网卡（比如同时连着网线和 Wi-Fi）时，指定从哪一张上网。\n\n填错名字会导致全部连不上；只有一张网卡时不用填。',
            ),
            _K.text,
            mihomoOnly: true,
            defaultLabel: tr('自动'),
          ),
        if (c.supports('settings.routingMark'))
          _Item(
            'routing-mark',
            tr('Routing Mark'),
            tr('Linux 出站连接打的 fwmark'),
            tr(
              '给 mihomo 发出的连接打上一个数字标记，配合 Linux 的策略路由（ip rule）或防火墙使用。\n\n只在自己配置过这类路由规则时才需要填。',
            ),
            _K.number,
            mihomoOnly: true,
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
          tr(
            '由内核负责解析域名，按域名分流、fake-ip 和防污染都依赖它。\n\n关闭后域名交给系统解析，部分规则可能失效，通常只在排查问题时临时关闭。',
          ),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'dns.enhanced-mode',
          tr('增强模式'),
          tr('fake-ip 更快、防污染；redir-host 返回真实 IP，兼容性更好'),
          tr(
            '决定内核怎样回答应用的域名查询。\n\nfake-ip：先给应用一个假地址，真正连接时再处理。速度快、不怕污染，推荐使用\nredir-host：返回真实地址。少数游戏、局域网设备或银行应用在 fake-ip 下异常时改用它',
          ),
          _K.choice,
          choices: ['fake-ip', 'redir-host'],
          defaultLabel: 'fake-ip',
        ),
        _Item(
          'dns.fake-ip-range',
          tr('Fake-IP 网段'),
          tr('分配给 fake-ip 的地址段'),
          tr(
            'fake-ip 模式分配假地址时使用的网段。\n\n默认网段是保留地址，一般不会冲突；只有和公司内网或其他 VPN 撞了网段时才需要改。',
          ),
          _K.text,
          defaultLabel: '198.18.0.1/16',
        ),
        _Item(
          'dns.ipv6',
          tr('DNS 返回 IPv6'),
          tr('关闭后只返回 IPv4 地址'),
          tr(
            '内核解析域名时是否给出 IPv6 地址。\n\n还要同时打开设置页里的 IPv6 才会真正生效；网络没有 IPv6 时请保持关闭，否则可能变慢。',
          ),
          _K.flag,
          defaultLabel: tr('跟随 IPv6'),
        ),
        _Item(
          'dns.default-nameserver',
          tr('默认 DNS'),
          tr('只用来解析其他 DNS 服务器的域名，必须是 IP'),
          tr(
            'DNS 服务器写成网址（如 https://dns.example/dns-query）时，要先查出它自己的 IP，这里就是干这个用的。\n\n不参与其他域名的解析，所以必须直接填 IP，例如 223.5.5.5。',
          ),
          _K.list,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.nameserver',
          tr('远程 DNS'),
          tr('主要的 DNS 服务器，可写 https:// tls:// 等'),
          tr(
            '平时查询域名用的主要服务器，可以填多个，内核同时查询并采用最快的回答。\n\n支持普通 IP、https://（DoH）、tls://（DoT）、quic:// 等写法。',
          ),
          _K.list,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.direct-nameserver',
          tr('直连 DNS'),
          tr('直连出站的域名用它解析（国内 DNS）'),
          tr(
            '规则判定为直连的网站，用这里的服务器再解析一次。\n\n填国内 DNS 能让国内网站连到离你最近的服务器；不填就沿用远程 DNS 的结果。',
          ),
          _K.list,
          defaultLabel: tr('无'),
        ),
        _Item(
          'dns.proxy-server-nameserver',
          tr('节点域名 DNS'),
          tr('专门解析节点服务器的域名'),
          tr(
            '专门用来查「节点服务器」的地址。节点域名被污染、所有节点都超时的时候，换成可靠的 DoH 往往能解决。\n\n用 Xray 连接的节点由系统 DNS 解析。',
          ),
          _K.list,
          mihomoOnly: true,
          defaultLabel: tr('订阅或模板'),
        ),
        _Item(
          'dns.respect-rules',
          tr('DNS 查询遵循规则'),
          tr('DNS 请求也按分流规则走代理或直连（需同时设置节点域名 DNS）'),
          tr(
            '开启后，发往 DNS 服务器的请求本身也按分流规则走，例如海外 DNS 经过代理查询。\n\n必须先设置「节点域名 DNS」，否则查节点地址要先连上节点，会互相等待而连不上。',
          ),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'dns.use-system-hosts',
          tr('使用系统 hosts'),
          tr('解析时先查系统的 hosts 文件'),
          tr('系统 hosts 文件里写过的域名，直接用里面的地址。\n\n开发调试时常用；怀疑 hosts 被其他软件改过时可以关闭。'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'dns.prefer-h3',
          tr('DoH 优先 HTTP/3'),
          tr('DoH 服务器支持时用 HTTP/3'),
          tr(
            '只影响 https:// 开头的 DNS 服务器：先尝试更快的 HTTP/3（走 UDP）。\n\n部分网络会限制 UDP，如果开启后解析变慢，请关闭。',
          ),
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
          tr('覆盖订阅的嗅探开关'),
          tr('订阅自带嗅探设置时，也按这里开或关'),
          tr(
            '「嗅探」是从连接的开头读出它要访问的域名，让按域名写的规则能够匹配。\n\n不设置时：订阅自带嗅探设置就用订阅的，没有就看设置页的「域名嗅探」。在这里选开或关，则一律以这里为准。',
          ),
          _K.flag,
          defaultLabel: tr('跟随订阅'),
        ),
        _Item(
          'sniffer.override-destination',
          tr('用嗅探结果覆盖目标'),
          tr('出站连接使用嗅探到的域名'),
          tr(
            '嗅探到域名后，用域名去连接，而不是应用原来给的 IP。\n\n能避开被污染的 IP，由节点那边重新解析；个别应用因此连不上时可以关闭。需要嗅探已开启。',
          ),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.parse-pure-ip',
          tr('嗅探纯 IP 连接'),
          tr('没有域名的连接也尝试嗅探'),
          tr('有些应用不查域名、直接连 IP。开启后也会尝试读出它们实际访问的域名。\n\n需要嗅探已开启。'),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.force-dns-mapping',
          tr('强制 DNS 映射'),
          tr('对 redir-host 的结果也做嗅探'),
          tr(
            '增强模式选 redir-host 时，应用拿到的是真实 IP。开启后仍然会嗅探这些连接，结果更准确。\n\n使用 fake-ip 时没有影响；需要嗅探已开启。',
          ),
          _K.flag,
          defaultLabel: tr('开'),
        ),
        _Item(
          'sniffer.sniff.HTTP.ports',
          tr('HTTP 嗅探端口'),
          tr('端口或范围，如 80、8080-8880'),
          tr('只在这些端口上读取没有加密的 HTTP 网站域名。\n\n网站用了特殊端口、规则匹配不到时，把端口加进来。需要嗅探已开启。'),
          _K.list,
          defaultLabel: '80, 8080-8880',
        ),
        _Item(
          'sniffer.sniff.TLS.ports',
          tr('TLS 嗅探端口'),
          tr('端口或范围'),
          tr('只在这些端口上读取 HTTPS 等加密连接的域名。只看握手里公开的域名，不会解密内容。\n\n需要嗅探已开启。'),
          _K.list,
          defaultLabel: '443, 8443',
        ),
        _Item(
          'sniffer.sniff.QUIC.ports',
          tr('QUIC 嗅探端口'),
          tr('端口或范围'),
          tr('QUIC 是走 UDP 的新一代网页连接，视频网站和谷歌服务常用。只在这些端口上读取它的域名。\n\n需要嗅探已开启。'),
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
          tr(
            '额外开一个只支持 HTTP 代理的端口。\n\n「混合端口」已经同时支持 HTTP 和 SOCKS5，只有某个软件必须使用单独端口时才需要。',
          ),
          _K.number,
          defaultLabel: tr('不开'),
          reconnect: true,
        ),
        _Item(
          'socks-port',
          tr('单独的 SOCKS5 端口'),
          tr('1 到 65535，不能与其他端口重复，留空关闭'),
          tr(
            '额外开一个只支持 SOCKS5 代理的端口。\n\n「混合端口」已经同时支持 HTTP 和 SOCKS5，只有某个软件必须使用单独端口时才需要。',
          ),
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
            tr(
              '让外部设备更容易主动连到你，联机游戏、语音通话和 P2P 下载可能更顺畅（类似 NAT 类型变好）。\n\n节点本身也要支持才有效果；平时不需要。',
            ),
            _K.flag,
            defaultLabel: tr('关'),
            reconnect: true,
          ),
          _Item(
            'tun.udp-timeout',
            tr('UDP 会话超时（秒）'),
            tr('UDP 会话多久没有数据就关闭'),
            tr('一条 UDP 会话多久没有数据就收回。\n\n游戏或通话静置一会儿就断开时可以调大；调小能省一点内存。'),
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
          tr(
            'GeoIP 数据用来判断一个 IP 属于哪个国家，GEOIP 规则靠它工作。dat 和 mmdb 是两种文件格式。\n\n效果基本一样，只有你自备的数据是 dat 格式时才需要打开。',
          ),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'geo-auto-update',
          tr('自动更新 GEO 数据'),
          tr('由内核定期下载 GeoIP / GeoSite'),
          tr(
            '让内核在后台定期下载最新的 IP 归属和网站分类数据，分流更准确。\n\n下载需要能访问下面的地址；也可以在「工具箱」里手动更新。',
          ),
          _K.flag,
          defaultLabel: tr('关'),
        ),
        _Item(
          'geo-update-interval',
          tr('GEO 更新间隔（小时）'),
          tr('自动更新的间隔'),
          tr('隔多少小时检查一次新数据，只在打开自动更新后有效。\n\n数据通常每天更新一次，不必设得很短。'),
          _K.number,
          defaultLabel: '24',
        ),
        _Item(
          'geox-url.geoip',
          tr('GeoIP 下载地址'),
          tr('dat 格式'),
          tr('GeoIP（IP 归属）数据的下载位置，仅在使用 dat 格式时用到。\n\n默认地址下载不动时，可以换成镜像地址。'),
          _K.text,
          defaultLabel: tr('内核默认'),
        ),
        _Item(
          'geox-url.geosite',
          tr('GeoSite 下载地址'),
          tr('dat 格式'),
          tr('GeoSite（网站分类）数据的下载位置，GEOSITE 规则靠它工作。\n\n默认地址下载不动时，可以换成镜像地址。'),
          _K.text,
          defaultLabel: tr('内核默认'),
        ),
        _Item(
          'geox-url.mmdb',
          tr('MMDB 下载地址'),
          tr('mmdb 格式'),
          tr('GeoIP（IP 归属）数据的下载位置，在使用默认的 mmdb 格式时用到。\n\n默认地址下载不动时，可以换成镜像地址。'),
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
          tr(
            '决定日志记录得多详细，从 silent（不记录）到 debug（最详细）。\n\n平时用 info 或 warning；只在排查问题时临时用 debug。Xray 固定只记录警告和错误。',
          ),
          _K.choice,
          choices: ['silent', 'error', 'warning', 'info', 'debug'],
          mihomoOnly: true,
          defaultLabel: 'info',
        ),
        _Item(
          'profile.store-fake-ip',
          tr('保存 Fake-IP 映射'),
          tr('重启后 fake-ip 地址不变'),
          tr(
            '记住每个域名分到的假地址，重新启动后仍然一致。\n\n关闭后，重启时一些还记着旧地址的应用可能短暂打不开网页。只在 fake-ip 模式下有用。',
          ),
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
      final st = c.settings;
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
                tr(
                  '没有改过的项使用订阅或内核自己的值，长按一项可以恢复默认，覆写仍能修改这里的设置。\n\n规则、DNS、嗅探始终由 mihomo 处理，不论节点用哪个内核。标有 mihomo 的项只影响由 mihomo 连接的节点。',
                ),
                style: TextStyle(color: m.muted, fontSize: 12.5, height: 1.5),
              ),
            ),
            for (final (title, ic, items) in _sections)
              SettingsGroup(
                title: title,
                children: [
                  for (final it in items) _tile(context, st, it, ic, save),
                ],
              ),
            SettingsGroup(
              title: tr('测速'),
              children: [
                for (final key in ['delayTestUrl', 'delayTimeoutMs'])
                  Builder(
                    builder: (context) {
                      final url = key == 'delayTestUrl';
                      final title = url ? tr('测速地址') : tr('超时（毫秒）');
                      final value = url
                          ? st.delayTestUrl
                          : '${st.delayTimeoutMs}';
                      return ListTile(
                        leading: icon(
                          url ? Icons.link : Icons.timer_outlined,
                          Mimo.cyan,
                        ),
                        title: SettingTitle(
                          title,
                          help: url
                              ? tr(
                                  '测速时让每个节点访问这个网址，用时就是延迟。\n\n请选一个小而稳定、国外也能访问的地址；换成某个网站的地址，就能看出节点访问它的快慢。',
                                )
                              : tr(
                                  '测速时等待多久没有回应就算超时，最多 15000 毫秒（15 秒）。\n\n设得太小，会把较慢但还能用的节点误判为超时。',
                                ),
                        ),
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
                  title: SettingTitle(
                    tr('同时测速的节点数'),
                    help: tr(
                      '一次同时测多少个节点。数字越大测得越快，但网络或路由器性能较弱时，结果会偏高甚至误报超时。\n\n如果全部测速后大量节点超时，单独测又正常，请调小。',
                    ),
                  ),
                  subtitle: Text(tr('地区和全部测速时同时进行的数量')),
                  trailing: Text(
                    '${st.delayConcurrency}',
                    style: const TextStyle(fontWeight: FontWeight.w700),
                  ),
                  onTap: () async {
                    final v = await promptText(
                      context,
                      tr('同时测速的节点数'),
                      initial: '${st.delayConcurrency}',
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
    ManagedSettings st,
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
        'advanced': st.advancedWith(it.path, nv),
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
              (!context.mounted || !validProxyPort(context, st, it.path, n))) {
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
            multiline: true,
          );
          if (t == null) return;
          final items = [
            for (final l in t.split(RegExp(r'[\n,]')))
              if (l.trim().isNotEmpty) l.trim(),
          ];
          await save(items.isEmpty ? null : items);
      }
    }

    // An address or a list needs the whole width, so it goes under the hint.
    final long = it.kind == _K.text || it.kind == _K.list;
    final value = Text(
      long && !set ? tr('默认（{0}）', [valueText]) : valueText,
      maxLines: 2,
      overflow: TextOverflow.ellipsis,
      style: TextStyle(
        fontWeight: set ? FontWeight.w700 : FontWeight.w400,
        color: set ? Theme.of(context).colorScheme.primary : m.muted,
        fontSize: 13,
      ),
    );

    return ListTile(
      leading: IconBadge(
        ic,
        size: 32,
        color: set ? Theme.of(context).colorScheme.primary : m.muted,
      ),
      title: SettingTitle(it.label, help: it.help, mihomoOnly: it.mihomoOnly),
      subtitle: long
          ? Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [Text(it.hint), const SizedBox(height: 4), value],
            )
          : Text(it.hint),
      trailing: long ? null : value,
      onTap: edit,
      onLongPress: set ? () => save(null) : null,
    );
  }
}

bool validProxyPort(
  BuildContext context,
  ManagedSettings settings,
  String key,
  int? port,
) {
  if (key == 'mixedPort' && port == 0) return true;
  if (port == null || port < 1 || port > 65535) {
    snack(context, tr('端口应为 1 到 65535'));
    return false;
  }
  final used = {
    'mixedPort': settings.mixedPort,
    for (final k in ['port', 'socks-port']) k: settings.advanced[k],
  };
  for (final MapEntry(key: other, :value) in used.entries) {
    if (other != key && value == port) {
      snack(context, tr('端口不能重复'));
      return false;
    }
  }
  return true;
}

class LanSharingTile extends StatelessWidget {
  const LanSharingTile(this.c, {super.key});
  final AppController c;

  @override
  Widget build(BuildContext context) {
    final s = c.settings;
    final enabled = s.allowLan;
    return SwitchListTile(
      secondary: IconBadge(
        Icons.wifi_tethering_rounded,
        size: 32,
        color: Mimo.indigo,
      ),
      title: Text(tr('允许局域网连接')),
      subtitle: Text(
        enabled
            ? '${s.lanAddress} · ${s.lanUser}'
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
    ManagedSettings s,
  ) {
    final ips = s.lanAddresses;
    final saved = s.lanAddress;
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
                initialValue: s.lanUser,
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
