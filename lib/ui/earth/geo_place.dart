/// Where a node sits inside its country, for the zoomed-in globe.
///
/// A small built-in table of the cities proxy nodes are usually in, matched
/// by name (Chinese, English or a stand-alone IATA airport code such as
/// "US-LAX-01") or by the Cloudflare colo an exit probe reached. Nodes that
/// match nothing stay on their country's centre.
library;

import 'geo_region.dart' show containsWord;

class Place {
  const Place(
    this.country,
    this.lat,
    this.lon, {
    this.zh = const [],
    this.en = const [],
    this.iata = const [],
  });
  final String country;
  final double lat, lon;
  final List<String> zh, en, iata;
}

const places = <Place>[
  // United States
  Place(
    'US',
    34.05,
    -118.24,
    zh: ['洛杉矶', '洛杉磯'],
    en: ['los angeles'],
    iata: ['LAX'],
  ),
  Place(
    'US',
    37.34,
    -121.89,
    zh: ['圣何塞', '聖荷西', '硅谷', '矽谷'],
    en: ['san jose', 'silicon valley'],
    iata: ['SJC'],
  ),
  Place('US', 37.55, -121.99, zh: ['弗里蒙特'], en: ['fremont']),
  Place(
    'US',
    37.77,
    -122.42,
    zh: ['旧金山', '舊金山', '三藩市'],
    en: ['san francisco'],
    iata: ['SFO'],
  ),
  Place(
    'US',
    47.61,
    -122.33,
    zh: ['西雅图', '西雅圖'],
    en: ['seattle'],
    iata: ['SEA'],
  ),
  Place('US', 45.52, -122.68, zh: ['波特兰'], en: ['portland'], iata: ['PDX']),
  Place('US', 36.17, -115.14, zh: ['拉斯维加斯'], en: ['las vegas'], iata: ['LAS']),
  Place('US', 33.45, -112.07, zh: ['凤凰城'], en: ['phoenix'], iata: ['PHX']),
  Place('US', 32.78, -96.80, zh: ['达拉斯'], en: ['dallas'], iata: ['DFW']),
  Place('US', 29.76, -95.37, zh: ['休斯顿'], en: ['houston'], iata: ['IAH']),
  Place('US', 39.74, -104.99, zh: ['丹佛'], en: ['denver'], iata: ['DEN']),
  Place('US', 40.76, -111.89, zh: ['盐湖城'], en: ['salt lake'], iata: ['SLC']),
  Place('US', 39.10, -94.58, zh: ['堪萨斯'], en: ['kansas city'], iata: ['MCI']),
  Place('US', 44.98, -93.27, en: ['minneapolis'], iata: ['MSP']),
  Place('US', 41.88, -87.63, zh: ['芝加哥'], en: ['chicago'], iata: ['ORD']),
  Place('US', 33.75, -84.39, zh: ['亚特兰大'], en: ['atlanta'], iata: ['ATL']),
  Place('US', 25.76, -80.19, zh: ['迈阿密'], en: ['miami'], iata: ['MIA']),
  Place(
    'US',
    39.04,
    -77.49,
    zh: ['阿什本', '弗吉尼亚', '华盛顿'],
    en: ['ashburn', 'virginia', 'washington'],
    iata: ['IAD'],
  ),
  Place(
    'US',
    40.71,
    -74.01,
    zh: ['纽约', '紐約'],
    en: ['new york'],
    iata: ['JFK', 'EWR', 'LGA'],
  ),
  Place('US', 42.36, -71.06, zh: ['波士顿'], en: ['boston'], iata: ['BOS']),
  Place(
    'US',
    21.31,
    -157.86,
    zh: ['夏威夷', '檀香山'],
    en: ['hawaii', 'honolulu'],
    iata: ['HNL'],
  ),
  // Canada
  Place('CA', 43.65, -79.38, zh: ['多伦多'], en: ['toronto'], iata: ['YYZ']),
  Place('CA', 49.28, -123.12, zh: ['温哥华'], en: ['vancouver'], iata: ['YVR']),
  Place('CA', 45.50, -73.57, zh: ['蒙特利尔'], en: ['montreal'], iata: ['YUL']),
  // Japan, Korea, Taiwan
  Place(
    'JP',
    35.68,
    139.69,
    zh: ['东京', '東京'],
    en: ['tokyo'],
    iata: ['NRT', 'HND'],
  ),
  Place('JP', 35.86, 139.65, zh: ['埼玉'], en: ['saitama']),
  Place('JP', 34.69, 135.50, zh: ['大阪'], en: ['osaka'], iata: ['KIX']),
  Place('JP', 35.18, 136.91, zh: ['名古屋'], en: ['nagoya'], iata: ['NGO']),
  Place('JP', 33.59, 130.40, zh: ['福冈', '福岡'], en: ['fukuoka'], iata: ['FUK']),
  Place('JP', 26.21, 127.68, zh: ['冲绳', '沖繩'], en: ['okinawa'], iata: ['OKA']),
  Place('KR', 37.57, 126.98, zh: ['首尔', '首爾'], en: ['seoul'], iata: ['ICN']),
  Place('KR', 37.88, 127.73, zh: ['春川'], en: ['chuncheon']),
  Place('KR', 35.18, 129.08, zh: ['釜山'], en: ['busan'], iata: ['PUS']),
  Place('TW', 25.03, 121.56, zh: ['台北', '臺北'], en: ['taipei'], iata: ['TPE']),
  Place('TW', 25.01, 121.47, zh: ['新北']),
  Place('TW', 24.15, 120.67, zh: ['台中'], en: ['taichung'], iata: ['RMQ']),
  Place('TW', 24.08, 120.54, zh: ['彰化'], en: ['changhua']),
  Place('TW', 22.63, 120.30, zh: ['高雄'], en: ['kaohsiung'], iata: ['KHH']),
  // China
  Place('CN', 39.90, 116.40, zh: ['北京'], en: ['beijing'], iata: ['PEK']),
  Place(
    'CN',
    31.23,
    121.47,
    zh: ['上海'],
    en: ['shanghai'],
    iata: ['PVG', 'SHA'],
  ),
  Place('CN', 23.13, 113.26, zh: ['广州'], en: ['guangzhou'], iata: ['CAN']),
  Place('CN', 22.54, 114.06, zh: ['深圳'], en: ['shenzhen'], iata: ['SZX']),
  Place('CN', 30.27, 120.16, zh: ['杭州'], en: ['hangzhou'], iata: ['HGH']),
  Place('CN', 30.57, 104.07, zh: ['成都'], en: ['chengdu'], iata: ['CTU']),
  // Europe
  Place(
    'GB',
    51.51,
    -0.13,
    zh: ['伦敦', '倫敦'],
    en: ['london'],
    iata: ['LHR', 'LGW'],
  ),
  Place('GB', 53.48, -2.24, zh: ['曼彻斯特'], en: ['manchester'], iata: ['MAN']),
  Place('FR', 48.86, 2.35, zh: ['巴黎'], en: ['paris'], iata: ['CDG']),
  Place('FR', 43.30, 5.37, zh: ['马赛'], en: ['marseille'], iata: ['MRS']),
  Place('DE', 50.11, 8.68, zh: ['法兰克福'], en: ['frankfurt'], iata: ['FRA']),
  Place('DE', 52.52, 13.40, zh: ['柏林'], en: ['berlin'], iata: ['BER', 'TXL']),
  Place('DE', 51.23, 6.77, zh: ['杜塞尔多夫'], en: ['dusseldorf'], iata: ['DUS']),
  Place('DE', 48.14, 11.58, zh: ['慕尼黑'], en: ['munich'], iata: ['MUC']),
  Place('DE', 53.55, 9.99, zh: ['汉堡'], en: ['hamburg'], iata: ['HAM']),
  Place('IT', 45.46, 9.19, zh: ['米兰'], en: ['milan'], iata: ['MXP']),
  Place('IT', 41.90, 12.50, zh: ['罗马'], en: ['rome'], iata: ['FCO']),
  Place('ES', 40.42, -3.70, zh: ['马德里'], en: ['madrid'], iata: ['MAD']),
  Place('ES', 41.39, 2.17, zh: ['巴塞罗那'], en: ['barcelona'], iata: ['BCN']),
  Place('RU', 55.76, 37.62, zh: ['莫斯科'], en: ['moscow'], iata: ['DME', 'SVO']),
  Place('RU', 59.93, 30.34, zh: ['圣彼得堡'], en: ['petersburg'], iata: ['LED']),
  Place(
    'RU',
    48.48,
    135.08,
    zh: ['伯力', '哈巴罗夫斯克'],
    en: ['khabarovsk'],
    iata: ['KHV'],
  ),
  Place(
    'RU',
    43.12,
    131.89,
    zh: ['海参崴', '符拉迪沃斯托克'],
    en: ['vladivostok'],
    iata: ['VVO'],
  ),
  Place('RU', 55.01, 82.93, zh: ['新西伯利亚'], en: ['novosibirsk'], iata: ['OVB']),
  // Asia and Oceania
  Place('IN', 19.08, 72.88, zh: ['孟买'], en: ['mumbai'], iata: ['BOM']),
  Place('IN', 28.61, 77.21, zh: ['新德里', '德里'], en: ['delhi'], iata: ['DEL']),
  Place('IN', 13.08, 80.27, zh: ['金奈'], en: ['chennai'], iata: ['MAA']),
  Place(
    'IN',
    12.97,
    77.59,
    zh: ['班加罗尔'],
    en: ['bangalore', 'bengaluru'],
    iata: ['BLR'],
  ),
  Place('VN', 21.03, 105.85, zh: ['河内'], en: ['hanoi'], iata: ['HAN']),
  Place(
    'VN',
    10.82,
    106.63,
    zh: ['胡志明'],
    en: ['ho chi minh', 'saigon'],
    iata: ['SGN'],
  ),
  Place('AU', -33.87, 151.21, zh: ['悉尼'], en: ['sydney'], iata: ['SYD']),
  Place('AU', -37.81, 144.96, zh: ['墨尔本'], en: ['melbourne'], iata: ['MEL']),
  Place('AU', -27.47, 153.03, zh: ['布里斯班'], en: ['brisbane'], iata: ['BNE']),
  Place('AU', -31.95, 115.86, zh: ['珀斯'], en: ['perth'], iata: ['PER']),
  // Americas
  Place('BR', -23.55, -46.63, zh: ['圣保罗'], en: ['sao paulo'], iata: ['GRU']),
  Place('BR', -22.91, -43.17, zh: ['里约'], en: ['rio'], iata: ['GIG']),
];

/// The place a node name names inside [country], or null.
Place? placeOf(String name, String country) {
  final lower = name.toLowerCase();
  for (final p in places) {
    if (p.country != country) continue;
    if (p.zh.any(name.contains) ||
        p.en.any((w) => containsWord(lower, w)) ||
        p.iata.any((c) => containsWord(name, c))) {
      return p;
    }
  }
  return null;
}

final Map<String, Place> _byIata = {
  for (final p in places)
    for (final c in p.iata) c: p,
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
