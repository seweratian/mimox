import '../api/client.dart';
import 'controller.dart';

/// Moves LAN sharing to the address of the network this machine is on now.
class LanFollower {
  LanFollower(this._c);

  final AppController _c;

  /// The address the last look wanted to move to, and the move last tried.
  String? _wanted;
  (String, String)? _tried;

  /// Looks once. A move restarts the engine, so it takes an address two
  /// looks in a row agree on, and is tried once per deployment and address.
  /// Never while the app is paused: Android may refuse to bring the VPN back
  /// from the background.
  Future<void> follow() async {
    if (_c.remote || _c.paused || !_c.settings.allowLan) return;
    await _readAddresses();
    final session = _c.sessionSnapshot;
    final active = session?.active;
    final next = _c.settings.lanNext;
    if (_c.paused ||
        _c.busy ||
        active == null ||
        session?.status != 'Active' ||
        next.isEmpty ||
        _c.lanCurrent) {
      _wanted = null;
      return;
    }
    final move = (active.id, next);
    if (_wanted != next) {
      _wanted = next;
    } else if (_tried != move) {
      _tried = move;
      await _c.applyPending();
    }
  }

  Future<void> _readAddresses() async {
    try {
      final now = await _c.api.settings();
      if (_c.disposed || _c.busy) return;
      _c.settings = _c.settings.readdressed(now);
      _c.changed();
    } on ApiException {
      // The next refresh looks again.
    }
  }
}
