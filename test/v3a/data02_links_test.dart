import 'dart:convert';
import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/data/profile_repo.dart';
import 'package:mimox/domain/compile_plan.dart' show canonical;
import 'package:mimox/domain/import_analyzer.dart';

const _dir = 'testdata/v3a/data02';
const _update = bool.fromEnvironment('V3A_UPDATE_GOLDENS');

void main() {
  test('DATA-02 Dart projections for base64 link subscriptions', () async {
    final vmess = base64.encode(
      utf8.encode(
        '{"ps":"VM","add":"vm.invalid","port":"443","id":"vm-fixture","net":"ws","host":"edge.invalid","path":"/v","tls":"tls"}',
      ),
    );
    final lines = [
      'ss://YWVzLTEyOC1nY206c2VjcmV0@ss.invalid:8388#SS',
      'vmess://$vmess',
      'vless://vl-fixture@vl.invalid:443?type=grpc&security=reality&pbk=fixture-key&sid=01&serviceName=front#VL',
      'trojan://sec%2Bret@tr.invalid:443?type=ws&host=example.invalid&path=%2Fws#TR',
      'hysteria2://hy-fixture@hy.invalid:443,50000-50002?up=5&obfs=salamander&obfs-password=fixture#HY',
      'tuic://tu-id:tu-pass@tu.invalid:443?disable_sni=1&alpn=h3#TU',
      'vless://xr-fixture@xr.invalid:443?type=kcp#Xray%20only',
    ];
    final body = base64Url.encode(utf8.encode(lines.join('\n')));
    final nodes = <Map<String, Object?>>[];
    for (final item in analyzeImport(body)) {
      expect(item.kind, ImportKind.node);
      final node = NodeInput(
        item.node!,
        xray: item.xray,
        xrayOnly: item.xrayOnly,
      );
      nodes.add({
        'spec': node.xrayOnly ? null : node.spec,
        'xray': node.xray,
        'name': node.spec['name'],
        'type': node.spec['type'],
        'caps': node.caps,
        'core': node.fingerprint.core,
        'full': node.fingerprint.full,
      });
    }
    expect(nodes, hasLength(lines.length));
    final data =
        '${const JsonEncoder.withIndent('  ').convert(canonical({'body': body, 'nodes': nodes}))}\n';
    final file = File('$_dir/links.json');
    if (_update) {
      await Directory(_dir).create(recursive: true);
      await file.writeAsString(data);
    } else {
      expect(file.readAsStringSync().replaceAll('\r\n', '\n'), data);
    }
  });
}
