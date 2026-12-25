import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/theme.dart';
import 'profile_importer.dart';

/// The import button and its menu. Opening, the entries rise out of the
/// button one after another (nearest first), growing and fading in;
/// closing plays it backwards. Open, the menu and its scrim are drawn in
/// the window's overlay, so the whole window dims.
class ImportDial extends StatefulWidget {
  const ImportDial({
    super.key,
    required this.sources,
    required this.open,
    required this.busy,
    required this.onToggle,
    required this.onPick,
  });
  final Set<ImportSource> sources;
  final bool open, busy;
  final VoidCallback onToggle;
  final ValueChanged<ImportSource> onPick;

  @override
  State<ImportDial> createState() => _ImportDialState();
}

class _ImportDialState extends State<ImportDial>
    with SingleTickerProviderStateMixin {
  late final _c = AnimationController(
    vsync: this,
    duration: const Duration(milliseconds: 380),
    reverseDuration: const Duration(milliseconds: 220),
    value: widget.open ? 1 : 0,
  );

  final _portal = OverlayPortalController();
  final _anchor = GlobalKey();
  bool _portalSyncScheduled = false;

  void _schedulePortalSync() {
    if (_portalSyncScheduled) return;
    _portalSyncScheduled = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _portalSyncScheduled = false;
      if (!mounted) return;
      if (widget.open) {
        if (!_portal.isShowing) setState(_portal.show);
      } else if (_c.status == AnimationStatus.dismissed && _portal.isShowing) {
        setState(_portal.hide);
      }
    });
  }

  @override
  void initState() {
    super.initState();
    _c.addStatusListener((st) {
      if (st == AnimationStatus.dismissed &&
          !widget.open &&
          _portal.isShowing &&
          mounted) {
        setState(_portal.hide);
      }
    });
    if (widget.open) _schedulePortalSync();
  }

  @override
  void didUpdateWidget(ImportDial old) {
    super.didUpdateWidget(old);
    if (widget.open != old.open) {
      if (widget.open) {
        _schedulePortalSync();
        _c.forward();
      } else {
        _c.reverse();
        if (_c.status == AnimationStatus.dismissed && _portal.isShowing) {
          _schedulePortalSync();
        }
      }
    }
  }

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  /// One entry's own 0..1 progress: entry [j] counted from the button.
  double _t(int j, int n) {
    const span = 0.55;
    final start = n <= 1 ? 0.0 : j * (1 - span) / (n - 1);
    final v = ((_c.value - start) / span).clamp(0.0, 1.0);
    return (_c.status == AnimationStatus.reverse
            ? Curves.easeInCubic
            : Curves.easeOutBack)
        .transform(v);
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final items = [
      for (final source in ImportSource.values)
        if (widget.sources.contains(source)) _entry(source),
    ];
    return LayoutBuilder(
      builder: (context, c) => OverlayPortal(
        controller: _portal,
        overlayChildBuilder: (overlayContext) =>
            _overlay(overlayContext, m, items, c.maxHeight),
        child: Opacity(
          opacity: _portal.isShowing ? 0 : 1,
          child: KeyedSubtree(key: _anchor, child: _button(m)),
        ),
      ),
    );
  }

  static (ImportSource, IconData, String) _entry(ImportSource source) {
    final (icon, label) = switch (source) {
      ImportSource.scan => (Icons.qr_code_scanner_rounded, tr('扫码导入')),
      ImportSource.qrImage => (Icons.qr_code_2_rounded, tr('二维码图片')),
      ImportSource.clipboard => (Icons.content_paste_rounded, tr('剪贴板导入')),
      ImportSource.url => (Icons.link_rounded, tr('订阅链接')),
      ImportSource.links => (Icons.edit_note_rounded, tr('粘贴分享链接/文本')),
      ImportSource.file => (Icons.file_open_rounded, tr('本地文件')),
      ImportSource.folder => (Icons.folder_open_rounded, tr('本地文件夹')),
      ImportSource.builder => (Icons.add_box_outlined, tr('新建自建节点')),
    };
    return (source, icon, label);
  }

  Widget _button(Mimo m) => AnimatedBuilder(
    animation: _c,
    builder: (context, _) => DecoratedBox(
      decoration: BoxDecoration(
        gradient: m.accent,
        borderRadius: BorderRadius.circular(18),
      ),
      child: FloatingActionButton.extended(
        key: const Key('v3-import-dial'),
        heroTag: null,
        backgroundColor: Colors.transparent,
        elevation: 0,
        hoverElevation: 0,
        focusElevation: 0,
        highlightElevation: 0,
        onPressed: widget.busy ? null : widget.onToggle,
        icon: Transform.rotate(
          angle: Curves.easeOutCubic.transform(_c.value) * 0.785398,
          child: const Icon(Icons.add),
        ),
        label: AnimatedSwitcher(
          switchInCurve: Curves.easeOutCubic,
          switchOutCurve: Curves.easeInCubic,
          duration: const Duration(milliseconds: 180),
          child: Text(
            widget.open ? tr('关闭') : tr('导入'),
            key: ValueKey(widget.open),
          ),
        ),
      ),
    ),
  );

  Widget _overlay(
    BuildContext context,
    Mimo m,
    List<(ImportSource, IconData, String)> items,
    double height,
  ) {
    return AnimatedBuilder(
      animation: _c,
      builder: (context, _) {
        final box = _anchor.currentContext?.findRenderObject() as RenderBox?;
        final ov =
            Overlay.maybeOf(context)?.context.findRenderObject() as RenderBox?;
        if (box == null || ov == null || !box.attached || !box.hasSize) {
          return const SizedBox.shrink();
        }
        final br = box.localToGlobal(
          box.size.bottomRight(Offset.zero),
          ancestor: ov,
        );
        return Stack(
          children: [
            Positioned.fill(
              child: GestureDetector(
                key: const Key('v3-import-scrim'),
                onTap: widget.open ? widget.onToggle : null,
                child: ColoredBox(
                  color: Colors.black.withValues(
                    alpha: 0.4 * Curves.easeOut.transform(_c.value),
                  ),
                ),
              ),
            ),
            Positioned(
              right: ov.size.width - br.dx,
              bottom: ov.size.height - br.dy,
              child: _menu(context, m, items, height),
            ),
          ],
        );
      },
    );
  }

  Widget _menu(
    BuildContext context,
    Mimo m,
    List<(ImportSource, IconData, String)> items,
    double height,
  ) {
    const step = 50.0; // one entry's height with its gap
    // A short page has no room for every entry above the button: they then
    // form columns side by side, each rising from the button.
    final room = height - 56 - 24;
    final perColumn = (room / step).floor().clamp(1, items.length);
    final fromButton = items.reversed.toList(); // nearest first
    final columns = <List<(int, int, (ImportSource, IconData, String))>>[];
    for (final (j, it) in fromButton.indexed) {
      final c = j ~/ perColumn;
      if (columns.length <= c) columns.add([]);
      columns[c].add((j, j % perColumn, it));
    }

    Widget entry(int j, int row, (ImportSource, IconData, String) it) {
      final (src, icon, label) = it;
      final t = _t(j, items.length);
      return IgnorePointer(
        ignoring: !widget.open,
        child: Opacity(
          opacity: t.clamp(0.0, 1.0),
          child: Transform.translate(
            // Starts inside the import button and rises to its place.
            offset: Offset(0, (1 - t) * step * (row + 1)),
            child: Transform.scale(
              scale: 0.5 + 0.5 * t,
              alignment: Alignment.centerRight,
              child: Padding(
                padding: const EdgeInsets.only(bottom: 10, left: 12),
                child: Row(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 12,
                        vertical: 7,
                      ),
                      decoration: BoxDecoration(
                        color: m.panel,
                        borderRadius: BorderRadius.circular(10),
                        border: Border.all(color: m.border),
                      ),
                      child: Text(
                        label,
                        style: const TextStyle(
                          fontWeight: FontWeight.w600,
                          fontSize: 13,
                        ),
                      ),
                    ),
                    const SizedBox(width: 10),
                    FloatingActionButton.small(
                      key: Key('v3-import-${src.name}'),
                      heroTag: null,
                      backgroundColor: m.panel,
                      foregroundColor: Theme.of(context).colorScheme.primary,
                      onPressed: () => widget.onPick(src),
                      child: Icon(icon),
                    ),
                  ],
                ),
              ),
            ),
          ),
        ),
      );
    }

    return AnimatedBuilder(
      animation: _c,
      builder: (context, _) => Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          if (_c.value > 0)
            Row(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.end,
              children: [
                for (final col in columns.reversed)
                  Column(
                    mainAxisSize: MainAxisSize.min,
                    crossAxisAlignment: CrossAxisAlignment.end,
                    children: [
                      for (final (j, row, it) in col.reversed)
                        entry(j, row, it),
                    ],
                  ),
              ],
            ),
          _button(m),
        ],
      ),
    );
  }
}
