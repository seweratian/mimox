part of 'v3_client.dart';

abstract interface class ToolApi {
  Future<LogPage> logs(String after);
  Future<String> rawConfig(String id, {bool redact = true});
  Future<Uint8List> diagnostics();
  Future<ToolVersions> versions();
  Future<GeoStatus> geoStatus();
  Future<GeoStatus> updateGeo({String? name});
  Future<String> dnsStatus({String? nodeId});
  Future<String> country(String id, {bool allowDoh = false});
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
