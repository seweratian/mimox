import 'dart:async';
import 'dart:ui' show ImageFilter;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/common.dart' show fmtRate;
import '../ui/theme.dart';
import '../ui/widgets.dart';

/// The workbench pages; the interface mode shows some of them.
enum HomeTab { home, proxies, profiles, connections, settings }

class HomeDestination {
  const HomeDestination(
    this.label,
    this.icon,
    this.selected,
    this.key, {
    required this.tab,
    this.header = true,
  });
  final String label;
  final IconData icon, selected;
  final Key key;
  final HomeTab tab;

  /// False for pages that bring their own header.
  final bool header;
}

// ---------------------------------------------------------------- desktop

/// The navigation beside the pages: 0 none (tab bar below), 1 rail, 2
/// sidebar. Its width animates between them; the old navigation fades out
/// at its own width (clipped) while the new one fades in.
class NavSlot extends StatefulWidget {
  const NavSlot({
    super.key,
    required this.mode,
    required this.sidebar,
    required this.rail,
  });
  final int mode;
  final Widget Function() sidebar, rail;

  @override
  State<NavSlot> createState() => _NavSlotState();
}

class _NavSlotState extends State<NavSlot> {
  static const _d = Duration(milliseconds: 420);
  static const _widths = [0.0, 72.0, 236.0];
  late var _shown = {widget.mode};
  Timer? _prune;

  @override
  void didUpdateWidget(NavSlot old) {
    super.didUpdateWidget(old);
    if (old.mode != widget.mode) {
      _shown.add(widget.mode);
      _prune?.cancel();
      _prune = Timer(_d, () {
        if (mounted) setState(() => _shown = {widget.mode});
      });
    }
  }

  @override
  void dispose() {
    _prune?.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    Widget layer(int mode, Widget Function() build) {
      final on = widget.mode == mode;
      return Positioned(
        left: 0,
        top: 0,
        bottom: 0,
        width: _widths[mode],
        child: IgnorePointer(
          ignoring: !on,
          child: AnimatedOpacity(
            duration: on ? _d : _d * 0.6,
            curve: on
                ? const Interval(0.3, 1, curve: Curves.easeOut)
                : Curves.easeIn,
            opacity: on ? 1 : 0,
            child: build(),
          ),
        ),
      );
    }

    return AnimatedContainer(
      duration: _d,
      curve: Curves.easeInOutCubic,
      width: _widths[widget.mode],
      child: ClipRect(
        child: Stack(
          clipBehavior: Clip.none,
          children: [
            if (_shown.contains(2)) layer(2, widget.sidebar),
            if (_shown.contains(1)) layer(1, widget.rail),
          ],
        ),
      ),
    );
  }
}

class HomeSidebar extends StatelessWidget {
  const HomeSidebar({
    super.key,
    required this.c,
    required this.dests,
    required this.index,
    required this.onSelect,
    this.switcher,
  });
  final AppController c;
  final List<HomeDestination> dests;
  final int index;
  final ValueChanged<int> onSelect;

  /// 本机 / routers, only while a router is saved.
  final Widget? switcher;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Container(
      width: 236,
      decoration: BoxDecoration(
        color: m.panel,
        border: Border(right: BorderSide(color: m.border)),
      ),
      child: SafeArea(
        right: false,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: EdgeInsets.fromLTRB(
                20,
                22,
                16,
                switcher == null ? 22 : 10,
              ),
              child: Row(
                children: [
                  const LogoMark(size: 34),
                  const SizedBox(width: 12),
                  Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      const GradientText(
                        'MimoX',
                        style: TextStyle(
                          fontSize: 20,
                          fontWeight: FontWeight.w800,
                          letterSpacing: -0.4,
                        ),
                      ),
                      Text(
                        tr('mihomo 内核'),
                        style: TextStyle(fontSize: 11, color: m.muted),
                      ),
                    ],
                  ),
                ],
              ),
            ),
            if (switcher != null)
              Container(
                margin: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                padding: const EdgeInsets.symmetric(
                  horizontal: 12,
                  vertical: 6,
                ),
                decoration: BoxDecoration(
                  color: m.panelHigh,
                  borderRadius: BorderRadius.circular(kRadiusSmall),
                  border: Border.all(color: m.border),
                ),
                child: switcher,
              ),
            Expanded(
              child: SingleChildScrollView(
                padding: const EdgeInsets.symmetric(horizontal: 12),
                child: Stack(
                  children: [
                    // One highlight that glides to the selected entry.
                    AnimatedPositioned(
                      duration: const Duration(milliseconds: 380),
                      curve: Curves.easeInOutCubic,
                      top: index * _NavItem.step + 2,
                      left: 0,
                      right: 0,
                      height: _NavItem.height,
                      child: IgnorePointer(
                        child: Container(
                          decoration: BoxDecoration(
                            gradient: m.accentSoft,
                            borderRadius: BorderRadius.circular(kRadiusSmall),
                          ),
                          alignment: Alignment.centerLeft,
                          padding: const EdgeInsets.only(left: 12),
                          child: Container(
                            width: 3,
                            height: 18,
                            decoration: BoxDecoration(
                              gradient: m.accent,
                              borderRadius: BorderRadius.circular(2),
                            ),
                          ),
                        ),
                      ),
                    ),
                    Column(
                      children: [
                        for (var i = 0; i < dests.length; i++)
                          _NavItem(
                            d: dests[i],
                            selected: i == index,
                            onTap: () => onSelect(i),
                          ),
                      ],
                    ),
                  ],
                ),
              ),
            ),
            Padding(padding: const EdgeInsets.all(12), child: _StatusCard(c)),
          ],
        ),
      ),
    );
  }
}

class _NavItem extends StatefulWidget {
  const _NavItem({
    required this.d,
    required this.selected,
    required this.onTap,
  });
  final HomeDestination d;
  final bool selected;
  final VoidCallback onTap;

  static const height = 44.0;
  static const step = height + 4;

  @override
  State<_NavItem> createState() => _NavItemState();
}

class _NavItemState extends State<_NavItem> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final sel = widget.selected;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 2),
      child: MouseRegion(
        onEnter: (_) => setState(() => _hover = true),
        onExit: (_) => setState(() => _hover = false),
        child: GestureDetector(
          key: widget.d.key,
          onTap: widget.onTap,
          child: AnimatedContainer(
            curve: Curves.easeOutCubic,
            duration: const Duration(milliseconds: 160),
            height: _NavItem.height,
            padding: const EdgeInsets.symmetric(horizontal: 12),
            // The selected look is the sliding highlight behind; only hover
            // here.
            decoration: BoxDecoration(
              color: !sel && _hover ? m.panelHigh : Colors.transparent,
              borderRadius: BorderRadius.circular(kRadiusSmall),
            ),
            child: Row(
              children: [
                const SizedBox(width: 13),
                Icon(
                  sel ? widget.d.selected : widget.d.icon,
                  size: 20,
                  color: sel ? cs.primary : m.muted,
                ),
                const SizedBox(width: 12),
                AnimatedDefaultTextStyle(
                  duration: const Duration(milliseconds: 200),
                  style: DefaultTextStyle.of(context).style.copyWith(
                    fontSize: 14,
                    fontWeight: sel ? FontWeight.w700 : FontWeight.w500,
                    color: sel ? cs.onSurface : m.muted,
                  ),
                  child: Text(widget.d.label),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// A small round connect / disconnect button (sidebar card and rail).
class _MiniPower extends StatelessWidget {
  const _MiniPower(this.c, {this.size = 34});
  final AppController c;
  final double size;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    final busy = c.working;
    final onTap = c.togglePower;
    return Tooltip(
      message: on ? tr('断开') : tr('连接'),
      child: GestureDetector(
        key: const Key('mini-power'),
        onTap: onTap,
        child: MouseRegion(
          cursor: onTap == null
              ? SystemMouseCursors.basic
              : SystemMouseCursors.click,
          child: AnimatedContainer(
            duration: const Duration(milliseconds: 260),
            curve: Curves.easeOutCubic,
            width: size,
            height: size,
            decoration: BoxDecoration(
              shape: BoxShape.circle,
              gradient: on ? m.accent : null,
              color: on ? null : m.panelHigh,
              border: Border.all(color: on ? Colors.transparent : m.border),
              boxShadow: on
                  ? [
                      BoxShadow(
                        color: m.glow.withValues(alpha: 0.45),
                        blurRadius: 12,
                      ),
                    ]
                  : null,
            ),
            child: busy
                ? Padding(
                    padding: EdgeInsets.all(size * 0.28),
                    child: CircularProgressIndicator(
                      strokeWidth: 2,
                      color: on ? Colors.white : m.muted,
                    ),
                  )
                : Icon(
                    Icons.power_settings_new_rounded,
                    size: size * 0.5,
                    color: on ? Colors.white : m.muted,
                  ),
          ),
        ),
      ),
    );
  }
}

/// The sidebar's live card: state and a connect button, the exit in use,
/// what is taken over, the speeds and their last minute.
class _StatusCard extends StatelessWidget {
  const _StatusCard(this.c);
  final AppController c;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    const num = TextStyle(
      fontSize: 12,
      fontFeatures: [FontFeature.tabularFigures()],
    );
    final subtitle =
        c.exitNode ??
        (c.isDirect || c.chosenNode == 'DIRECT'
            ? c.homePlaceholder
            : c.activeProfileName.isEmpty
            ? (c.remote ? tr('远程路由器') : tr('本机'))
            : c.activeProfileName);
    return Container(
      key: const Key('status-card'),
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      decoration: BoxDecoration(
        gradient: on ? m.accentSoft : null,
        color: on ? null : m.panelHigh,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(color: m.border),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Row(
            children: [
              StatusDot(on: on),
              const SizedBox(width: 8),
              Expanded(
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      on ? tr('已连接') : tr('未连接'),
                      style: const TextStyle(fontWeight: FontWeight.w700),
                    ),
                    Text(
                      subtitle,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(fontSize: 11.5, color: m.muted),
                    ),
                  ],
                ),
              ),
              _MiniPower(c),
            ],
          ),
          const SizedBox(height: 10),
          RateChart(c.telemetry.history, height: 34, showGrid: false),
          const SizedBox(height: 6),
          Row(
            children: [
              Icon(Icons.arrow_upward_rounded, size: 14, color: Mimo.cyan),
              const SizedBox(width: 4),
              Expanded(
                child: Text(
                  fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                  style: num,
                ),
              ),
              Icon(Icons.arrow_downward_rounded, size: 14, color: Mimo.violet),
              const SizedBox(width: 4),
              Expanded(
                child: Text(
                  fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                  style: num,
                ),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

// ---------------------------------------------------------------- phone

/// Floating, blurred tab bar; the selected tab grows a gradient capsule
/// with its label.
class HomeTabBar extends StatelessWidget {
  const HomeTabBar({
    super.key,
    required this.dests,
    required this.index,
    required this.onSelect,
  });
  final List<HomeDestination> dests;
  final int index;
  final ValueChanged<int> onSelect;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    // A tiny window: icons only, a thinner bar.
    final sz = MediaQuery.sizeOf(context);
    final tiny = sz.width < 300 || sz.height < 480;
    return SafeArea(
      top: false,
      child: Padding(
        padding: tiny
            ? const EdgeInsets.fromLTRB(8, 2, 8, 6)
            : const EdgeInsets.fromLTRB(14, 4, 14, 10),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(tiny ? 20 : 26),
          child: BackdropFilter(
            filter: ImageFilter.blur(sigmaX: 18, sigmaY: 18),
            child: AnimatedContainer(
              key: const Key('tab-bar'),
              duration: const Duration(milliseconds: 260),
              curve: Curves.easeOutCubic,
              height: tiny ? 48 : 64,
              padding: const EdgeInsets.symmetric(horizontal: 6),
              decoration: BoxDecoration(
                color: m.panel.withValues(alpha: 0.86),
                borderRadius: BorderRadius.circular(tiny ? 20 : 26),
                border: Border.all(color: m.border),
              ),
              // The selected tab takes two shares of the width; the widths
              // animate, so the capsule glides to the new tab.
              child: LayoutBuilder(
                builder: (context, box) {
                  final unit = box.maxWidth / (dests.length + (tiny ? 0 : 1));
                  return Row(
                    // Another mode's set of tabs starts afresh: old widths
                    // gliding beside a new tab would overflow the bar.
                    key: ValueKey(dests.length),
                    children: [
                      for (var i = 0; i < dests.length; i++)
                        AnimatedContainer(
                          duration: const Duration(milliseconds: 320),
                          curve: Curves.easeOutCubic,
                          width: i == index && !tiny ? unit * 2 : unit,
                          child: _TabItem(
                            d: dests[i],
                            selected: i == index,
                            compact: tiny,
                            onTap: () => onSelect(i),
                          ),
                        ),
                    ],
                  );
                },
              ),
            ),
          ),
        ),
      ),
    );
  }
}

/// Landscape phone and narrow windows: the tab bar stood on its side, icons
/// only, so the pages keep their full height. The connect button stays at
/// the bottom, reachable on every page.
class HomeRail extends StatelessWidget {
  const HomeRail({
    super.key,
    required this.c,
    required this.dests,
    required this.index,
    required this.onSelect,
  });
  final AppController c;
  final List<HomeDestination> dests;
  final int index;
  final ValueChanged<int> onSelect;

  static const _item = 46.0;
  static const _step = _item + 8;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return SafeArea(
      right: false,
      child: Padding(
        padding: const EdgeInsets.fromLTRB(8, 10, 4, 10),
        child: ClipRRect(
          borderRadius: BorderRadius.circular(24),
          child: BackdropFilter(
            filter: ImageFilter.blur(sigmaX: 18, sigmaY: 18),
            child: Container(
              width: 60,
              padding: const EdgeInsets.symmetric(vertical: 8),
              decoration: BoxDecoration(
                color: m.panel.withValues(alpha: 0.86),
                borderRadius: BorderRadius.circular(24),
                border: Border.all(color: m.border),
              ),
              child: Column(
                children: [
                  Expanded(
                    child: Center(
                      child: SingleChildScrollView(
                        child: SizedBox(
                          height: dests.length * _step,
                          width: _item,
                          child: Stack(
                            children: [
                              AnimatedPositioned(
                                duration: const Duration(milliseconds: 380),
                                curve: Curves.easeInOutCubic,
                                top: index * _step + 4,
                                left: 0,
                                width: _item,
                                height: _item,
                                child: IgnorePointer(
                                  child: Container(
                                    decoration: BoxDecoration(
                                      gradient: m.accent,
                                      borderRadius: BorderRadius.circular(16),
                                    ),
                                  ),
                                ),
                              ),
                              Column(
                                children: [
                                  for (var i = 0; i < dests.length; i++)
                                    Padding(
                                      padding: const EdgeInsets.symmetric(
                                        vertical: 4,
                                      ),
                                      child: Tooltip(
                                        message: dests[i].label,
                                        child: GestureDetector(
                                          key: dests[i].key,
                                          behavior: HitTestBehavior.opaque,
                                          onTap: () => onSelect(i),
                                          child: SizedBox(
                                            width: _item,
                                            height: _item,
                                            child:
                                                TweenAnimationBuilder<double>(
                                                  tween: Tween(
                                                    end: i == index ? 1 : 0,
                                                  ),
                                                  duration: const Duration(
                                                    milliseconds: 300,
                                                  ),
                                                  curve: Curves.easeOutCubic,
                                                  builder: (context, t, _) =>
                                                      Icon(
                                                        i == index
                                                            ? dests[i].selected
                                                            : dests[i].icon,
                                                        size: 22,
                                                        color: Color.lerp(
                                                          m.muted,
                                                          Colors.white,
                                                          t,
                                                        ),
                                                      ),
                                                ),
                                          ),
                                        ),
                                      ),
                                    ),
                                ],
                              ),
                            ],
                          ),
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 6),
                  _MiniPower(c, size: 42),
                  const SizedBox(height: 4),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

class _TabItem extends StatelessWidget {
  const _TabItem({
    required this.d,
    required this.selected,
    required this.onTap,
    this.compact = false,
  });
  final HomeDestination d;
  final bool selected;

  /// Icon only (tiny windows).
  final bool compact;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return GestureDetector(
      key: d.key,
      behavior: HitTestBehavior.opaque,
      onTap: onTap,
      child: Center(
        child: AnimatedContainer(
          duration: const Duration(milliseconds: 220),
          curve: Curves.easeOutCubic,
          height: compact ? 36 : 44,
          padding: EdgeInsets.symmetric(
            horizontal: selected ? (compact ? 9 : 14) : 0,
          ),
          decoration: BoxDecoration(
            gradient: selected ? m.accent : null,
            borderRadius: BorderRadius.circular(18),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              AnimatedSwitcher(
                switchInCurve: Curves.easeOutCubic,
                switchOutCurve: Curves.easeInCubic,
                duration: const Duration(milliseconds: 220),
                transitionBuilder: (child, a) => ScaleTransition(
                  scale: Tween(begin: 0.7, end: 1.0).animate(a),
                  child: FadeTransition(opacity: a, child: child),
                ),
                child: Icon(
                  selected ? d.selected : d.icon,
                  key: ValueKey(selected),
                  size: 22,
                  color: selected ? Colors.white : m.muted,
                ),
              ),
              // The label unfolds from the icon.
              Flexible(
                child: ClipRect(
                  child: AnimatedAlign(
                    duration: const Duration(milliseconds: 320),
                    curve: Curves.easeOutCubic,
                    alignment: Alignment.centerLeft,
                    widthFactor: selected && !compact ? 1 : 0,
                    child: AnimatedOpacity(
                      curve: Curves.easeOutCubic,
                      duration: const Duration(milliseconds: 220),
                      opacity: selected && !compact ? 1 : 0,
                      child: Padding(
                        padding: const EdgeInsets.only(left: 6),
                        child: Text(
                          d.label,
                          maxLines: 1,
                          overflow: TextOverflow.fade,
                          softWrap: false,
                          style: const TextStyle(
                            color: Colors.white,
                            fontWeight: FontWeight.w700,
                            fontSize: 13,
                          ),
                        ),
                      ),
                    ),
                  ),
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }
}
