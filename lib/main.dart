import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';
import 'package:path_provider/path_provider.dart';

import 'app.dart';

/// MimoX is the V3 workbench over mimoxd. On Android it attaches to the
/// control plane its :core process serves.
Future<void> main(List<String> args) async {
  WidgetsFlutterBinding.ensureInitialized();
  // Its own data directory, MIMOX_DATA_DIR when set.
  final named = Platform.environment['MIMOX_DATA_DIR'];
  final dataDir = named != null && named.isNotEmpty
      ? named
      : '${(await getApplicationSupportDirectory()).path}${Platform.pathSeparator}v3';
  // <filesDir>/v3 on Android: where ControlPlaneBridge serves mimoxd.sock.
  runApp(
    MimoApp(
      dataDir: dataDir,
      attachOnly: Platform.isAndroid,
      startHidden: args.contains('--minimized'),
      args: args,
    ),
  );
}
