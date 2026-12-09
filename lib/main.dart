import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import 'v3/v3_app.dart';

/// MimoX is the V3 workbench over mimoxd. On Android it attaches to the
/// control plane its :core process serves.
Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  // Its own data directory, MIMOX_V3_DATA_DIR when set.
  final named = Platform.environment['MIMOX_V3_DATA_DIR'];
  final dataDir = named != null && named.isNotEmpty
      ? named
      : '${(await getApplicationSupportDirectory()).path}${Platform.pathSeparator}v3';
  // <filesDir>/v3 on Android: where V3ControlPlaneBridge serves mimoxd.sock.
  runApp(
    V3DesktopApp(
      dataDir: dataDir,
      attachOnly: Platform.isAndroid,
      startHidden: args.contains('--minimized'),
      args: args,
    ),
  );
}
