import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:mimox/api/client.dart';
import 'package:mimox/session/controller.dart';
import 'package:mimox/profiles/profiles_page.dart';

import 'advanced_settings_test.dart' show app;

class _QrImportApi implements DaemonApi {
  @override
  set catalogEpoch(String? value) {}

  final importedUrls = <(String, String?)>[];
  final importedLinks = <(String, bool)>[];

  @override
  Future<DaemonHello> hello() async => DaemonHello.fromJson({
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
  Future<SessionSnapshot> inspect() async => SessionSnapshot.fromJson({
    'status': 'Idle',
    'eventSeq': '1',
    'generation': '1',
    'catalogEpoch': '1',
  });

  @override
  Future<List<Profile>> profiles() async => const [];

  @override
  Future<Profile> importProfile({
    String? url,
    List<int>? content,
    String? name,
    String? userAgent,
  }) async {
    if (url != null) importedUrls.add((url, name));
    return Profile(id: '1', name: name ?? 'Sub', kind: 'subscription');
  }

  @override
  Future<OwnImport> importOwnNodes(String text, ImportTarget target) async {
    importedLinks.add((text, target.pick));
    return OwnImport.fromJson({
      'nodeIds': ['10'],
      'warnings': const [],
      'reviewNodeIds': const [],
    });
  }

  @override
  Future<ManagedSettings> settings() async => ManagedSettings({'mode': 'rule'});

  @override
  Future<List<SessionSnapshot>> watch(String instanceId, String after) async =>
      const [];

  @override
  dynamic noSuchMethod(Invocation invocation) => super.noSuchMethod(invocation);
}

void main() {
  testWidgets(
    'QR scan entry is hidden on desktop and imports share links and clash deep links on mobile',
    (t) async {
      final api = _QrImportApi();
      final c = AppController(api);
      addTearDown(c.dispose);
      c.hello = await api.hello();
      c.sessionSnapshot = await api.inspect();

      // Desktop (scanSupported: false) hides the QR scan action.
      await t.pumpWidget(
        app(Scaffold(body: ProfilesPage(c, scanSupported: false))),
      );
      await t.tap(find.byKey(const Key('import-dial')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('import-scan')), findsNothing);
      await t.tapAt(const Offset(20, 20));
      await t.pumpAndSettle();

      // Mobile (scanSupported: true) shows 扫码导入 and routes scanned share links.
      String scanned = 'vless://uuid@example.invalid:443#JP-QR';
      await t.pumpWidget(
        app(
          Scaffold(
            body: ProfilesPage(
              c,
              scanSupported: true,
              onScanQr: (_) async => scanned,
            ),
          ),
        ),
      );
      await t.tap(find.byKey(const Key('import-dial')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('import-scan')), findsOneWidget);

      await t.tap(find.byKey(const Key('import-scan')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('import-links-dialog')), findsOneWidget);
      await t.tap(find.byKey(const Key('import-links-pick')));
      await t.pumpAndSettle();
      expect(api.importedLinks.single, (scanned, true));

      // Scanning a clash:// subscription QR imports the underlying URL & name.
      scanned = 'clash://install-config?url=https%3A%2F%2Fsub.example.invalid%2Fsub&name=Airport';
      await t.tap(find.byKey(const Key('import-dial')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('import-scan')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('sub-import-ok')));
      await t.pumpAndSettle();
      expect(api.importedUrls.single, (
        'https://sub.example.invalid/sub',
        'Airport',
      ));
    },
  );
}
