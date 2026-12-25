import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/v3/v3_client.dart';
import 'package:mimox/v3/v3_controller.dart';
import 'package:mimox/v3/v3_profiles_page.dart';

import 'v3_r5b_test.dart' show app;

class _QrImportApi implements V3Api {
  @override
  set catalogEpoch(String? value) {}

  final importedUrls = <(String, String?)>[];
  final importedLinks = <(String, bool)>[];

  @override
  Future<V3Hello> hello() async => V3Hello.fromJson({
    'operations': [
      'profile.list',
      'profile.import',
      'library.import',
      'library.node',
      'compile.preview',
      'session.inspect',
    ],
  });

  @override
  Future<V3Snapshot> inspect() async => V3Snapshot.fromJson({
    'status': 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
  });

  @override
  Future<List<V3Profile>> profiles() async => const [];

  @override
  Future<V3Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async {
    if (url != null) importedUrls.add((url, name));
    return V3Profile(id: '1', name: name ?? 'Sub', kind: 'subscription');
  }

  @override
  Future<V3OwnImport> importOwnNodes(String text, {bool pick = false}) async {
    importedLinks.add((text, pick));
    return V3OwnImport.fromJson({
      'nodeIds': ['10'],
      'warnings': const [],
      'reviewNodeIds': const [],
    });
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<List<V3Snapshot>> watch(String instanceId, String after) async =>
      const [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  testWidgets(
    'QR scan entry is hidden on desktop and imports share links and clash deep links on mobile',
    (t) async {
      final api = _QrImportApi();
      final c = V3Controller(api);
      addTearDown(c.dispose);
      c.hello = await api.hello();
      c.sessionSnapshot = await api.inspect();

      // Desktop (scanSupported: false) hides the QR scan action.
      await t.pumpWidget(
        app(Scaffold(body: V3ProfilesPage(c, scanSupported: false))),
      );
      await t.tap(find.byKey(const Key('v3-import-dial')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-scan')), findsNothing);
      await t.tapAt(const Offset(20, 20));
      await t.pumpAndSettle();

      // Mobile (scanSupported: true) shows 扫码导入 and routes scanned share links.
      String scanned = 'vless://uuid@example.invalid:443#JP-QR';
      await t.pumpWidget(
        app(
          Scaffold(
            body: V3ProfilesPage(
              c,
              scanSupported: true,
              onScanQr: (_) async => scanned,
            ),
          ),
        ),
      );
      await t.tap(find.byKey(const Key('v3-import-dial')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-scan')), findsOneWidget);

      await t.tap(find.byKey(const Key('v3-import-scan')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('v3-import-links-dialog')), findsOneWidget);
      await t.tap(find.byKey(const Key('v3-import-links-pick')));
      await t.pumpAndSettle();
      expect(api.importedLinks.single, (scanned, true));

      // Scanning a clash:// subscription QR imports the underlying URL & name.
      scanned = 'clash://install-config?url=https%3A%2F%2Fsub.example.invalid%2Fsub&name=Airport';
      await t.tap(find.byKey(const Key('v3-import-dial')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('v3-import-scan')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('v3-sub-import-ok')));
      await t.pumpAndSettle();
      expect(api.importedUrls.single, (
        'https://sub.example.invalid/sub',
        'Airport',
      ));
    },
  );
}
