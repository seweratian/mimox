import 'dart:ui' as ui;

import 'package:flutter_test/flutter_test.dart';
import 'package:mimox/nodes/node_qr.dart';
import 'package:mimox/importing/qr_image_decoder.dart';

void main() {
  testWidgets('the drawn code scans back to the link', (tester) async {
    await tester.runAsync(() async {
      for (final link in [
        'vless://11111111-2222-3333-4444-555555555555@example.invalid:443?security=reality&sni=a.invalid#Tokyo',
        'ss://YWVzLTI1Ni1nY206cGFzcw@example.invalid:8388#日本 01',
        'vmess://${'a' * 1200}',
      ]) {
        final recorder = ui.PictureRecorder();
        QrPainter(encodeQr(link)!)
            .paint(ui.Canvas(recorder), const ui.Size(640, 640));
        final image = await recorder.endRecording().toImage(640, 640);
        final data = (await image.toByteData())!;
        final read = decodeQrFromRgba(data.buffer.asUint8List(), 640, 640)!;
        expect(Uri.decodeFull(read), link);
      }
    });
  });

  test('a link too long for a code is refused', () {
    expect(encodeQr('vless://${'a' * 4000}'), isNull);
  });
}
