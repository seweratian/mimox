import 'package:flutter/foundation.dart';

/// Share immutable textures while at least one globe needs them. Removing
/// the last owner also invalidates an unfinished load, even for the same key.
class EarthPool<K, T extends Object> {
  EarthPool(this.load, this.dispose);
  final Future<T?> Function(K key, bool Function() cancelled) load;
  final void Function(T) dispose;
  final _entries = <K, _Entry<T>>{};

  EarthLease<T> acquire(K key) {
    final entry = _entries.putIfAbsent(key, () => _Entry<T>());
    if (++entry.users == 1) {
      entry.ready = _load(key, entry);
    }
    return EarthLease._(entry.ready, () {
      if (--entry.users != 0) return;
      _entries.remove(key);
      if (entry.value case final value?) dispose(value);
      entry.value = null;
    });
  }

  Future<T?> _load(K key, _Entry<T> entry) async {
    try {
      final value = await load(key, () => entry.users == 0);
      if (value != null && entry.users == 0) {
        dispose(value);
        return null;
      }
      return entry.value = value;
    } catch (error) {
      debugPrint('earth texture unavailable: $error');
      return null;
    }
  }
}

class _Entry<T> {
  int users = 0;
  late final Future<T?> ready;
  T? value;
}

class EarthLease<T> {
  EarthLease._(this.ready, this.release);
  final Future<T?> ready;
  final VoidCallback release;
}
