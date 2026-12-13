import 'dart:typed_data';

import 'package:file_picker/file_picker.dart';

import 'package:material_ui/material_ui.dart';

import 'v3_controller.dart';
import 'v3_client.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart';
import '../ui/mimo_dropdown.dart';
import '../ui/theme.dart';
import '../ui/card_panel.dart';
import '../ui/widgets.dart';

/// One program chosen in the picker, as a rule pattern.
class PickedProgram {
  const PickedProgram({
    required this.name,
    required this.matchKind,
    required this.pattern,
    this.icon,
  });
  final String name, matchKind, pattern;
  final Uint8List? icon;
}

/// A rule pattern covering everything inside [dir].
String folderPattern(String dir) =>
    '${dir.replaceAll(RegExp(r'[\\/]+$'), '')}\\*';

/// True for a rule made from a folder (the picker's apps and games).
bool isFolderPattern(String kind, String pattern) =>
    kind == 'path_glob' &&
    pattern.endsWith(r'\*') &&
    !pattern.substring(0, pattern.length - 2).contains('*');

/// 选择程序 (desktop): installed apps and games found on this PC (Uninstall
/// entries, Steam, Epic, with their icons), the running programs, or any
/// exe / folder by hand. Apps and games become a rule for their whole
/// folder, so launchers, helpers and updated exe names are all covered.
class ProgramPickerPage extends StatefulWidget {
  const ProgramPickerPage(this.c, {super.key, this.existing = const {}});

  /// Patterns (lower case) that already have a rule.
  final Set<String> existing;
  final V3Controller c;
  @override
  State<ProgramPickerPage> createState() => _ProgramPickerPageState();
}

class _Item {
  _Item(this.p, this.sub);
  final PickedProgram p;
  final String sub;
}

class _ProgramPickerPageState extends State<ProgramPickerPage> {
  List<V3Program>? _apps;
  List<V3Program>? _running;
  final _errors = <bool, String>{};
  final _loading = <bool>{};
  String _q = '';
  bool _system = false;
  final _sel = <String, PickedProgram>{}; // pattern (lower) → pick

  @override
  void initState() {
    super.initState();
    _load(false);
    _load(true);
  }

  Future<void> _load(bool running) async {
    if (!_loading.add(running)) return;
    setState(() => _errors.remove(running));
    try {
      final rows = await widget.c.scanPrograms(
        running ? 'running' : 'installed',
      );
      if (!mounted) return;
      setState(() {
        if (running) {
          _running = rows;
        } else {
          _apps = rows;
        }
      });
    } catch (e) {
      if (mounted) {
        setState(
          () =>
              _errors[running] = e is V3ApiException && e.code == 'Unsupported'
              ? tr('仅支持 Windows')
              : tr('扫描失败，请重试'),
        );
      }
    } finally {
      _loading.remove(running);
    }
  }

  static bool _isSystem(String? path) {
    if (path == null) return true;
    final p = path.toLowerCase();
    return p.startsWith(r'c:\windows\') ||
        p.contains(r'\windowsapps\') ||
        p.contains(r'\microsoft\edgewebview\');
  }

  List<_Item> _installed(bool games) => [
    for (final a in _apps ?? const <V3Program>[])
      if (a.game == games)
        _Item(
          PickedProgram(
            name: a.name,
            matchKind: 'path_glob',
            pattern: folderPattern(a.dir),
            icon: a.icon,
          ),
          [
            if (a.source == "steam")
              "Steam"
            else if (a.source == "epic")
              "Epic"
            else if (a.publisher.isNotEmpty)
              a.publisher,
            a.dir,
          ].join(" · "),
        ),
  ];

  List<_Item> _runningItems() {
    return [
      for (final r in _running ?? const <V3Program>[])
        if (r.exe.isNotEmpty && (_system || !_isSystem(r.exe)))
          _Item(
            PickedProgram(
              name: r.name,
              matchKind: 'exe_path',
              pattern: r.exe,
              icon: r.icon,
            ),
            r.exe,
          ),
    ];
  }

  void _toggle(PickedProgram p) => setState(() {
    final k = p.pattern.toLowerCase();
    _sel.containsKey(k) ? _sel.remove(k) : _sel[k] = p;
  });

  Future<void> _browseExe() async {
    final f = await FilePicker.pickFile(
      dialogTitle: tr('选择程序'),
      type: FileType.custom,
      allowedExtensions: const ['exe'],
    );
    final path = f?.path;
    if (path == null || !mounted) return;
    Navigator.pop(context, <PickedProgram>[
      ..._sel.values,
      PickedProgram(
        name: path.split(RegExp(r'[\\/]')).last,
        matchKind: 'exe_path',
        pattern: path,
      ),
    ]);
  }

  Future<void> _browseFolder() async {
    final uri = await FilePicker.pickDirectory(
      dialogTitle: tr('选择文件夹：里面的所有程序都按这条规则走'),
    );
    if (uri == null || !mounted) return;
    final dir = uri.toFilePath(windows: true);
    Navigator.pop(context, <PickedProgram>[
      ..._sel.values,
      PickedProgram(
        name: dir.split(RegExp(r'[\\/]')).last,
        matchKind: 'path_glob',
        pattern: folderPattern(dir),
      ),
    ]);
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final q = _q.toLowerCase();
    List<_Item> filter(List<_Item> l) => [
      for (final i in l)
        if (q.isEmpty ||
            i.p.name.toLowerCase().contains(q) ||
            i.sub.toLowerCase().contains(q))
          i,
    ];
    Widget list(List<_Item>? items, {String? empty, bool running = false}) {
      final error = _errors[running];
      if (items == null || error != null) {
        return error != null
            ? Center(
                child: TextButton.icon(
                  onPressed: () => _load(running),
                  icon: const Icon(Icons.refresh),
                  label: Text(error),
                ),
              )
            : const Center(child: CircularProgressIndicator());
      }
      final shown = filter(items);
      if (shown.isEmpty) {
        return Center(
          child: Text(empty ?? tr('没有找到'), style: TextStyle(color: m.muted)),
        );
      }
      return LayoutBuilder(
        builder: (context, c) {
          final cols = (c.maxWidth / 360).floor().clamp(1, 4);
          return GridView.builder(
            padding: const EdgeInsets.fromLTRB(12, 4, 12, 96),
            gridDelegate: SliverGridDelegateWithFixedCrossAxisCount(
              crossAxisCount: cols,
              mainAxisExtent: 64,
              crossAxisSpacing: 8,
            ),
            itemCount: shown.length,
            itemBuilder: (context, i) {
              final it = shown[i];
              final k = it.p.pattern.toLowerCase();
              final added = widget.existing.contains(k);
              return _ProgramTile(
                item: it,
                selected: added || _sel.containsKey(k),
                added: added,
                onTap: added ? null : () => _toggle(it.p),
              );
            },
          );
        },
      );
    }

    return DefaultTabController(
      length: 3,
      child: Scaffold(
        appBar: AppBar(
          title: Text(tr('选择程序')),
          actions: [
            TextButton.icon(
              onPressed: _browseExe,
              icon: const Icon(Icons.description_outlined, size: 18),
              label: Text(tr('浏览 exe')),
            ),
            TextButton.icon(
              onPressed: _browseFolder,
              icon: const Icon(Icons.folder_open_rounded, size: 18),
              label: Text(tr('选文件夹')),
            ),
            const SizedBox(width: 8),
          ],
          bottom: PreferredSize(
            preferredSize: const Size.fromHeight(104),
            child: Column(
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 16, 6),
                  child: TextField(
                    decoration: InputDecoration(
                      prefixIcon: const Icon(Icons.search),
                      hintText: tr('搜索程序或路径'),
                      isDense: true,
                    ),
                    onChanged: (v) => setState(() => _q = v.trim()),
                  ),
                ),
                TabBar(
                  tabs: [
                    Tab(
                      text: tr('应用 {0}', [
                        _apps == null ? '' : _installed(false).length,
                      ]),
                    ),
                    Tab(
                      text: tr('游戏 {0}', [
                        _apps == null ? '' : _installed(true).length,
                      ]),
                    ),
                    Tab(text: tr('正在运行')),
                  ],
                ),
              ],
            ),
          ),
        ),
        body: TabBarView(
          children: [
            list(_apps == null ? null : _installed(false)),
            list(
              _apps == null ? null : _installed(true),
              empty: tr('没有找到 Steam / Epic / GOG 游戏。别的游戏在「应用」里，或者用「选文件夹」'),
            ),
            Column(
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
                  child: Row(
                    children: [
                      FilterChip(
                        label: Text(tr('显示系统进程')),
                        selected: _system,
                        onSelected: (v) => setState(() => _system = v),
                      ),
                      const Spacer(),
                      IconButton(
                        tooltip: tr('刷新'),
                        onPressed: () => _load(true),
                        icon: const Icon(Icons.refresh_rounded),
                      ),
                    ],
                  ),
                ),
                Expanded(
                  child: list(
                    _running == null ? null : _runningItems(),
                    running: true,
                  ),
                ),
              ],
            ),
          ],
        ),
        bottomNavigationBar: SafeArea(
          child: Padding(
            padding: const EdgeInsets.fromLTRB(16, 8, 16, 12),
            child: Row(
              children: [
                Expanded(
                  child: Text(
                    _sel.isEmpty
                        ? tr('应用和游戏按整个文件夹匹配：启动器、子进程和更新后的程序都包括在内')
                        : tr('已选 {0} 个', [_sel.length]),
                    style: TextStyle(color: m.muted, fontSize: 12.5),
                  ),
                ),
                const SizedBox(width: 12),
                FilledButton(
                  onPressed: _sel.isEmpty
                      ? null
                      : () => Navigator.pop(context, _sel.values.toList()),
                  child: Text(tr('下一步')),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _ProgramTile extends StatelessWidget {
  const _ProgramTile({
    required this.item,
    required this.selected,
    required this.added,
    this.onTap,
  });
  final _Item item;
  final bool selected, added;
  final VoidCallback? onTap;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final icon = item.p.icon;
    return Material(
      color: selected && !added
          ? Theme.of(context).colorScheme.primary.withValues(alpha: 0.10)
          : Colors.transparent,
      borderRadius: BorderRadius.circular(kRadiusSmall),
      child: InkWell(
        borderRadius: BorderRadius.circular(kRadiusSmall),
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8),
          child: Row(
            children: [
              SizedBox(
                width: 36,
                height: 36,
                child: icon != null
                    ? Image.memory(
                        icon,
                        errorBuilder: (_, _, _) =>
                            const Icon(Icons.apps_rounded),
                        width: 32,
                        height: 32,
                        filterQuality: FilterQuality.medium,
                        gaplessPlayback: true,
                      )
                    : IconBadge(Icons.apps_rounded, size: 32, color: m.muted),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(
                  mainAxisAlignment: MainAxisAlignment.center,
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    Text(
                      item.p.name,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: const TextStyle(fontWeight: FontWeight.w600),
                    ),
                    Text(
                      added ? tr('已有规则') : item.sub,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(color: m.muted, fontSize: 11.5),
                    ),
                  ],
                ),
              ),
              Checkbox(
                value: selected,
                onChanged: onTap == null ? null : (_) => onTap!(),
              ),
            ],
          ),
        ),
      ),
    );
  }
}

/// What the picked programs' traffic does (one choice for all).
class _ActionSheet extends StatefulWidget {
  const _ActionSheet({
    required this.profile,
    required this.groups,
    required this.count,
  });
  final V3Profile? profile;
  final List<String> groups;
  final int count;
  @override
  State<_ActionSheet> createState() => _ActionSheetState();
}

class _ActionSheetState extends State<_ActionSheet> {
  String _action = 'follow_rules';
  bool _children = false;
  String? _group;

  @override
  Widget build(BuildContext context) {
    final groups = widget.groups;
    final m = Mimo.of(context);
    return SafeArea(
      child: Padding(
        padding: EdgeInsets.only(
          bottom: MediaQuery.viewInsetsOf(context).bottom,
        ),
        child: SingleChildScrollView(
          child: RadioGroup<String>(
            groupValue: _action,
            onChanged: (v) => setState(() => _action = v ?? _action),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(24, 0, 24, 8),
                  child: Text(
                    tr('这 {0} 个程序的流量', [widget.count]),
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                ),
                RadioListTile(
                  value: 'follow_rules',
                  title: Text(tr('按配置规则')),
                  subtitle: Text(tr('和浏览器一样按当前配置的规则分流')),
                ),
                RadioListTile(
                  value: 'force_group',
                  title: Text(tr('走指定的策略组')),
                  subtitle: Text(tr('例如游戏总是走「游戏」组')),
                ),
                if (_action == 'force_group')
                  Padding(
                    padding: const EdgeInsets.fromLTRB(24, 0, 24, 8),
                    child: groups.isEmpty
                        ? Text(
                            tr('连接后才能选择策略组；也可以先选「按配置规则」，以后再改'),
                            style: TextStyle(color: m.muted),
                          )
                        : MimoDropdownField<String>(
                            initialValue: _group,
                            decoration: InputDecoration(
                              labelText: tr('策略组（属于当前配置「{0}」）', [
                                widget.profile?.name ?? '',
                              ]),
                            ),
                            items: [
                              for (final g in groups)
                                DropdownMenuItem(value: g, child: Text(g)),
                            ],
                            onChanged: (v) => setState(() => _group = v),
                          ),
                  ),
                SwitchListTile(
                  title: Text(tr('包含子进程')),
                  value: _children,
                  onChanged: (v) => setState(() => _children = v),
                ),
                RadioListTile(value: 'direct', title: Text(tr('直连'))),
                RadioListTile(
                  value: 'reject',
                  title: Text(tr('拒绝')),
                  subtitle: Text(tr('这些程序不能联网')),
                ),
                Padding(
                  padding: const EdgeInsets.fromLTRB(24, 8, 24, 12),
                  child: FilledButton(
                    onPressed: _action == 'force_group' && _group == null
                        ? null
                        : () => Navigator.pop(context, (
                            action: _action,
                            group: _group,
                            children: _children,
                          )),
                    child: Text(tr('添加 {0} 条规则', [widget.count])),
                  ),
                ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

Future<List<V3Rule>> pickPrograms(
  BuildContext context,
  V3Controller c,
  List<V3Rule> rows,
  V3Profile? profile,
  List<String> groups,
) async {
  final existing = rows.map((r) => r.pattern.toLowerCase()).toSet();
  final picker = ProgramPickerPage(c, existing: existing);
  final picks = MediaQuery.sizeOf(context).width >= 700
      ? await showCardPanel<List<PickedProgram>>(
          context,
          width: 960,
          maxHeight: 720,
          builder: (_) => SizedBox(height: 720, child: picker),
        )
      : await Navigator.of(
          context,
        ).push<List<PickedProgram>>(MaterialPageRoute(builder: (_) => picker));
  if (!context.mounted || picks == null) return [];
  final fresh = picks
      .where((p) => existing.add(p.pattern.toLowerCase()))
      .toList();
  if (fresh.isEmpty) {
    snack(context, tr('已有规则'));
    return [];
  }
  final choice =
      await showModalBottomSheet<
        ({String action, String? group, bool children})
      >(
        context: context,
        showDragHandle: true,
        isScrollControlled: true,
        builder: (_) =>
            _ActionSheet(profile: profile, groups: groups, count: fresh.length),
      );
  if (choice == null) return [];
  return [
    for (final p in fresh)
      V3Rule(
        name: p.name,
        matchKind: p.matchKind,
        pattern: p.pattern,
        action: choice.action,
        children: choice.children,
        profileId: profile?.id,
        targetGroup: choice.group,
      ),
  ];
}
