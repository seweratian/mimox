// Client-side bundle importer for multi-file, folder, ZIP, and drag-and-drop
// imports. Resolves external OpenVPN companion files (`ca`/`cert`/`key`/
// `tls-auth`/`tls-crypt`/`tls-crypt-v2`/`auth-user-pass <file>`) strictly from
// user-selected files into standard inline tags, while also recognizing
// WireGuard/AmneziaWG `.conf`, sing-box/Xray `.json`, share-link `.txt`, and
// Clash `.yaml`/`.yml` files in the same bundle — keeping mimoxd's
// zero-filesystem-read security boundary intact.

import 'dart:convert';
import 'dart:io';

import 'package:archive/archive.dart';

const _ovpnFileDirectives = {
  'ca',
  'cert',
  'key',
  'tls-auth',
  'tls-crypt',
  'tls-crypt-v2',
};

const _bundleTextExtensions = {
  'ovpn',
  'crt',
  'cer',
  'pem',
  'key',
  'txt',
  'auth',
  'conf',
  'json',
  'yaml',
  'yml',
};

const _qrImageExtensions = {'png', 'jpg', 'jpeg', 'webp', 'bmp', 'gif'};

final _ovpnOpenTag = RegExp(r'^<([a-zA-Z0-9_-]+)>$');
final _ovpnRemote = RegExp(
  r'^\s*remote\s+\S+',
  multiLine: true,
  caseSensitive: false,
);
final _ovpnHint = RegExp(
  r'^\s*(?:client\b|dev\s+(?:tun|tap)|proto\s+(?:udp|tcp)|<ca>|<connection>|cipher\s+|data-ciphers\s+|auth-user-pass\b|ca\s+|cert\s+|key\s+)',
  multiLine: true,
  caseSensitive: false,
);
final _clashYamlRe = RegExp(
  r'^(?:proxies|proxy-providers|proxy-groups)\s*:',
  multiLine: true,
);
final _wgSectionRe = RegExp(
  r'^\s*\[Interface\]\s*$',
  multiLine: true,
  caseSensitive: false,
);
final _base64BodyRe = RegExp(r'^[A-Za-z0-9+/=_-]{16,}$');

/// True when [text] looks like an OpenVPN client profile (inline or external).
bool looksLikeOvpn(String text) =>
    _ovpnRemote.hasMatch(text) && _ovpnHint.hasMatch(text);

/// True when [text] looks like a Clash YAML configuration.
bool looksLikeClashYaml(String text) => _clashYamlRe.hasMatch(text);

/// True when [name] has an image extension that may contain a QR code.
bool isQrImageFileName(String name) =>
    _qrImageExtensions.contains(_extensionOf(name));

/// Kind of importable configuration found inside a multi-file, folder, or ZIP
/// bundle.
enum ImportBundleKind { ovpn, ownNodes, yaml }

/// One resolved configuration item extracted from a bundle.
class ImportBundleItem {
  const ImportBundleItem({
    required this.kind,
    required this.name,
    required this.text,
    this.missing = const [],
  });

  final ImportBundleKind kind;
  final String name;
  final String text;
  final List<String> missing;

  bool get isReady => missing.isEmpty;
}

/// Aggregated result of extracting a multi-file, folder, ZIP, or drag-and-drop
/// batch.
class ImportBundleReport {
  const ImportBundleReport({
    this.items = const [],
    this.imagePaths = const [],
    this.imageFiles = const [],
  });

  final List<ImportBundleItem> items;

  /// Local filesystem paths of dropped QR images (desktop drag & drop).
  final List<String> imagePaths;

  /// In-memory QR image payloads (e.g. from file picker or Android share).
  final List<(String name, List<int> bytes)> imageFiles;

  List<ImportBundleItem> get readyItems => [
    for (final item in items)
      if (item.isReady) item,
  ];

  List<String> get missingFiles =>
      <String>{for (final item in items) ...item.missing}.toList();

  bool get isEmpty => items.isEmpty && imagePaths.isEmpty && imageFiles.isEmpty;
}

/// Result of resolving external companion files for one `.ovpn` document.
class OvpnBundleResult {
  const OvpnBundleResult({
    required this.name,
    required this.text,
    this.missing = const [],
  });

  final String name;
  final String text;
  final List<String> missing;
}

/// Tokenizes one OpenVPN directive line, supporting single/double quotes and
/// backslash escapes inside quotes (matching OpenVPN & Go `ovpnTokens`).
List<String> _ovpnTokens(String line) {
  final out = <String>[];
  final cur = StringBuffer();
  var quote = '';
  for (var i = 0; i < line.length; i++) {
    final c = line[i];
    if (quote.isNotEmpty) {
      if (c == '\\' && i + 1 < line.length) {
        cur.write(line[++i]);
      } else if (c == quote) {
        quote = '';
      } else {
        cur.write(c);
      }
      continue;
    }
    if (c == '"' || c == "'") {
      quote = c;
    } else if (c == ' ' || c == '\t') {
      if (cur.isNotEmpty) {
        out.add(cur.toString());
        cur.clear();
      }
    } else if (c == '#' || c == ';') {
      break;
    } else {
      cur.write(c);
    }
  }
  if (cur.isNotEmpty) out.add(cur.toString());
  return out;
}

/// Normalizes a relative companion reference inside a bundle, or returns null
/// when it attempts path traversal or uses an absolute/drive path.
String? _safeRelativePath(String raw) {
  var p = raw.trim().replaceAll('\\', '/');
  if (p.isEmpty || p == '[inline]') return null;
  if (p.startsWith('/') || RegExp(r'^[a-zA-Z]:').hasMatch(p)) return null;
  while (p.startsWith('./')) {
    p = p.substring(2);
  }
  final parts = <String>[];
  for (final seg in p.split('/')) {
    if (seg.isEmpty || seg == '.') continue;
    if (seg == '..') return null;
    parts.add(seg);
  }
  return parts.isEmpty ? null : parts.join('/');
}

String _baseName(String path) {
  final norm = path.replaceAll('\\', '/');
  final idx = norm.lastIndexOf('/');
  return idx < 0 ? norm : norm.substring(idx + 1);
}

String _dirName(String path) {
  final norm = path.replaceAll('\\', '/');
  final idx = norm.lastIndexOf('/');
  return idx < 0 ? '' : norm.substring(0, idx);
}

String _extensionOf(String path) {
  final base = _baseName(path).toLowerCase();
  final dot = base.lastIndexOf('.');
  return dot < 0 ? '' : base.substring(dot + 1);
}

/// Lists external companion filenames referenced by [ovpnText].
List<String> referencedOvpnFiles(String ovpnText) {
  final refs = <String>[];
  var activeTag = '';
  for (final raw in ovpnText.replaceAll('\r', '').split('\n')) {
    final line = raw.trim();
    if (activeTag.isNotEmpty) {
      if (line.toLowerCase() == '</$activeTag>') activeTag = '';
      continue;
    }
    if (line.isEmpty || line.startsWith('#') || line.startsWith(';')) continue;
    final tagMatch = _ovpnOpenTag.firstMatch(line);
    if (tagMatch != null) {
      final tag = tagMatch.group(1)!.toLowerCase();
      if (tag != 'connection') activeTag = tag;
      continue;
    }
    final tokens = _ovpnTokens(line);
    if (tokens.length < 2) continue;
    final dir = tokens[0].toLowerCase();
    if (_ovpnFileDirectives.contains(dir) || dir == 'auth-user-pass') {
      final target = tokens[1].trim();
      if (target.isNotEmpty && target != '[inline]') {
        refs.add(target);
      }
    }
  }
  return refs;
}

({OvpnBundleResult result, Set<String> consumedLowerRel}) _inlineOvpnTracked(
  String ovpnText,
  Map<String, String> files, {
  String name = 'client.ovpn',
  String ovpnRelPath = '',
}) {
  final byRel = <String, String>{};
  final byBase = <String, List<String>>{};
  for (final entry in files.entries) {
    final rel = _safeRelativePath(entry.key);
    if (rel == null) continue;
    final lowerRel = rel.toLowerCase();
    byRel[lowerRel] = entry.value;
    final base = _baseName(lowerRel);
    (byBase[base] ??= []).add(lowerRel);
  }
  final ovpnDir = _dirName(_safeRelativePath(ovpnRelPath) ?? '');
  final consumed = <String>{};

  String? resolve(String rawRef) {
    final rel = _safeRelativePath(rawRef);
    if (rel == null) return null;
    if (ovpnDir.isNotEmpty) {
      final nested = '$ovpnDir/$rel'.toLowerCase();
      if (byRel.containsKey(nested)) {
        consumed.add(nested);
        return byRel[nested];
      }
    }
    final lower = rel.toLowerCase();
    if (byRel.containsKey(lower)) {
      consumed.add(lower);
      return byRel[lower];
    }
    final baseMatches = byBase[_baseName(lower)];
    if (baseMatches != null && baseMatches.length == 1) {
      final matchedRel = baseMatches.single;
      consumed.add(matchedRel);
      return byRel[matchedRel];
    }
    return null;
  }

  final out = StringBuffer();
  final missing = <String>[];
  final inlineBlocks = <(String, String)>[];
  var activeTag = '';

  for (final raw in ovpnText.replaceAll('\r', '').split('\n')) {
    final line = raw.trim();
    if (activeTag.isNotEmpty) {
      out.writeln(raw);
      if (line.toLowerCase() == '</$activeTag>') activeTag = '';
      continue;
    }
    if (line.isEmpty || line.startsWith('#') || line.startsWith(';')) {
      out.writeln(raw);
      continue;
    }
    final tagMatch = _ovpnOpenTag.firstMatch(line);
    if (tagMatch != null) {
      final tag = tagMatch.group(1)!.toLowerCase();
      if (tag != 'connection') activeTag = tag;
      out.writeln(raw);
      continue;
    }
    final tokens = _ovpnTokens(line);
    if (tokens.length >= 2) {
      final dir = tokens[0].toLowerCase();
      final ref = tokens[1].trim();
      if ((_ovpnFileDirectives.contains(dir) || dir == 'auth-user-pass') &&
          ref.isNotEmpty &&
          ref != '[inline]') {
        final content = resolve(ref);
        if (content == null) {
          if (!missing.contains(ref)) missing.add(ref);
          out.writeln(raw);
        } else {
          if (dir == 'tls-auth' &&
              tokens.length >= 3 &&
              (tokens[2] == '0' || tokens[2] == '1')) {
            out.writeln('key-direction ${tokens[2]}');
          }
          inlineBlocks.add((dir, content.trim()));
        }
        continue;
      }
    }
    out.writeln(raw);
  }

  for (final (tag, body) in inlineBlocks) {
    out
      ..writeln('<$tag>')
      ..writeln(body)
      ..writeln('</$tag>');
  }
  return (
    result: OvpnBundleResult(
      name: name,
      text: out.toString(),
      missing: missing,
    ),
    consumedLowerRel: consumed,
  );
}

/// Replaces external file directives in [ovpnText] with inline XML-style blocks
/// resolved strictly from [files] (keys are relative paths or basenames).
///
/// If [ovpnRelPath] is inside a subdirectory (e.g. `vpn/client.ovpn`),
/// references are resolved relative to that subdirectory first, then root,
/// then by unique basename match (case-insensitive).
OvpnBundleResult inlineOvpnBundle(
  String ovpnText,
  Map<String, String> files, {
  String name = 'client.ovpn',
  String ovpnRelPath = '',
}) => _inlineOvpnTracked(
  ovpnText,
  files,
  name: name,
  ovpnRelPath: ovpnRelPath,
).result;

bool _looksLikeTxtImport(String text) {
  final trimmed = text.trim();
  if (trimmed.isEmpty) return false;
  if (looksLikeClashYaml(trimmed) ||
      looksLikeOvpn(trimmed) ||
      _wgSectionRe.hasMatch(trimmed)) {
    return true;
  }
  final lines = [
    for (final l in trimmed.split('\n'))
      if (l.trim().isNotEmpty && !l.trim().startsWith('#')) l.trim(),
  ];
  if (lines.any((l) => l.contains('://'))) return true;
  if (lines.length == 1 && _base64BodyRe.hasMatch(lines.first)) {
    return true;
  }
  return false;
}

bool _looksLikeJsonConfig(String text) {
  final trimmed = text.trim();
  if (!trimmed.startsWith('{') || !trimmed.endsWith('}')) return false;
  try {
    final decoded = jsonDecode(trimmed);
    return decoded is Map && decoded.isNotEmpty;
  } on FormatException {
    return false;
  }
}

/// Extracts all supported configs from a map of `relativePath -> text`:
/// - `.ovpn` (and OpenVPN `.conf`) with companion cert/key/auth inlining
/// - WireGuard / AmneziaWG `.conf`
/// - sing-box / Xray `.json`
/// - share-link / base64 `.txt` (excluding files consumed as OpenVPN companions)
/// - Clash `.yaml` / `.yml`
ImportBundleReport extractImportBundleFromTexts(Map<String, String> texts) {
  final normalized = <String, String>{};
  for (final entry in texts.entries) {
    final rel = _safeRelativePath(entry.key);
    if (rel == null) continue;
    if (rel.startsWith('__MACOSX/') || _baseName(rel).startsWith('._')) {
      continue;
    }
    normalized[rel] = entry.value;
  }

  final sortedPaths = normalized.keys.toList()..sort();
  final ovpnPaths = <String>[];
  for (final rel in sortedPaths) {
    final ext = _extensionOf(rel);
    if (ext == 'ovpn' || (ext == 'conf' && looksLikeOvpn(normalized[rel]!))) {
      ovpnPaths.add(rel);
    }
  }

  final items = <ImportBundleItem>[];
  final consumed = <String>{};

  for (final rel in ovpnPaths) {
    consumed.add(rel.toLowerCase());
    final tracked = _inlineOvpnTracked(
      normalized[rel]!,
      normalized,
      name: _baseName(rel),
      ovpnRelPath: rel,
    );
    consumed.addAll(tracked.consumedLowerRel);
    items.add(
      ImportBundleItem(
        kind: ImportBundleKind.ovpn,
        name: tracked.result.name,
        text: tracked.result.text,
        missing: tracked.result.missing,
      ),
    );
  }

  for (final rel in sortedPaths) {
    if (consumed.contains(rel.toLowerCase())) continue;
    final text = normalized[rel]!;
    final trimmed = text.trim();
    if (trimmed.isEmpty) continue;
    final ext = _extensionOf(rel);
    final name = _baseName(rel);

    switch (ext) {
      case 'yaml' || 'yml':
        if (looksLikeClashYaml(trimmed)) {
          items.add(
            ImportBundleItem(
              kind: ImportBundleKind.yaml,
              name: name,
              text: text,
            ),
          );
        }
      case 'conf':
        if (_wgSectionRe.hasMatch(trimmed)) {
          items.add(
            ImportBundleItem(
              kind: ImportBundleKind.ownNodes,
              name: name,
              text: text,
            ),
          );
        }
      case 'json':
        if (_looksLikeJsonConfig(trimmed)) {
          items.add(
            ImportBundleItem(
              kind: ImportBundleKind.ownNodes,
              name: name,
              text: text,
            ),
          );
        }
      case 'txt':
        if (_looksLikeTxtImport(trimmed)) {
          items.add(
            ImportBundleItem(
              kind: looksLikeClashYaml(trimmed)
                  ? ImportBundleKind.yaml
                  : ImportBundleKind.ownNodes,
              name: name,
              text: text,
            ),
          );
        }
    }
  }

  return ImportBundleReport(items: items);
}

/// Extracts all supported configs (OpenVPN + companions, WireGuard/AmneziaWG,
/// sing-box/Xray JSON, share-link `.txt`, Clash `.yaml`/`.yml`) from a ZIP
/// archive.
ImportBundleReport extractImportBundleFromZip(
  List<int> zipBytes, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) {
  final archive = ZipDecoder().decodeBytes(zipBytes);
  final texts = <String, String>{};
  var total = 0;
  var count = 0;
  for (final entry in archive) {
    if (!entry.isFile) continue;
    final rel = _safeRelativePath(entry.name);
    if (rel == null) continue;
    if (rel.startsWith('__MACOSX/') || _baseName(rel).startsWith('._')) {
      continue;
    }
    final ext = _extensionOf(rel);
    if (!_bundleTextExtensions.contains(ext)) continue;
    count++;
    if (count > maxFiles) break;
    final content = entry.content;
    total += content.length;
    if (total > maxTotalBytes) {
      throw const FormatException('archive exceeds size limit');
    }
    texts[rel] = utf8.decode(content, allowMalformed: true);
  }
  return extractImportBundleFromTexts(texts);
}

/// Extracts all `.ovpn` files from a user-selected ZIP archive and inlines any
/// companion certificate/key/auth files found inside the same archive.
List<OvpnBundleResult> extractOvpnFromZip(
  List<int> zipBytes, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) {
  final report = extractImportBundleFromZip(
    zipBytes,
    maxTotalBytes: maxTotalBytes,
    maxFiles: maxFiles,
  );
  return [
    for (final item in report.items)
      if (item.kind == ImportBundleKind.ovpn)
        OvpnBundleResult(
          name: item.name,
          text: item.text,
          missing: item.missing,
        ),
  ];
}

/// Resolves companion files referenced by [ovpnText] strictly inside the same
/// directory as [ovpnFilePath] (rejecting traversal and escaping symlinks).
Future<OvpnBundleResult> loadOvpnWithSiblings(
  String ovpnFilePath,
  String ovpnText, {
  int maxFileBytes = 2 << 20,
}) async {
  final refs = referencedOvpnFiles(ovpnText);
  final baseName = _baseName(ovpnFilePath);
  if (refs.isEmpty) {
    return OvpnBundleResult(name: baseName, text: ovpnText);
  }
  final dir = File(ovpnFilePath).parent;
  final dirReal = await dir.resolveSymbolicLinks();
  final prefix = dirReal.endsWith(Platform.pathSeparator)
      ? dirReal
      : '$dirReal${Platform.pathSeparator}';
  final companions = <String, String>{};

  for (final rawRef in refs) {
    final rel = _safeRelativePath(rawRef);
    if (rel == null) continue;
    final candidate = File(
      '$dirReal${Platform.pathSeparator}${rel.replaceAll('/', Platform.pathSeparator)}',
    );
    if (!await candidate.exists()) continue;
    final real = await candidate.resolveSymbolicLinks();
    if (!real.startsWith(prefix)) continue;
    final stat = await File(real).stat();
    if (stat.type != FileSystemEntityType.file || stat.size > maxFileBytes) {
      continue;
    }
    companions[rel] = utf8.decode(
      await File(real).readAsBytes(),
      allowMalformed: true,
    );
  }
  return inlineOvpnBundle(ovpnText, companions, name: baseName);
}

/// Scans a user-selected directory (up to 2 levels deep, bounded in count and
/// size, rejecting escaping symlinks) and extracts every supported config
/// bundle inside (OpenVPN + companions, WireGuard, sing-box/Xray, share links,
/// and Clash YAML).
Future<ImportBundleReport> loadImportBundleFromDirectory(
  Directory dir, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) async {
  if (!await dir.exists()) return const ImportBundleReport();
  final dirReal = await dir.resolveSymbolicLinks();
  final prefix = dirReal.endsWith(Platform.pathSeparator)
      ? dirReal
      : '$dirReal${Platform.pathSeparator}';
  final texts = <String, String>{};
  var total = 0;
  var count = 0;

  Future<void> walk(Directory current, int depth) async {
    await for (final entity in current.list(followLinks: false)) {
      if (count >= maxFiles || total >= maxTotalBytes) return;
      final type = await FileSystemEntity.type(entity.path, followLinks: false);
      if (type == FileSystemEntityType.link) continue;
      if (type == FileSystemEntityType.directory) {
        if (depth < 2) await walk(Directory(entity.path), depth + 1);
        continue;
      }
      if (type != FileSystemEntityType.file) continue;
      final file = File(entity.path);
      final real = await file.resolveSymbolicLinks();
      if (!real.startsWith(prefix)) continue;
      final rel = real
          .substring(prefix.length)
          .replaceAll(Platform.pathSeparator, '/');
      final ext = _extensionOf(rel);
      if (!_bundleTextExtensions.contains(ext)) continue;
      final size = await file.length();
      if (size > 2 << 20 || total + size > maxTotalBytes) continue;
      count++;
      total += size;
      texts[rel] = utf8.decode(await file.readAsBytes(), allowMalformed: true);
    }
  }

  await walk(Directory(dirReal), 0);
  return extractImportBundleFromTexts(texts);
}

/// Scans a user-selected directory and inlines every `.ovpn` bundle inside.
Future<List<OvpnBundleResult>> loadOvpnFromDirectory(
  Directory dir, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) async {
  final report = await loadImportBundleFromDirectory(
    dir,
    maxTotalBytes: maxTotalBytes,
    maxFiles: maxFiles,
  );
  return [
    for (final item in report.items)
      if (item.kind == ImportBundleKind.ovpn)
        OvpnBundleResult(
          name: item.name,
          text: item.text,
          missing: item.missing,
        ),
  ];
}

/// Loads a mixed list of local file and folder paths (e.g. from Windows native
/// Drag & Drop): folders are scanned recursively, `.zip` archives are unpacked,
/// QR images are collected in [ImportBundleReport.imagePaths], and loose files
/// (such as a 4-file OpenVPN selection) are bundled together.
Future<ImportBundleReport> loadImportBundleFromPaths(
  List<String> paths, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) async {
  final items = <ImportBundleItem>[];
  final imagePaths = <String>[];
  final looseTexts = <String, String>{};
  final loosePathsByName = <String, String>{};
  var total = 0;
  var count = 0;

  for (final raw in paths) {
    final path = raw.trim();
    if (path.isEmpty) continue;
    final type = await FileSystemEntity.type(path, followLinks: false);
    if (type == FileSystemEntityType.notFound ||
        type == FileSystemEntityType.link) {
      continue;
    }
    if (type == FileSystemEntityType.directory) {
      final dirReport = await loadImportBundleFromDirectory(
        Directory(path),
        maxTotalBytes: maxTotalBytes - total,
        maxFiles: maxFiles - count,
      );
      items.addAll(dirReport.items);
      continue;
    }
    if (type != FileSystemEntityType.file) continue;
    final file = File(path);
    final name = _baseName(path);
    final ext = _extensionOf(name);
    if (isQrImageFileName(name)) {
      final size = await file.length();
      if (size > 0 && size <= 16 << 20) {
        imagePaths.add(path);
      }
      continue;
    }
    final size = await file.length();
    if (size <= 0 || total + size > maxTotalBytes) continue;
    if (ext == 'zip') {
      total += size;
      final zipBytes = await file.readAsBytes();
      final zipReport = extractImportBundleFromZip(
        zipBytes,
        maxTotalBytes: maxTotalBytes,
        maxFiles: maxFiles,
      );
      items.addAll(zipReport.items);
      continue;
    }
    if (!_bundleTextExtensions.contains(ext)) continue;
    if (count >= maxFiles) continue;
    count++;
    total += size;
    final text = utf8.decode(await file.readAsBytes(), allowMalformed: true);
    var key = name;
    var suffix = 2;
    while (looseTexts.containsKey(key)) {
      key = '${suffix++}_$name';
    }
    looseTexts[key] = text;
    loosePathsByName[key] = path;
  }

  if (looseTexts.isNotEmpty) {
    if (looseTexts.length == 1) {
      final entry = looseTexts.entries.single;
      final ext = _extensionOf(entry.key);
      if (ext == 'ovpn' || (ext == 'conf' && looksLikeOvpn(entry.value))) {
        final resolved = await loadOvpnWithSiblings(
          loosePathsByName[entry.key]!,
          entry.value,
        );
        items.add(
          ImportBundleItem(
            kind: ImportBundleKind.ovpn,
            name: resolved.name,
            text: resolved.text,
            missing: resolved.missing,
          ),
        );
        return ImportBundleReport(items: items, imagePaths: imagePaths);
      }
    }
    final looseReport = extractImportBundleFromTexts(looseTexts);
    items.addAll(looseReport.items);
  }

  return ImportBundleReport(items: items, imagePaths: imagePaths);
}
