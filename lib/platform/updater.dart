import 'dart:async';
import 'dart:io';

import 'package:crypto/crypto.dart';
import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
import 'package:path_provider/path_provider.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';

class UpdateController extends ChangeNotifier {
  UpdateController(
    this.c,
    this.prefs, {
    this.quit,
    this.isAndroid,
    this.getAbi,
  });
  final AppController c;
  final SharedPreferences prefs;
  final Future<void> Function()? quit;
  final bool Function()? isAndroid;
  final Future<String?> Function()? getAbi;
  static const channel = MethodChannel('mimox/app');
  bool checking = false;
  bool _disposed = false;
  String? error;
  double? progress;
  AppRelease? latest;
  String? _abi;
  bool _abiResolved = false;

  bool get _android => isAndroid?.call() ?? Platform.isAndroid;

  bool get hasUpdate {
    final r = latest;
    if (r == null || !r.available) return false;
    return r.forDevice(android: _android, abi: _android ? _abi : null) != null;
  }

  Future<String?> _resolveAbi() async {
    if (!_android) return null;
    if (_abiResolved) return _abi;
    _abiResolved = true;
    try {
      _abi = getAbi != null
          ? await getAbi!()
          : await channel.invokeMethod<String>('abi');
    } on PlatformException {
      _abi = null;
    } on MissingPluginException {
      _abi = null;
    }
    return _abi;
  }

  bool get checkOnConnect => prefs.getBool('update.onConnect') ?? true;
  set checkOnConnect(bool v) {
    unawaited(prefs.setBool('update.onConnect', v));
    _notify();
  }

  Future<void> skip(String version) async {
    await prefs.setString('update.skip', version);
  }

  int? get lastChecked => prefs.getInt('update.lastCheck');
  void _notify() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    super.dispose();
  }

  Future<AppRelease?> check({bool automatic = false}) async {
    if (_disposed ||
        checking ||
        progress != null ||
        c.remote ||
        !c.supports('update.check')) {
      return null;
    }
    final now = DateTime.now().millisecondsSinceEpoch;
    if (automatic) {
      final elapsed = now - (lastChecked ?? 0);
      if (!checkOnConnect ||
          !c.serving ||
          elapsed >= 0 && elapsed < const Duration(hours: 6).inMilliseconds) {
        return null;
      }
    }
    checking = true;
    error = null;
    _notify();
    try {
      await prefs.setInt('update.lastCheck', now);
      if (_android) await _resolveAbi();
      latest = await c.api.checkUpdate();
      if (_disposed || !hasUpdate) return null;
      if (automatic &&
          (!checkOnConnect ||
              !c.serving ||
              latest!.version == prefs.getString('update.skip'))) {
        return null;
      }
      return latest;
    } catch (e) {
      error = e is ApiException ? e.code : tr('无法获取发布信息');
      return null;
    } finally {
      checking = false;
      _notify();
    }
  }

  Future<String?> install(AppRelease r) async {
    if (_disposed ||
        c.remote ||
        progress != null ||
        !c.supports('update.download')) {
      return tr('当前无法更新');
    }
    progress = 0;
    _notify();
    Directory? staging;
    File? file;
    var handedOff = false;
    try {
      final android = _android;
      if (!android && (!Platform.isWindows || quit == null)) {
        return tr('当前无法更新');
      }
      final abi = android ? await _resolveAbi() : null;
      final asset = r.forDevice(android: android, abi: abi);
      if (asset == null) return tr('没有适用于此设备的更新包');
      final root = await getTemporaryDirectory();
      final dir = Directory('${root.path}/updates');
      await dir.create(recursive: true);
      if (android) {
        file = File('${dir.path}/${asset.digest}.apk');
      } else {
        staging = await dir.createTemp('setup-');
        file = File('${staging.path}/${asset.name}');
      }
      // Returning from Android's unknown-sources permission screen can
      // reuse the verified APK without another download.
      final cached =
          android &&
          await file.exists() &&
          await file.length() == asset.size &&
          (await sha256.bind(file.openRead()).single).toString() ==
              asset.digest;
      if (!cached) {
        if (android && await file.exists()) await file.delete();
        await c.api.downloadUpdate(r.tag, asset, file, (p) {
          progress = p;
          _notify();
        });
      }
      // On Android, once the downloaded APK passed full size + SHA-256
      // verification, keep it cached even if install handoff needs permission
      // or the user briefly backgrounded the app, so retrying is instant.
      if (android) handedOff = true;
      if (_disposed || c.paused) return tr('请回到应用后重试');
      if (android) {
        progress = 1.0;
        _notify();
        final result = await channel.invokeMethod<String>('installApk', {
          'path': file.path,
        });
        if (result == 'permission') {
          return 'permission';
        }
        if (result == 'background') {
          return tr('请回到应用后重试');
        }
        if (result != null) {
          return tr('无法启动系统安装程序（{0}）', [result]);
        }
      } else {
        // Use only the release installer. Never run a shell or overwrite the live installation.
        await Process.start(
          file.absolute.path,
          const [],
          workingDirectory: staging!.path,
          mode: ProcessStartMode.detached,
        );
        handedOff = true;
        await quit!();
      }
      return null;
    } catch (e) {
      return e is ApiException
          ? e.code
          : e is FormatException
          ? tr('更新包校验失败')
          : tr('下载或启动安装程序失败');
    } finally {
      if (!handedOff) {
        try {
          if (file != null && await file.exists()) await file.delete();
          if (staging != null) await staging.delete();
        } on FileSystemException {
          /* Best effort. */
        }
      }
      progress = null;
      _notify();
    }
  }
}
