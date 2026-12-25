import 'package:material_ui/material_ui.dart';

import '../ui/theme.dart';

/// A heading with an optional hint and action, as 1.0.x's sections.
class PageSection extends StatelessWidget {
  const PageSection(this.title, {super.key, this.hint, this.action});
  final String title;
  final String? hint;
  final Widget? action;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Padding(
      padding: const EdgeInsets.fromLTRB(4, 18, 0, 8),
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.end,
        children: [
          Expanded(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  title,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(
                    fontSize: 17,
                    fontWeight: FontWeight.w800,
                  ),
                ),
                if (hint != null)
                  Text(
                    hint!,
                    maxLines: 2,
                    overflow: TextOverflow.ellipsis,
                    style: TextStyle(fontSize: 12, color: m.muted),
                  ),
              ],
            ),
          ),
          ?action,
        ],
      ),
    );
  }
}

/// A card's frame: accent outline and tint while it is the one in use,
/// a stronger outline while a node is dragged over it.
class ActiveBorder extends StatelessWidget {
  const ActiveBorder({
    super.key,
    required this.active,
    required this.child,
    this.onTap,
    this.highlight = false,
  });
  final bool active, highlight;
  final Widget child;
  final VoidCallback? onTap;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    return AnimatedContainer(
      curve: Curves.easeOutCubic,
      duration: const Duration(milliseconds: 150),
      decoration: BoxDecoration(
        color: m.panel,
        gradient: active || highlight ? m.accentSoft : null,
        borderRadius: BorderRadius.circular(kRadius),
        border: Border.all(
          color: highlight
              ? cs.primary
              : (active ? cs.primary.withValues(alpha: 0.7) : m.border),
          width: active || highlight ? 1.5 : 1,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: Material(
        type: MaterialType.transparency,
        child: InkWell(onTap: onTap, child: child),
      ),
    );
  }
}

/// A figure on a card, over its label.
class Stat extends StatelessWidget {
  const Stat(this.label, this.value, {super.key, this.sub, this.color});
  final String label, value;
  final String? sub;
  final Color? color;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Expanded(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(label, style: TextStyle(fontSize: 11, color: m.muted)),
          const SizedBox(height: 2),
          Text(
            value,
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
            style: TextStyle(
              fontSize: 14.5,
              fontWeight: FontWeight.w700,
              color: color,
            ),
          ),
          if (sub != null)
            Text(
              sub!,
              maxLines: 1,
              overflow: TextOverflow.ellipsis,
              style: TextStyle(fontSize: 11, color: color ?? m.muted),
            ),
        ],
      ),
    );
  }
}
