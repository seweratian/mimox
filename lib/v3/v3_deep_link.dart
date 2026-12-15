// `clash://` and `mimox://` subscription links for the V3 app (SPEC
// F-IMP-7), and `mimox://remote` router pairing links: a link only opens a
// confirmation; nothing is downloaded, saved or contacted before the user
// confirms.

import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import 'v3_controller.dart';
import 'v3_compact.dart';
import 'v3_incoming_import.dart';
import 'v3_remote_devices.dart';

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

/// Where deep links and OS-level imports (Windows Drag & Drop, Android Share /
/// Open With) come from: the native runner's `mimox/app` channel.
abstract interface class V3LinkSource {
  /// Starts delivering raw links, incoming OS imports, and window activations;
  /// returns the link the app was launched with, if any.
  Future<String?> listen({
    required void Function(String link) onLink,
    required void Function() onActivate,
    void Function(V3IncomingImport payload)? onImport,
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
    void Function(V3IncomingImport payload)? onImport,
  }) async {
    _channel.setMethodCallHandler((call) async {
      switch (call.method) {
        case 'activate':
          onActivate();
        case 'deepLink':
          onActivate();
          if (call.arguments is String) onLink(call.arguments as String);
        case 'incomingImport':
          onActivate();
          final parsed = parseV3IncomingImport(call.arguments);
          if (parsed != null) onImport?.call(parsed);
      }
    });
    String? initialLink;
    try {
      initialLink = await _channel.invokeMethod<String>('takeInitialLink');
    } on MissingPluginException {
      return null; // A runner without the channel (Windows answers nothing).
    } on PlatformException {
      initialLink = null;
    }
    if (onImport != null) {
      try {
        final raw = await _channel.invokeMethod<Object?>('takePendingImport');
        final parsed = parseV3IncomingImport(raw);
        if (parsed != null) onImport(parsed);
      } on MissingPluginException {
        // Runner predates incomingImport support.
      } on PlatformException {
        // Ignore transient channel errors on startup.
      }
    }
    return initialLink;
  }
}

/// Links and incoming OS imports waiting for the user, in arrival order:
/// [V3LinkImport]s, [V3RemoteDevice] pairings, and [V3IncomingImport] payloads.
class V3LinkQueue extends ChangeNotifier {
  final _pending = <Object>[];

  bool get isEmpty => _pending.isEmpty;

  /// Queues [raw] when it is a supported import or pairing link; ignores
  /// anything else.
  void add(String raw) {
    final Object? link = parseV3RemoteLink(raw) ?? parseV3ImportLink(raw);
    if (link == null) return;
    _pending.add(link);
    notifyListeners();
  }

  /// Queues an OS-delivered import (Windows Drag & Drop or Android Share /
  /// Open With).
  void addImport(V3IncomingImport payload) {
    _pending.add(payload);
    notifyListeners();
  }

  Object take() => _pending.removeAt(0);
}

/// Shows one confirmation dialog per queued link over [child]; only a
/// confirmed import reaches [V3Controller.importUrl], and only a confirmed
/// pairing reaches [onPair]. Pairing links are dropped without [onPair].
/// Also handles OS-delivered imports ([V3IncomingImport]) in arrival order.
class V3LinkImporter extends StatefulWidget {
  const V3LinkImporter({
    super.key,
    required this.controller,
    required this.links,
    required this.child,
    this.onPair,
    this.qrDecoder,
  });

  final V3Controller controller;
  final V3LinkQueue links;
  final Widget child;

  /// Asks the user to confirm a pairing link; saves and connects on yes.
  final Future<void> Function(BuildContext context, V3RemoteDevice device)?
  onPair;

  /// Optional QR image decoder override for tests.
  final Future<String?> Function(Uint8List bytes)? qrDecoder;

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
    WidgetsBinding.instance
      ..addPostFrameCallback((_) => _confirmNext())
      // An idle app has no frame coming on its own.
      ..ensureVisualUpdate();
  }

  Future<void> _confirmNext() async {
    expandCompactRequest.value++;
    if (!mounted) return;
    final next = widget.links.take();
    if (next is V3RemoteDevice) {
      await widget.onPair?.call(context, next);
    } else if (next is V3LinkImport) {
      await _confirmImport(next);
    } else if (next is V3IncomingImport) {
      if (next is V3IncomingText) {
        final remote = parseV3RemoteLink(next.text);
        if (remote != null) {
          await widget.onPair?.call(context, remote);
        } else {
          final deep = parseV3ImportLink(next.text);
          if (deep != null) {
            await _confirmImport(deep);
          } else {
            await handleV3IncomingImport(
              context,
              widget.controller,
              next,
              onPair: widget.onPair,
              qrDecoder: widget.qrDecoder,
            );
          }
        }
      } else {
        await handleV3IncomingImport(
          context,
          widget.controller,
          next,
          onPair: widget.onPair,
          qrDecoder: widget.qrDecoder,
        );
      }
    }
    _open = false;
    if (mounted) _schedule();
  }

  Future<void> _confirmImport(V3LinkImport link) async {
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
  }

  @override
  Widget build(BuildContext context) => widget.child;
}
