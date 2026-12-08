// `clash://` and `mimox://` subscription links for the V3 app (SPEC
// F-IMP-7): a link only opens an import preview; nothing is downloaded or
// saved before the user confirms.

import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_controller.dart';

/// A subscription URL offered by a deep link, with its suggested name.
class V3LinkImport {
  const V3LinkImport({required this.url, this.name});

  final String url;
  final String? name;
}

/// Parses `clash://install-config?url=…&name=…` or
/// `mimox://install-config|import?url=…&name=…`. Returns null for any other
/// link, or one whose url is not http(s).
V3LinkImport? parseV3ImportLink(String raw) {
  final uri = Uri.tryParse(raw.trim());
  if (uri == null) return null;
  final scheme = uri.scheme.toLowerCase();
  if (scheme != 'clash' && scheme != 'mimox') return null;
  final action = uri.host.isNotEmpty
      ? uri.host.toLowerCase()
      : (uri.pathSegments.firstOrNull ?? '').toLowerCase();
  final allowed =
      action == 'install-config' || (scheme == 'mimox' && action == 'import');
  if (!allowed) return null;
  var (url, name) =
      _unencodedUrl(uri.query) ??
      (uri.queryParameters['url'], uri.queryParameters['name']);
  url = url?.trim();
  name = name?.trim();
  final target = url == null ? null : Uri.tryParse(url);
  if (target == null ||
      (target.scheme != 'http' && target.scheme != 'https') ||
      target.host.isEmpty) {
    return null;
  }
  return V3LinkImport(
    url: url!,
    name: name == null || name.isEmpty ? null : name,
  );
}

/// Providers often leave `&` inside `url=` unencoded
/// (`url=https://a.example/sub?token=x&flag=clash&name=A`): keep the URL's own
/// query and take only `name=` out of it.
(String, String?)? _unencodedUrl(String query) {
  final m = RegExp(
    r'(?:^|&)url=(https?://)',
    caseSensitive: false,
  ).firstMatch(query);
  if (m == null) return null;
  var rest = query.substring(m.start + (query[m.start] == '&' ? 5 : 4));
  String? name;
  final n = RegExp(r'&name=([^&]*)', caseSensitive: false).firstMatch(rest);
  if (n != null) {
    try {
      name = Uri.decodeQueryComponent(n.group(1)!);
    } on FormatException {
      name = n.group(1);
    }
    rest = rest.substring(0, n.start) + rest.substring(n.end);
  }
  return (rest, name);
}

/// Where deep links come from: the native runner's `mimox/app` channel
/// (Android intents, Windows single-instance hand-off).
abstract interface class V3LinkSource {
  /// Starts delivering raw links and window activations; returns the link
  /// the app was launched with, if any.
  Future<String?> listen({
    required void Function(String link) onLink,
    required void Function() onActivate,
  });
}

class MethodChannelV3LinkSource implements V3LinkSource {
  const MethodChannelV3LinkSource();

  static const _channel = MethodChannel('mimox/app');

  /// The runners that implement `mimox/app`.
  static bool get supported => Platform.isAndroid || Platform.isWindows;

  @override
  Future<String?> listen({
    required void Function(String link) onLink,
    required void Function() onActivate,
  }) async {
    _channel.setMethodCallHandler((call) async {
      switch (call.method) {
        case 'activate':
          onActivate();
        case 'deepLink':
          onActivate();
          if (call.arguments is String) onLink(call.arguments as String);
      }
    });
    try {
      return await _channel.invokeMethod<String>('takeInitialLink');
    } on MissingPluginException {
      return null; // A runner without the channel (Windows answers nothing).
    } on PlatformException {
      return null;
    }
  }
}

/// Import links waiting for the user, in arrival order.
class V3LinkQueue extends ChangeNotifier {
  final _pending = <V3LinkImport>[];

  bool get isEmpty => _pending.isEmpty;

  /// Queues [raw] when it is a supported import link; ignores anything else.
  void add(String raw) {
    final link = parseV3ImportLink(raw);
    if (link == null) return;
    _pending.add(link);
    notifyListeners();
  }

  V3LinkImport take() => _pending.removeAt(0);
}

/// Shows one confirmation dialog per queued link over [child]; only a
/// confirmed link reaches [V3Controller.importUrl].
class V3LinkImporter extends StatefulWidget {
  const V3LinkImporter({
    super.key,
    required this.controller,
    required this.links,
    required this.child,
  });

  final V3Controller controller;
  final V3LinkQueue links;
  final Widget child;

  @override
  State<V3LinkImporter> createState() => _V3LinkImporterState();
}

class _V3LinkImporterState extends State<V3LinkImporter> {
  var _open = false;

  @override
  void initState() {
    super.initState();
    widget.links.addListener(_schedule);
    _schedule();
  }

  @override
  void dispose() {
    widget.links.removeListener(_schedule);
    super.dispose();
  }

  void _schedule() {
    if (_open || widget.links.isEmpty) return;
    _open = true;
    WidgetsBinding.instance.addPostFrameCallback((_) => _confirmNext());
  }

  Future<void> _confirmNext() async {
    if (!mounted) return;
    final link = widget.links.take();
    final ok = await showDialog<bool>(
      context: context,
      builder: (context) => AlertDialog(
        key: const Key('v3-link-dialog'),
        title: Text(tr('导入订阅')),
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if (link.name != null) Text(tr('名称：{0}', [link.name!])),
            SelectableText(link.url),
            const SizedBox(height: 8),
            Text(tr('确认后才会下载并保存这个订阅')),
          ],
        ),
        actions: [
          TextButton(
            key: const Key('v3-link-cancel'),
            onPressed: () => Navigator.pop(context, false),
            child: Text(tr('取消')),
          ),
          FilledButton(
            key: const Key('v3-link-import'),
            onPressed: () => Navigator.pop(context, true),
            child: Text(tr('导入')),
          ),
        ],
      ),
    );
    if (ok == true && mounted) {
      await widget.controller.importUrl(link.url, name: link.name);
    }
    _open = false;
    if (mounted) _schedule();
  }

  @override
  Widget build(BuildContext context) => widget.child;
}
