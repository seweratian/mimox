// Narrow UI-process bridge to Android's MethodChannel("mimox/v3").
// Only used in Android V3 mode; desktop builds never invoke this channel.

import 'package:flutter/services.dart';

import 'v3_client.dart';
import 'v3_daemon_process.dart';

/// Platform hooks that the Android V3 UI needs from its Activity / `:core`
/// service before talking to the local control plane over Unix socket.
abstract interface class V3HostBridge {
  /// Ensures the Android `:core` process has started `libmimox_controlplane.so`
  /// and published `daemon.json` / `mimoxd.sock`.
  Future<void> ensureControlPlane();

  /// Requests Android VPN consent if needed and notifies `:core` of GRANTED.
  /// Returns `true` when consent is held, `false` when the user declined.
  Future<bool> prepareVpn();
}

/// Real MethodChannel implementation talking to `MainActivity` ("mimox/v3").
class MethodChannelV3HostBridge implements V3HostBridge {
  const MethodChannelV3HostBridge([
    this._channel = const MethodChannel('mimox/v3'),
  ]);

  final MethodChannel _channel;

  @override
  Future<void> ensureControlPlane() async {
    try {
      await _channel.invokeMethod<void>('ensureControlPlane');
    } on MissingPluginException {
      throw V3LaunchException('Android V3 host channel is not available');
    } on PlatformException catch (e) {
      throw V3LaunchException(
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
      throw V3ApiException(
        0,
        'VpnPrepareFailed',
        'Android V3 host channel is not available',
      );
    } on PlatformException catch (e) {
      throw V3ApiException(
        0,
        'VpnPrepareFailed',
        e.message ?? 'failed to prepare Android VPN consent',
      );
    }
  }
}
