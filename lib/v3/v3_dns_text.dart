import 'dart:convert';

/// DNS is a JSON object on the wire. Also accept common pasted YAML block
/// mappings and scalar sequences. Reject unsupported constructs explicitly.
Map<String, dynamic> parseDnsText(String input) {
  final text = input.trim();
  if (text.isEmpty || text.length > 262144) throw const FormatException();
  final Object? root;
  if (text.startsWith('{')) {
    root = jsonDecode(text);
  } else {
    final rows = <({int indent, String value})>[];
    for (final line in const LineSplitter().convert(text)) {
      if (line.trim().isEmpty || line.trimLeft().startsWith('#')) continue;
      if (line.contains('\t')) throw const FormatException();
      rows.add((
        indent: line.length - line.trimLeft().length,
        value: line.trim(),
      ));
    }
    if (rows.isEmpty) throw const FormatException();
    int index = 0;
    Object block(int depth) {
      if (depth > 20) throw const FormatException();
      final indent = rows[index].indent;
      final isList = rows[index].value.startsWith('- ');
      final list = <Object?>[];
      final map = <String, dynamic>{};
      while (index < rows.length && rows[index].indent == indent) {
        final line = rows[index].value;
        if (isList != line.startsWith('- ')) break;
        index++;
        if (isList) {
          list.add(_scalar(line.substring(2).trim()));
          continue;
        }
        final sep = line.indexOf(RegExp(r':(?:\s|$)'));
        if (sep < 1) throw const FormatException();
        final key = _scalar(line.substring(0, sep).trim());
        if (key is! String || map.containsKey(key)) {
          throw const FormatException();
        }
        final v = line.substring(sep + 1).trim();
        if (v.isNotEmpty) {
          map[key] = _scalar(v);
        } else if (index < rows.length &&
            (rows[index].indent > indent ||
                (rows[index].indent == indent &&
                    rows[index].value.startsWith('- ')))) {
          map[key] = block(depth + 1);
        } else {
          throw const FormatException();
        }
      }
      return isList ? list : map;
    }

    root = block(0);
    if (index != rows.length) throw const FormatException();
  }
  if (root is! Map<String, dynamic> ||
      root.isEmpty ||
      root.containsKey('dns') ||
      root.containsKey('enable') && root['enable'] != true) {
    throw const FormatException();
  }
  for (final key in [
    'nameserver',
    'proxy-server-nameserver',
    'direct-nameserver',
    'default-nameserver',
    'fallback',
  ]) {
    if (root.containsKey(key)) {
      final v = root[key];
      if (v is! List ||
          v.any((e) => e is! String || e.trim().isEmpty) ||
          key == 'nameserver' && v.isEmpty) {
        throw const FormatException();
      }
    }
  }
  return root;
}

Object? _scalar(String s) {
  if (s.isEmpty || s.contains(' #') || RegExp(r'^[&*!>|%]').hasMatch(s)) {
    throw const FormatException();
  }
  if (s.startsWith("'")) {
    if (s.length < 2 || !s.endsWith("'")) throw const FormatException();
    return s.substring(1, s.length - 1).replaceAll("''", "'");
  }
  if (s.startsWith('"') || s.startsWith('{')) return jsonDecode(s);
  if (s.startsWith('[')) {
    if (!s.endsWith(']')) throw const FormatException();
    try {
      return jsonDecode(s);
    } on FormatException {
      final values = s.substring(1, s.length - 1);
      if (values.contains(RegExp(r'''["'\[\]{}]'''))) {
        throw const FormatException();
      }
      return values.split(',').map((e) => _scalar(e.trim())).toList();
    }
  }
  if (s.contains(': ') || s == '---' || s == '...') {
    throw const FormatException();
  }
  return switch (s) {
    'true' => true,
    'false' => false,
    'null' => null,
    _ => int.tryParse(s) ?? s,
  };
}
