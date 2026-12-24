// The profiles page: the node library, the own nodes,
// then the subscriptions and files, with the import button and its menu in
// the bottom right. The selected profile's rule source, overrides and nodes
// sit beside the list on wide screens, below it on phones. Long-press a
// node outside the library and drop it on the library to add it.

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../importing/import_dial.dart';
import '../importing/profile_importer.dart';
import '../l10n/l10n.dart';
import '../nodes/node_actions.dart';
import '../nodes/node_list.dart';
import '../nodes/patch_review.dart';
import '../session/controller.dart';
import '../session/policy_view.dart';
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag, confirm, snack;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, Panel;
import 'profile_cards.dart';
import 'profile_details.dart';
import 'profile_edit_dialog.dart';
import 'rule_templates.dart';
import 'subscription_card.dart';

class ProfilesPage extends StatefulWidget {
  const ProfilesPage(
    this.c, {
    super.key,
    this.scanSupported,
    this.onScanQr,
    this.onPickDirectory,
    this.onPickAndroidFolder,
    this.onPickQrImage,
  });

  final AppController c;
  final bool? scanSupported;
  final Future<String?> Function(BuildContext)? onScanQr;
  final Future<String?> Function(BuildContext)? onPickDirectory;
  final Future<Map<String, String>?> Function(BuildContext)?
  onPickAndroidFolder;
  final Future<String?> Function(BuildContext)? onPickQrImage;

  @override
  State<ProfilesPage> createState() => _ProfilesPageState();
}

class _ProfilesPageState extends State<ProfilesPage> {
  bool _libraryOpen = false;
  bool _librarySettings = false;

  Future<void> _openLibrarySettings() async {
    if (c.library == null) await c.ensureLibrary();
    if (mounted && c.libraryDetail != null) {
      setState(() => _librarySettings = true);
    }
  }

  bool _dial = false;
  NodeDrag? _dragging;

  AppController get c => widget.c;

  NodeActions get _nodes => NodeActions(context, c);
  ProfileImporter get _importer => ProfileImporter(context, c, (
    scanQr: widget.onScanQr,
    qrImage: widget.onPickQrImage,
    directory: widget.onPickDirectory,
    androidFolder: widget.onPickAndroidFolder,
  ), canScan: widget.scanSupported);

  /// Own or subscription nodes that are not in the library yet.
  bool _canDropOnLibrary(NodeDrag? d) =>
      d != null && d.list != 'lib' && !d.node.inLibrary && _nodes.canPick;

  void _dropOnLibrary(NodeDrag d) {
    setState(() => _dragging = null);
    _nodes.add(d.node);
  }

  Future<void> _import(ImportSource source) async {
    setState(() => _dial = false);
    await _importer.run(source);
  }

  /// Updates [p]; nodes the update left waiting for review are put to the
  /// user at once.
  Future<void> _refresh(Profile p) => _review(_refreshOne(p));

  /// The nodes [p]'s update left waiting for review; just their count where
  /// this client cannot confirm them (a remote operator).
  Future<(int, List<CatalogNode>)> _refreshOne(Profile p) async {
    final r = await c.refreshProfile(p.id);
    if (!mounted || r == null || r.reviewNodeIds.isEmpty) {
      return (0, const <CatalogNode>[]);
    }
    if (!c.editor.canEditNodes) {
      return (r.reviewNodeIds.length, const <CatalogNode>[]);
    }
    try {
      final nodes = await c.nodesOf(p.id, r.reviewNodeIds);
      return (nodes.length, nodes);
    } on ApiException {
      if (mounted) snack(context, tr('无法读取待确认节点，请稍后在节点列表中查看'));
      return (0, const <CatalogNode>[]);
    }
  }

  /// Puts the nodes to review to the user: to confirm here, or, without the
  /// right to, a note that an administrator confirms them.
  Future<void> _review(Future<(int, List<CatalogNode>)> refreshed) async {
    final (count, nodes) = await refreshed;
    if (count == 0 || !mounted) return;
    if (nodes.isEmpty) {
      snack(context, tr('这次更新有 {0} 个节点待确认，需要管理员在节点编辑器里确认', [count]));
      return;
    }
    await showPatchReview(context, c, nodes);
  }

  Future<void> _refreshAll() => _review(() async {
    var count = 0;
    final nodes = <CatalogNode>[];
    for (final p in c.profiles.where((p) => p.kind == 'subscription')) {
      if (!mounted) break;
      final (n, list) = await _refreshOne(p);
      count += n;
      nodes.addAll(list);
    }
    return (count, nodes);
  }());

  Future<void> _editProfile(Profile p) async {
    if (!c.allows('profile.update')) return;
    ProfileDetail? detail;
    if (c.selectedProfileDetail?.profile.id == p.id) {
      detail = c.selectedProfileDetail;
    } else {
      try {
        detail = await c.api.profileDetail(p.id);
      } on Object {
        detail = null;
      }
    }
    // Null when it could not be read.
    String? url;
    if (p.kind == 'subscription') {
      try {
        url = await c.api.profileSource(p.id);
      } on Object {
        url = null;
      }
    }
    if (!mounted) return;
    final patch = await showDialog<Map<String, Object?>>(
      context: context,
      builder: (_) => ProfileEditDialog(profile: p, detail: detail, url: url),
    );
    if (patch == null || patch.isEmpty || !mounted) return;
    final ok = await c.editor.updateProfile(p.id, patch);
    if (ok && mounted) snack(context, tr('已保存配置信息'));
  }

  Future<void> _delete(Profile p) async {
    final yes = await confirm(
      context,
      tr('删除配置'),
      tr('删除“{0}”？', [p.name]),
      ok: tr('删除'),
      danger: true,
    );
    if (yes) await c.deleteProfile(p.id);
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final detail = c.selectedProfileDetail;
    final lib = c.library;
    final libDetail = c.libraryDetail;
    final subs = c.profiles.where((p) => !p.isLibrary).toList();
    final own = libDetail?.ownNodes ?? const <CatalogNode>[];
    // The library card shows before the library exists: the daemon makes
    // it with the first pick or own node, not on load.
    final list = <Widget>[
      if (lib != null || c.supports('library.ensure')) ...[
        _libraryCard(lib, libDetail),
        if (_librarySettings && libDetail != null) ProfileDetails(c, libDetail),
        PageSection(
          tr('自建节点'),
          hint: tr('点一个节点就单独使用它；节点库里的节点用节点库的规则'),
          action: c.editor.canCreateNodes
              ? TextButton.icon(
                  key: const Key('library-new-node'),
                  onPressed: c.busy ? null : _importer.openBuilder,
                  icon: const Icon(Icons.add_rounded, size: 18),
                  label: Text(tr('新建自建节点')),
                )
              : null,
        ),
        own.isEmpty
            ? Panel(
                child: Text(
                  tr('还没有自建节点。点右下角「导入」粘贴 vless:// ss:// 等分享链接。'),
                  style: TextStyle(color: m.muted),
                ),
              )
            : Panel(
                padding: EdgeInsets.zero,
                child: NodeList(
                  key: const Key('own-nodes'),
                  list: 'own',
                  nodes: own,
                  actions: _nodes,
                  activeId: _runsAlone(lib) ? lib!.soloNode : null,
                  canDrag: _nodes.canPick,
                  onDrag: (d) => setState(() => _dragging = d),
                  onTap: lib == null ? null : (n) => _runAlone(lib, n),
                ),
              ),
        if (own.isNotEmpty && c.settings.ownNodeRules != null)
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 8, 4, 0),
            child: Row(
              children: [
                Text(
                  tr('单独使用时的规则'),
                  style: TextStyle(fontSize: 12.5, color: m.muted),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: DropdownButton<String>(
                    key: const Key('own-node-rules'),
                    isExpanded: true,
                    underline: const SizedBox.shrink(),
                    value: c.settings.ownNodeRules,
                    onChanged: c.busy || !c.allows('settings.set')
                        ? null
                        : (v) => c.setOwnNodeRules(v!),
                    items: [
                      for (final (value, label) in [
                        for (final (value, label, _) in ruleTemplates())
                          (value, label),
                        ('library', tr('跟随节点库的规则')),
                      ])
                        DropdownMenuItem(
                          value: value,
                          child: Text(label, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                  ),
                ),
              ],
            ),
          ),
      ],
      PageSection(
        tr('订阅'),
        hint: tr('机场订阅和本地 Clash 配置，点卡片切换'),
        action:
            c.allows('profile.refresh') &&
                subs.any((p) => p.kind == 'subscription')
            ? TextButton.icon(
                key: const Key('profiles-refresh-all'),
                onPressed: c.busy ? null : _refreshAll,
                icon: const Icon(Icons.refresh_rounded, size: 18),
                label: Text(tr('全部更新')),
              )
            : null,
      ),
      if (subs.isEmpty)
        Panel(
          child: Text(
            tr('还没有订阅。点右下角「导入」粘贴订阅地址、分享链接或整篇 Clash 配置。'),
            style: TextStyle(color: m.muted),
          ),
        ),
      for (final p in subs)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: SubscriptionCard(
            c: c,
            p: p,
            nodes: c.nodeLists[p.id]?.nodes,
            actions: _nodes,
            onDrag: (d) => setState(() => _dragging = d),
            onEdit: () => _editProfile(p),
            onDelete: () => _delete(p),
            onRefresh: () => _refresh(p),
          ),
        ),
    ];
    final details = detail == null || detail.profile.isLibrary
        ? null
        : ProfileDetails(c, detail);
    final dropping = _canDropOnLibrary(_dragging);
    // Every part is built at once (no lazy list), so a scroll to any card
    // finds it.
    final page = LayoutBuilder(
      builder: (context, box) {
        final two = twoColumns(box.maxWidth) && details != null;
        Widget col(List<Widget> w) =>
            Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: w);
        return LayoutSwitchFade(
          layout: two,
          child: SingleChildScrollView(
            padding: const EdgeInsets.fromLTRB(16, 4, 16, 110),
            child: two
                ? Row(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Expanded(child: col(list)),
                      const SizedBox(width: 20),
                      Expanded(child: details),
                    ],
                  )
                : col([...list, ?details]),
          ),
        );
      },
    );
    return Scaffold(
      backgroundColor: Colors.transparent,
      body: Stack(
        fit: StackFit.expand,
        children: [
          page,
          // While a node outside the library is dragged, a floating drop
          // zone keeps the library in reach.
          Positioned(
            left: 0,
            right: 0,
            top: 10,
            child: Center(
              child: IgnorePointer(
                ignoring: !dropping,
                child: AnimatedSlide(
                  offset: dropping ? Offset.zero : const Offset(0, -1.6),
                  duration: const Duration(milliseconds: 260),
                  curve: Curves.easeOutBack,
                  child: AnimatedOpacity(
                    curve: Curves.easeOutCubic,
                    opacity: dropping ? 1 : 0,
                    duration: const Duration(milliseconds: 180),
                    child: DragTarget<NodeDrag>(
                      onWillAcceptWithDetails: (d) => _canDropOnLibrary(d.data),
                      onAcceptWithDetails: (d) => _dropOnLibrary(d.data),
                      builder: (context, cand, _) =>
                          _DropPill(hover: cand.isNotEmpty),
                    ),
                  ),
                ),
              ),
            ),
          ),
        ],
      ),
      floatingActionButton: c.allows('profile.import')
          ? ImportDial(
              sources: _importer.sources,
              open: _dial,
              busy: c.busy,
              onToggle: () => setState(() => _dial = !_dial),
              onPick: _import,
            )
          : null,
    );
  }

  /// A tap in 自建节点: the node alone, on its own rules.
  VoidCallback? _runAlone(Profile lib, CatalogNode n) =>
      c.busy || !c.canActivateProfile(lib, soloNode: n.id)
      ? null
      : () => c.useProfile(lib.id, soloNode: n.id);

  bool _runsAlone(Profile? lib) =>
      lib != null && c.shownProfileId == lib.id && lib.soloNode != null;

  /// The library node in use while the whole library runs.
  String? _libraryNodeInUse(Profile? lib) =>
      lib == null || c.shownProfileId != lib.id || lib.soloNode != null
      ? null
      : c.policy?.nodeIds[c.chosenNode];

  /// The library, or before it exists an empty one with the rules it will
  /// start with.
  Widget _libraryCard(Profile? lib, ProfileDetail? d) {
    final m = Mimo.of(context);
    final whole = lib != null && c.shownProfileId == lib.id && !_runsAlone(lib);
    final picks = lib == null ? const <CatalogNode>[] : d?.nodes;
    final ownCount = picks?.where((n) => n.source == 'user').length;
    final subCount = picks == null ? null : picks.length - ownCount!;
    final rule = ruleSourceLabel(
      c,
      lib == null ? 'template:bypass_cn' : d?.ruleSource,
    );
    // An empty library cannot run: a tap opens it to set its rules.
    final VoidCallback? tap = c.busy || whole
        ? null
        : lib != null && (lib.nodeCount ?? 0) > 0
        ? (c.canActivateProfile(lib) ? () => c.useProfile(lib.id) : null)
        : c.supports('library.ensure')
        ? _openLibrarySettings
        : null;
    return DragTarget<NodeDrag>(
      onWillAcceptWithDetails: (x) => _canDropOnLibrary(x.data),
      onAcceptWithDetails: (x) => _dropOnLibrary(x.data),
      builder: (context, cand, _) => ActiveBorder(
        key: const Key('library-card'),
        active: whole,
        highlight: cand.isNotEmpty,
        onTap: tap,
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 14, 12, 6),
              child: Row(
                children: [
                  const IconBadge(
                    Icons.inventory_2_rounded,
                    filled: true,
                    size: 38,
                  ),
                  const SizedBox(width: 12),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Text(
                          tr('节点库'),
                          style: const TextStyle(
                            fontSize: 16,
                            fontWeight: FontWeight.w700,
                          ),
                        ),
                        Text(
                          tr('规则：{0}', [rule]),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(fontSize: 12, color: m.muted),
                        ),
                      ],
                    ),
                  ),
                  if (whole) Tag(tr('当前')),
                  IconButton(
                    key: const Key('library-settings'),
                    tooltip: tr('节点库设置'),
                    isSelected: _librarySettings,
                    icon: const Icon(Icons.tune_rounded),
                    onPressed: c.busy
                        ? null
                        : _librarySettings
                        ? () => setState(() => _librarySettings = false)
                        : _openLibrarySettings,
                  ),
                ],
              ),
            ),
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 4, 8, 6),
              child: Row(
                children: [
                  Stat(tr('自建节点'), '${ownCount ?? '…'}'),
                  Stat(tr('订阅收藏'), '${subCount ?? '…'}'),
                  TextButton.icon(
                    key: const Key('library-expand'),
                    onPressed: () =>
                        setState(() => _libraryOpen = !_libraryOpen),
                    icon: Icon(
                      _libraryOpen
                          ? Icons.expand_less_rounded
                          : Icons.expand_more_rounded,
                      size: 20,
                    ),
                    label: Text(_libraryOpen ? tr('收起') : tr('查看节点')),
                  ),
                ],
              ),
            ),
            if (_libraryOpen)
              (picks?.isEmpty ?? true)
                  ? Padding(
                      padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
                      child: Text(
                        tr('节点库是空的。长按自建或订阅里的节点拖到这张卡片上，或点订阅节点旁的星标。'),
                        style: TextStyle(color: m.muted, fontSize: 12.5),
                      ),
                    )
                  : NodeList(
                      key: const Key('library-nodes'),
                      list: 'lib',
                      nodes: picks!,
                      actions: _nodes,
                      activeId: _libraryNodeInUse(lib),
                      canDrag: _nodes.canReorder,
                      onDrag: (x) => setState(() => _dragging = x),
                      onTap: (n) => c.canPickLibraryNode
                          ? () => c.pickLibraryNode(n)
                          : null,
                      onReorder: _nodes.canReorder ? c.reorderLibrary : null,
                    ),
          ],
        ),
      ),
    );
  }
}

/// Floating drop zone shown while a node outside the library is dragged.
class _DropPill extends StatelessWidget {
  const _DropPill({required this.hover});
  final bool hover;
  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return AnimatedScale(
      key: const Key('library-drop'),
      scale: hover ? 1.08 : 1,
      duration: const Duration(milliseconds: 160),
      curve: Curves.easeOut,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 22, vertical: 14),
        decoration: BoxDecoration(
          gradient: m.accent,
          borderRadius: BorderRadius.circular(40),
          border: Border.all(
            color: Colors.white.withValues(alpha: hover ? 0.95 : 0.35),
            width: hover ? 2.5 : 1.2,
          ),
          boxShadow: [
            BoxShadow(
              color: Theme.of(context).colorScheme.primary
                  .withValues(alpha: hover ? 0.55 : 0.35),
              blurRadius: hover ? 28 : 18,
              offset: const Offset(0, 8),
            ),
          ],
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              hover ? Icons.move_to_inbox_rounded : Icons.inventory_2_rounded,
              color: Colors.white,
              size: 22,
            ),
            const SizedBox(width: 10),
            Text(
              hover ? tr('松手加入节点库') : tr('拖到这里加入节点库'),
              style: const TextStyle(
                color: Colors.white,
                fontWeight: FontWeight.w800,
                fontSize: 14.5,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
