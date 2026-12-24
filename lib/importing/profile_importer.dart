import 'dart:convert' show utf8;
import 'dart:io' show Directory, Platform;
import 'dart:typed_data' show Uint8List;

import 'package:file_picker/file_picker.dart';
import 'package:flutter/services.dart' show Clipboard;
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../nodes/node_builder_page.dart';
import '../session/controller.dart';
import '../ui/common.dart' show fmtBytes, snack;
import 'incoming_import.dart';
import 'ovpn_bundle.dart';
import 'qr_image_decoder.dart';
import 'qr_scan_page.dart';
import 'subscription_import.dart';

/// Where an import comes from, in the order of the import menu.
enum ImportSource {
  scan,
  qrImage,
  clipboard,
  url,
  links,
  file,
  folder,
  builder,
}

/// How the platform lets the user pick things; tests replace them. Null uses
/// the platform's own.
typedef ImportPickers = ({
  Future<String?> Function(BuildContext)? scanQr,
  Future<String?> Function(BuildContext)? qrImage,
  Future<String?> Function(BuildContext)? directory,
  Future<Map<String, String>?> Function(BuildContext)? androidFolder,
});

/// Brings profiles and own nodes in from every [ImportSource]. A Clash YAML
/// becomes a profile; a sing-box or Xray JSON, a WireGuard or AmneziaWG
/// .conf, an OpenVPN .ovpn with its certificates, a QR code or a list of
/// share links become own nodes or a subscription.
class ProfileImporter {
  const ProfileImporter(this._context, this._c, this._pick, {this.canScan});

  /// The page's, which the messages and dialogs show on.
  final BuildContext _context;
  final AppController _c;
  final ImportPickers _pick;

  /// Whether there is a camera to scan with; null asks the platform.
  final bool? canScan;

  // What the daemon lists is what this client may do: the role's operations
  // for a remote, everything a local daemon of this version has.
  bool get _canImportNodes => _c.supports('library.import');

  /// What the menu offers here.
  Set<ImportSource> get sources {
    final scan = canScan ?? Platform.isAndroid;
    return {
      if (scan) ImportSource.scan else ImportSource.qrImage,
      ImportSource.clipboard,
      ImportSource.url,
      if (_canImportNodes) ImportSource.links,
      ImportSource.file,
      if (_canImportNodes) ImportSource.folder,
      if (_c.editor.canCreateNodes) ImportSource.builder,
    };
  }

  Future<void> run(ImportSource source) => switch (source) {
    ImportSource.scan => _scan(),
    ImportSource.qrImage => _qrImage(),
    ImportSource.clipboard => _clipboard(),
    ImportSource.url => importSubscription(_context, _c),
    ImportSource.links => _askLinks(''),
    ImportSource.file => _file(),
    ImportSource.folder => _folder(),
    ImportSource.builder => openBuilder(),
  };

  Future<void> openBuilder() =>
      Navigator.of(_context)
          .push<bool>(MaterialPageRoute(builder: (_) => NodeBuilderPage(_c)));

  void _say(String text) {
    if (_context.mounted) snack(_context, text);
  }

  Future<void> _scan() async {
    final String? text;
    try {
      text = await (_pick.scanQr?.call(_context) ?? scanQrCode());
    } catch (_) {
      return _say(tr('无法打开扫码器'));
    }
    if (text != null) await _text(text, fromQr: true);
  }

  Future<void> _qrImage() async {
    if (_pick.qrImage case final pick?) {
      final text = await pick(_context);
      if (text != null) await _text(text, fromQr: true);
      return;
    }
    final file = await FilePicker.pickFile(
      dialogTitle: tr('选择二维码图片'),
      type: FileType.image,
    );
    if (file == null) return;
    final bytes = await readImportFile(file, 16 << 20);
    if (bytes == null) return _say(tr('图片过大或无法读取'));
    await _qrBytes(bytes);
  }

  Future<void> _qrBytes(Uint8List bytes) async {
    final text = await decodeQrFromImageBytes(bytes);
    if (text == null || text.trim().isEmpty) {
      return _say(tr('未在图片中识别到有效二维码'));
    }
    await _text(text, fromQr: true);
  }

  Future<void> _clipboard() async {
    final data = await Clipboard.getData(Clipboard.kTextPlain);
    await _text(data?.text ?? '', fromQr: false);
  }

  /// Whatever [text] holds; a lone http(s) address that could be either a
  /// subscription or an HTTP proxy is put to the user first.
  Future<void> _text(String text, {required bool fromQr}) async {
    if (!_context.mounted) return;
    await runImportText(
      _context,
      _c,
      text,
      fromQr: fromQr,
      onAskLinks: _askLinks,
    );
  }

  Future<void> _askLinks(String initial) async {
    if (!_canImportNodes || !_context.mounted) return;
    final answer = await showDialog<(String, bool)>(
      context: _context,
      builder: (_) => _LinksDialog(
        initial: initial,
        previews: _c.supports('library.preview'),
      ),
    );
    if (answer == null || answer.$1.trim().isEmpty) return;
    await _nodes(answer.$1, pick: answer.$2);
  }

  Future<void> _nodes(String text, {required bool pick}) async {
    if (!_context.mounted) return;
    await importOwnNodesWithFeedback(_context, _c, text, pick: pick);
  }

  Future<void> _bundle(ImportBundleReport report, {String? empty}) async {
    if (!_context.mounted) return;
    await runImportBundleReport(
      _context,
      _c,
      report,
      emptyMessage: empty,
      onAskLinks: _askLinks,
    );
  }

  /// Unpacks with [read] and imports what it found.
  Future<void> _archive(
    ImportBundleReport Function() read, {
    required String empty,
  }) async {
    final ImportBundleReport report;
    try {
      report = read();
    } on FormatException {
      return _say(tr('ZIP 压缩包无效或超过大小限制'));
    }
    await _bundle(report, empty: empty);
  }

  Future<void> _file() async {
    final files = await FilePicker.pickFiles(
      dialogTitle: _canImportNodes
          ? tr('选择配置、节点或压缩包文件（支持多选）')
          : tr('选择 Clash YAML 文件'),
    );
    if (files.isEmpty) return;
    if (files.length > 1 && !_canImportNodes) {
      return _say(tr('请选择单个 Clash YAML 文件'));
    }
    final max = _c.hello?.maxSourceBytes ?? 0;
    final limit = max > 0 ? max : 32 << 20;
    final read = <({String name, Uint8List bytes})>[];
    var left = limit;
    for (final file in files) {
      final bytes = await readImportFile(file, left);
      if (bytes == null) {
        return _say(tr('文件超过 {0} 或大小未知，无法导入', [fmtBytes(limit)]));
      }
      left -= bytes.length;
      read.add((name: file.name, bytes: bytes));
    }
    if (files.length > 1) {
      return _archive(
        () => buildImportBundleFromMemoryFiles(read, maxTotalBytes: limit),
        empty: tr('所选文件中未找到可导入的配置或二维码'),
      );
    }
    await _single(
      read.single.name,
      read.single.bytes,
      files.single.path,
      limit,
    );
  }

  Future<void> _single(
    String name,
    Uint8List bytes,
    String? path,
    int limit,
  ) async {
    if (isQrImageFileName(name)) return _qrBytes(bytes);
    if (_canImportNodes) {
      final text = utf8.decode(bytes, allowMalformed: true);
      switch (name.toLowerCase().split('.').last) {
        case 'zip':
          return _archive(
            () => extractImportBundleFromZip(bytes, maxTotalBytes: limit),
            empty: tr('ZIP 压缩包中未找到可导入的配置文件'),
          );
        case 'ovpn':
          final bundle = path != null && path.isNotEmpty
              ? await loadOvpnWithSiblings(path, text)
              : inlineOvpnBundle(text, const {}, name: name);
          return _bundle(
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
          );
        case 'json' || 'conf' || 'txt'
            when classifyImportText(text.trim()) != TextGuess.yaml:
          return _nodes(text, pick: false);
      }
    }
    await _c.importFile(bytes, name: name);
  }

  Future<void> _folder() async {
    final ImportBundleReport report;
    if (_pick.androidFolder != null ||
        (Platform.isAndroid && _pick.directory == null)) {
      final Map<String, String>? files;
      try {
        files =
            await (_pick.androidFolder?.call(_context) ??
                pickAndroidFolderFiles());
      } catch (_) {
        return _say(tr('无法打开文件夹选择器'));
      }
      if (files == null) return;
      report = extractImportBundleFromTexts(files);
    } else {
      final path = await (_pick.directory?.call(_context) ?? _pickDirectory());
      if (path == null || path.isEmpty) return;
      report = await loadImportBundleFromDirectory(Directory(path));
    }
    await _bundle(report, empty: tr('文件夹中未找到可导入的配置文件'));
  }

  static Future<String?> _pickDirectory() async {
    final uri = await FilePicker.pickDirectory(dialogTitle: tr('选择配置文件夹'));
    return uri != null && uri.isScheme('file') ? uri.toFilePath() : null;
  }
}

/// The bytes of a file to import, or null with nothing read when it is
/// past [limit] or its length is unknown.
Future<Uint8List?> readImportFile(PlatformFile file, int limit) async {
  final length = await file.length();
  if (length == null || length > limit) return null;
  final bytes = await file.readAsBytes();
  return bytes.length > limit ? null : bytes;
}

/// Share links, one per line. The preview that follows asks where they go;
/// a daemon without one is told here: 仅导入 keeps them as own nodes only,
/// 导入并加入节点库 also adds them to the library.
class _LinksDialog extends StatefulWidget {
  const _LinksDialog({required this.initial, required this.previews});
  final String initial;
  final bool previews;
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
    key: const Key('import-links-dialog'),
    title: Text(tr('粘贴分享链接/文本')),
    content: SizedBox(
      width: 480,
      child: TextField(
        key: const Key('import-links-field'),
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
      if (widget.previews)
        FilledButton(
          key: const Key('import-links-next'),
          onPressed: () => Navigator.pop(context, (_text.text, false)),
          child: Text(tr('下一步')),
        )
      else ...[
        OutlinedButton(
          key: const Key('import-links-only'),
          onPressed: () => Navigator.pop(context, (_text.text, false)),
          child: Text(tr('仅导入')),
        ),
        FilledButton(
          key: const Key('import-links-pick'),
          onPressed: () => Navigator.pop(context, (_text.text, true)),
          child: Text(tr('导入并加入节点库')),
        ),
      ],
    ],
  );
}
