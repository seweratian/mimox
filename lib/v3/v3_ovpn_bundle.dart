// Client-side OpenVPN companion-file inliner for multi-file, folder, and ZIP
// imports. Turns external `ca`/`cert`/`key`/`tls-auth`/`tls-crypt`/
// `tls-crypt-v2`/`auth-user-pass <file>` directives into standard inline tags
// strictly from user-selected files, keeping mimoxd's zero-filesystem-read
// security boundary intact.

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

/// True when [text] looks like an OpenVPN client profile (inline or external).
bool looksLikeOvpn(String text) =>
    _ovpnRemote.hasMatch(text) && _ovpnHint.hasMatch(text);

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
}) {
  final byRel = <String, String>{};
  final byBase = <String, List<String>>{};
  for (final entry in files.entries) {
    final rel = _safeRelativePath(entry.key);
    if (rel == null) continue;
    final lowerRel = rel.toLowerCase();
    byRel[lowerRel] = entry.value;
    final base = _baseName(lowerRel);
    (byBase[base] ??= []).add(entry.value);
  }
  final ovpnDir = _dirName(_safeRelativePath(ovpnRelPath) ?? '');

  String? resolve(String rawRef) {
    final rel = _safeRelativePath(rawRef);
    if (rel == null) return null;
    if (ovpnDir.isNotEmpty) {
      final nested = '$ovpnDir/$rel'.toLowerCase();
      if (byRel.containsKey(nested)) return byRel[nested];
    }
    final lower = rel.toLowerCase();
    if (byRel.containsKey(lower)) return byRel[lower];
    final baseMatches = byBase[_baseName(lower)];
    if (baseMatches != null && baseMatches.length == 1) {
      return baseMatches.single;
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
  return OvpnBundleResult(name: name, text: out.toString(), missing: missing);
}

/// Extracts all `.ovpn` files from a user-selected ZIP archive and inlines any
/// companion certificate/key/auth files found inside the same archive.
List<OvpnBundleResult> extractOvpnFromZip(
  List<int> zipBytes, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) {
  final archive = ZipDecoder().decodeBytes(zipBytes);
  final texts = <String, String>{};
  final ovpnPaths = <String>[];
  var total = 0;
  var count = 0;
  for (final entry in archive) {
    if (!entry.isFile) continue;
    final rel = _safeRelativePath(entry.name);
    if (rel == null) continue;
    if (rel.startsWith('__MACOSX/') || _baseName(rel).startsWith('._')) {
      continue;
    }
    count++;
    if (count > maxFiles) break;
    final content = entry.content;
    total += content.length;
    if (total > maxTotalBytes) {
      throw const FormatException('archive exceeds size limit');
    }
    final decoded = utf8.decode(content, allowMalformed: true);
    texts[rel] = decoded;
    if (rel.toLowerCase().endsWith('.ovpn')) {
      ovpnPaths.add(rel);
    }
  }
  return [
    for (final p in ovpnPaths)
      inlineOvpnBundle(texts[p]!, texts, name: _baseName(p), ovpnRelPath: p),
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
/// size, rejecting escaping symlinks) and inlines every `.ovpn` bundle inside.
Future<List<OvpnBundleResult>> loadOvpnFromDirectory(
  Directory dir, {
  int maxTotalBytes = 16 << 20,
  int maxFiles = 256,
}) async {
  if (!await dir.exists()) return const [];
  final dirReal = await dir.resolveSymbolicLinks();
  final prefix = dirReal.endsWith(Platform.pathSeparator)
      ? dirReal
      : '$dirReal${Platform.pathSeparator}';
  final texts = <String, String>{};
  final ovpnPaths = <String>[];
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
      final lower = rel.toLowerCase();
      // Only read OpenVPN configs and plausible companion text files.
      final ext = lower.contains('.') ? lower.split('.').last : '';
      const allowed = {
        'ovpn',
        'crt',
        'cer',
        'pem',
        'key',
        'txt',
        'auth',
        'conf',
      };
      if (!allowed.contains(ext)) continue;
      final size = await file.length();
      if (size > 2 << 20 || total + size > maxTotalBytes) continue;
      count++;
      total += size;
      final decoded = utf8.decode(
        await file.readAsBytes(),
        allowMalformed: true,
      );
      texts[rel] = decoded;
      if (lower.endsWith('.ovpn')) ovpnPaths.add(rel);
    }
  }

  await walk(Directory(dirReal), 0);
  ovpnPaths.sort();
  return [
    for (final p in ovpnPaths)
      inlineOvpnBundle(texts[p]!, texts, name: _baseName(p), ovpnRelPath: p),
  ];
}
