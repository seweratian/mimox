import 'package:flutter/foundation.dart';

/// True only while the desktop window is hidden or minimized. Losing
/// keyboard focus alone must not suspend a visible window.
final desktopWindowHidden = ValueNotifier<bool>(false);
