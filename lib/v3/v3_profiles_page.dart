// The profiles page, as 1.0.x drew it: the node library, the own nodes,
// then the subscriptions and files, with the import button and its menu in
// the bottom right. The selected profile's rule source, overrides and nodes
// sit beside the list on wide screens, below it on phones. Long-press a
// node outside the library and drop it on the library to add it.

import 'dart:convert' show JsonEncoder, utf8;
import 'dart:io' show Directory, Platform;
import 'dart:typed_data' show Uint8List;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/services.dart' show Clipboard, ClipboardData;
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/adaptive.dart' show LayoutSwitchFade, twoColumns;
import '../ui/common.dart' show Tag, copyText, fmtBytes, fmtTime, snack;
import '../ui/theme.dart';
import '../ui/widgets.dart' show IconBadge, Panel;
import 'v3_chain_dns_preview.dart';
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_errors.dart';
import 'v3_home_model.dart';
import 'v3_incoming_import.dart';
import 'v3_rules_page.dart';
import 'v3_composition_page.dart';
import 'v3_node_builder_page.dart';
import 'v3_node_detail_page.dart';
import 'v3_node_qr.dart';
import 'v3_ovpn_bundle.dart';
import 'v3_patch_review.dart';
import 'v3_qr_image_decoder.dart';
import 'v3_qr_scan_page.dart';
import 'v3_subscription_import.dart';

class V3ProfilesPage extends StatefulWidget {
  const V3ProfilesPage(
    this.c, {
    super.key,
    this.scanSupported,
    this.onScanQr,
    this.onPickDirectory,
    this.onPickAndroidFolder,
    this.onPickQrImage,
  });

  final V3Controller c;
  final bool? scanSupported;
  final Future<String?> Function(BuildContext)? onScanQr;
  final Future<String?> Function(BuildContext)? onPickDirectory;
  final Future<Map<String, String>?> Function(BuildContext)?
  onPickAndroidFolder;
  final Future<String?> Function(BuildContext)? onPickQrImage;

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

enum _Source { scan, qrImage, clipboard, url, links, file, folder, builder }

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
      case _Source.qrImage:
        await _fromQrImage();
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
    if (!c.editor.canCreateNodes) return;
    await Navigator.of(context)
        .push<bool>(MaterialPageRoute(builder: (_) => V3NodeBuilderPage(c)));
  }

  /// Opens a node's detail page (remote viewers and operators cannot).
  ValueChanged<V3Node>? get _openNode => c.editor.canEditNodes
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
    if (!c.editor.canEditNodes) {
      return (r.reviewNodeIds.length, const <V3Node>[]);
    }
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

  Future<void> _fromQrImage() async {
    if (widget.onPickQrImage != null) {
      final text = await widget.onPickQrImage!(context);
      if (text == null || !mounted) return;
      await _importText(text, fromQr: true);
      return;
    }
    final file = await FilePicker.pickFile(
      dialogTitle: tr('选择二维码图片'),
      type: FileType.image,
    );
    if (file == null || !mounted) return;
    final bytes = await readImportFile(file, 16 << 20);
    if (!mounted) return;
    if (bytes == null) {
      snack(context, tr('图片过大或无法读取'));
      return;
    }
    final text = await decodeQrFromImageBytes(
      bytes is Uint8List ? bytes : Uint8List.fromList(bytes),
    );
    if (!mounted) return;
    if (text == null || text.trim().isEmpty) {
      snack(context, tr('未在图片中识别到有效二维码'));
      return;
    }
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

  Future<void> _importText(String text, {required bool fromQr}) =>
      runV3ImportText(context, c, text, fromQr: fromQr, onAskLinks: _askLinks);

  Future<void> _askUrl() => importSubscription(context, c);

  Future<void> _askLinks(String initial) async {
    if (!_canImportLinks) return;
    final r = await showDialog<(String, bool)>(
      context: context,
      builder: (_) => _LinksDialog(initial: initial),
    );
    if (r == null || r.$1.trim().isEmpty || !mounted) return;
    await _importLinks(r.$1, pick: r.$2);
  }

  Future<void> _importLinks(String text, {required bool pick}) =>
      importV3OwnNodesWithFeedback(context, c, text, pick: pick);

  bool get _canImportFolder =>
      _canImportLinks &&
      (widget.onPickDirectory != null ||
          widget.onPickAndroidFolder != null ||
          Platform.isWindows ||
          Platform.isMacOS ||
          Platform.isLinux ||
          Platform.isAndroid);

  bool get _canPickQrImage => !_canScan;

  /// A Clash YAML becomes a profile; a sing-box or Xray JSON, a WireGuard
  /// or AmneziaWG .conf, an OpenVPN .ovpn (single, multi-file with
  /// certificates/keys, or ZIP archive), QR image, or a list of share links
  /// become own nodes or subscriptions.
  Future<void> _importFile() async {
    final files = await FilePicker.pickFiles(
      dialogTitle: _canImportLinks
          ? tr('选择配置、节点或压缩包文件（支持多选）')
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
      final picked = <({String name, Uint8List bytes})>[];
      var total = 0;
      for (final f in files) {
        final bytes = await readImportFile(f, limit - total);
        if (!mounted) return;
        if (bytes == null) {
          snack(context, tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
          return;
        }
        total += bytes.length;
        picked.add((
          name: f.name,
          bytes: bytes is Uint8List ? bytes : Uint8List.fromList(bytes),
        ));
      }
      try {
        final report = buildImportBundleFromMemoryFiles(
          picked,
          maxTotalBytes: limit,
        );
        if (!mounted) return;
        await runV3ImportBundleReport(
          context,
          c,
          report,
          emptyMessage: tr('所选文件中未找到可导入的配置或二维码'),
          onAskLinks: _askLinks,
        );
      } on FormatException {
        if (mounted) snack(context, tr('ZIP 压缩包无效或超过大小限制'));
      }
      return;
    }

    final file = files.single;
    final bytes = await readImportFile(file, limit);
    if (!mounted) return;
    if (bytes == null) {
      snack(context, tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
      return;
    }
    if (isQrImageFileName(file.name)) {
      final decoded = await decodeQrFromImageBytes(
        bytes is Uint8List ? bytes : Uint8List.fromList(bytes),
      );
      if (!mounted) return;
      if (decoded == null || decoded.trim().isEmpty) {
        snack(context, tr('未在图片中识别到有效二维码'));
        return;
      }
      await _importText(decoded, fromQr: true);
      return;
    }
    final ext = file.name.toLowerCase().split('.').last;
    if (_canImportLinks && ext == 'zip') {
      try {
        final report = extractImportBundleFromZip(bytes, maxTotalBytes: limit);
        if (!mounted) return;
        await runV3ImportBundleReport(
          context,
          c,
          report,
          emptyMessage: tr('ZIP 压缩包中未找到可导入的配置文件'),
          onAskLinks: _askLinks,
        );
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
      await runV3ImportBundleReport(
        context,
        c,
        ImportBundleReport(
          items: [
            ImportBundleItem(
              kind: ImportBundleKind.ovpn,
              name: bundle.name,
              text: bundle.text,
              missing: bundle.missing,
            ),
          ],
        ),
        onAskLinks: _askLinks,
      );
      return;
    }
    if (_canImportLinks && _ownNodeFiles.contains(ext)) {
      final text = utf8.decode(bytes, allowMalformed: true);
      if (classifyV3ImportText(text.trim()) != V3TextGuess.yaml) {
        await _importLinks(text, pick: false);
        return;
      }
    }
    await c.importFile(bytes, name: file.name);
  }

  Future<void> _importFolder() async {
    if (!_canImportFolder) return;
    if (widget.onPickAndroidFolder != null ||
        (Platform.isAndroid && widget.onPickDirectory == null)) {
      Map<String, String>? files;
      try {
        files = widget.onPickAndroidFolder != null
            ? await widget.onPickAndroidFolder!(context)
            : await pickV3AndroidFolderFiles();
      } catch (_) {
        if (mounted) snack(context, tr('无法打开文件夹选择器'));
        return;
      }
      if (files == null || !mounted) return;
      final report = extractImportBundleFromTexts(files);
      await runV3ImportBundleReport(
        context,
        c,
        report,
        emptyMessage: tr('文件夹中未找到可导入的配置文件'),
        onAskLinks: _askLinks,
      );
      return;
    }
    String? dirPath;
    if (widget.onPickDirectory != null) {
      dirPath = await widget.onPickDirectory!(context);
    } else {
      final uri = await FilePicker.pickDirectory(dialogTitle: tr('选择配置文件夹'));
      if (uri != null && uri.isScheme('file')) {
        dirPath = uri.toFilePath();
      }
    }
    if (dirPath == null || dirPath.isEmpty || !mounted) return;
    final report = await loadImportBundleFromDirectory(Directory(dirPath));
    if (!mounted) return;
    await runV3ImportBundleReport(
      context,
      c,
      report,
      emptyMessage: tr('文件夹中未找到可导入的配置文件'),
      onAskLinks: _askLinks,
    );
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

  Future<void> _editProfile(V3Profile p) async {
    if (!c.allows('profile.update')) return;
    V3ProfileDetail? detail;
    if (c.selectedProfileDetail?.profile.id == p.id) {
      detail = c.selectedProfileDetail;
    } else {
      try {
        detail = await c.api.profileDetail(p.id);
      } on Object {
        detail = null;
      }
    }
    // Null when it is not known: from an older daemon, or on an error.
    String? url;
    if (p.kind == 'subscription' && c.supports('profile.source')) {
      try {
        url = await c.api.profileSource(p.id);
      } on Object {
        url = null;
      }
    }
    if (!mounted) return;
    final patch = await showDialog<Map<String, Object?>>(
      context: context,
      builder: (_) => _ProfileEditDialog(profile: p, detail: detail, url: url),
    );
    if (patch == null || patch.isEmpty || !mounted) return;
    final ok = await c.editor.updateProfile(p.id, patch);
    if (ok && mounted) snack(context, tr('已保存配置信息'));
  }

  Future<void> _copyNodeExport(
    V3Node n, {
    bool yaml = false,
    bool qr = false,
  }) async {
    if (!c.editor.canExportNodes) return;
    try {
      final exported = await c.editor.exportNode(n.id);
      if (!mounted) return;
      if (qr && exported.link != null) {
        await showNodeQr(context, n.label, exported);
        return;
      }
      final text = yaml ? exported.yaml : (exported.link ?? '');
      if (text.trim().isEmpty) {
        snack(context, tr('这种节点没有通用的分享链接格式，可以复制 YAML'));
        return;
      }
      await Clipboard.setData(ClipboardData(text: text));
      if (!mounted) return;
      snack(context, yaml ? tr('已复制节点 YAML') : tr('已复制分享链接'));
    } on V3ApiException catch (e) {
      if (!mounted) return;
      snack(
        context,
        e.notExportable
            ? tr('这个节点只有 Xray 出站，没有 mihomo 参数，不能导出为分享链接或 YAML')
            : v3ErrorText(e.toString()),
      );
    }
  }

  Future<void> _deleteNode(V3Node n) async {
    if (!c.editor.canDeleteNodes) return;
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        title: Text(tr('删除节点？')),
        content: Text(tr('删除节点「{0}」，它在节点库和各个策略组里的引用也会删除。', [n.label])),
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
    if (ok != true || !mounted) return;
    if (await c.editor.deleteNode(n.id)) {
      if (mounted) snack(context, tr('已删除节点：{0}', [n.label]));
    } else if (mounted) {
      snack(
        context,
        c.lastErrorCode == 'ProfileInUse'
            ? tr('这个节点正被连接使用，或当前部署还没重新加载：先断开连接，或重新应用配置后再删除。')
            : (c.displayError ?? tr('删除失败')),
      );
    }
  }

  /// Previews migrating [p]'s relay groups to dialer-proxy chains and, on
  /// the user's word, saves the result as a new profile. [p] is not
  /// changed; the daemon keeps the new profile only once the engine's own
  /// check passes.
  Future<void> _migrateRelay(V3Profile p) async {
    final preview = await c.editor.previewRelayMigration(p.id);
    if (!mounted) return;
    if (preview == null) {
      snack(context, c.displayError ?? tr('无法预览 Relay 迁移'));
      return;
    }
    final name = TextEditingController(text: tr('{0}（Relay 迁移）', [p.name]));
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        key: const Key('v3-relay-migration-dialog'),
        title: Text(tr('迁移 Relay')),
        content: SizedBox(
          width: 460,
          child: SingleChildScrollView(
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(tr('原配置不会改动。迁移结果另存为新配置，通过内核校验后才保存。')),
                if (preview.migrated.isEmpty && preview.refused.isEmpty)
                  Padding(
                    padding: const EdgeInsets.only(top: 12),
                    child: Text(tr('这个配置的源文件中没有 relay 策略组。')),
                  ),
                for (final m in preview.migrated)
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    leading: const Icon(Icons.check_circle_outline, size: 18),
                    title: Text(m.group),
                    subtitle: Text(m.hops.join(' → ')),
                  ),
                for (final r in preview.refused)
                  ListTile(
                    dense: true,
                    contentPadding: EdgeInsets.zero,
                    leading: Icon(
                      Icons.error_outline,
                      size: 18,
                      color: Theme.of(context).colorScheme.error,
                    ),
                    title: Text(r.group),
                    subtitle: Text(_relayRefusal(r)),
                  ),
                if (preview.savable)
                  TextField(
                    key: const Key('v3-relay-migration-name'),
                    controller: name,
                    decoration: InputDecoration(labelText: tr('新配置名称')),
                  ),
              ],
            ),
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          if (preview.savable)
            FilledButton(
              key: const Key('v3-relay-migration-save'),
              onPressed: () => Navigator.pop(context, true),
              child: Text(tr('另存为新配置')),
            ),
        ],
      ),
    );
    final chosen = name.text.trim();
    name.dispose();
    if (ok != true || !mounted) return;
    final saved = await c.editor.saveRelayMigration(p.id, chosen);
    if (!mounted) return;
    snack(
      context,
      saved != null
          ? tr('已另存为新配置「{0}」', [saved.name])
          : (c.displayError ?? tr('Relay 迁移失败')),
    );
  }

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
    await c.editor.saveOverride(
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
          hint: tr('点一个节点就单独使用它；节点库里的节点用节点库的规则'),
          action: c.editor.canCreateNodes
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
                  activeId: _runsAlone(lib) ? lib!.soloNode : null,
                  canDrag: _canPick,
                  onTap: lib == null ? null : (n) => _runAlone(lib, n),
                  onDrag: (d) => setState(() => _dragging = d),
                  onAdd: _canPick ? (n) => _addToLibrary(n) : null,
                  onRemove: _canPick ? _removeFromLibrary : null,
                  onOpen: _openNode,
                  onCopyLink: c.editor.canExportNodes
                      ? (n) => _copyNodeExport(n)
                      : null,
                  onShowQr: c.editor.canExportNodes
                      ? (n) => _copyNodeExport(n, qr: true)
                      : null,
                  onCopyYaml: c.editor.canExportNodes
                      ? (n) => _copyNodeExport(n, yaml: true)
                      : null,
                  onDelete: c.editor.canDeleteNodes ? _deleteNode : null,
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
                    key: const Key('v3-own-node-rules'),
                    isExpanded: true,
                    underline: const SizedBox.shrink(),
                    value: c.settings.ownNodeRules,
                    onChanged: c.busy || !c.allows('settings.set')
                        ? null
                        : (v) => c.setOwnNodeRules(v!),
                    items: [
                      for (final (value, label) in [
                        ..._ruleTemplates(),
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
            onEdit: () => _editProfile(p),
            onInspect: () => c.selectProfile(p.id),
            onDelete: () => _delete(p),
            onRefresh: () => _refresh(p),
            onMigrateRelay: c.editor.canMigrateRelay
                ? () => _migrateRelay(p)
                : null,
            onOpen: _openNode,
            onCopyLink: c.editor.canExportNodes
                ? (n) => _copyNodeExport(n)
                : null,
            onShowQr: c.editor.canExportNodes
                ? (n) => _copyNodeExport(n, qr: true)
                : null,
            onCopyYaml: c.editor.canExportNodes
                ? (n) => _copyNodeExport(n, yaml: true)
                : null,
            onDeleteNode: c.editor.canDeleteNodes ? _deleteNode : null,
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
              qrImage: _canPickQrImage,
              links: _canImportLinks,
              folder: _canImportFolder,
              builder: c.editor.canCreateNodes,
            )
          : null,
    );
  }

  /// A tap in 自建节点: the node alone, on its own rules.
  VoidCallback? _runAlone(V3Profile lib, V3Node n) =>
      c.busy || !c.canActivateProfile(lib, soloNode: n.id)
      ? null
      : () => c.useProfile(lib.id, soloNode: n.id);

  bool _runsAlone(V3Profile? lib) =>
      lib != null && _current == lib.id && lib.soloNode != null;

  /// The library node in use while the whole library runs.
  String? _libraryNodeInUse(V3Profile? lib) =>
      lib == null || _current != lib.id || lib.soloNode != null
      ? null
      : c.policy?.nodeIds[c.chosenNode];

  String? get _current =>
      c.sessionSnapshot?.active?.profileId ?? c.selectedProfileId;

  /// The library, or before it exists an empty one with the rules it will
  /// start with.
  Widget _libraryCard(V3Profile? lib, V3ProfileDetail? d) {
    final m = Mimo.of(context);
    final whole = lib != null && _current == lib.id && !_runsAlone(lib);
    final picks = lib == null ? const <V3Node>[] : d?.nodes;
    final ownCount = picks?.where((n) => n.source == 'user').length;
    final subCount = picks == null ? null : picks.length - ownCount!;
    final rule = _ruleSourceLabel(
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
                      activeId: _libraryNodeInUse(lib),
                      canDrag: _canReorder,
                      onTap: (n) => c.canPickLibraryNode
                          ? () => c.pickLibraryNode(n)
                          : null,
                      onReorder: _canReorder ? c.reorderLibrary : null,
                      onDrag: (x) => setState(() => _dragging = x),
                      onRemove: _canPick ? _removeFromLibrary : null,
                      onOpen: _openNode,
                      onCopyLink: c.editor.canExportNodes
                          ? (n) => _copyNodeExport(n)
                          : null,
                      onShowQr: c.editor.canExportNodes
                          ? (n) => _copyNodeExport(n, qr: true)
                          : null,
                      onCopyYaml: c.editor.canExportNodes
                          ? (n) => _copyNodeExport(n, yaml: true)
                          : null,
                      onDelete: c.editor.canDeleteNodes ? _deleteNode : null,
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
                for (final w in preview.warnings)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(w, style: TextStyle(color: cs.error)),
                  ),
                if (preview.chainDns.isNotEmpty)
                  V3ChainDnsPreview(preview.chainDns),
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
                : (v) => c.editor.setRuleSource(detail.profile.id, v),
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
                      : () => c.editor.setBorrow(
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
                        : (v) => c.editor.saveOverride(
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
                        : () => c.editor.deleteOverride(o.id),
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
                trailing: c.remote && !c.editor.canEditNodes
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
                                : () => c.editor.updateNode(
                                    n.id,
                                    favorite: !n.favorite,
                                  ),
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
                                : () => c.editor.updateNode(
                                    n.id,
                                    hidden: !n.hidden,
                                  ),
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
    required this.onEdit,
    required this.onInspect,
    required this.onDelete,
    required this.onRefresh,
    required this.onOpen,
    this.onMigrateRelay,
    this.onCopyLink,
    this.onShowQr,
    this.onCopyYaml,
    this.onDeleteNode,
  });
  final V3Controller c;
  final V3Profile p;
  final List<V3Node>? nodes;
  final bool canPick;
  final ValueChanged<_Drag?> onDrag;
  final ValueChanged<V3Node> onAdd, onRemove;
  final VoidCallback onEdit, onInspect, onDelete, onRefresh;
  final VoidCallback? onMigrateRelay;
  final ValueChanged<V3Node>? onOpen,
      onCopyLink,
      onShowQr,
      onCopyYaml,
      onDeleteNode;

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
                Builder(
                  builder: (context) {
                    final canEdit = c.allows('profile.update');
                    final canRefresh = !local && c.allows('profile.refresh');
                    final canDelete = c.allows('profile.delete');
                    final items = <PopupMenuEntry<String>>[
                      if (canEdit)
                        PopupMenuItem(
                          key: Key('v3-profile-edit-${p.id}'),
                          value: 'edit',
                          child: ListTile(
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            leading: const Icon(Icons.edit_outlined, size: 18),
                            title: Text(tr('编辑信息')),
                          ),
                        ),
                      if (canRefresh)
                        PopupMenuItem(
                          value: 'refresh',
                          child: ListTile(
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            leading: const Icon(
                              Icons.refresh_rounded,
                              size: 18,
                            ),
                            title: Text(tr('立即更新')),
                          ),
                        ),
                      PopupMenuItem(
                        value: 'inspect',
                        child: ListTile(
                          dense: true,
                          contentPadding: EdgeInsets.zero,
                          leading: const Icon(Icons.tune_rounded, size: 18),
                          title: Text(tr('规则与覆写')),
                        ),
                      ),
                      if (onMigrateRelay != null)
                        PopupMenuItem(
                          key: Key('v3-profile-migrate-relay-${p.id}'),
                          value: 'migrate-relay',
                          child: ListTile(
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            leading: const Icon(Icons.link_rounded, size: 18),
                            title: Text(tr('迁移 Relay')),
                          ),
                        ),
                      if (canDelete) ...[
                        const PopupMenuDivider(),
                        PopupMenuItem(
                          value: 'delete',
                          child: ListTile(
                            dense: true,
                            contentPadding: EdgeInsets.zero,
                            leading: Icon(
                              Icons.delete_outline,
                              size: 18,
                              color: cs.error,
                            ),
                            title: Text(
                              tr('删除'),
                              style: TextStyle(color: cs.error),
                            ),
                          ),
                        ),
                      ],
                    ];
                    return PopupMenuButton<String>(
                      key: Key('v3-profile-menu-${p.id}'),
                      icon: Icon(Icons.more_vert_rounded, color: m.muted),
                      enabled: !c.busy,
                      onSelected: (v) {
                        switch (v) {
                          case 'edit':
                            onEdit();
                          case 'refresh':
                            onRefresh();
                          case 'inspect':
                            onInspect();
                          case 'migrate-relay':
                            onMigrateRelay!();
                          case 'delete':
                            onDelete();
                        }
                      },
                      itemBuilder: (_) => items,
                    );
                  },
                ),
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
                    onCopyLink: onCopyLink,
                    onShowQr: onShowQr,
                    onCopyYaml: onCopyYaml,
                    onDelete: onDeleteNode,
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
    this.onCopyLink,
    this.onShowQr,
    this.onCopyYaml,
    this.onDelete,
  });
  final String list;
  final List<V3Node> nodes;

  /// Opens a node's detail page; null where this client cannot.
  final ValueChanged<V3Node>? onOpen;
  final ValueChanged<V3Node>? onCopyLink, onShowQr, onCopyYaml, onDelete;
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
    final canDeleteNode = onDelete != null && (n.source == 'user' || n.stale);
    final menu = <PopupMenuEntry<String>>[
      if (onOpen != null)
        PopupMenuItem(
          key: Key('v3-node-open-$list-${n.id}'),
          value: 'open',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.edit_outlined, size: 18),
            title: Text(tr('详情与编辑')),
          ),
        ),
      if (!star && list != 'lib' && !n.inLibrary && onAdd != null)
        PopupMenuItem(
          value: 'lib',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.star_outline_rounded, size: 18),
            title: Text(tr('加入节点库')),
          ),
        ),
      if (!star && n.inLibrary && onRemove != null)
        PopupMenuItem(
          value: 'unlib',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.star_rounded, size: 18),
            title: Text(tr('移出节点库')),
          ),
        ),
      if (onCopyLink != null)
        PopupMenuItem(
          value: 'copy_link',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.link_rounded, size: 18),
            title: Text(tr('复制分享链接')),
          ),
        ),
      if (onShowQr != null)
        PopupMenuItem(
          key: Key('v3-node-qr-${n.id}'),
          value: 'qr',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.qr_code_rounded, size: 18),
            title: Text(tr('显示二维码')),
          ),
        ),
      if (onCopyYaml != null)
        PopupMenuItem(
          value: 'copy_yaml',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: const Icon(Icons.code_rounded, size: 18),
            title: Text(tr('复制 YAML')),
          ),
        ),
      if (canDeleteNode) ...[
        if (onOpen != null ||
            onCopyLink != null ||
            (!star && (onAdd != null || onRemove != null)))
          const PopupMenuDivider(),
        PopupMenuItem(
          value: 'delete',
          child: ListTile(
            dense: true,
            contentPadding: EdgeInsets.zero,
            leading: Icon(Icons.delete_outline, size: 18, color: cs.error),
            title: Text(tr('删除'), style: TextStyle(color: cs.error)),
          ),
        ),
      ],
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
              ),
            if (menu.isNotEmpty)
              PopupMenuButton<String>(
                key: Key('v3-node-menu-$list-${n.id}'),
                icon: Icon(Icons.more_vert_rounded, color: m.muted, size: 20),
                onSelected: (v) {
                  switch (v) {
                    case 'open':
                      onOpen!(n);
                    case 'lib':
                      onAdd!(n);
                    case 'unlib':
                      onRemove!(n);
                    case 'copy_link':
                      onCopyLink!(n);
                    case 'qr':
                      onShowQr!(n);
                    case 'copy_yaml':
                      onCopyYaml!(n);
                    case 'delete':
                      onDelete!(n);
                  }
                },
                itemBuilder: (_) => menu,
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
    required this.qrImage,
    required this.links,
    required this.folder,
    required this.builder,
  });
  final bool open, busy;
  final VoidCallback onToggle;
  final ValueChanged<_Source> onPick;

  /// Camera / gallery QR code scanning (mobile only).
  final bool scan;

  /// Local QR code image decoding (desktop).
  final bool qrImage;

  /// Share links can be imported (the daemon offers it to this client).
  final bool links;

  /// Local folders can be selected directly on desktop and Android (SAF).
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
      if (widget.qrImage)
        (_Source.qrImage, Icons.qr_code_2_rounded, tr('二维码图片')),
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

class _ProfileEditDialog extends StatefulWidget {
  const _ProfileEditDialog({required this.profile, this.detail, this.url});

  final V3Profile profile;
  final V3ProfileDetail? detail;

  /// The address now, when known.
  final String? url;

  @override
  State<_ProfileEditDialog> createState() => _ProfileEditDialogState();
}

class _ProfileEditDialogState extends State<_ProfileEditDialog> {
  late final TextEditingController _name;
  late final _url = TextEditingController(text: widget.url);
  final _interval = TextEditingController();
  final _userAgent = TextEditingController();
  late bool _autoUpdate;
  late bool _useProxyUpdate;
  String? _primaryGroup;
  bool _clearUserAgent = false;
  String? _error;

  bool get _isSubscription => widget.profile.kind == 'subscription';

  @override
  void initState() {
    super.initState();
    final d = widget.detail;
    _name = TextEditingController(text: widget.profile.name);
    _autoUpdate = d?.autoUpdate ?? true;
    _useProxyUpdate = d?.useProxyUpdate ?? false;
    _primaryGroup = d?.primaryGroup ?? widget.profile.primaryGroup;
    final mins = d?.updateIntervalMin;
    if (mins != null && mins > 0) {
      _interval.text = '$mins';
    }
  }

  @override
  void dispose() {
    _name.dispose();
    _url.dispose();
    _interval.dispose();
    _userAgent.dispose();
    super.dispose();
  }

  void _submit() {
    final name = _name.text.trim();
    if (name.isEmpty) {
      setState(() => _error = tr('名称不能为空'));
      return;
    }
    final patch = <String, Object?>{};
    if (name != widget.profile.name) {
      patch['name'] = name;
    }
    if (_isSubscription) {
      final urlText = _url.text.trim();
      if (urlText.isNotEmpty) {
        final uri = Uri.tryParse(urlText);
        if (uri == null ||
            (uri.scheme != 'http' && uri.scheme != 'https') ||
            uri.host.isEmpty) {
          setState(() => _error = tr('请输入有效的 http(s) 订阅链接'));
          return;
        }
        if (urlText != widget.url) patch['url'] = urlText;
      }
      final prevAuto = widget.detail?.autoUpdate ?? true;
      if (_autoUpdate != prevAuto) {
        patch['autoUpdate'] = _autoUpdate;
      }
      final prevProxy = widget.detail?.useProxyUpdate ?? false;
      if (_useProxyUpdate != prevProxy) {
        patch['useProxyUpdate'] = _useProxyUpdate;
      }
      final interval = parseUpdateInterval(_interval.text);
      if (interval.error != null) {
        setState(() => _error = interval.error);
        return;
      }
      final parsedInterval = interval.minutes;
      if (parsedInterval != widget.detail?.updateIntervalMin) {
        patch['updateIntervalMin'] = parsedInterval == null
            ? null
            : '$parsedInterval';
      }
      final uaText = _userAgent.text.trim();
      if (_clearUserAgent) {
        patch['userAgent'] = null;
      } else if (uaText.isNotEmpty) {
        patch['userAgent'] = uaText;
      }
    }
    final prevPrimary =
        widget.detail?.primaryGroup ?? widget.profile.primaryGroup;
    if (_primaryGroup != prevPrimary) {
      patch['primaryGroup'] = _primaryGroup;
    }
    Navigator.pop(context, patch);
  }

  @override
  Widget build(BuildContext context) {
    final d = widget.detail;
    final cs = Theme.of(context).colorScheme;
    return AlertDialog(
      key: const Key('v3-profile-edit-dialog'),
      title: Text(_isSubscription ? tr('编辑订阅') : tr('编辑配置')),
      content: SizedBox(
        width: 440,
        child: SingleChildScrollView(
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              TextField(
                key: const Key('v3-profile-edit-name'),
                controller: _name,
                decoration: InputDecoration(labelText: tr('名称')),
              ),
              if (_isSubscription) ...[
                const SizedBox(height: 12),
                TextField(
                  key: const Key('v3-profile-edit-url'),
                  controller: _url,
                  decoration: InputDecoration(
                    labelText: widget.url == null
                        ? tr('订阅地址（留空保留原地址）')
                        : tr('订阅地址'),
                    suffixIcon: widget.url == null
                        ? null
                        : IconButton(
                            key: const Key('v3-profile-edit-url-copy'),
                            tooltip: tr('复制'),
                            icon: const Icon(Icons.copy_rounded),
                            onPressed: () => copyText(
                              context,
                              _url.text.trim(),
                              what: tr('订阅地址'),
                            ),
                          ),
                    hintText: d != null && d.urlOrigin.isNotEmpty
                        ? '${d.urlOrigin}/…'
                        : 'https://',
                  ),
                ),
                const SizedBox(height: 8),
                SubscriptionUpdateFields(
                  keyPrefix: 'v3-profile-edit',
                  autoUpdate: _autoUpdate,
                  onAutoUpdate: (v) => setState(() => _autoUpdate = v),
                  interval: _interval,
                  onInterval: () => setState(() => _error = null),
                  useProxy: _useProxyUpdate,
                  onUseProxy: (v) => setState(() => _useProxyUpdate = v),
                ),
                const SizedBox(height: 4),
                TextField(
                  key: const Key('v3-profile-edit-ua'),
                  controller: _userAgent,
                  enabled: !_clearUserAgent,
                  decoration: InputDecoration(
                    labelText: tr('自定义 User-Agent（可选）'),
                    hintText: d?.hasUserAgent == true
                        ? tr('已自定义；留空保持不变')
                        : 'clash.meta',
                  ),
                ),
                if (d?.hasUserAgent == true)
                  CheckboxListTile(
                    contentPadding: EdgeInsets.zero,
                    dense: true,
                    controlAffinity: ListTileControlAffinity.leading,
                    title: Text(tr('恢复默认 User-Agent')),
                    value: _clearUserAgent,
                    onChanged: (v) =>
                        setState(() => _clearUserAgent = v == true),
                  ),
              ],
              if (d != null &&
                  (d.selectorGroups.isNotEmpty || _primaryGroup != null)) ...[
                const SizedBox(height: 12),
                Builder(
                  builder: (context) {
                    final choices = <String>[...d.selectorGroups];
                    final missingSaved =
                        _primaryGroup != null &&
                        !choices.contains(_primaryGroup);
                    if (missingSaved) {
                      choices.insert(0, _primaryGroup!);
                    }
                    return DropdownButtonFormField<String?>(
                      key: const Key('v3-profile-edit-primary-group'),
                      initialValue: _primaryGroup,
                      isExpanded: true,
                      decoration: InputDecoration(
                        labelText: tr('首页控制组（仅手动选择组）'),
                      ),
                      items: [
                        DropdownMenuItem<String?>(
                          value: null,
                          child: Text(tr('未指定（不猜测）')),
                        ),
                        for (final g in choices)
                          DropdownMenuItem<String?>(
                            value: g,
                            child: Text(
                              missingSaved && g == _primaryGroup
                                  ? tr('{0}（当前已失效）', [g])
                                  : g,
                              overflow: TextOverflow.ellipsis,
                            ),
                          ),
                      ],
                      onChanged: (v) => setState(() => _primaryGroup = v),
                    );
                  },
                ),
              ],
              if (_error != null) ...[
                const SizedBox(height: 8),
                Text(
                  _error!,
                  style: TextStyle(color: cs.error, fontSize: 12.5),
                ),
              ],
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
          key: const Key('v3-profile-edit-save'),
          onPressed: _submit,
          child: Text(tr('保存')),
        ),
      ],
    );
  }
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
        await c.editor.saveOverride(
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
                                    ? (v) => c.editor.saveOverride(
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
                                    ? () => c.editor.deleteOverride(o.id)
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

/// Why a relay group has no exact dialer-proxy equivalent.
String _relayRefusal(V3RefusedRelay r) => switch (r.reason) {
  'dynamic-members' => tr('成员来自 Provider 或筛选（{0}），无法等价迁移', [r.member]),
  'shared-member-list' => tr('成员列表与其他策略组共用，无法单独迁移'),
  'empty' => tr('没有成员'),
  'group-member' => tr('成员「{0}」是策略组，只能迁移固定节点链', [r.member]),
  'builtin-member' => tr('成员「{0}」是内置策略，只能迁移固定节点链', [r.member]),
  'missing-member' => tr('成员「{0}」不存在', [r.member]),
  'repeated-hop' => tr('节点「{0}」在链中重复出现', [r.member]),
  'has-dialer-proxy' => tr('节点「{0}」已有 dialer-proxy', [r.member]),
  'name-conflict' => tr('名称「{0}」已被占用', [r.member]),
  _ => r.reason,
};
