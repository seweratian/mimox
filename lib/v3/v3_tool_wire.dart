part of 'v3_client.dart';

abstract interface class ToolApi {
  Future<LogPage> logs(String after);
  Future<String> rawConfig(String id, {bool redact = true});
  Future<Uint8List> diagnostics();
  Future<ToolVersions> versions();
  Future<GeoStatus> geoStatus();
  Future<GeoStatus> updateGeo({String? name});
  Future<V3DnsSettings> dnsSettings();
  Future<String> dnsStatus({String? nodeId});
  Future<Map<String, V3NodeLocation>> nodeLocations();
  Future<V3NodeLocation> locateNode(
    String id, {
    bool exitProbe = false,
    String? profileId,
    String? proxyName,
    bool refresh = false,
  });

  /// Puts node [id] on the map by hand; null leaves it to what is found out.
  Future<void> setNodePlace(String id, V3NodePlace? place);
}

/// The dns section in use and the ready-made ones, the default first.
class V3DnsSettings {
  V3DnsSettings.fromJson(Map<String, dynamic> j)
    : current = _string(j['current']),
      config = _object(j['config'], 'dns'),
      presets = {
        for (final p in j['presets'] as List)
          _string(p['id']): _object(p['config'], 'dns'),
      };

  /// The preset [config] equals; empty for the user's own.
  final String current;
  final Map<String, dynamic> config;
  final Map<String, Map<String, dynamic>> presets;
}

/// Where the user put a node: a city, or without one the country's centre.
class V3NodePlace {
  const V3NodePlace(this.country, {this.city = '', this.lat = 0, this.lon = 0});
  factory V3NodePlace.fromJson(Map<String, dynamic> j) => V3NodePlace(
    _string(j['country']),
    city: j['city'] == null ? '' : _string(j['city']),
    lat: (j['lat'] as num?)?.toDouble() ?? 0,
    lon: (j['lon'] as num?)?.toDouble() ?? 0,
  );
  final String country, city;
  final double lat, lon;
  Map<String, Object> toJson() => {
    'country': country,
    if (city.isNotEmpty) ...{'city': city, 'lat': lat, 'lon': lon},
  };
}

class V3NodeLocation {
  const V3NodeLocation({
    required this.country,
    this.exitIp = '',
    this.colo = '',
    this.city = '',
    this.lat = 0,
    this.lon = 0,
    this.source = 'geoip',
    this.cached = false,
    this.checkedAt,
    this.stale = false,
  });
  factory V3NodeLocation.fromJson(Map<String, dynamic> j) => V3NodeLocation(
    country: _string(j['country']).toUpperCase(),
    exitIp: j['exitIp'] == null ? '' : _string(j['exitIp']),
    colo: j['colo'] == null ? '' : _string(j['colo']).toUpperCase(),
    city: j['city'] == null ? '' : _string(j['city']),
    lat: (j['lat'] as num?)?.toDouble() ?? 0,
    lon: (j['lon'] as num?)?.toDouble() ?? 0,
    source: j['source'] == null ? 'geoip' : _string(j['source']),
    cached: j['cached'] == true,
    checkedAt: _optInt(j['checkedAt'], 'checkedAt'),
    stale: j['stale'] == true,
  );
  final String country;
  final String exitIp;

  /// IATA code of the Cloudflare data centre an exit probe reached (near the
  /// exit); empty for GeoIP lookups.
  final String colo;

  /// The city a database gives the exit IP, and its place on the map; empty
  /// when it does not say. A data centre's IP can be listed elsewhere.
  final String city;
  final double lat, lon;
  final String source;
  final bool cached;

  /// When it was looked up, unix ms; null from an older daemon.
  final int? checkedAt;

  /// An exit result the daemon no longer serves for a new probe: the
  /// provider may have moved the exit since.
  final bool stale;
  bool get isExit => source == 'exit';
}

class LogLine {
  LogLine.fromJson(Map<String, dynamic> j)
    : time = DateTime.fromMillisecondsSinceEpoch(
        int.parse(_counter(j['timeMs'], 'timestamp')),
      ),
      level = _string(j['level']),
      payload = _string(j['message']);
  final DateTime time;
  final String level, payload;
}

class LogPage {
  LogPage.fromJson(Map<String, dynamic> j)
    : deployment = _string(j['deploymentId']),
      next = _counter(j['next'], 'cursor'),
      reset = j['reset'] == true,
      failed = j['streamFailed'] == true,
      entries = [
        for (final row in _list(j['entries']))
          LogLine.fromJson(_object(row, 'log')),
      ];
  final String deployment, next;
  final bool reset, failed;
  final List<LogLine> entries;
}

class GeoFile {
  GeoFile.fromJson(Map<String, dynamic> j)
    : name = _string(j['name']),
      exists = j['exists'] == true,
      valid = j['valid'] == true,
      sha = _string(j['sha256']),
      size = int.parse(_counter(j['size'], 'size')),
      modified = DateTime.fromMillisecondsSinceEpoch(
        int.parse(_counter(j['modifiedMs'], 'modified')),
      );
  final String name, sha;
  final bool exists, valid;
  final int size;
  final DateTime modified;
}

class GeoStatus {
  GeoStatus.fromJson(Map<String, dynamic> j)
    : updating = j['updating'] == true,
      files = [
        for (final f in _list(j['files'])) GeoFile.fromJson(_object(f, 'file')),
      ];
  final bool updating;
  final List<GeoFile> files;
}

class ToolVersions {
  ToolVersions.fromJson(Map<String, dynamic> j)
    : pins = Map<String, String>.from(_object(j['engines'], 'engines')),
      installed = j['installed'] == null
          ? const {}
          : Map<String, String>.from(_object(j['installed'], 'installed')),
      geo = GeoStatus.fromJson({'files': j['geodata']});
  final Map<String, String> pins, installed;
  final GeoStatus geo;
}
