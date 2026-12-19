// A node's share link as a QR code, for MimoX on another phone to scan.

import 'package:material_ui/material_ui.dart';
import 'package:zxing2/qrcode.dart';

import '../l10n/l10n.dart';
import 'v3_client.dart';

/// [link] as a QR code, or null when it is too long for one. Anything but
/// ASCII is percent-encoded: scanners disagree on the character set.
QRCode? encodeQr(String link) {
  final ascii = link.replaceAllMapped(
    RegExp(r'[^\x00-\x7f]+'),
    (m) => Uri.encodeComponent(m[0]!),
  );
  try {
    return Encoder.encode(ascii, ErrorCorrectionLevel.l);
  } on Exception {
    // zxing2 does not export its WriterException: "Data too big".
    return null;
  }
}

/// Shows the share link of [export], the node called [name].
Future<void> showNodeQr(
  BuildContext context,
  String name,
  V3NodeExport export,
) {
  final code = encodeQr(export.link!);
  return showDialog<void>(
    context: context,
    builder: (context) => AlertDialog(
      key: const Key('v3-node-qr'),
      title: Text(name, maxLines: 2, overflow: TextOverflow.ellipsis),
      content: SizedBox(
        width: 320,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            spacing: 12,
            children: [
              if (code == null)
                Text(tr('这个节点的链接太长，放不进二维码，请复制链接或 YAML。'))
              else ...[
                AspectRatio(
                  aspectRatio: 1,
                  child: CustomPaint(painter: QrPainter(code)),
                ),
                Text(
                  tr('二维码里有这个节点的服务器和密码，只给信任的人看。'),
                  style: Theme.of(context).textTheme.bodySmall,
                ),
              ],
              if (export.lostFields.isNotEmpty)
                Text(
                  tr('链接里放不下这些字段，对方导入后会缺失：{0}。需要完整信息请用 YAML。', [
                    export.lostFields.join(tr('、')),
                  ]),
                  style: Theme.of(context).textTheme.bodySmall,
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('关闭')),
        ),
      ],
    ),
  );
}

/// Black on white whatever the theme, with the quiet zone scanners need.
class QrPainter extends CustomPainter {
  const QrPainter(this.code);
  final QRCode code;

  static const _quiet = 4;

  @override
  void paint(Canvas canvas, Size size) {
    canvas.drawRect(Offset.zero & size, Paint()..color = Colors.white);
    final m = code.matrix!;
    final side = size.shortestSide / (m.width + 2 * _quiet);
    final path = Path();
    for (var y = 0; y < m.height; y++) {
      for (var x = 0; x < m.width; x++) {
        if (m.get(x, y) != 1) continue;
        path.addRect(
          Rect.fromLTWH((x + _quiet) * side, (y + _quiet) * side, side, side),
        );
      }
    }
    // Without antialiasing no light lines show between the modules.
    canvas.drawPath(
      path,
      Paint()
        ..color = Colors.black
        ..isAntiAlias = false,
    );
  }

  @override
  bool shouldRepaint(QrPainter old) => old.code != code;
}
