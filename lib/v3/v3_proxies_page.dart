// The policy group page: live selections and latency tests.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_controller.dart';
import 'v3_widgets.dart';

class V3ProxiesPage extends StatelessWidget {
  const V3ProxiesPage(this.c, {super.key});

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    if (!(c.sessionSnapshot?.serving ?? false)) {
      return Center(child: Text(tr('连接后才能查看策略组')));
    }
    if (c.proxyGroups.isEmpty) return Center(child: Text(tr('没有策略组')));
    return ListView(
      padding: const EdgeInsets.all(16),
      children: [
        for (final g in c.proxyGroups)
          V3Section(
            title: g.name,
            children: [
              Row(
                children: [
                  Expanded(
                    child: Text(
                      tr('{0} · 当前：{1}', [g.type, g.current]),
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                  TextButton.icon(
                    icon: const Icon(Icons.speed, size: 18),
                    label: Text(tr('测速')),
                    onPressed: c.allows('session.delay')
                        ? () => c.testGroup(g)
                        : null,
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                runSpacing: 8,
                children: [
                  for (final name in g.options)
                    ChoiceChip(
                      key: Key('v3-proxy-${g.name}-$name'),
                      selected: name == g.current,
                      label: Text(_optionLabel(name)),
                      onSelected:
                          g.selectable &&
                              !c.busy &&
                              name != g.current &&
                              c.allows('session.submit')
                          ? (_) => c.selectProxy(g.name, name)
                          : null,
                    ),
                ],
              ),
            ],
          ),
      ],
    );
  }

  String _optionLabel(String name) {
    if (c.testing.contains(name)) return '$name · …';
    if (!c.delays.containsKey(name)) return name;
    final ms = c.delays[name];
    return ms == null ? '$name · ${tr('超时')}' : '$name · $ms ms';
  }
}
