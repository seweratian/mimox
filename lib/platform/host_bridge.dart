// Narrow UI-process bridge to Android's MethodChannel("mimox/app").
// Only used in Android V3 mode; desktop builds never invoke this channel.

import 'package:flutter/services.dart';

import '../api/client.dart';
import 'daemon_process.dart';

/// Platform hooks that the Android V3 UI needs from its Activity / `:core`
/// service before talking to the local control plane over Unix socket.
abstract interface class HostBridge {
  /// Ensures the Android `:core` process has started `libmimox_controlplane.so`
  /// and published `daemon.json` / `mimoxd.sock`.
  Future<void> ensureControlPlane();

  /// Requests Android VPN consent if needed and notifies `:core` of GRANTED.
  /// Returns `true` when consent is held, `false` when the user declined.
  Future<bool> prepareVpn();
}

/// Real MethodChannel implementation talking to `MainActivity` ("mimox/app").
class MethodChannelV3HostBridge implements HostBridge {
  const MethodChannelV3HostBridge([
    this._channel = const MethodChannel('mimox/app'),
  ]);

  final MethodChannel _channel;

  @override
  Future<void> ensureControlPlane() async {
    try {
      await _channel.invokeMethod<void>('ensureControlPlane');
    } on MissingPluginException {
      throw LaunchException('Android V3 host channel is not available');
    } on PlatformException catch (e) {
      throw LaunchException(
        e.message ?? 'failed to start MimoX control plane',
        detail: e.details?.toString() ?? '',
      );
    }
  }

  @override
  Future<bool> prepareVpn() async {
    try {
      return await _channel.invokeMethod<bool>('prepareVpn') == true;
    } on MissingPluginException {
      throw ApiException(
        0,
        'VpnPrepareFailed',
        'Android V3 host channel is not available',
      );
    } on PlatformException catch (e) {
      throw ApiException(
        0,
        'VpnPrepareFailed',
        e.message ?? 'failed to prepare Android VPN consent',
      );
    }
  }
}
