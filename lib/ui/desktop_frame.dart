// window_manager's caption widget lives in its 0.5-compatible library.
// ignore_for_file: deprecated_member_use
import 'package:material_ui/material_ui.dart';
import 'package:window_manager/legacy.dart';

/// Set by the shell: the page under the caption is dark (the globe), so the
/// window buttons are drawn light whatever the app theme.
final captionOverDark = ValueNotifier<bool>(false);

/// Desktop: the system title bar is hidden (V3DesktopShell) and MimoX draws
/// its own, the same on Windows, macOS and Linux: a drag strip with the window buttons over the top of every page,
/// in the page's own colours. Pages see it as a status-bar-like top inset,
/// so their SafeArea / AppBar make room for it and the globe runs under it.
/// Its close button goes to the shell's close handler, so close-to-tray
/// applies to it as to the system's.
class DesktopFrame extends StatelessWidget {
  const DesktopFrame({
    super.key,
    required this.enabled,
    required this.onClose,
    required this.child,
  });
  final Widget child;

  /// The close button: the shell's close handler (tray or quit).
  final VoidCallback onClose;

  /// Only while the shell has hidden the system title bar; elsewhere (other
  /// platforms, tests, Android) the child is shown as it is.
  final bool enabled;

  @override
  Widget build(BuildContext context) {
    if (!enabled) return child;
    final mq = MediaQuery.of(context);
    final inset = EdgeInsets.only(top: kWindowCaptionHeight);
    return Stack(
      children: [
        MediaQuery(
          data: mq.copyWith(
            padding: mq.padding + inset,
            viewPadding: mq.viewPadding + inset,
          ),
          child: child,
        ),
        Positioned(
          top: 0,
          left: 0,
          right: 0,
          height: kWindowCaptionHeight,
          child: ValueListenableBuilder<bool>(
            valueListenable: captionOverDark,
            builder: (context, dark, _) => WindowCaption(
              brightness: dark ? Brightness.dark : Theme.of(context).brightness,
              backgroundColor: Colors.transparent,
              onClose: onClose,
            ),
          ),
        ),
      ],
    );
  }
}
