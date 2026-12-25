import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/earth/geo_place.dart';
import '../ui/earth/geo_region.dart';

/// Nodes grouped by the region their name points at.
class RegionNodes {
  RegionNodes(this.region, this.nodes);
  final Region? region;
  final List<String> nodes;
  String get id => region?.code ?? '?';
  String get name =>
      region == null ? tr('未识别地区') : (L10n.english ? region!.en : region!.zh);
}

Region? nodeRegion(AppController? c, String n) =>
    c?.locations.regionOfNode(n) ?? regionOf(n);

/// The city node [n] of [region] is in, and what that rests on: set by the
/// user, else where a database puts its exit IP, else named by the node, else
/// the Cloudflare colo its exit probe reached (Cloudflare picks it, so the
/// exit is only likely near). Null is the country's centre.
({double lat, double lon, String city, String basis})? nodeCity(
  AppController c,
  String n,
  Region region,
) {
  final set = c.locations.placeOf(n);
  if (set != null && set.country == region.code) {
    return set.city.isEmpty
        ? null
        : (
            lat: set.lat,
            lon: set.lon,
            city: cityLabel(set.city, region.code, english: L10n.english),
            basis: tr('手动设置'),
          );
  }
  final loc = switch (c.locations.of(n)) {
    final l? when l.isExit && l.country == region.code => l,
    _ => null,
  };
  if (loc != null && loc.city.isNotEmpty) {
    return (
      lat: loc.lat,
      lon: loc.lon,
      city: cityLabel(loc.city, region.code, english: L10n.english),
      basis: tr('城市按出口 IP 定位'),
    );
  }
  final named = placeOf(n, region.code);
  if (named != null) {
    return (
      lat: named.lat,
      lon: named.lon,
      city: named.label(english: L10n.english),
      basis: tr('城市按名称推断'),
    );
  }
  final colo = placeOfColo(loc?.colo ?? '');
  if (colo == null || colo.country != region.code) return null;
  return (
    lat: colo.lat,
    lon: colo.lon,
    city: colo.label(english: L10n.english),
    basis: tr('城市按 Cloudflare 机房估算'),
  );
}

/// Where node [n] of [region] sits on the globe: its [nodeCity], else the
/// country's centre.
({double lat, double lon}) nodeSpot(AppController c, String n, Region region) {
  final p = nodeCity(c, n, region);
  if (p != null) return (lat: p.lat, lon: p.lon);
  final f = countryFrames[region.code];
  return f == null
      ? (lat: region.lat, lon: region.lon)
      : (lat: f.lat, lon: f.lon);
}

/// A node name for a label on its own country: without the flag and a
/// leading country name or code ("美国 洛杉矶 01" → "洛杉矶 01").
String shortNodeName(String n, Region region) {
  final s = stripLeadingFlag(n);
  for (final w in [region.zh, region.en, region.code]) {
    if (!s.startsWith(w)) continue;
    final rest = s
        .substring(w.length)
        .replaceFirst(RegExp(r'^[\s\-_|·:]+'), '');
    if (rest.isNotEmpty) return rest;
  }
  return s;
}

List<RegionNodes> groupByRegion(List<String> nodes, [AppController? c]) {
  final by = <String, RegionNodes>{};
  for (final n in nodes) {
    final r = nodeRegion(c, n);
    by.putIfAbsent(r?.code ?? '?', () => RegionNodes(r, [])).nodes.add(n);
  }
  return by.values.toList()..sort((a, b) {
    if (a.region == null) return 1;
    if (b.region == null) return -1;
    return b.nodes.length.compareTo(a.nodes.length);
  });
}
