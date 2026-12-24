import 'dart:io';

import 'android_platform.dart';

/// Opens a web page in the user's browser; false when nothing did. [url]
/// comes from a provider: anything but http and https is refused.
Future<bool> openLink(String url) async {
  final uri = Uri.tryParse(url);
  if (uri == null || !(uri.isScheme('http') || uri.isScheme('https'))) {
    return false;
  }
  final link = uri.toString();
  if (AndroidPlatform.current case final android?) {
    return android.openLink(link);
  }
  final (program, args) = switch (Platform.operatingSystem) {
    'windows' => ('rundll32', ['url.dll,FileProtocolHandler', link]),
    'macos' => ('open', [link]),
    _ => ('xdg-open', [link]),
  };
  try {
    return (await Process.run(program, args)).exitCode == 0;
  } on ProcessException {
    return false;
  }
}
