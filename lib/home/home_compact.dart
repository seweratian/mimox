import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../session/ui_prefs.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart';
import 'compact_window.dart';
import 'home_page.dart';
import 'home_parts.dart';
import 'home_widgets.dart';
import 'takeover_modes.dart';

class CompactHome extends StatelessWidget {
  final bool mini;
  const CompactHome({
    super.key,
    this.mini = false,
    required this.c,
    required this.prefs,
  });
  final AppController c;
  final UiPrefs prefs;

  static const _cardWidth = 360.0;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final on = c.running;
    return Center(
      child: SingleChildScrollView(
        padding: const EdgeInsets.all(12),
        child: SizedBox(
          width: _cardWidth,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (!mini) ...[
                Row(
                  children: [
                    Expanded(
                      child: Align(
                        alignment: Alignment.centerLeft,
                        child: ProfileChip(c),
                      ),
                    ),
                    HomeViewMenu(prefs),
                  ],
                ),
                const SizedBox(height: 8),
              ],
              Container(
                key: mini ? miniKey : const Key('compact-card'),
                padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
                decoration: BoxDecoration(
                  color: m.panel,
                  borderRadius: BorderRadius.circular(22),
                  border: Border.all(color: m.border),
                ),
                child: Column(
                  mainAxisSize: MainAxisSize.min,
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Row(
                      children: [
                        PowerOrb(
                          key: const Key('power'),
                          on: on,
                          busy: c.working,
                          onTap: c.togglePower,
                          size: 64,
                        ),
                        const SizedBox(width: 12),
                        Expanded(
                          child: Column(
                            crossAxisAlignment: CrossAxisAlignment.stretch,
                            children: [
                              Row(
                                children: [
                                  if (mini)
                                    IconButton(
                                      onPressed: () =>
                                          expandCompactRequest.value++,
                                      tooltip: tr('展开'),
                                      visualDensity: VisualDensity.compact,
                                      icon: const Icon(
                                        Icons.open_in_full,
                                        size: 16,
                                      ),
                                    ),
                                  StatusDot(on: on),
                                  const SizedBox(width: 6),
                                  Text(
                                    homeStatusText(c),
                                    style: const TextStyle(
                                      fontSize: 15,
                                      fontWeight: FontWeight.w800,
                                    ),
                                  ),
                                ],
                              ),
                              const SizedBox(height: 6),
                              NodeButton(c),
                            ],
                          ),
                        ),
                      ],
                    ),
                    if (c.showsHomeGroup) ...[
                      const SizedBox(height: 10),
                      GroupTile(c, dense: true),
                    ],
                    const SizedBox(height: 10),
                    ModeSwitch(c, height: 34, radius: 12, fontSize: 12.5),
                    if (TakeoverModes.available(c)) ...[
                      const SizedBox(height: 8),
                      TakeoverModes(c, dense: true),
                    ],
                    const SizedBox(height: 10),
                    SpeedStrip(c),
                  ],
                ),
              ),
              if (!mini && !c.hasRunnableProfile) ...[
                const SizedBox(height: 12),
                Text(
                  tr('先在“配置”页导入订阅或文件'),
                  textAlign: TextAlign.center,
                  style: TextStyle(color: m.muted, fontSize: 12),
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }
}
