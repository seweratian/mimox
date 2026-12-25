// The 0.5-compatible window_manager API, as in app/desktop_shell.dart.
// ignore_for_file: deprecated_member_use
import 'dart:async';
import 'dart:ffi'
    show Bool, DynamicLibrary, DynamicLibraryExtension, Int16, Int32, Uint32;
import 'dart:io' show Platform;

import 'package:material_ui/material_ui.dart';
import 'package:window_manager/legacy.dart';

/// Compact mode (SPEC #46): a window small in both directions (or smaller
/// than the card) becomes the card, gliding to the card size once the resize
/// stops; pulled a little larger, it springs back to the pages size.
/// The window that fits the card, until the card has been measured.
const _cardWindowGuess = Size(384, 300);

/// The compact panel takes over once the window is dragged below the card's
/// own size, and lets go once it is a little larger than the card again.
const _leaveSlack = 32.0;

/// How far below the card the window may be dragged (to trigger compact;
/// it then glides back to the card's size).
const _belowCard = 48.0;

Size get _cardWindow => compactWindowSize.value ?? _cardWindowGuess;

/// The window's minimum size: a little under the card, so dragging past the
/// card is possible and switches to compact.
Size get compactMinSize =>
    Size(_cardWindow.width - _belowCard, _cardWindow.height - _belowCard);

/// The pages need room in at least one direction: a window narrower than
/// this AND shorter than this squeezes the globe and the panels (a narrow
/// but tall window, or a wide but short one, still works).
const _zone = Size(680, 640);

/// The window is too small for the pages: compact.
bool _tooSmall(Size s) =>
    (s.width < _zone.width && s.height < _zone.height) ||
    s.width < _cardWindow.width - 1 ||
    s.height < _cardWindow.height - 1;

/// Where the window goes back to when it leaves compact mode, if it was
/// never larger.
const _defaultNormal = Size(1040, 720);

/// The card's width in the compact window.
const compactCardWidth = 360.0;

/// Measured size of the window that fits the compact card exactly.
final compactWindowSize = ValueNotifier<Size?>(null);

/// Incrementing this asks [CompactSwitch] to leave compact mode and expand
/// back to the full pages size (e.g. when a deep link opens the import page).
final expandCompactRequest = ValueNotifier<int>(0);

bool get _desktop => Platform.isWindows || Platform.isMacOS || Platform.isLinux;

/// Left mouse button held: the user is still dragging the window edge. Linux
/// has no such query under Wayland; there the pause after a resize decides.
final bool Function() _mouseDown = () {
  try {
    if (Platform.isMacOS) {
      final f =
          DynamicLibrary.open(
            '/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics',
          ).lookupFunction<
            Bool Function(Int32, Uint32),
            bool Function(int, int)
          >('CGEventSourceButtonState');
      return () => f(0, 0); // combined session state, left button
    }
    if (!Platform.isWindows) return () => false;
    final f = DynamicLibrary.open('user32.dll')
        .lookupFunction<Int16 Function(Int32), int Function(int)>(
          'GetAsyncKeyState',
        );
    return () => f(0x01) & 0x8000 != 0;
  } catch (_) {
    return () => false;
  }
}();

/// Swaps the whole app for the compact panel when the window is small, on
/// any page, cross-fading between them. The pages stay alive (offstage,
/// paused) underneath, so growing the window brings back exactly what was
/// open.
class CompactSwitch extends StatefulWidget {
  const CompactSwitch({
    super.key,
    required this.child,
    required this.compact,
    this.snapWindow = true,
  });
  final Widget child;

  /// The compact panel (tests put a stand-in here).
  final WidgetBuilder compact;

  /// Resize the real window to the card (off in tests).
  final bool snapWindow;
  @override
  State<CompactSwitch> createState() => _CompactSwitchState();
}

class _CompactSwitchState extends State<CompactSwitch>
    with SingleTickerProviderStateMixin, WindowListener {
  bool _compact = false;
  late final _ctl = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 320),
  );
  Timer? _settle;
  bool _snapping = false;

  bool get _window => _desktop && widget.snapWindow;

  @override
  void initState() {
    super.initState();
    expandCompactRequest.addListener(_expandFromCompact);
    if (_window) {
      windowManager.addListener(this);
      _minSize();
      compactWindowSize.addListener(_minSize);
    }
  }

  @override
  void dispose() {
    expandCompactRequest.removeListener(_expandFromCompact);
    if (_window) {
      windowManager.removeListener(this);
      compactWindowSize.removeListener(_minSize);
    }
    _settle?.cancel();
    _ctl.dispose();
    super.dispose();
  }

  Future<void> _expandFromCompact() async {
    if (!_compact || !mounted) return;
    _atCard = false;
    _leave();
    if (!_window) return;
    final back = _lastNormal;
    final target = back == null || _tooSmall(back) ? _defaultNormal : back;
    _snapping = true;
    try {
      await windowManager.setSize(target);
    } finally {
      _snapping = false;
    }
  }

  void _minSize() => windowManager.setMinimumSize(compactMinSize);

  @override
  void onWindowResize() {
    if (_snapping) return;
    _settle?.cancel();
    _settle = Timer(const Duration(milliseconds: 350), _snapWhenReleased);
  }

  /// The window size the pages last settled at (where leaving compact
  /// returns to): taken when a resize ends, not mid-drag.
  Size? _lastNormal;

  /// The compact window has glided to the card's size (only then does
  /// pulling it larger bring the pages back).
  bool _atCard = false;

  @override
  void onWindowMaximize() {
    if (_compact) _leave();
  }

  void _leave() {
    if (!_compact || !mounted) return;
    setState(() => _compact = false);
    _ctl.reverse();
  }

  /// After the resize stopped and the mouse is up. In compact mode: pulled
  /// a little larger than the card, the window springs back to the pages'
  /// size; otherwise it glides back to the card's size.
  Future<void> _snapWhenReleased() async {
    if (!mounted) return;
    if (_mouseDown()) {
      _settle = Timer(const Duration(milliseconds: 120), _snapWhenReleased);
      return;
    }
    if (!_compact) {
      final s = await windowManager.getSize();
      if (!_tooSmall(s) && !await windowManager.isMaximized()) _lastNormal = s;
      return;
    }
    final card = compactWindowSize.value;
    if (card == null || await windowManager.isMaximized() || !mounted) return;
    final from = await windowManager.getSize();
    if (!mounted) return;
    // Just shrunk into compact: settle on the card first. Pulled larger
    // than the card afterwards: back to the pages' size.
    final grown =
        _atCard &&
        (from.width > card.width + _leaveSlack ||
            from.height > card.height + _leaveSlack);
    Size target;
    if (grown) {
      _atCard = false;
      _leave();
      if (!_tooSmall(from)) return; // already big enough for the pages
      final back = _lastNormal;
      target = back == null || _tooSmall(back) ? _defaultNormal : back;
    } else {
      target = card;
      _atCard = true;
    }
    if ((from.width - target.width).abs() < 2 &&
        (from.height - target.height).abs() < 2) {
      return;
    }
    _snapping = true;
    try {
      const steps = 12;
      for (var i = 1; i <= steps; i++) {
        final t = Curves.easeOutCubic.transform(i / steps);
        await windowManager.setSize(Size.lerp(from, target, t)!);
        await Future<void>.delayed(const Duration(milliseconds: 16));
        if (!mounted || _compact == grown) break;
      }
    } finally {
      _snapping = false;
    }
  }

  @override
  Widget build(BuildContext context) {
    if (!_desktop) return widget.child;
    final sz = MediaQuery.sizeOf(context);
    if (!sz.isEmpty && !_snapping) {
      // Into compact as soon as the window is too small for the pages. Out
      // of it (real window): when the resize ends, in _snapWhenReleased.
      final next = _compact ? (_window ? true : _tooSmall(sz)) : _tooSmall(sz);
      if (next != _compact) {
        _compact = next;
        if (next) _atCard = false;
        next ? _ctl.forward() : _ctl.reverse();
        if (next && _window) {
          _settle?.cancel();
          _settle = Timer(const Duration(milliseconds: 350), _snapWhenReleased);
        }
      }
    }
    return AnimatedBuilder(
      animation: _ctl,
      builder: (context, _) {
        final t = Curves.easeInOutCubic.transform(_ctl.value);
        final pagesGone = _ctl.value >= 1;
        return Stack(
          fit: StackFit.expand,
          children: [
            Offstage(
              offstage: pagesGone,
              child: TickerMode(
                enabled: !pagesGone,
                child: IgnorePointer(
                  ignoring: _compact,
                  child: Opacity(
                    opacity: 1 - t,
                    child: Transform.scale(
                      scale: 1 - 0.05 * t,
                      child: widget.child,
                    ),
                  ),
                ),
              ),
            ),
            if (_ctl.value > 0)
              IgnorePointer(
                ignoring: !_compact,
                child: Opacity(
                  opacity: t,
                  child: Transform.scale(
                    scale: 0.92 + 0.08 * t,
                    // Its own navigator: the node list and the program panel
                    // open over the compact panel, not over the hidden pages.
                    // No hero controller of its own: MaterialApp's belongs
                    // to the main navigator, and sharing it breaks every
                    // push there once this navigator has been disposed
                    // (0.6.8: settings pages would not open after the window
                    // had been small once).
                    child: HeroControllerScope.none(
                      child: Navigator(
                        key: const ValueKey('compact-nav'),
                        onGenerateRoute: (_) => PageRouteBuilder<void>(
                          pageBuilder: (context, _, _) =>
                              widget.compact(context),
                          transitionDuration: Duration.zero,
                        ),
                      ),
                    ),
                  ),
                ),
              ),
          ],
        );
      },
    );
  }
}
