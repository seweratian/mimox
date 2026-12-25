// Unified cross-platform import pipeline shared by the Profiles page,
// Windows native Drag & Drop (`WM_DROPFILES`), and Android system Share /
// Open With (`ACTION_SEND`, `ACTION_SEND_MULTIPLE`, `ACTION_VIEW`).

import 'dart:convert' show utf8;
import 'dart:io' show File, FileSystemException;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../api/client.dart' show OwnImport;
import '../l10n/l10n.dart';
import '../nodes/node_detail_page.dart';
import '../session/controller.dart';
import '../session/exit_batch.dart';
import '../session/remote_devices.dart';
import '../ui/common.dart' show snack;
import 'deep_link.dart' show parseImportLink;
import 'import_preview.dart';
import 'ovpn_bundle.dart';
import 'qr_image_decoder.dart';
import 'subscription_import.dart';

/// Launches Android's native SAF folder picker (`ACTION_OPEN_DOCUMENT_TREE`)
/// over `mimox/app` and returns `relativePath -> UTF-8 text` for supported
/// config/certificate files, or null when cancelled.
Future<Map<String, String>?> pickAndroidFolderFiles() async {
  const channel = MethodChannel('mimox/app');
  final raw = await channel.invokeMapMethod<Object?, Object?>(
    'pickFolderFiles',
  );
  if (raw == null) return null;
  final out = <String, String>{};
  for (final entry in raw.entries) {
    final k = entry.key;
    final v = entry.value;
    if (k is String && v is String) out[k] = v;
  }
  return out;
}

/// An incoming import delivered by the OS shell (Windows Drag & Drop or
/// Android Share / Open With).
sealed class IncomingImport {
  const IncomingImport();
}

final class IncomingText extends IncomingImport {
  const IncomingText(this.text, {this.fromQr = false});
  final String text;
  final bool fromQr;
}

final class IncomingQrError extends IncomingImport {
  const IncomingQrError();
}

final class IncomingPaths extends IncomingImport {
  const IncomingPaths(this.paths);
  final List<String> paths;
}

final class IncomingFiles extends IncomingImport {
  const IncomingFiles(this.files);
  final List<({String name, Uint8List bytes})> files;
}

/// Parses a structured payload sent over `MethodChannel('mimox/app')`
/// (`incomingImport` / `takePendingImport`).
IncomingImport? parseIncomingImport(Object? raw) {
  if (raw is! Map) return null;
  final kind = raw['kind'];
  switch (kind) {
    case 'text':
      final text = raw['text'];
      if (text is String && text.trim().isNotEmpty) {
        return IncomingText(text);
      }
      return null;
    case 'qrText':
      final text = raw['text'];
      if (text is String && text.trim().isNotEmpty) {
        return IncomingText(text, fromQr: true);
      }
      return const IncomingQrError();
    case 'qrError':
      return const IncomingQrError();
    case 'paths':
      final list = raw['paths'];
      if (list is! List) return null;
      final paths = [
        for (final p in list)
          if (p is String && p.trim().isNotEmpty) p,
      ];
      return paths.isEmpty ? null : IncomingPaths(paths);
    case 'files':
      final list = raw['files'];
      if (list is! List) return null;
      final files = <({String name, Uint8List bytes})>[];
      for (final item in list) {
        if (item is! Map) continue;
        final name = item['name'];
        final bytes = item['bytes'];
        if (name is String && bytes is Uint8List && bytes.isNotEmpty) {
          files.add((name: name, bytes: bytes));
        }
      }
      return files.isEmpty ? null : IncomingFiles(files);
    default:
      return null;
  }
}

/// Classification of raw pasted, scanned, or shared text without network I/O.
enum TextGuess { yaml, subscription, ambiguousHttp, links, unknown }

/// What pasted/scanned/shared text is: a Clash config, a subscription URL,
/// share links/single-node configs, or a lone http(s) URL that may be either.
TextGuess classifyImportText(String text) {
  if (text.isEmpty) return TextGuess.unknown;
  if (looksLikeClashYaml(text)) return TextGuess.yaml;
  final lines = [
    for (final l in text.split('\n'))
      if (l.trim().isNotEmpty && !l.trim().startsWith('#')) l.trim(),
  ];
  if (lines.length == 1 &&
      RegExp(r'^https?://', caseSensitive: false).hasMatch(lines.first)) {
    return _httpIntent(lines.first);
  }
  if (lines.any((l) => l.contains('://'))) return TextGuess.links;
  if (text.startsWith('{') ||
      text.contains('[Interface]') ||
      RegExp(r'^remote\s', multiLine: true).hasMatch(text)) {
    return TextGuess.links;
  }
  if (RegExp(r'^[A-Za-z0-9+/=_-]{16,}$').hasMatch(text)) {
    return TextGuess.links;
  }
  return TextGuess.unknown;
}

TextGuess _httpIntent(String line) {
  final hasFragment = line.contains('#');
  final rest = line.substring(line.indexOf('://') + 3).split('#').first;
  final authorityEnd = rest.indexOf(RegExp(r'[/?]'));
  final authority = authorityEnd < 0 ? rest : rest.substring(0, authorityEnd);
  final tail = authorityEnd < 0 ? '' : rest.substring(authorityEnd);
  final hasPathOrQuery = tail.isNotEmpty && tail != '/';
  if (hasFragment && !hasPathOrQuery) return TextGuess.links;
  if (authority.contains('@') || !hasPathOrQuery) {
    return TextGuess.ambiguousHttp;
  }
  return TextGuess.subscription;
}

/// Previews own-node text, imports it where the user says and presents what
/// the preview did not (with quick jump to the node detail editor when a
/// single node needs credentials or completion). [pick] is the target where
/// the daemon cannot preview.
Future<void> importOwnNodesWithFeedback(
  BuildContext context,
  AppController controller,
  String text, {
  bool pick = false,
}) async {
  final plan = await askNodeImport(context, controller, [
    (file: null, text: text),
  ], pick: pick);
  if (plan == null) return;
  final target = plan.target;
  final r = await controller.importLinks(plan.texts, target);
  if (r == null || !context.mounted) return;
  final count = r.nodeIds.length;
  final msg = target.pick
      ? tr('已导入 {0} 个节点并加入节点库', [count])
      : target.groups.isEmpty
      ? tr('已导入 {0} 个节点', [count])
      : tr('已导入 {0} 个节点并加入「{1}」', [count, target.groups.join('、')]);
  final notes = [
    for (final w in r.warnings)
      if (!plan.failed.contains(w)) w,
  ];
  if (notes.isEmpty) {
    probeImportedNodes(
      context,
      controller,
      r.libraryId,
      r.nodeIds,
      message: msg,
    );
    return;
  }
  final edit = await showDialog<bool>(
    context: context,
    builder: (context) => AlertDialog(
      key: const Key('import-warnings'),
      scrollable: true,
      title: Text(msg),
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(tr('导入时有 {0} 条提示：', [notes.length])),
          const SizedBox(height: 8),
          for (final w in notes)
            Padding(
              padding: const EdgeInsets.only(bottom: 4),
              child: Text('• $w'),
            ),
        ],
      ),
      actions: [
        if (controller.editor.canEditNodes && r.nodeIds.length == 1)
          TextButton(
            key: const Key('import-warnings-edit'),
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
  if (!context.mounted) return;
  probeImportedNodes(context, controller, r.libraryId, r.nodeIds);
  if (edit == true) {
    await Navigator.of(context).push<bool>(
      MaterialPageRoute(
        builder: (_) => NodeDetailPage(controller, r.nodeIds.single),
      ),
    );
  }
}

/// Imports a classified text payload (from clipboard, QR scan, QR image, or
/// Android Share).
Future<void> runImportText(
  BuildContext context,
  AppController controller,
  String text, {
  required bool fromQr,
  bool fromShare = false,
  Future<void> Function(String initial)? onAskLinks,
  Future<void> Function(BuildContext context, RemoteDevice device)? onPair,
}) async {
  final trimmed = text.trim();
  if (onPair != null) {
    final remote = parseRemoteLink(trimmed);
    if (remote != null) {
      await onPair(context, remote);
      return;
    }
  }
  final deep = parseImportLink(trimmed);
  if (deep != null) {
    await importSubscription(
      context,
      controller,
      url: deep.url,
      name: deep.name,
    );
    return;
  }
  final canImportLinks = controller.supports('library.import');
  switch (classifyImportText(trimmed)) {
    case TextGuess.yaml:
      await controller.importFile(
        utf8.encode(text),
        name: fromQr
            ? tr('二维码')
            : fromShare
            ? tr('系统分享')
            : tr('剪贴板'),
      );
    case TextGuess.subscription:
      await importSubscription(context, controller, url: trimmed);
    case TextGuess.links:
      if (!canImportLinks) {
        if (context.mounted) snack(context, tr('当前目标不支持导入节点链接'));
        return;
      }
      if (onAskLinks != null && !controller.supports('library.preview')) {
        await onAskLinks(trimmed);
      } else {
        await importOwnNodesWithFeedback(context, controller, trimmed);
      }
    case TextGuess.ambiguousHttp:
      final asNode = await showDialog<bool>(
        context: context,
        builder: (context) => AlertDialog(
          key: const Key('import-http-choice'),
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
            if (canImportLinks)
              TextButton(
                key: const Key('import-as-node'),
                onPressed: () => Navigator.pop(context, true),
                child: Text(tr('作为 HTTP 代理节点')),
              ),
            FilledButton(
              key: const Key('import-as-subscription'),
              onPressed: () => Navigator.pop(context, false),
              child: Text(tr('作为订阅导入')),
            ),
          ],
        ),
      );
      if (asNode == null || !context.mounted) return;
      if (asNode) {
        await importOwnNodesWithFeedback(context, controller, trimmed);
      } else {
        await importSubscription(context, controller, url: trimmed);
      }
    case TextGuess.unknown:
      snack(
        context,
        fromQr
            ? tr('无法识别二维码里的内容')
            : fromShare
            ? tr('无法识别分享的内容')
            : (trimmed.isEmpty ? tr('剪贴板里没有文本') : tr('无法识别剪贴板里的内容')),
      );
  }
}

/// Converts a list of in-memory files (e.g. from Android Share / Open With or
/// multi-file picker) into an [ImportBundleReport].
ImportBundleReport buildImportBundleFromMemoryFiles(
  List<({String name, Uint8List bytes})> files, {
  int maxTotalBytes = 16 << 20,
}) {
  final items = <ImportBundleItem>[];
  final imageFiles = <(String, List<int>)>[];
  final texts = <String, String>{};
  for (final f in files) {
    final lower = f.name.toLowerCase();
    if (isQrImageFileName(lower)) {
      imageFiles.add((f.name, f.bytes));
      continue;
    }
    if (lower.endsWith('.zip')) {
      final zipReport = extractImportBundleFromZip(
        f.bytes,
        maxTotalBytes: maxTotalBytes,
      );
      items.addAll(zipReport.items);
      continue;
    }
    var key = f.name;
    var suffix = 2;
    while (texts.containsKey(key)) {
      key = '${suffix++}_${f.name}';
    }
    texts[key] = utf8.decode(f.bytes, allowMalformed: true);
  }
  if (texts.isNotEmpty) {
    final textReport = extractImportBundleFromTexts(texts);
    items.addAll(textReport.items);
  }
  return ImportBundleReport(items: items, imageFiles: imageFiles);
}

/// Executes an [ImportBundleReport] against [controller], importing all ready
/// YAML profiles and own-node/OpenVPN bundles and decoding any QR images.
Future<void> runImportBundleReport(
  BuildContext context,
  AppController controller,
  ImportBundleReport report, {
  String? emptyMessage,
  Future<void> Function(String initial)? onAskLinks,
  Future<void> Function(BuildContext context, RemoteDevice device)? onPair,
  Future<String?> Function(Uint8List bytes)? qrDecoder,
}) async {
  final decodeQr = qrDecoder ?? decodeQrFromImageBytes;
  final canImportLinks = controller.supports('library.import');
  final ready = report.readyItems;
  final missingFiles = report.missingFiles;

  // Handle QR images first if no config items are present, or after configs.
  final qrPayloads = <String>[];
  var qrAttempts = 0;
  for (final path in report.imagePaths) {
    qrAttempts++;
    final bytes = await File(path).readAsBytes();
    final decoded = await decodeQr(bytes);
    if (decoded != null && decoded.trim().isNotEmpty) {
      qrPayloads.add(decoded.trim());
    }
  }
  for (final (_, bytes) in report.imageFiles) {
    qrAttempts++;
    final decoded = await decodeQr(
      bytes is Uint8List ? bytes : Uint8List.fromList(bytes),
    );
    if (decoded != null && decoded.trim().isNotEmpty) {
      qrPayloads.add(decoded.trim());
    }
  }

  if (!context.mounted) return;

  if (ready.isEmpty && qrPayloads.isEmpty) {
    if (missingFiles.isNotEmpty) {
      snack(
        context,
        tr('OpenVPN 缺少关联文件：{0}（请同时选择这些文件、导入整个文件夹或压缩为 ZIP 导入）', [
          missingFiles.join('、'),
        ]),
      );
      return;
    }
    if (qrAttempts > 0) {
      snack(context, tr('未在图片中识别到有效二维码'));
      return;
    }
    snack(context, emptyMessage ?? tr('未找到可导入的配置文件'));
    return;
  }

  // Single QR image with no other files -> go straight through interactive QR flow.
  if (ready.isEmpty && qrPayloads.length == 1) {
    await runImportText(
      context,
      controller,
      qrPayloads.single,
      fromQr: true,
      onAskLinks: onAskLinks,
      onPair: onPair,
    );
    return;
  }

  // Single ready own-node/OVPN item with no missing companions or extra files
  // -> preserve the detailed warnings dialog experience.
  if (ready.length == 1 &&
      ready.single.kind != ImportBundleKind.yaml &&
      missingFiles.isEmpty &&
      qrPayloads.isEmpty) {
    if (!canImportLinks) {
      snack(context, tr('当前目标不支持导入节点文件'));
      return;
    }
    await importOwnNodesWithFeedback(context, controller, ready.single.text);
    return;
  }

  var importedProfiles = 0;
  final nodeTexts = <NodeText>[];
  for (final item in ready) {
    if (!context.mounted) return;
    if (item.kind == ImportBundleKind.yaml) {
      await controller.importFile(utf8.encode(item.text), name: item.name);
      if (controller.displayError == null) importedProfiles++;
    } else if (canImportLinks) {
      nodeTexts.add((file: item.name, text: item.text));
    }
  }
  OwnImport? nodes;
  if (nodeTexts.isNotEmpty) {
    if (!context.mounted) return;
    final plan = await askNodeImport(context, controller, nodeTexts);
    if (plan != null) {
      nodes = await controller.importLinks(plan.texts, plan.target);
    }
  }

  for (final text in qrPayloads) {
    if (!context.mounted) return;
    await runImportText(
      context,
      controller,
      text,
      fromQr: true,
      onAskLinks: onAskLinks,
      onPair: onPair,
    );
  }

  if (!context.mounted) return;
  final importedNodes = nodes?.nodeIds.length ?? 0;
  if (importedNodes == 0 && importedProfiles == 0) return;

  final parts = <String>[
    if (importedProfiles > 0) tr('{0} 个配置', [importedProfiles]),
    if (importedNodes > 0) tr('{0} 个节点', [importedNodes]),
  ];
  final summary = tr('已导入 {0}', [parts.join('、')]);
  final message = missingFiles.isEmpty
      ? summary
      : tr('{0}；另有配置缺少关联文件：{1}', [summary, missingFiles.join('、')]);
  if (nodes == null) {
    snack(context, message);
  } else {
    probeImportedNodes(
      context,
      controller,
      nodes.libraryId,
      nodes.nodeIds,
      message: message,
    );
  }
}

/// Entry point for OS-delivered imports (Windows Drag & Drop, Android Share /
/// Open With).
Future<void> handleIncomingImport(
  BuildContext context,
  AppController controller,
  IncomingImport payload, {
  Future<void> Function(BuildContext context, RemoteDevice device)? onPair,
  Future<String?> Function(Uint8List bytes)? qrDecoder,
}) async {
  if (!controller.allows('profile.import')) {
    snack(context, tr('当前目标不支持导入配置'));
    return;
  }
  final max = controller.hello?.maxSourceBytes ?? 0;
  final limit = max > 0 ? max : 32 << 20;

  switch (payload) {
    case IncomingQrError():
      snack(context, tr('未在图片中识别到有效二维码'));
    case IncomingText(:final text, :final fromQr):
      await runImportText(
        context,
        controller,
        text,
        fromQr: fromQr,
        fromShare: !fromQr,
        onPair: onPair,
      );
    case IncomingPaths(:final paths):
      try {
        final report = await loadImportBundleFromPaths(
          paths,
          maxTotalBytes: limit,
        );
        if (!context.mounted) return;
        await runImportBundleReport(
          context,
          controller,
          report,
          emptyMessage: tr('拖入的文件中未找到可导入的配置或二维码'),
          onPair: onPair,
          qrDecoder: qrDecoder,
        );
      } on FormatException {
        if (context.mounted) snack(context, tr('ZIP 压缩包无效或超过大小限制'));
      } on FileSystemException {
        if (context.mounted) {
          snack(context, tr('文件无法读取，可能正被其他程序占用或没有权限'));
        }
      }
    case IncomingFiles(:final files):
      try {
        // Single non-zip, non-image file: if it's raw Clash YAML without the
        // standard extension (e.g. a shared temp file), also allow importing it.
        if (files.length == 1 &&
            !isQrImageFileName(files.single.name) &&
            !files.single.name.toLowerCase().endsWith('.zip')) {
          final report = buildImportBundleFromMemoryFiles(
            files,
            maxTotalBytes: limit,
          );
          if (!report.isEmpty) {
            await runImportBundleReport(
              context,
              controller,
              report,
              onPair: onPair,
              qrDecoder: qrDecoder,
            );
            return;
          }
          final text = utf8.decode(files.single.bytes, allowMalformed: true);
          await runImportText(
            context,
            controller,
            text,
            fromQr: false,
            fromShare: true,
            onPair: onPair,
          );
          return;
        }
        final report = buildImportBundleFromMemoryFiles(
          files,
          maxTotalBytes: limit,
        );
        if (!context.mounted) return;
        await runImportBundleReport(
          context,
          controller,
          report,
          emptyMessage: tr('分享的文件中未找到可导入的配置'),
          onPair: onPair,
          qrDecoder: qrDecoder,
        );
      } on FormatException {
        if (context.mounted) snack(context, tr('ZIP 压缩包无效或超过大小限制'));
      }
  }
}
