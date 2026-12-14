import 'package:flutter/services.dart';

/// Launches the native Android QR scanner (camera + gallery image decoding)
/// over the narrow `mimox/v3` channel. Returns the decoded text, or null when
/// cancelled.
Future<String?> scanV3QrCode() async {
  const channel = MethodChannel('mimox/v3');
  return channel.invokeMethod<String>('scanQr');
}
