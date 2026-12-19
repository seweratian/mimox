/// Where a node sits inside its country, for the zoomed-in globe.
///
/// A small built-in table of the cities proxy nodes are usually in, matched
/// by name (Chinese, English or a stand-alone upper-case code such as
/// "US-LAX-01") or by the Cloudflare colo an exit probe reached. Nodes that
/// match nothing stay on their country's centre. A bare 华盛顿 / "washington"
/// names no place on purpose: it may be the state or the capital.
library;

import 'geo_region.dart' show containsWord;

class Place {
  const Place(
    this.country,
    this.lat,
    this.lon, {
    this.zh = const [],
    this.en = const [],
    this.codes = const [],
  });
  final String country;
  final double lat, lon;

  /// Chinese names (found anywhere in a node name) and lower-case English
  /// names (whole words).
  final List<String> zh, en;

  /// Upper-case codes, whole words: IATA airport or metro codes (Cloudflare
  /// colos use them too), and LA.
  final List<String> codes;

  /// The city's name in the language shown.
  String label({required bool english}) => english
      ? en.first.replaceAllMapped(
          RegExp(r'\b[a-z]'),
          (m) => m[0]!.toUpperCase(),
        )
      : zh.first;
}

const places = <Place>[
  // United States
  Place(
    'US',
    34.05,
    -118.24,
    zh: ['洛杉矶', '洛杉磯'],
    en: ['los angeles'],
    codes: ['LAX', 'LA'],
  ),
  Place(
    'US',
    37.34,
    -121.89,
    zh: ['圣何塞', '聖荷西', '硅谷', '矽谷'],
    en: ['san jose', 'silicon valley'],
    codes: ['SJC'],
  ),
  Place('US', 37.35, -121.96, zh: ['圣克拉拉', '聖塔克拉拉'], en: ['santa clara']),
  Place('US', 37.44, -122.14, zh: ['帕洛阿尔托', '帕罗奥图'], en: ['palo alto']),
  Place('US', 37.55, -121.99, zh: ['弗里蒙特'], en: ['fremont']),
  Place(
    'US',
    37.77,
    -122.42,
    zh: ['旧金山', '舊金山', '三藩市'],
    en: ['san francisco'],
    codes: ['SFO'],
  ),
  Place(
    'US',
    38.58,
    -121.49,
    zh: ['萨克拉门托'],
    en: ['sacramento'],
    codes: ['SMF'],
  ),
  Place(
    'US',
    32.72,
    -117.16,
    zh: ['圣迭戈', '圣地亚哥'],
    en: ['san diego'],
    codes: ['SAN'],
  ),
  Place(
    'US',
    47.61,
    -122.33,
    zh: ['西雅图', '西雅圖', '华盛顿州'],
    en: ['seattle', 'washington state'],
    codes: ['SEA'],
  ),
  Place('US', 45.52, -122.68, zh: ['波特兰'], en: ['portland'], codes: ['PDX']),
  Place('US', 36.17, -115.14, zh: ['拉斯维加斯'], en: ['las vegas'], codes: ['LAS']),
  Place('US', 33.45, -112.07, zh: ['凤凰城'], en: ['phoenix'], codes: ['PHX']),
  Place('US', 40.76, -111.89, zh: ['盐湖城'], en: ['salt lake'], codes: ['SLC']),
  Place('US', 39.74, -104.99, zh: ['丹佛'], en: ['denver'], codes: ['DEN']),
  Place('US', 32.78, -96.80, zh: ['达拉斯'], en: ['dallas'], codes: ['DFW']),
  Place('US', 29.76, -95.37, zh: ['休斯顿'], en: ['houston'], codes: ['IAH']),
  Place('US', 30.27, -97.74, zh: ['奥斯汀'], en: ['austin'], codes: ['AUS']),
  Place('US', 39.10, -94.58, zh: ['堪萨斯'], en: ['kansas city'], codes: ['MCI']),
  Place(
    'US',
    44.98,
    -93.27,
    zh: ['明尼阿波利斯'],
    en: ['minneapolis'],
    codes: ['MSP'],
  ),
  Place(
    'US',
    38.63,
    -90.20,
    zh: ['圣路易斯'],
    en: ['st. louis', 'st louis', 'saint louis'],
    codes: ['STL'],
  ),
  Place('US', 41.88, -87.63, zh: ['芝加哥'], en: ['chicago'], codes: ['ORD']),
  Place('US', 42.33, -83.05, zh: ['底特律'], en: ['detroit'], codes: ['DTW']),
  Place('US', 39.96, -83.00, zh: ['哥伦布'], en: ['columbus'], codes: ['CMH']),
  Place('US', 33.75, -84.39, zh: ['亚特兰大'], en: ['atlanta'], codes: ['ATL']),
  Place('US', 35.23, -80.84, zh: ['夏洛特'], en: ['charlotte'], codes: ['CLT']),
  Place('US', 25.76, -80.19, zh: ['迈阿密'], en: ['miami'], codes: ['MIA']),
  Place('US', 27.95, -82.46, zh: ['坦帕'], en: ['tampa'], codes: ['TPA']),
  Place('US', 28.54, -81.38, zh: ['奥兰多'], en: ['orlando'], codes: ['MCO']),
  Place(
    'US',
    39.04,
    -77.49,
    zh: ['阿什本', '弗吉尼亚'],
    en: ['ashburn', 'virginia'],
    codes: ['IAD'],
  ),
  Place(
    'US',
    38.91,
    -77.04,
    zh: ['华盛顿特区'],
    en: ['washington dc', 'washington d.c.'],
    codes: ['DCA'],
  ),
  Place('US', 39.95, -75.17, zh: ['费城'], en: ['philadelphia'], codes: ['PHL']),
  Place('US', 40.44, -80.00, zh: ['匹兹堡'], en: ['pittsburgh'], codes: ['PIT']),
  Place('US', 42.89, -78.88, zh: ['布法罗'], en: ['buffalo'], codes: ['BUF']),
  Place(
    'US',
    40.71,
    -74.01,
    zh: ['纽约', '紐約', '新泽西'],
    en: ['new york', 'new jersey', 'secaucus', 'piscataway'],
    codes: ['JFK', 'EWR', 'LGA', 'NYC'],
  ),
  Place('US', 42.36, -71.06, zh: ['波士顿'], en: ['boston'], codes: ['BOS']),
  Place(
    'US',
    21.31,
    -157.86,
    zh: ['夏威夷', '檀香山'],
    en: ['hawaii', 'honolulu'],
    codes: ['HNL'],
  ),
  // Canada
  Place('CA', 43.65, -79.38, zh: ['多伦多'], en: ['toronto'], codes: ['YYZ']),
  Place('CA', 49.28, -123.12, zh: ['温哥华'], en: ['vancouver'], codes: ['YVR']),
  Place('CA', 45.50, -73.57, zh: ['蒙特利尔'], en: ['montreal'], codes: ['YUL']),
  Place('CA', 51.05, -114.07, zh: ['卡尔加里'], en: ['calgary'], codes: ['YYC']),
  // Japan, Korea, Taiwan
  Place(
    'JP',
    35.68,
    139.69,
    zh: ['东京', '東京'],
    en: ['tokyo'],
    codes: ['NRT', 'HND'],
  ),
  Place('JP', 35.86, 139.65, zh: ['埼玉'], en: ['saitama']),
  Place('JP', 34.69, 135.50, zh: ['大阪'], en: ['osaka'], codes: ['KIX']),
  Place('JP', 35.18, 136.91, zh: ['名古屋'], en: ['nagoya'], codes: ['NGO']),
  Place('JP', 33.59, 130.40, zh: ['福冈', '福岡'], en: ['fukuoka'], codes: ['FUK']),
  Place('JP', 43.06, 141.35, zh: ['札幌'], en: ['sapporo'], codes: ['CTS']),
  Place('JP', 26.21, 127.68, zh: ['冲绳', '沖繩'], en: ['okinawa'], codes: ['OKA']),
  Place('KR', 37.57, 126.98, zh: ['首尔', '首爾'], en: ['seoul'], codes: ['ICN']),
  Place('KR', 37.88, 127.73, zh: ['春川'], en: ['chuncheon']),
  Place('KR', 35.18, 129.08, zh: ['釜山'], en: ['busan'], codes: ['PUS']),
  Place('TW', 25.03, 121.56, zh: ['台北', '臺北'], en: ['taipei'], codes: ['TPE']),
  Place('TW', 25.01, 121.47, zh: ['新北'], en: ['new taipei']),
  Place('TW', 24.99, 121.30, zh: ['桃园', '桃園'], en: ['taoyuan']),
  Place('TW', 24.80, 120.97, zh: ['新竹'], en: ['hsinchu']),
  Place(
    'TW',
    24.15,
    120.67,
    zh: ['台中', '臺中'],
    en: ['taichung'],
    codes: ['RMQ'],
  ),
  Place('TW', 24.08, 120.54, zh: ['彰化'], en: ['changhua']),
  Place('TW', 22.63, 120.30, zh: ['高雄'], en: ['kaohsiung'], codes: ['KHH']),
  // China
  Place('CN', 39.90, 116.40, zh: ['北京'], en: ['beijing'], codes: ['PEK']),
  Place(
    'CN',
    31.23,
    121.47,
    zh: ['上海'],
    en: ['shanghai'],
    codes: ['PVG', 'SHA'],
  ),
  Place('CN', 23.13, 113.26, zh: ['广州'], en: ['guangzhou'], codes: ['CAN']),
  Place('CN', 22.54, 114.06, zh: ['深圳'], en: ['shenzhen'], codes: ['SZX']),
  Place('CN', 30.27, 120.16, zh: ['杭州'], en: ['hangzhou'], codes: ['HGH']),
  Place('CN', 30.57, 104.07, zh: ['成都'], en: ['chengdu'], codes: ['CTU']),
  // Europe
  Place(
    'GB',
    51.51,
    -0.13,
    zh: ['伦敦', '倫敦'],
    en: ['london'],
    codes: ['LHR', 'LGW'],
  ),
  Place('GB', 53.48, -2.24, zh: ['曼彻斯特'], en: ['manchester'], codes: ['MAN']),
  Place('GB', 55.95, -3.19, zh: ['爱丁堡'], en: ['edinburgh'], codes: ['EDI']),
  Place('IE', 53.35, -6.26, zh: ['都柏林'], en: ['dublin'], codes: ['DUB']),
  Place('FR', 48.86, 2.35, zh: ['巴黎'], en: ['paris'], codes: ['CDG']),
  Place('FR', 43.30, 5.37, zh: ['马赛'], en: ['marseille'], codes: ['MRS']),
  Place('FR', 50.69, 3.17, zh: ['鲁贝'], en: ['roubaix']),
  Place('NL', 52.37, 4.90, zh: ['阿姆斯特丹'], en: ['amsterdam'], codes: ['AMS']),
  Place('NL', 51.92, 4.48, zh: ['鹿特丹'], en: ['rotterdam'], codes: ['RTM']),
  Place('DE', 50.11, 8.68, zh: ['法兰克福'], en: ['frankfurt'], codes: ['FRA']),
  Place('DE', 52.52, 13.40, zh: ['柏林'], en: ['berlin'], codes: ['BER', 'TXL']),
  Place(
    'DE',
    51.23,
    6.77,
    zh: ['杜塞尔多夫'],
    en: ['dusseldorf', 'düsseldorf'],
    codes: ['DUS'],
  ),
  Place('DE', 48.14, 11.58, zh: ['慕尼黑'], en: ['munich'], codes: ['MUC']),
  Place('DE', 53.55, 9.99, zh: ['汉堡'], en: ['hamburg'], codes: ['HAM']),
  Place(
    'DE',
    49.45,
    11.08,
    zh: ['纽伦堡'],
    en: ['nuremberg', 'nurnberg', 'nürnberg'],
    codes: ['NUE'],
  ),
  Place('DE', 50.48, 12.37, zh: ['法尔肯施泰因'], en: ['falkenstein']),
  Place(
    'CH',
    47.38,
    8.54,
    zh: ['苏黎世'],
    en: ['zurich', 'zürich'],
    codes: ['ZRH'],
  ),
  Place('CH', 46.20, 6.14, zh: ['日内瓦'], en: ['geneva'], codes: ['GVA']),
  Place('IT', 45.46, 9.19, zh: ['米兰'], en: ['milan'], codes: ['MXP']),
  Place('IT', 41.90, 12.50, zh: ['罗马'], en: ['rome'], codes: ['FCO']),
  Place('ES', 40.42, -3.70, zh: ['马德里'], en: ['madrid'], codes: ['MAD']),
  Place('ES', 41.39, 2.17, zh: ['巴塞罗那'], en: ['barcelona'], codes: ['BCN']),
  Place('SE', 59.33, 18.07, zh: ['斯德哥尔摩'], en: ['stockholm'], codes: ['ARN']),
  Place('FI', 60.17, 24.94, zh: ['赫尔辛基'], en: ['helsinki'], codes: ['HEL']),
  Place('PL', 52.23, 21.01, zh: ['华沙'], en: ['warsaw'], codes: ['WAW']),
  Place('RU', 55.76, 37.62, zh: ['莫斯科'], en: ['moscow'], codes: ['DME', 'SVO']),
  Place('RU', 59.93, 30.34, zh: ['圣彼得堡'], en: ['petersburg'], codes: ['LED']),
  Place('RU', 55.01, 82.93, zh: ['新西伯利亚'], en: ['novosibirsk'], codes: ['OVB']),
  Place(
    'RU',
    48.48,
    135.08,
    zh: ['伯力', '哈巴罗夫斯克'],
    en: ['khabarovsk'],
    codes: ['KHV'],
  ),
  Place(
    'RU',
    43.12,
    131.89,
    zh: ['海参崴', '符拉迪沃斯托克'],
    en: ['vladivostok'],
    codes: ['VVO'],
  ),
  Place('TR', 41.01, 28.98, zh: ['伊斯坦布尔'], en: ['istanbul'], codes: ['IST']),
  // Middle East, Asia and Oceania
  Place('AE', 25.20, 55.27, zh: ['迪拜'], en: ['dubai'], codes: ['DXB']),
  Place('IN', 19.08, 72.88, zh: ['孟买'], en: ['mumbai'], codes: ['BOM']),
  Place('IN', 28.61, 77.21, zh: ['新德里', '德里'], en: ['delhi'], codes: ['DEL']),
  Place('IN', 13.08, 80.27, zh: ['金奈'], en: ['chennai'], codes: ['MAA']),
  Place(
    'IN',
    12.97,
    77.59,
    zh: ['班加罗尔'],
    en: ['bangalore', 'bengaluru'],
    codes: ['BLR'],
  ),
  Place('TH', 13.76, 100.50, zh: ['曼谷'], en: ['bangkok'], codes: ['BKK']),
  Place('VN', 21.03, 105.85, zh: ['河内'], en: ['hanoi'], codes: ['HAN']),
  Place(
    'VN',
    10.82,
    106.63,
    zh: ['胡志明'],
    en: ['ho chi minh', 'saigon'],
    codes: ['SGN'],
  ),
  Place('MY', 3.14, 101.69, zh: ['吉隆坡'], en: ['kuala lumpur'], codes: ['KUL']),
  Place('ID', -6.21, 106.85, zh: ['雅加达'], en: ['jakarta'], codes: ['CGK']),
  Place('PH', 14.60, 120.98, zh: ['马尼拉'], en: ['manila'], codes: ['MNL']),
  Place('AU', -33.87, 151.21, zh: ['悉尼'], en: ['sydney'], codes: ['SYD']),
  Place('AU', -37.81, 144.96, zh: ['墨尔本'], en: ['melbourne'], codes: ['MEL']),
  Place('AU', -27.47, 153.03, zh: ['布里斯班'], en: ['brisbane'], codes: ['BNE']),
  Place('AU', -31.95, 115.86, zh: ['珀斯'], en: ['perth'], codes: ['PER']),
  Place('AU', -34.93, 138.60, zh: ['阿德莱德'], en: ['adelaide'], codes: ['ADL']),
  Place('NZ', -36.85, 174.76, zh: ['奥克兰'], en: ['auckland'], codes: ['AKL']),
  // Latin America and Africa
  Place('MX', 19.43, -99.13, zh: ['墨西哥城'], en: ['mexico city'], codes: ['MEX']),
  Place(
    'BR',
    -23.55,
    -46.63,
    zh: ['圣保罗'],
    en: ['sao paulo', 'são paulo'],
    codes: ['GRU'],
  ),
  Place('BR', -22.91, -43.17, zh: ['里约'], en: ['rio'], codes: ['GIG']),
  Place(
    'AR',
    -34.60,
    -58.38,
    zh: ['布宜诺斯艾利斯'],
    en: ['buenos aires'],
    codes: ['EZE'],
  ),
  Place('CL', -33.45, -70.67, zh: ['圣地亚哥'], en: ['santiago'], codes: ['SCL']),
  Place(
    'ZA',
    -26.20,
    28.05,
    zh: ['约翰内斯堡'],
    en: ['johannesburg'],
    codes: ['JNB'],
  ),
  Place('ZA', -33.92, 18.42, zh: ['开普敦'], en: ['cape town'], codes: ['CPT']),
];

/// The place a node name names inside [country], or null. The longest name
/// found wins, so "San Jose" is not San Diego's "SAN" and 华盛顿州 is
/// Seattle.
Place? placeOf(String name, String country) {
  final lower = name.toLowerCase();
  Place? best;
  var length = 0;
  for (final p in places) {
    if (p.country != country) continue;
    for (final w in [
      ...p.zh.where(name.contains),
      ...p.en.where((w) => containsWord(lower, w)),
      ...p.codes.where((c) => containsWord(name, c)),
    ]) {
      if (w.length > length) (best, length) = (p, w.length);
    }
  }
  return best;
}

final Map<String, Place> _byIata = {
  for (final p in places)
    for (final c in p.codes) c: p,
};

/// The place of a Cloudflare colo (an IATA code), or null when it is not in
/// the table.
Place? placeOfColo(String colo) => _byIata[colo];

/// What the globe frames when it zooms into a country: the centre and the
/// span (degrees of arc across) that shows the whole country.
typedef CountryFrame = ({double lat, double lon, double span});

/// Frames of the countries in `regions`; a country missing here is framed at
/// its region point with [defaultSpan].
const countryFrames = <String, CountryFrame>{
  'HK': (lat: 22.35, lon: 114.15, span: 3),
  'MO': (lat: 22.19, lon: 113.54, span: 3),
  'SG': (lat: 1.35, lon: 103.82, span: 3),
  'TW': (lat: 23.7, lon: 121.0, span: 5),
  'JP': (lat: 36.0, lon: 136.5, span: 20),
  'KR': (lat: 36.4, lon: 127.9, span: 8),
  'US': (lat: 39.0, lon: -98.0, span: 56),
  'CA': (lat: 56.0, lon: -96.0, span: 60),
  'MX': (lat: 23.6, lon: -102.5, span: 30),
  'BR': (lat: -14.2, lon: -51.9, span: 40),
  'AR': (lat: -38.4, lon: -63.6, span: 35),
  'CL': (lat: -35.7, lon: -71.5, span: 40),
  'GB': (lat: 54.0, lon: -2.5, span: 11),
  'IE': (lat: 53.4, lon: -8.0, span: 5),
  'FR': (lat: 46.6, lon: 2.4, span: 11),
  'DE': (lat: 51.2, lon: 10.4, span: 10),
  'NL': (lat: 52.2, lon: 5.3, span: 4),
  'BE': (lat: 50.6, lon: 4.6, span: 3),
  'CH': (lat: 46.8, lon: 8.2, span: 4),
  'AT': (lat: 47.6, lon: 14.1, span: 6),
  'IT': (lat: 42.5, lon: 12.6, span: 12),
  'ES': (lat: 40.2, lon: -3.7, span: 11),
  'PT': (lat: 39.6, lon: -8.0, span: 6),
  'SE': (lat: 62.0, lon: 16.0, span: 16),
  'NO': (lat: 64.5, lon: 13.0, span: 18),
  'FI': (lat: 64.5, lon: 26.0, span: 12),
  'DK': (lat: 56.0, lon: 10.0, span: 5),
  'PL': (lat: 52.0, lon: 19.4, span: 8),
  'UA': (lat: 48.4, lon: 31.2, span: 14),
  'RU': (lat: 60.0, lon: 90.0, span: 100),
  'TR': (lat: 39.0, lon: 35.2, span: 18),
  'IL': (lat: 31.4, lon: 35.0, span: 4),
  'AE': (lat: 24.3, lon: 54.3, span: 5),
  'ID': (lat: -2.5, lon: 118.0, span: 45),
  'IN': (lat: 22.0, lon: 79.0, span: 32),
  'PK': (lat: 30.4, lon: 69.3, span: 16),
  'KZ': (lat: 48.0, lon: 67.0, span: 30),
  'MN': (lat: 46.9, lon: 103.8, span: 25),
  'TH': (lat: 13.5, lon: 101.0, span: 14),
  'VN': (lat: 16.0, lon: 106.3, span: 15),
  'MY': (lat: 4.2, lon: 108.0, span: 20),
  'PH': (lat: 12.9, lon: 121.8, span: 16),
  'KH': (lat: 12.6, lon: 104.9, span: 6),
  'MM': (lat: 19.8, lon: 96.0, span: 15),
  'AU': (lat: -26.0, lon: 134.0, span: 40),
  'NZ': (lat: -41.0, lon: 174.0, span: 14),
  'ZA': (lat: -29.0, lon: 25.0, span: 16),
  'EG': (lat: 26.8, lon: 30.8, span: 12),
  'NG': (lat: 9.1, lon: 8.7, span: 12),
  'CN': (lat: 35.9, lon: 104.2, span: 45),
};

const defaultSpan = 12.0;
