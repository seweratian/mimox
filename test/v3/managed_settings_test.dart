import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/v3/v3_client.dart';

void main() {
  test('fields left out have the defaults of the daemon', () {
    final s = ManagedSettings();
    expect(
      (s.mode, s.mixedPort, s.tunStack, s.tunMtu),
      ('rule', 7890, 'gvisor', 1500),
    );
    expect(
      (s.ipv6, s.sniffer, s.dnsForce, s.allowLan),
      (true, true, false, false),
    );
    expect((s.lastProfileId, s.ownNodeRules, s.dns), (null, null, null));
  });

  test('a field of the wrong type is refused by name', () {
    expect(
      () => ManagedSettings({'mixedPort': '7890'}),
      throwsA(
        isA<FormatException>().having(
          (e) => e.message,
          'message',
          contains('mixedPort'),
        ),
      ),
    );
  });

  test('a patch changes its fields only, and null clears one', () {
    final s = ManagedSettings({
      'mode': 'global',
      'lastProfileId': '9007199254740993',
      'nodePlaces': {
        '7': {'country': 'JP'},
      },
    });
    final p = s.patched({'lastProfileId': null, 'mixedPort': 0});
    expect((p.mode, p.mixedPort, p.lastProfileId), ('global', 0, null));
    expect(p.nodePlaces['7']?.country, 'JP');
    expect(s.lastProfileId, '9007199254740993');
  });

  test('advanced values are read, set and removed at a dotted path', () {
    final s = ManagedSettings({
      'advanced': {
        'port': 8080,
        'sniffer': {
          'sniff': {
            'TLS': {
              'ports': [443],
            },
          },
        },
      },
    });
    expect(s.advancedAt('sniffer.sniff.TLS.ports'), [443]);
    expect(s.advancedAt('port.none'), null);
    expect(s.advancedWith('dns.ipv6', false), {
      ...s.advanced,
      'dns': {'ipv6': false},
    });
    // The maps left empty go too, the rest stays.
    expect(s.advancedWith('sniffer.sniff.TLS.ports', null), {'port': 8080});
    expect(s.advancedAt('sniffer.sniff.TLS.ports'), [443]);
  });
}
