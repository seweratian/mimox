import 'package:flutter/services.dart';

/// Launches the native Android QR scanner (camera + gallery image decoding)
/// over the narrow `mimox/app` channel. Returns the decoded text, or null when
/// cancelled.
Future<String?> scanQrCode() async {
  const channel = MethodChannel('mimox/app');
  return channel.invokeMethod<String>('scanQr');
}
