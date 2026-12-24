import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/common.dart' show fmtRate;
import '../ui/earth/geo_region.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'earth_panels.dart';

class MiniEarth extends StatelessWidget {
  const MiniEarth({
    super.key,
    required this.s,
    required this.leaf,
    required this.region,
    required this.onNode,
  });
  final AppController s;
  final String? leaf;
  final Region? region;
  final VoidCallback? onNode;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final pad = MediaQuery.paddingOf(context);
    return LayoutBuilder(
      builder: (context, c) {
        final orb = math
            .min(c.maxWidth * 0.5, c.maxHeight * 0.32)
            .clamp(56.0, 120.0);
        Widget rate(IconData i, Color col, int v) => Flexible(
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Icon(i, size: 13, color: col),
              const SizedBox(width: 3),
              Flexible(
                child: Text(
                  fmtRate(v),
                  maxLines: 1,
                  overflow: TextOverflow.fade,
                  softWrap: false,
                  style: const TextStyle(
                    color: Colors.white,
                    fontSize: 12,
                    fontWeight: FontWeight.w700,
                    fontFeatures: [FontFeature.tabularFigures()],
                  ),
                ),
              ),
            ],
          ),
        );
        return Center(
          child: SingleChildScrollView(
            padding: EdgeInsets.fromLTRB(12, pad.top + 12, 12, 12),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 320),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      StatusDot(on: s.running),
                      const SizedBox(width: 6),
                      Text(
                        s.running ? tr('已连接') : tr('未连接'),
                        style: const TextStyle(
                          color: Colors.white,
                          fontSize: 16,
                          fontWeight: FontWeight.w800,
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  Center(
                    child: Orb(c: s, size: orb),
                  ),
                  const SizedBox(height: 12),
                  // The node: tap to pick another in its region.
                  Material(
                    color: Colors.white.withValues(alpha: 0.07),
                    shape: StadiumBorder(
                      side: BorderSide(
                        color: Colors.white.withValues(alpha: 0.12),
                      ),
                    ),
                    child: InkWell(
                      customBorder: const StadiumBorder(),
                      onTap: onNode,
                      child: Padding(
                        padding: const EdgeInsets.fromLTRB(5, 5, 10, 5),
                        child: Row(
                          children: [
                            CodeBadge(region?.code ?? '··'),
                            const SizedBox(width: 8),
                            Expanded(
                              child: Text(
                                leaf ?? s.homePlaceholder,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: const TextStyle(
                                  color: Colors.white,
                                  fontSize: 13,
                                  fontWeight: FontWeight.w600,
                                ),
                              ),
                            ),
                            if (onNode != null)
                              Icon(
                                Icons.unfold_more_rounded,
                                size: 16,
                                color: m.muted,
                              ),
                          ],
                        ),
                      ),
                    ),
                  ),
                  const SizedBox(height: 8),
                  // Speed, one strip.
                  Container(
                    height: 30,
                    padding: const EdgeInsets.symmetric(horizontal: 12),
                    decoration: BoxDecoration(
                      color: Colors.white.withValues(alpha: 0.07),
                      borderRadius: BorderRadius.circular(999),
                      border: Border.all(
                        color: Colors.white.withValues(alpha: 0.12),
                      ),
                    ),
                    child: Row(
                      mainAxisAlignment: MainAxisAlignment.spaceEvenly,
                      children: [
                        rate(
                          Icons.arrow_upward_rounded,
                          Mimo.cyan,
                          s.telemetry.traffic?.upBytes ?? 0,
                        ),
                        const SizedBox(width: 8),
                        rate(
                          Icons.arrow_downward_rounded,
                          Mimo.violet,
                          s.telemetry.traffic?.downBytes ?? 0,
                        ),
                      ],
                    ),
                  ),
                ],
              ),
            ),
          ),
        );
      },
    );
  }
}
