import '../l10n/l10n.dart';

/// The built-in rule templates a profile or the library can use instead of
/// its own rules: rule source, name and what it does.
List<(String, String, String)> ruleTemplates() => [
  (
    'template:bypass_cn',
    tr('绕过大陆'),
    tr('内置官方 GeoSite/GeoIP 离线直连，零外部依赖，完整覆盖 Google / 翻译 / Play 商店'),
  ),
  (
    'template:bypass_cn_adblock',
    tr('去广告 + 绕过大陆'),
    tr('在「绕过大陆」之上拦截常见的广告域名，同样离线可用'),
  ),
  (
    'template:gfw',
    tr('仅代理 GFW 列表'),
    tr('只有 GFW 列表里的网站、Google 和 Telegram 走代理，其他全部直连'),
  ),
  (
    'template:fine',
    tr('精细分流（DustinWin）'),
    tr('每日更新 .mrs 规则集，独立分组控制 AI 服务、谷歌服务、国际流媒体、电报消息与国内直连'),
  ),
  ('template:global', tr('全局代理'), tr('全部走「节点选择」')),
];
