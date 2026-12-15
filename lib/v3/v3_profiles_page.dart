// The profiles page, as 1.0.x drew it: the node library, the own nodes,
// then the subscriptions and files, with the import button and its menu in
// the bottom right. The selected profile's rule source, overrides and nodes
// sit beside the list on wide screens, below it on phones. Long-press a
// node outside the library and drop it on the library to add it.

import 'dart:convert' show JsonEncoder, utf8;
import 'dart:io' show Directory, Platform;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/services.dart' show Clipboard;
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag, fmtBytes, fmtTime, snack;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, Panel;
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_deep_link.dart' show parseV3ImportLink;
import 'v3_home_model.dart';
import 'v3_rules_page.dart';
import 'v3_composition_page.dart';
import 'v3_node_builder_page.dart';
import 'v3_node_detail_page.dart';
import 'v3_ovpn_bundle.dart';
import 'v3_patch_review.dart';
import 'v3_qr_scan_page.dart';

class V3ProfilesPage extends StatefulWidget {
  const V3ProfilesPage(
    this.c, {
    super.key,
    this.scanSupported,
    this.onScanQr,
    this.onPickDirectory,
  });

  final V3Controller c;
  final bool? scanSupported;
  final Future<String?> Function(BuildContext)? onScanQr;
  final Future<String?> Function(BuildContext)? onPickDirectory;

  @override
  State<V3ProfilesPage> createState() => _ProfilesPageState();
}

/// A node being dragged, and the list it was lifted from (`lib`, `own` or
/// `sub:<id>`).
class _Drag {
  const _Drag(this.node, this.list);
  final V3Node node;
  final String list;
}

enum _Source { scan, clipboard, url, links, file, folder, builder }

class _ProfilesPageState extends State<V3ProfilesPage> {
  bool _libraryOpen = false;
  bool _librarySettings = false;

  Future<void> _openLibrarySettings() async {
    if (c.library == null) await c.ensureLibrary();
    if (mounted && c.libraryDetail != null) {
      setState(() => _librarySettings = true);
    }
  }

  bool _dial = false;
  _Drag? _dragging;

  V3Controller get c => widget.c;

  // The daemon lists what this client may do: the role's operations for a
  // remote, everything a local daemon of this version offers.
  bool get _canImportLinks => c.supports('library.import');
  bool get _canScan => widget.scanSupported ?? Platform.isAndroid;

  // Stars and drags wait while another command runs.
  bool get _canPick => !c.busy && c.supports('library.pick');
  bool get _canReorder => !c.busy && c.supports('library.reorder');

  /// Own or subscription nodes that are not in the library yet.
  bool _canDropOnLibrary(_Drag? d) =>
      d != null && d.list != 'lib' && !d.node.inLibrary && _canPick;

  Future<void> _addToLibrary(V3Node n) async {
    setState(() => _dragging = null);
    await c.addToLibrary(n.id);
    if (mounted && c.displayError == null) {
      snack(context, tr('已加入节点库：{0}', [n.label]));
    }
  }

  Future<void> _removeFromLibrary(V3Node n) async {
    await c.removeFromLibrary(n.id);
    if (mounted && c.displayError == null) {
      snack(context, tr('已移出节点库：{0}', [n.label]));
    }
  }

  Future<void> _pick(_Source src) async {
    setState(() => _dial = false);
    switch (src) {
      case _Source.scan:
        await _fromScan();
      case _Source.clipboard:
        await _fromClipboard();
      case _Source.url:
        await _askUrl();
      case _Source.links:
        await _askLinks('');
      case _Source.file:
        await _importFile();
      case _Source.folder:
        await _importFolder();
      case _Source.builder:
        await _openBuilder();
    }
  }

  Future<void> _openBuilder() async {
    if (!c.canCreateNodes) return;
    await Navigator.of(context)
        .push<bool>(MaterialPageRoute(builder: (_) => V3NodeBuilderPage(c)));
  }

  /// Opens a node's detail page (remote viewers and operators cannot).
  ValueChanged<V3Node>? get _openNode => c.canEditNodes
      ? (n) => Navigator.of(context).push<bool>(
          MaterialPageRoute(builder: (_) => V3NodeDetailPage(c, n.id)),
        )
      : null;

  /// Updates [p]; nodes the update left waiting for review are put to the
  /// user at once.
  Future<void> _refresh(V3Profile p) => _review(_refreshOne(p));

  /// The nodes [p]'s update left waiting for review; just their count where
  /// this client cannot confirm them (a remote operator).
  Future<(int, List<V3Node>)> _refreshOne(V3Profile p) async {
    final r = await c.refreshProfile(p.id);
    if (!mounted || r == null || r.reviewNodeIds.isEmpty) {
      return (0, const <V3Node>[]);
    }
    if (!c.canEditNodes) return (r.reviewNodeIds.length, const <V3Node>[]);
    try {
      final nodes = await c.nodesOf(p.id, r.reviewNodeIds);
      return (nodes.length, nodes);
    } on V3ApiException {
      if (mounted) snack(context, tr('无法读取待确认节点，请稍后在节点列表中查看'));
      return (0, const <V3Node>[]);
    }
  }

  /// Puts the nodes to review to the user: to confirm here, or, without the
  /// right to, a note that an administrator confirms them.
  Future<void> _review(Future<(int, List<V3Node>)> refreshed) async {
    final (count, nodes) = await refreshed;
    if (count == 0 || !mounted) return;
    if (nodes.isEmpty) {
      snack(context, tr('这次更新有 {0} 个节点待确认，需要管理员在节点编辑器里确认', [count]));
      return;
    }
    await showV3PatchReview(context, c, nodes);
  }

  Future<void> _fromScan() async {
    String? text;
    try {
      text = widget.onScanQr != null
          ? await widget.onScanQr!(context)
          : await scanV3QrCode();
    } catch (_) {
      if (mounted) snack(context, tr('无法打开扫码器'));
      return;
    }
    if (text == null || !mounted) return;
    await _importText(text, fromQr: true);
  }

  /// Whatever the clipboard holds: a Clash 配置, a subscription address,
  /// share links; a lone http(s) address that could be either a
  /// subscription or an HTTP proxy is put to the user first.
  Future<void> _fromClipboard() async {
    final text = (await Clipboard.getData(Clipboard.kTextPlain))?.text ?? '';
    if (!mounted) return;
    await _importText(text, fromQr: false);
  }

  Future<void> _importText(String text, {required bool fromQr}) async {
    final trimmed = text.trim();
    final deep = parseV3ImportLink(trimmed);
    if (deep != null) {
      await c.importUrl(deep.url, name: deep.name);
      return;
    }
    switch (_classify(trimmed)) {
      case _Guess.yaml:
        await c.importFile(
          utf8.encode(text),
          name: fromQr ? tr('二维码') : tr('剪贴板'),
        );
      case _Guess.subscription:
        await c.importUrl(trimmed);
      case _Guess.links:
        await _askLinks(trimmed);
      case _Guess.ambiguousHttp:
        final asNode = await showDialog<bool>(
          context: context,
          builder: (context) => AlertDialog(
            key: const Key('v3-import-http-choice'),
            title: Text(tr('这是订阅还是 HTTP 代理？')),
            content: Text(
              fromQr
                  ? tr('二维码里是一个 http(s) 地址，它可能是订阅地址，也可能是一个 HTTP 代理节点。')
                  : tr('剪贴板里是一个 http(s) 地址，它可能是订阅地址，也可能是一个 HTTP 代理节点。'),
            ),
            actions: [
              TextButton(
                onPressed: () => Navigator.pop(context),
                child: Text(tr('取消')),
              ),
              if (_canImportLinks)
                TextButton(
                  key: const Key('v3-import-as-node'),
                  onPressed: () => Navigator.pop(context, true),
                  child: Text(tr('作为 HTTP 代理节点')),
                ),
              FilledButton(
                key: const Key('v3-import-as-subscription'),
                onPressed: () => Navigator.pop(context, false),
                child: Text(tr('作为订阅导入')),
              ),
            ],
          ),
        );
        if (asNode == null || !mounted) return;
        if (asNode) {
          await _importLinks(trimmed, pick: false);
        } else {
          await c.importUrl(trimmed);
        }
      case _Guess.unknown:
        snack(
          context,
          fromQr
              ? tr('无法识别二维码里的内容')
              : (trimmed.isEmpty ? tr('剪贴板里没有文本') : tr('无法识别剪贴板里的内容')),
        );
    }
  }

  Future<void> _askUrl() async {
    final url = await showDialog<String>(
      context: context,
      builder: (_) => const _UrlDialog(),
    );
    if (url == null || url.isEmpty || !mounted) return;
    await c.importUrl(url);
  }

  Future<void> _askLinks(String initial) async {
    if (!_canImportLinks) return;
    final r = await showDialog<(String, bool)>(
      context: context,
      builder: (_) => _LinksDialog(initial: initial),
    );
    if (r == null || r.$1.trim().isEmpty || !mounted) return;
    await _importLinks(r.$1, pick: r.$2);
  }

  Future<void> _importLinks(String text, {required bool pick}) async {
    final r = await c.importLinks(text, pick: pick);
    if (r == null || !mounted) return;
    final msg = pick
        ? tr('已导入 {0} 个节点并加入节点库', [r.nodeIds.length])
        : tr('已导入 {0} 个节点', [r.nodeIds.length]);
    if (r.warnings.isEmpty) {
      snack(context, msg);
      return;
    }
    // Lines that could not be read, or a node that still needs something
    // before it runs (an .ovpn without credentials): all of it is shown.
    final open = _openNode;
    final edit = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        key: const Key('v3-import-warnings'),
        scrollable: true,
        title: Text(msg),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(tr('导入时有 {0} 条提示：', [r.warnings.length])),
            const SizedBox(height: 8),
            for (final w in r.warnings)
              Padding(
                padding: const EdgeInsets.only(bottom: 4),
                child: Text('• $w'),
              ),
          ],
        ),
        actions: [
          if (open != null && r.nodeIds.length == 1)
            TextButton(
              key: const Key('v3-import-warnings-edit'),
              onPressed: () => Navigator.pop(context, true),
              child: Text(tr('打开节点')),
            ),
          FilledButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('知道了')),
          ),
        ],
      ),
    );
    if (edit == true && mounted) {
      await Navigator.of(context).push<bool>(
        MaterialPageRoute(
          builder: (_) => V3NodeDetailPage(c, r.nodeIds.single),
        ),
      );
    }
  }

  bool get _canImportFolder =>
      _canImportLinks &&
      (widget.onPickDirectory != null ||
          Platform.isWindows ||
          Platform.isMacOS ||
          Platform.isLinux);

  /// A Clash YAML becomes a profile; a sing-box or Xray JSON, a WireGuard
  /// or AmneziaWG .conf, an OpenVPN .ovpn (single, multi-file with
  /// certificates/keys, or ZIP archive) or a list of share links become
  /// own nodes.
  Future<void> _importFile() async {
    final files = await FilePicker.pickFiles(
      dialogTitle: _canImportLinks
          ? tr('选择配置或节点文件（支持多选 OpenVPN 文件与 ZIP）')
          : tr('选择 Clash YAML 文件'),
    );
    if (files.isEmpty || !mounted) return;
    final max = c.hello?.maxSourceBytes ?? 0;
    final limit = max > 0 ? max : 32 << 20;

    if (files.length > 1) {
      if (!_canImportLinks) {
        snack(context, tr('请选择单个 Clash YAML 文件'));
        return;
      }
      final texts = <String, String>{};
      final ovpnNames = <String>[];
      var total = 0;
      for (final f in files) {
        final bytes = await readImportFile(f, limit - total);
        if (!mounted) return;
        if (bytes == null) {
          snack(context, tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
          return;
        }
        total += bytes.length;
        texts[f.name] = utf8.decode(bytes, allowMalformed: true);
        if (f.name.toLowerCase().endsWith('.ovpn')) {
          ovpnNames.add(f.name);
        }
      }
      if (ovpnNames.isEmpty) {
        snack(context, tr('多选文件导入仅用于 OpenVPN（需包含 .ovpn 文件和证书/密钥）'));
        return;
      }
      final bundles = [
        for (final name in ovpnNames)
          inlineOvpnBundle(texts[name]!, texts, name: name),
      ];
      await _importOvpnBundles(bundles);
      return;
    }

    final file = files.single;
    final bytes = await readImportFile(file, limit);
    if (!mounted) return;
    if (bytes == null) {
      snack(context, tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
      return;
    }
    final ext = file.name.toLowerCase().split('.').last;
    if (_canImportLinks && ext == 'zip') {
      try {
        final bundles = extractOvpnFromZip(bytes, maxTotalBytes: limit);
        if (!mounted) return;
        if (bundles.isEmpty) {
          snack(context, tr('ZIP 压缩包中未找到 .ovpn 配置文件'));
          return;
        }
        await _importOvpnBundles(bundles);
      } on FormatException {
        if (mounted) snack(context, tr('ZIP 压缩包无效或超过大小限制'));
      }
      return;
    }
    if (_canImportLinks && ext == 'ovpn') {
      final text = utf8.decode(bytes, allowMalformed: true);
      final path = file.path;
      final bundle = path != null && path.isNotEmpty
          ? await loadOvpnWithSiblings(path, text)
          : inlineOvpnBundle(text, const {}, name: file.name);
      if (!mounted) return;
      await _importOvpnBundles([bundle]);
      return;
    }
    if (_canImportLinks && _ownNodeFiles.contains(ext)) {
      final text = utf8.decode(bytes, allowMalformed: true);
      if (_classify(text.trim()) != _Guess.yaml) {
        await _importLinks(text, pick: false);
        return;
      }
    }
    await c.importFile(bytes, name: file.name);
  }

  Future<void> _importFolder() async {
    if (!_canImportFolder) return;
    String? dirPath;
    if (widget.onPickDirectory != null) {
      dirPath = await widget.onPickDirectory!(context);
    } else {
      final uri = await FilePicker.pickDirectory(
        dialogTitle: tr('选择包含 OpenVPN 配置的文件夹'),
      );
      if (uri != null && uri.isScheme('file')) {
        dirPath = uri.toFilePath();
      }
    }
    if (dirPath == null || dirPath.isEmpty || !mounted) return;
    final bundles = await loadOvpnFromDirectory(Directory(dirPath));
    if (!mounted) return;
    if (bundles.isEmpty) {
      snack(context, tr('文件夹中未找到 .ovpn 配置文件'));
      return;
    }
    await _importOvpnBundles(bundles);
  }

  Future<void> _importOvpnBundles(List<OvpnBundleResult> bundles) async {
    final ready = [
      for (final b in bundles)
        if (b.missing.isEmpty) b,
    ];
    final missingFiles = <String>{for (final b in bundles) ...b.missing}
        .toList();
    if (ready.isEmpty) {
      snack(
        context,
        tr('OpenVPN 缺少关联文件：{0}（请同时选择这些文件、导入整个文件夹或压缩为 ZIP 导入）', [
          missingFiles.join('、'),
        ]),
      );
      return;
    }
    if (ready.length == 1 && missingFiles.isEmpty) {
      await _importLinks(ready.single.text, pick: false);
      return;
    }
    var imported = 0;
    for (final b in ready) {
      final r = await c.importLinks(b.text, pick: false);
      if (!mounted) return;
      if (r != null) imported += r.nodeIds.length;
    }
    if (!mounted || imported == 0) return;
    if (missingFiles.isEmpty) {
      snack(context, tr('已导入 {0} 个节点', [imported]));
    } else {
      snack(
        context,
        tr('已导入 {0} 个节点；另有配置缺少关联文件：{1}', [imported, missingFiles.join('、')]),
      );
    }
  }

  static const _ownNodeFiles = {'json', 'conf', 'ovpn', 'txt'};

  Future<void> _refreshAll() => _review(() async {
    var count = 0;
    final nodes = <V3Node>[];
    for (final p in c.profiles.where((p) => p.kind == 'subscription')) {
      if (!mounted) break;
      final (n, list) = await _refreshOne(p);
      count += n;
      nodes.addAll(list);
    }
    return (count, nodes);
  }());

  Future<void> _delete(V3Profile p) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('删除配置')),
        content: Text(tr('删除“{0}”？', [p.name])),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('删除')),
          ),
        ],
      ),
    );
    if (ok == true && mounted) await c.deleteProfile(p.id);
  }

  Future<void> _editOverride({
    required String profileId,
    V3Override? existing,
  }) async {
    final result = await showV3OverrideEditor(context, existing: existing);
    if (result == null || !mounted || result.name.isEmpty) return;
    await c.upsertOverride(
      id: existing?.id,
      profileId: existing == null ? profileId : existing.profileId,
      name: result.name,
      kind: result.kind,
      content: existing != null && result.content.isEmpty
          ? null
          : result.content,
      enabled: result.enabled,
      priority: result.priority,
    );
  }

  List<DropdownMenuItem<String?>> _ruleSourceItems(V3ProfileDetail detail) {
    final items = <DropdownMenuItem<String?>>[
      if (!detail.profile.isLibrary)
        DropdownMenuItem(value: null, child: Text(tr('使用配置自身规则'))),
      for (final (value, label) in _ruleTemplates())
        DropdownMenuItem(value: value, child: Text(label)),
      for (final other in c.profiles)
        if (other.id != detail.profile.id && !other.isLibrary)
          DropdownMenuItem(
            value: 'borrow:${other.id}',
            child: Text(tr('借用：{0}', [other.name])),
          ),
    ];
    final current = detail.ruleSource;
    if (!items.any((e) => e.value == current)) {
      items.add(DropdownMenuItem(value: current, child: Text(current ?? '')));
    }
    return items;
  }

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final detail = c.selectedProfileDetail;
    final lib = c.library;
    final libDetail = c.libraryDetail;
    final subs = c.profiles.where((p) => !p.isLibrary).toList();
    final own = libDetail?.ownNodes ?? const <V3Node>[];
    // The library card shows before the library exists: the daemon makes
    // it with the first pick or own node, not on load.
    final list = <Widget>[
      if (lib != null || c.supports('library.ensure')) ...[
        _libraryCard(lib, libDetail),
        if (_librarySettings && libDetail != null) ..._details(libDetail),
        _Section(
          tr('自建节点'),
          action: c.canCreateNodes
              ? TextButton.icon(
                  key: const Key('v3-library-new-node'),
                  onPressed: c.busy ? null : _openBuilder,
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
                child: _NodeList(
                  key: const Key('v3-own-nodes'),
                  list: 'own',
                  nodes: own,
                  activeId: _soloInUse(lib),
                  canDrag: _canPick,
                  onTap: lib == null ? null : (n) => _preferNode(lib, n),
                  onDrag: (d) => setState(() => _dragging = d),
                  onAdd: _canPick ? (n) => _addToLibrary(n) : null,
                  onRemove: _canPick ? _removeFromLibrary : null,
                  onOpen: _openNode,
                ),
              ),
      ],
      _Section(
        tr('订阅'),
        hint: tr('机场订阅和本地 Clash 配置，点卡片切换'),
        action:
            c.allows('profile.refresh') &&
                subs.any((p) => p.kind == 'subscription')
            ? TextButton.icon(
                key: const Key('v3-profiles-refresh-all'),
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
          child: _SubscriptionCard(
            c: c,
            p: p,
            nodes: c.nodeLists[p.id]?.nodes,
            canPick: _canPick,
            onDrag: (d) => setState(() => _dragging = d),
            onAdd: _addToLibrary,
            onRemove: _removeFromLibrary,
            onDelete: () => _delete(p),
            onRefresh: () => _refresh(p),
            onOpen: _openNode,
          ),
        ),
    ];
    final details = detail == null || detail.profile.isLibrary
        ? const <Widget>[]
        : _details(detail);
    final dropping = _canDropOnLibrary(_dragging);
    // Every part is built at once (no lazy list), so a scroll to any card
    // finds it.
    final page = LayoutBuilder(
      builder: (context, box) {
        final two = twoColumns(box.maxWidth) && details.isNotEmpty;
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
                      Expanded(child: col(details)),
                    ],
                  )
                : col([...list, ...details]),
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
                    child: DragTarget<_Drag>(
                      onWillAcceptWithDetails: (d) => _canDropOnLibrary(d.data),
                      onAcceptWithDetails: (d) => _addToLibrary(d.data.node),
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
          ? _ImportDial(
              open: _dial,
              busy: c.busy,
              onToggle: () => setState(() => _dial = !_dial),
              onPick: _pick,
              scan: _canScan,
              links: _canImportLinks,
              folder: _canImportFolder,
              builder: c.canCreateNodes,
            )
          : null,
    );
  }

  /// An explicit tap supersedes an older selector choice, including when
  /// this same library node was the last own node tapped.
  VoidCallback? _preferNode(V3Profile lib, V3Node n) =>
      c.busy || !c.canActivateProfile(lib, soloNode: n.id)
      ? null
      : () async {
          await c.useProfile(lib.id, soloNode: n.id);
          if (!mounted ||
              c.displayError != null ||
              c.policy?.profileId != lib.id) {
            return;
          }
          final name = c.policy!.nodeIds.entries
              .where((e) => e.value == n.id)
              .firstOrNull
              ?.key;
          if (name != null && c.exitNode != name && c.canSelectLeaf(name)) {
            await c.selectLeaf(name);
          }
        };

  String? _soloInUse(V3Profile? lib) => lib != null && _current == lib.id
      ? (c.policy == null ? lib.soloNode : c.policy!.nodeIds[c.exitNode])
      : null;

  String? get _current =>
      c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;

  /// The library, or before it exists an empty one with the rules it will
  /// start with.
  Widget _libraryCard(V3Profile? lib, V3ProfileDetail? d) {
    final m = Mimo.of(context);
    final whole = lib != null && _current == lib.id;
    final picks = lib == null ? const <V3Node>[] : d?.nodes;
    final ownCount = picks?.where((n) => n.source == 'user').length;
    final subCount = picks == null ? null : picks.length - ownCount!;
    final rule = _ruleSourceLabel(
      c,
      lib == null ? 'template:bypass_cn' : d?.ruleSource,
    );
    // An empty library cannot run: a tap opens it to set its rules.
    final VoidCallback? tap = c.busy || (whole && lib.soloNode == null)
        ? null
        : lib != null && (lib.nodeCount ?? 0) > 0
        ? (c.canActivateProfile(lib) ? () => c.useProfile(lib.id) : null)
        : c.supports('library.ensure')
        ? _openLibrarySettings
        : null;
    return DragTarget<_Drag>(
      onWillAcceptWithDetails: (x) => _canDropOnLibrary(x.data),
      onAcceptWithDetails: (x) => _addToLibrary(x.data.node),
      builder: (context, cand, _) => _ActiveBorder(
        key: const Key('v3-library-card'),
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
                    key: const Key('v3-library-settings'),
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
                  _Stat(tr('自建节点'), '${ownCount ?? '…'}'),
                  _Stat(tr('订阅收藏'), '${subCount ?? '…'}'),
                  TextButton.icon(
                    key: const Key('v3-library-expand'),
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
                  : _NodeList(
                      key: const Key('v3-library-nodes'),
                      list: 'lib',
                      nodes: picks!,
                      activeId: _soloInUse(lib),
                      canDrag: _canReorder,
                      // Only an own node can run alone.
                      onTap: (n) =>
                          n.source == 'user' ? _preferNode(lib!, n) : null,
                      onReorder: _canReorder ? c.reorderLibrary : null,
                      onDrag: (x) => setState(() => _dragging = x),
                      onRemove: _canPick ? _removeFromLibrary : null,
                      onOpen: _openNode,
                    ),
          ],
        ),
      ),
    );
  }

  /// The selected profile: compile preview, rule source and borrowing,
  /// overrides, nodes.
  List<Widget> _details(V3ProfileDetail detail) {
    final cs = Theme.of(context).colorScheme;
    final m = Mimo.of(context);
    final preview = c.preview;
    bool off(String operation) => c.busy || !c.allows(operation);
    return [
      _Section(
        detail.profile.isLibrary ? tr('节点库设置') : detail.profile.name,
        hint: detail.urlOrigin.isEmpty
            ? null
            : tr('来源：{0}', [detail.urlOrigin]),
        action: TextButton.icon(
          onPressed: off('compile.preview')
              ? null
              : () => c.previewSelected(detail.profile.id),
          icon: const Icon(Icons.fact_check_outlined, size: 18),
          label: Text(tr('预览编译')),
        ),
      ),
      if (preview != null && preview.profileId == detail.profile.id)
        Padding(
          padding: const EdgeInsets.only(bottom: 10),
          child: Panel(
            color: m.panelHigh,
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(
                  tr('{0} 个节点，{1} 个策略组，{2} 条规则', [
                    preview.nodeCount,
                    preview.groups.length,
                    preview.ruleCount,
                  ]),
                ),
                if (preview.xrayRequired) Text(tr('需要 Xray 引擎')),
              ],
            ),
          ),
        ),
      Wrap(
        spacing: 8,
        children: [
          if (c.supports('rule.list'))
            TextButton.icon(
              onPressed: () => Navigator.push(
                context,
                MaterialPageRoute(
                  builder: (_) => RulesPage(c, profile: detail.profile),
                ),
              ),
              icon: const Icon(Icons.rule),
              label: Text(tr('自定义规则')),
            ),
          if (c.supports('addition.list'))
            TextButton.icon(
              onPressed: () => Navigator.push(
                context,
                MaterialPageRoute(builder: (_) => CompositionPage(c, detail)),
              ),
              icon: const Icon(Icons.playlist_add),
              label: Text(tr('从其他来源加入')),
            ),
          if (c.supports('borrow.set') || detail.borrow.isNotEmpty)
            TextButton.icon(
              onPressed: () => Navigator.push(
                context,
                MaterialPageRoute(
                  builder: (_) => CompositionPage(c, detail, borrow: true),
                ),
              ),
              icon: const Icon(Icons.alt_route),
              label: Text(tr('借用组映射')),
            ),
        ],
      ),
      _Group(
        icon: Icons.alt_route_rounded,
        title: tr('规则来源'),
        children: [
          DropdownButton<String?>(
            key:
                detail.profile.isLibrary &&
                    c.selectedProfileDetail?.profile.isLibrary == false
                ? const Key('v3-library-rule-source')
                : const Key('v3-rule-source-dropdown'),
            isExpanded: true,
            underline: const SizedBox.shrink(),
            value: detail.ruleSource,
            onChanged: off('profile.update')
                ? null
                : (v) => c.setProfileRuleSource(detail.profile.id, v),
            items: _ruleSourceItems(detail),
          ),
          if (detail.borrow.isNotEmpty) ...[
            const SizedBox(height: 6),
            Text(tr('借用组映射'), style: TextStyle(fontSize: 12, color: m.muted)),
            for (final b in detail.borrow)
              ListTile(
                dense: true,
                contentPadding: EdgeInsets.zero,
                title: Text('${b.group} · ${b.mode}'),
                trailing: IconButton(
                  tooltip: tr('重置借用映射'),
                  icon: const Icon(Icons.undo),
                  onPressed: off('borrow.set')
                      ? null
                      : () => c.setBorrow(
                          profileId: detail.profile.id,
                          group: b.group,
                          remove: true,
                        ),
                ),
              ),
          ],
        ],
      ),
      _Group(
        icon: Icons.edit_note_rounded,
        title: tr('覆写（{0}）', [detail.overrides.length]),
        action: FilledButton.tonalIcon(
          key: const Key('v3-override-add'),
          icon: const Icon(Icons.add, size: 18),
          label: Text(tr('新增覆写')),
          onPressed: off('override.upsert')
              ? null
              : () => _editOverride(profileId: detail.profile.id),
        ),
        children: [
          if (detail.overrides.isEmpty)
            Text(tr('暂无覆写'), style: TextStyle(fontSize: 12, color: m.muted)),
          for (final o in detail.overrides)
            ListTile(
              dense: true,
              contentPadding: EdgeInsets.zero,
              title: Text(o.name),
              subtitle: Text('${o.kind} · ${o.scope} · #${o.priority}'),
              trailing: Wrap(
                crossAxisAlignment: WrapCrossAlignment.center,
                children: [
                  Switch(
                    key: Key('v3-override-toggle-${o.id}'),
                    value: o.enabled,
                    onChanged: off('override.upsert')
                        ? null
                        : (v) => c.upsertOverride(
                            id: o.id,
                            profileId: o.profileId,
                            name: o.name,
                            kind: o.kind,
                            enabled: v,
                            priority: o.priority,
                          ),
                  ),
                  IconButton(
                    key: Key('v3-override-edit-${o.id}'),
                    tooltip: tr('编辑覆写'),
                    icon: const Icon(Icons.edit_outlined),
                    onPressed: off('override.upsert')
                        ? null
                        : () => _editOverride(
                            profileId: detail.profile.id,
                            existing: o,
                          ),
                  ),
                  IconButton(
                    key: Key('v3-override-delete-${o.id}'),
                    tooltip: tr('删除覆写'),
                    icon: const Icon(Icons.delete_outline),
                    onPressed: off('override.delete')
                        ? null
                        : () => c.deleteOverride(o.id),
                  ),
                ],
              ),
            ),
        ],
      ),
      if (detail.nodes.isNotEmpty)
        ExpansionTile(
          initiallyExpanded: !detail.profile.isLibrary,
          title: Text(tr('节点列表（{0}）', [detail.nodes.length])),
          children: [
            for (final n in detail.nodes)
              ListTile(
                dense: true,
                contentPadding: EdgeInsets.zero,
                title: Text(
                  n.name,
                  style: n.hidden
                      ? TextStyle(
                          color: cs.onSurfaceVariant,
                          decoration: TextDecoration.lineThrough,
                        )
                      : null,
                ),
                subtitle: Text(
                  '${n.type}${n.ipFamily.isEmpty ? '' : ' · ${n.ipFamily}'} · ${n.engine}${n.remark != null && n.remark!.isNotEmpty ? ' · ${n.remark}' : ''}',
                ),
                trailing: c.remote && !c.canEditNodes
                    ? null
                    : Wrap(
                        children: [
                          IconButton(
                            key: Key('v3-node-fav-${n.id}'),
                            tooltip: n.favorite ? tr('取消收藏') : tr('收藏节点'),
                            icon: Icon(
                              n.favorite
                                  ? Icons.star_rounded
                                  : Icons.star_border,
                              color: n.favorite ? cs.tertiary : null,
                            ),
                            onPressed: off('node.update')
                                ? null
                                : () =>
                                      c.updateNode(n.id, favorite: !n.favorite),
                          ),
                          IconButton(
                            key: Key('v3-node-hide-${n.id}'),
                            tooltip: n.hidden ? tr('显示节点') : tr('隐藏节点'),
                            icon: Icon(
                              n.hidden
                                  ? Icons.visibility_off_outlined
                                  : Icons.visibility_outlined,
                            ),
                            onPressed: off('node.update')
                                ? null
                                : () => c.updateNode(n.id, hidden: !n.hidden),
                          ),
                        ],
                      ),
              ),
          ],
        ),
    ];
  }
}

/// A heading with an optional hint and action, as 1.0.x's sections.
class _Section extends StatelessWidget {
  const _Section(this.title, {this.hint, this.action});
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

/// One part of the selected profile: an icon and a title over its rows.
class _Group extends StatelessWidget {
  const _Group({
    required this.icon,
    required this.title,
    required this.children,
    this.action,
  });
  final IconData icon;
  final String title;
  final List<Widget> children;
  final Widget? action;

  @override
  Widget build(BuildContext context) => Padding(
    padding: const EdgeInsets.only(bottom: 10),
    child: Panel(
      padding: const EdgeInsets.fromLTRB(14, 12, 12, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Row(
            children: [
              IconBadge(icon, size: 30),
              const SizedBox(width: 10),
              Expanded(
                child: Text(
                  title,
                  style: const TextStyle(
                    fontSize: 14.5,
                    fontWeight: FontWeight.w700,
                  ),
                ),
              ),
              ?action,
            ],
          ),
          const SizedBox(height: 8),
          ...children,
        ],
      ),
    ),
  );
}

/// A card's frame: accent outline and tint while it is the one in use,
/// a stronger outline while a node is dragged over it.
class _ActiveBorder extends StatelessWidget {
  const _ActiveBorder({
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

/// A subscription or local file: its usage, expiry and last update; tap
/// to use it, open to see its nodes and star them into the library.
class _SubscriptionCard extends StatelessWidget {
  const _SubscriptionCard({
    required this.c,
    required this.p,
    required this.nodes,
    required this.canPick,
    required this.onDrag,
    required this.onAdd,
    required this.onRemove,
    required this.onDelete,
    required this.onRefresh,
    required this.onOpen,
  });
  final V3Controller c;
  final V3Profile p;
  final List<V3Node>? nodes;
  final bool canPick;
  final ValueChanged<_Drag?> onDrag;
  final ValueChanged<V3Node> onAdd, onRemove;
  final VoidCallback onDelete, onRefresh;
  final ValueChanged<V3Node>? onOpen;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final local = p.kind != 'subscription';
    final inUse = c.sessionSnapshot?.active?.profileId == p.id;
    final selected = p.id == c.selectedProfileId;
    final open = nodes != null;
    // A negative figure is unknown; a sum past the 64-bit range saturates.
    int? known(int? v) => v == null || v < 0 ? null : v;
    final up = known(p.infoUpload), down = known(p.infoDownload);
    final used = up == null && down == null
        ? null
        : _addSaturating(up ?? 0, down ?? 0);
    final total = known(p.infoTotal);
    final ratio = used != null && total != null && total > 0
        ? (used / total).clamp(0.0, 1.0)
        : null;
    final left = used != null && total != null && total > 0
        ? (total - used).clamp(0, total)
        : null;

    // Expiry: date and days left; never shown as 0 when unknown.
    String expireValue;
    String? expireSub;
    Color? expireColor;
    final e = p.infoExpire;
    // Seconds; beyond what a date can hold it is unknown, as is a negative.
    if (e == null || e < 0 || e > _maxExpireSeconds) {
      expireValue = tr('未提供');
    } else if (e == 0) {
      expireValue = tr('长期有效');
    } else {
      final d = DateTime.fromMillisecondsSinceEpoch(e * 1000).toLocal();
      final days = d.difference(DateTime.now()).inDays;
      expireValue = _date(d);
      expireSub = days < 0 ? tr('已过期') : tr('剩 {0} 天', [days]);
      if (days < 7) expireColor = days < 0 ? m.bad : m.fair;
    }
    final leftColor = ratio != null && ratio > 0.9 ? m.bad : null;

    return _ActiveBorder(
      key: Key('v3-profile-card-${p.id}'),
      active: inUse || selected,
      onTap:
          c.busy || (selected && (inUse || !c.live)) || !c.canActivateProfile(p)
          ? null
          : () => c.useProfile(p.id),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(16, 12, 4, 6),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                Badge(
                  key: Key('v3-profile-error-${p.id}'),
                  isLabelVisible: p.lastError.isNotEmpty,
                  child: IconBadge(
                    local ? Icons.description_rounded : Icons.cloud_rounded,
                    size: 34,
                    color: local ? Mimo.cyan : null,
                  ),
                ),
                const SizedBox(width: 12),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        p.name,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontSize: 15.5,
                          fontWeight: FontWeight.w700,
                        ),
                      ),
                      Text(
                        [
                          if (local) tr('本地配置'),
                          tr('{0} 个节点', [p.nodeCount ?? '…']),
                        ].join(' · '),
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: TextStyle(fontSize: 12, color: m.muted),
                      ),
                    ],
                  ),
                ),
                if (inUse) Tag(tr('当前')),
                if (!local && c.allows('profile.refresh'))
                  IconButton(
                    key: Key('v3-profile-refresh-${p.id}'),
                    tooltip: tr('更新订阅'),
                    onPressed: c.busy ? null : onRefresh,
                    icon: Icon(Icons.refresh_rounded, color: m.muted, size: 20),
                  ),
                if (c.allows('profile.delete'))
                  PopupMenuButton<String>(
                    key: Key('v3-profile-menu-${p.id}'),
                    icon: Icon(Icons.more_vert_rounded, color: m.muted),
                    enabled: !c.busy,
                    onSelected: (_) => onDelete(),
                    itemBuilder: (_) => [
                      PopupMenuItem(value: 'delete', child: Text(tr('删除'))),
                    ],
                  )
                else
                  const SizedBox(width: 8),
              ],
            ),
            if (!local) ...[
              const SizedBox(height: 12),
              if (ratio != null) ...[
                Padding(
                  padding: const EdgeInsets.only(right: 12),
                  child: ClipRRect(
                    borderRadius: BorderRadius.circular(3),
                    child: SizedBox(
                      key: Key('v3-profile-usage-${p.id}'),
                      height: 6,
                      child: Stack(
                        children: [
                          Container(color: m.panelHigh),
                          FractionallySizedBox(
                            widthFactor: ratio,
                            child: Container(
                              decoration: BoxDecoration(
                                gradient: ratio > 0.9 ? null : m.accent,
                                color: ratio > 0.9 ? m.bad : null,
                              ),
                            ),
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
                const SizedBox(height: 10),
              ],
              Padding(
                padding: const EdgeInsets.only(right: 12),
                child: Row(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    _Stat(
                      tr('剩余流量'),
                      fmtBytes(left),
                      sub: total == null
                          ? null
                          : tr('共 {0}', [fmtBytes(total)]),
                      color: leftColor,
                    ),
                    _Stat(
                      tr('到期'),
                      expireValue,
                      sub: expireSub,
                      color: expireColor,
                    ),
                    _Stat(tr('更新于'), fmtTime(p.lastUpdatedAt)),
                  ],
                ),
              ),
            ] else
              Padding(
                padding: const EdgeInsets.only(top: 6),
                child: Text(
                  tr('修改于 {0}', [fmtTime(p.lastUpdatedAt)]),
                  style: TextStyle(fontSize: 12, color: m.muted),
                ),
              ),
            if (p.lastError.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: 8, right: 12),
                child: Text(
                  tr('上次更新失败（仍在用旧数据）：{0}', [v3ErrorText(p.lastError)]),
                  style: TextStyle(color: cs.error, fontSize: 12),
                ),
              ),
            Row(
              children: [
                const Spacer(),
                TextButton.icon(
                  key: Key('v3-profile-expand-${p.id}'),
                  onPressed: () => c.toggleNodeList(p.id),
                  icon: Icon(
                    open
                        ? Icons.expand_less_rounded
                        : Icons.expand_more_rounded,
                    size: 20,
                  ),
                  label: Text(open ? tr('收起') : tr('查看节点')),
                ),
              ],
            ),
            if (open)
              Padding(
                padding: const EdgeInsets.only(right: 12, bottom: 6),
                child: Container(
                  decoration: BoxDecoration(
                    color: m.panelHigh.withValues(alpha: 0.5),
                    borderRadius: BorderRadius.circular(kRadiusSmall),
                  ),
                  clipBehavior: Clip.antiAlias,
                  child: _NodeList(
                    list: 'sub:${p.id}',
                    nodes: nodes!,
                    canDrag: canPick,
                    onDrag: onDrag,
                    onAdd: canPick ? onAdd : null,
                    onRemove: canPick ? onRemove : null,
                    star: true,
                    onOpen: onOpen,
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

String _date(DateTime d) =>
    '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Nodes of one list. Long-press lifts a row: drop it on another row of the
/// same list to move it there ([onReorder]), or on the library to add it.
class _NodeList extends StatelessWidget {
  const _NodeList({
    super.key,
    required this.list,
    required this.nodes,
    required this.onDrag,
    required this.canDrag,
    this.onTap,
    this.onReorder,
    this.onAdd,
    this.onRemove,
    this.activeId,
    this.star = false,
    this.onOpen,
  });
  final String list;
  final List<V3Node> nodes;

  /// Opens a node's detail page; null where this client cannot.
  final ValueChanged<V3Node>? onOpen;
  final ValueChanged<_Drag?> onDrag;
  final bool canDrag;

  /// What a tap on a node does; null for none.
  final VoidCallback? Function(V3Node)? onTap;
  final ValueChanged<List<String>>? onReorder;

  /// Adds a node outside the library to it, or takes a member out.
  final ValueChanged<V3Node>? onAdd, onRemove;
  final String? activeId;

  /// A star beside each node puts it in the library or takes it out.
  final bool star;

  @override
  Widget build(BuildContext context) {
    final m = Mimo.of(context);
    return Column(
      children: [
        for (final (i, n) in nodes.indexed) ...[
          if (i > 0) Divider(height: 1, indent: 60, color: m.border),
          DragTarget<_Drag>(
            onWillAcceptWithDetails: (d) =>
                onReorder != null &&
                d.data.list == list &&
                d.data.node.id != n.id,
            onAcceptWithDetails: (d) {
              final ids = [
                for (final x in nodes)
                  if (x.id != d.data.node.id) x.id,
              ];
              ids.insert(ids.indexOf(n.id), d.data.node.id);
              onReorder!(ids);
            },
            builder: (context, cand, _) => LongPressDraggable<_Drag>(
              key: Key('v3-node-drag-$list-${n.id}'),
              data: _Drag(n, list),
              maxSimultaneousDrags: canDrag ? 1 : 0,
              onDragStarted: () => onDrag(_Drag(n, list)),
              onDragEnd: (_) => onDrag(null),
              feedback: Material(
                elevation: 10,
                borderRadius: BorderRadius.circular(kRadiusSmall),
                color: m.panelHigh,
                child: SizedBox(
                  width: 300,
                  child: ListTile(
                    leading: const IconBadge(
                      Icons.drag_indicator_rounded,
                      size: 30,
                      filled: true,
                    ),
                    title: Text(
                      n.label,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                  ),
                ),
              ),
              childWhenDragging: Opacity(
                opacity: 0.35,
                child: _row(context, n),
              ),
              child: Container(
                decoration: BoxDecoration(
                  border: cand.isNotEmpty
                      ? Border(
                          top: BorderSide(
                            color: Theme.of(context).colorScheme.primary,
                            width: 2.5,
                          ),
                        )
                      : null,
                ),
                child: _row(context, n),
              ),
            ),
          ),
        ],
      ],
    );
  }

  Widget _row(BuildContext context, V3Node n) {
    final m = Mimo.of(context);
    final cs = Theme.of(context).colorScheme;
    final active = n.id == activeId;
    final menu = <PopupMenuEntry<String>>[
      if (list != 'lib' && !n.inLibrary && onAdd != null)
        PopupMenuItem(value: 'lib', child: Text(tr('加入节点库'))),
      if (n.inLibrary && onRemove != null)
        PopupMenuItem(value: 'unlib', child: Text(tr('移出节点库'))),
    ];
    return Material(
      key: Key('v3-$list-node-${n.id}'),
      color: active ? cs.primary.withValues(alpha: 0.12) : Colors.transparent,
      child: ListTile(
        dense: true,
        leading: IconBadge(
          active ? Icons.radio_button_checked_rounded : Icons.dns_rounded,
          size: 30,
          color: n.stale ? m.muted : null,
        ),
        title: Text(
          n.label,
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
          style: TextStyle(
            fontWeight: active ? FontWeight.w700 : FontWeight.w500,
            color: n.stale ? m.muted : null,
          ),
        ),
        subtitle: Text(
          [
            n.type,
            if (n.ipFamily.isNotEmpty) n.ipFamily,
            if (n.source == 'user' && list == 'lib') tr('自建'),
          ].join(' · '),
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
        trailing: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            if (n.needsReview) ...[
              Tag(
                key: Key('v3-node-review-${n.id}'),
                n.source == 'user' && n.type == 'openvpn'
                    ? tr('待补凭证')
                    : tr('待确认'),
                color: m.fair,
              ),
              const SizedBox(width: 4),
            ],
            if (list == 'own' && !n.inLibrary) Tag(tr('不在库中'), color: m.muted),
            if (n.stale) ...[
              const SizedBox(width: 4),
              Tag(tr('已移除'), color: m.muted),
            ],
            if (star)
              IconButton(
                key: Key('v3-node-star-${n.id}'),
                tooltip: n.inLibrary ? tr('移出节点库') : tr('加入节点库'),
                onPressed: n.inLibrary
                    ? (onRemove == null ? null : () => onRemove!(n))
                    : (onAdd == null ? null : () => onAdd!(n)),
                icon: Icon(
                  n.inLibrary ? Icons.star_rounded : Icons.star_border_rounded,
                  color: n.inLibrary ? cs.primary : m.muted,
                  size: 20,
                ),
              )
            else if (menu.isNotEmpty)
              PopupMenuButton<String>(
                key: Key('v3-node-menu-$list-${n.id}'),
                icon: Icon(Icons.more_vert_rounded, color: m.muted, size: 20),
                onSelected: (v) => v == 'lib' ? onAdd!(n) : onRemove!(n),
                itemBuilder: (_) => menu,
              ),
            if (onOpen != null)
              IconButton(
                key: Key('v3-node-open-$list-${n.id}'),
                tooltip: tr('详情与编辑'),
                onPressed: () => onOpen!(n),
                icon: Icon(Icons.chevron_right_rounded, color: m.muted),
              ),
          ],
        ),
        onTap: onTap?.call(n),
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
      key: const Key('v3-library-drop'),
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

/// The import button and its menu. Opening, the entries rise out of the
/// button one after another (nearest first), growing and fading in;
/// closing plays it backwards. Open, the menu and its scrim are drawn in
/// the window's overlay, so the whole window dims.
class _ImportDial extends StatefulWidget {
  const _ImportDial({
    required this.open,
    required this.busy,
    required this.onToggle,
    required this.onPick,
    required this.scan,
    required this.links,
    required this.folder,
    required this.builder,
  });
  final bool open, busy;
  final VoidCallback onToggle;
  final ValueChanged<_Source> onPick;

  /// Camera / gallery QR code scanning (mobile only).
  final bool scan;

  /// Share links can be imported (the daemon offers it to this client).
  final bool links;

  /// Local OpenVPN folders can be selected directly on desktop.
  final bool folder;

  /// Own nodes can be filled in by hand.
  final bool builder;
  @override
  State<_ImportDial> createState() => _ImportDialState();
}

class _ImportDialState extends State<_ImportDial>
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
  void didUpdateWidget(_ImportDial old) {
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
      if (widget.scan)
        (_Source.scan, Icons.qr_code_scanner_rounded, tr('扫码导入')),
      (_Source.clipboard, Icons.content_paste_rounded, tr('剪贴板导入')),
      (_Source.url, Icons.link_rounded, tr('订阅链接')),
      if (widget.links)
        (_Source.links, Icons.edit_note_rounded, tr('粘贴分享链接/文本')),
      (_Source.file, Icons.file_open_rounded, tr('本地文件')),
      if (widget.folder)
        (_Source.folder, Icons.folder_open_rounded, tr('本地文件夹')),
      if (widget.builder)
        (_Source.builder, Icons.add_box_outlined, tr('新建自建节点')),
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
    List<(_Source, IconData, String)> items,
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
    List<(_Source, IconData, String)> items,
    double height,
  ) {
    const step = 50.0; // one entry's height with its gap
    // A short page has no room for every entry above the button: they then
    // form columns side by side, each rising from the button.
    final room = height - 56 - 24;
    final perColumn = (room / step).floor().clamp(1, items.length);
    final fromButton = items.reversed.toList(); // nearest first
    final columns = <List<(int, int, (_Source, IconData, String))>>[];
    for (final (j, it) in fromButton.indexed) {
      final c = j ~/ perColumn;
      if (columns.length <= c) columns.add([]);
      columns[c].add((j, j % perColumn, it));
    }

    Widget entry(int j, int row, (_Source, IconData, String) it) {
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

enum _Guess { yaml, subscription, ambiguousHttp, links, unknown }

/// What pasted text is, without touching the network: a Clash config, a
/// subscription address, share links, or a lone http(s) address that may
/// be either a subscription or an HTTP proxy.
_Guess _classify(String text) {
  if (text.isEmpty) return _Guess.unknown;
  if (RegExp(
    r'^(proxies|proxy-providers|proxy-groups):',
    multiLine: true,
  ).hasMatch(text)) {
    return _Guess.yaml;
  }
  final lines = [
    for (final l in text.split('\n'))
      if (l.trim().isNotEmpty && !l.trim().startsWith('#')) l.trim(),
  ];
  if (lines.length == 1 &&
      RegExp(r'^https?://', caseSensitive: false).hasMatch(lines.first)) {
    return _httpIntent(lines.first);
  }
  if (lines.any((l) => l.contains('://'))) return _Guess.links;
  // A sing-box or Xray JSON, a WireGuard .conf or an OpenVPN profile:
  // mimoxd reads them as own nodes.
  if (text.startsWith('{') ||
      text.contains('[Interface]') ||
      RegExp(r'^remote\s', multiLine: true).hasMatch(text)) {
    return _Guess.links;
  }
  // A base64 body of share links, as subscriptions send them.
  if (RegExp(r'^[A-Za-z0-9+/=_-]{16,}$').hasMatch(text)) return _Guess.links;
  return _Guess.unknown;
}

/// 1.0.x's rule: a fragment and no path is a proxy (its name); user info,
/// or no path or query, could be either; a path or query is a subscription.
_Guess _httpIntent(String line) {
  final hasFragment = line.contains('#');
  final rest = line.substring(line.indexOf('://') + 3).split('#').first;
  final authorityEnd = rest.indexOf(RegExp(r'[/?]'));
  final authority = authorityEnd < 0 ? rest : rest.substring(0, authorityEnd);
  final tail = authorityEnd < 0 ? '' : rest.substring(authorityEnd);
  final hasPathOrQuery = tail.isNotEmpty && tail != '/';
  if (hasFragment && !hasPathOrQuery) return _Guess.links;
  if (authority.contains('@') || !hasPathOrQuery) return _Guess.ambiguousHttp;
  return _Guess.subscription;
}

class _UrlDialog extends StatefulWidget {
  const _UrlDialog();
  @override
  State<_UrlDialog> createState() => _UrlDialogState();
}

class _UrlDialogState extends State<_UrlDialog> {
  final _url = TextEditingController();
  @override
  void dispose() {
    _url.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    title: Text(tr('订阅链接')),
    content: TextField(
      key: const Key('v3-import-url-field'),
      controller: _url,
      autofocus: true,
      decoration: const InputDecoration(hintText: 'https://'),
      onSubmitted: (v) => Navigator.pop(context, v.trim()),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(tr('取消')),
      ),
      FilledButton(
        key: const Key('v3-import-url-ok'),
        onPressed: () => Navigator.pop(context, _url.text.trim()),
        child: Text(tr('导入订阅')),
      ),
    ],
  );
}

/// Share links, one per line: 仅导入 keeps them as own nodes only;
/// 导入并加入节点库 also adds them to the library.
class _LinksDialog extends StatefulWidget {
  const _LinksDialog({required this.initial});
  final String initial;
  @override
  State<_LinksDialog> createState() => _LinksDialogState();
}

class _LinksDialogState extends State<_LinksDialog> {
  late final _text = TextEditingController(text: widget.initial);
  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
    key: const Key('v3-import-links-dialog'),
    title: Text(tr('粘贴分享链接/文本')),
    content: SizedBox(
      width: 480,
      child: TextField(
        key: const Key('v3-import-links-field'),
        controller: _text,
        autofocus: widget.initial.isEmpty,
        minLines: 4,
        maxLines: 10,
        decoration: InputDecoration(
          hintText: tr('每行一个：vless:// vmess:// trojan:// ss:// hysteria2:// …'),
        ),
      ),
    ),
    actions: [
      TextButton(
        onPressed: () => Navigator.pop(context),
        child: Text(tr('取消')),
      ),
      OutlinedButton(
        key: const Key('v3-import-links-only'),
        onPressed: () => Navigator.pop(context, (_text.text, false)),
        child: Text(tr('仅导入')),
      ),
      FilledButton(
        key: const Key('v3-import-links-pick'),
        onPressed: () => Navigator.pop(context, (_text.text, true)),
        child: Text(tr('导入并加入节点库')),
      ),
    ],
  );
}

/// The built-in rule templates a profile or the library can use instead of
/// its own rules.
List<(String, String)> _ruleTemplates() => [
  ('template:bypass_cn', tr('内置模板：绕过中国大陆')),
  ('template:fine', tr('精细分流（DustinWin）')),
  ('template:global', tr('内置模板：全局代理')),
];

/// How [source] reads to the user.
/// The latest moment a [DateTime] can hold, in seconds since the epoch.
const _maxExpireSeconds = 8640000000000;

int _addSaturating(int a, int b) => a > (-1 >>> 1) - b ? -1 >>> 1 : a + b;

/// The bytes of a file to import, or null with nothing read when it is
/// past [limit] or its length is unknown.
Future<List<int>?> readImportFile(PlatformFile file, int limit) async {
  final length = await file.length();
  if (length == null || length > limit) return null;
  final bytes = await file.readAsBytes();
  return bytes.length > limit ? null : bytes;
}

String _ruleSourceLabel(V3Controller c, String? source) {
  if (source == null) return tr('使用配置自身规则');
  for (final (value, label) in _ruleTemplates()) {
    if (value == source) return label;
  }
  if (source.startsWith('borrow:')) {
    final id = source.substring('borrow:'.length);
    final p = c.profiles.where((p) => p.id == id).firstOrNull;
    return tr('借用：{0}', [p?.name ?? id]);
  }
  return source;
}

class _Stat extends StatelessWidget {
  const _Stat(this.label, this.value, {this.sub, this.color});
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

class V3OverrideDraft {
  const V3OverrideDraft({
    required this.name,
    required this.kind,
    required this.content,
    required this.enabled,
    required this.priority,
  });

  final String name;
  final String kind;
  final String content;
  final bool enabled;
  final int priority;
}

Future<V3OverrideDraft?> showV3OverrideEditor(
  BuildContext context, {
  V3Override? existing,
}) => showDialog<V3OverrideDraft>(
  context: context,
  builder: (_) => _OverrideEditorDialog(existing: existing),
);

class _OverrideEditorDialog extends StatefulWidget {
  const _OverrideEditorDialog({this.existing});

  final V3Override? existing;

  @override
  State<_OverrideEditorDialog> createState() => _OverrideEditorDialogState();
}

class _OverrideEditorDialogState extends State<_OverrideEditorDialog> {
  late final TextEditingController _name;
  late final TextEditingController _content;
  late final TextEditingController _priority;
  final _prependRules = TextEditingController();
  final _appendRules = TextEditingController();
  final _deleteRules = TextEditingController();
  final _deleteProxies = TextEditingController();
  final _deleteGroups = TextEditingController();
  final _hosts = TextEditingController();
  bool _visualRaw = false;
  late String _kind;
  late bool _enabled;

  @override
  void initState() {
    super.initState();
    _name = TextEditingController(text: widget.existing?.name ?? '');
    _content = TextEditingController();
    _priority = TextEditingController(
      text: '${widget.existing?.priority ?? 0}',
    );
    _kind = widget.existing?.kind ?? 'yaml_merge';
    _enabled = widget.existing?.enabled ?? true;
  }

  @override
  void dispose() {
    _name.dispose();
    _content.dispose();
    _priority.dispose();
    _prependRules.dispose();
    _appendRules.dispose();
    _deleteRules.dispose();
    _deleteProxies.dispose();
    _deleteGroups.dispose();
    _hosts.dispose();
    super.dispose();
  }

  static List<String> _lines(TextEditingController c) => [
    for (final line in c.text.split(RegExp(r'\r?\n')))
      if (line.trim().isNotEmpty) line.trim(),
  ];

  String _buildVisualContent() {
    if (_visualRaw) return _content.text;
    final out = <String, Object?>{};
    final prepend = _lines(_prependRules);
    final append = _lines(_appendRules);
    final delRules = _lines(_deleteRules);
    final delProxies = _lines(_deleteProxies);
    final delGroups = _lines(_deleteGroups);
    final hostMap = <String, String>{};
    for (final line in _lines(_hosts)) {
      final sep = line.indexOf('=');
      final colon = line.indexOf(':');
      final i = sep > 0 ? sep : colon;
      if (i > 0) {
        final k = line.substring(0, i).trim();
        final v = line.substring(i + 1).trim();
        if (k.isNotEmpty && v.isNotEmpty) hostMap[k] = v;
      }
    }
    if (prepend.isNotEmpty) out['prependRules'] = prepend;
    if (append.isNotEmpty) out['appendRules'] = append;
    if (delRules.isNotEmpty) out['deleteRules'] = delRules;
    if (delProxies.isNotEmpty) out['deleteProxies'] = delProxies;
    if (delGroups.isNotEmpty) out['deleteGroups'] = delGroups;
    if (hostMap.isNotEmpty) out['hosts'] = hostMap;
    if (out.isEmpty) return '';
    return const JsonEncoder.withIndent('  ').convert(out);
  }

  @override
  Widget build(BuildContext context) {
    final existing = widget.existing;
    final isVisual = _kind == 'visual';
    return AlertDialog(
      title: Text(existing == null ? tr('新增覆写') : tr('编辑覆写')),
      content: SizedBox(
        width: 480,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('v3-override-name-field'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('名称')),
              ),
              const SizedBox(height: 8),
              Row(
                children: [
                  Text(tr('类型')),
                  const SizedBox(width: 12),
                  DropdownButton<String>(
                    value:
                        const ['yaml_merge', 'script', 'visual'].contains(_kind)
                        ? _kind
                        : 'yaml_merge',
                    onChanged: (v) => setState(() => _kind = v ?? 'yaml_merge'),
                    items: [
                      DropdownMenuItem(
                        value: 'yaml_merge',
                        child: Text(tr('YAML 合并')),
                      ),
                      DropdownMenuItem(value: 'script', child: Text(tr('脚本'))),
                      DropdownMenuItem(value: 'visual', child: Text(tr('可视化'))),
                    ],
                  ),
                  const SizedBox(width: 16),
                  Expanded(
                    child: TextField(
                      controller: _priority,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: tr('优先级')),
                    ),
                  ),
                ],
              ),
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                title: Text(tr('启用')),
                value: _enabled,
                onChanged: (v) => setState(() => _enabled = v),
              ),
              if (isVisual) ...[
                Align(
                  alignment: Alignment.centerRight,
                  child: TextButton(
                    onPressed: () {
                      if (!_visualRaw) {
                        final built = _buildVisualContent();
                        if (built.isNotEmpty) _content.text = built;
                      }
                      setState(() => _visualRaw = !_visualRaw);
                    },
                    child: Text(_visualRaw ? tr('切换可视化表单') : tr('编辑原始 JSON')),
                  ),
                ),
                if (!_visualRaw) ...[
                  if (existing != null)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 8),
                      child: Text(
                        tr('留空全部字段则保留原内容；填写任意字段将生成新的可视化覆写'),
                        style: Theme.of(context).textTheme.bodySmall,
                      ),
                    ),
                  TextField(
                    controller: _prependRules,
                    maxLines: 3,
                    decoration: InputDecoration(
                      labelText: tr('前置规则（每行一条）'),
                      hintText: 'DOMAIN-SUFFIX,example.com,DIRECT',
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _appendRules,
                    maxLines: 3,
                    decoration: InputDecoration(
                      labelText: tr('后置规则（插在 MATCH 之前，每行一条）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteRules,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除规则（精确匹配，每行一条）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteProxies,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除节点名称（每行一个）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _deleteGroups,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('删除策略组名称（每行一个）'),
                      alignLabelWithHint: true,
                    ),
                  ),
                  const SizedBox(height: 8),
                  TextField(
                    controller: _hosts,
                    maxLines: 2,
                    decoration: InputDecoration(
                      labelText: tr('自定义 Hosts（每行一条：域名=IP）'),
                      hintText: 'router.lan=192.168.1.1',
                      alignLabelWithHint: true,
                    ),
                  ),
                ] else
                  TextField(
                    key: const Key('v3-override-content-field'),
                    controller: _content,
                    maxLines: 8,
                    decoration: InputDecoration(
                      labelText: tr('可视化覆写 JSON'),
                      alignLabelWithHint: true,
                    ),
                  ),
              ] else
                TextField(
                  key: const Key('v3-override-content-field'),
                  controller: _content,
                  maxLines: 6,
                  decoration: InputDecoration(
                    labelText: existing == null
                        ? tr('覆写内容（YAML / 脚本）')
                        : tr('新内容（留空则保留原内容）'),
                    alignLabelWithHint: true,
                  ),
                ),
            ],
          ),
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: Text(tr('取消')),
        ),
        FilledButton(
          key: const Key('v3-override-save'),
          onPressed: () => Navigator.pop(
            context,
            V3OverrideDraft(
              name: _name.text.trim(),
              kind: _kind,
              content: isVisual ? _buildVisualContent() : _content.text,
              enabled: _enabled,
              priority: int.tryParse(_priority.text.trim()) ?? 0,
            ),
          ),
          child: Text(tr('保存')),
        ),
      ],
    );
  }
}

/// Standalone overrides management page opened from 工具箱 → 覆写.
class V3OverridesPage extends StatelessWidget {
  const V3OverridesPage(this.c, {super.key});
  final V3Controller c;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
    listenable: c,
    builder: (context, _) {
      final detail = c.selectedProfileDetail;
      final profile = detail?.profile;
      final overrides = detail?.overrides ?? const <V3Override>[];
      final canEdit = !c.busy && c.allows('override.upsert');
      final canDelete = !c.busy && c.allows('override.delete');

      Future<void> edit({String? profileId, V3Override? existing}) async {
        final draft = await showV3OverrideEditor(context, existing: existing);
        if (draft == null || draft.name.isEmpty) return;
        await c.upsertOverride(
          id: existing?.id,
          profileId: existing == null ? profileId : existing.profileId,
          name: draft.name,
          kind: draft.kind,
          content: existing != null && draft.content.isEmpty
              ? null
              : draft.content,
          enabled: draft.enabled,
          priority: draft.priority,
        );
      }

      return Scaffold(
        appBar: AppBar(
          title: Text(tr('覆写')),
          actions: [
            if (canEdit)
              TextButton.icon(
                onPressed: () => edit(profileId: null),
                icon: const Icon(Icons.public_rounded, size: 18),
                label: Text(tr('新增全局覆写')),
              ),
            if (canEdit && profile != null)
              IconButton(
                tooltip: tr('新增覆写'),
                icon: const Icon(Icons.add),
                onPressed: () => edit(profileId: profile.id),
              ),
          ],
        ),
        body: detail == null
            ? Center(child: Text(tr('请先在配置页选择或导入一个配置')))
            : ListView(
                padding: const EdgeInsets.all(16),
                children: [
                  Text(
                    tr('当前配置：{0}', [profile!.name]),
                    style: Theme.of(context).textTheme.titleSmall,
                  ),
                  const SizedBox(height: 12),
                  if (overrides.isEmpty)
                    Center(
                      child: Padding(
                        padding: const EdgeInsets.symmetric(vertical: 48),
                        child: Text(tr('还没有覆写，点右上角添加 YAML 合并、JS 脚本或可视化覆写')),
                      ),
                    )
                  else
                    for (final o in overrides)
                      Card(
                        margin: const EdgeInsets.only(bottom: 8),
                        child: ListTile(
                          title: Text(o.name),
                          subtitle: Text(
                            '${o.kind} · ${o.scope == 'global' ? tr('全局') : tr('当前配置')} · #${o.priority}',
                          ),
                          trailing: Row(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Switch(
                                value: o.enabled,
                                onChanged: canEdit
                                    ? (v) => c.upsertOverride(
                                        id: o.id,
                                        profileId: o.profileId,
                                        name: o.name,
                                        kind: o.kind,
                                        enabled: v,
                                        priority: o.priority,
                                      )
                                    : null,
                              ),
                              IconButton(
                                tooltip: tr('编辑'),
                                icon: const Icon(Icons.edit_outlined),
                                onPressed: canEdit
                                    ? () => edit(
                                        profileId: o.profileId,
                                        existing: o,
                                      )
                                    : null,
                              ),
                              IconButton(
                                tooltip: tr('删除'),
                                icon: const Icon(Icons.delete_outline),
                                onPressed: canDelete
                                    ? () => c.deleteOverride(o.id)
                                    : null,
                              ),
                            ],
                          ),
                        ),
                      ),
                ],
              ),
      );
    },
  );
}
