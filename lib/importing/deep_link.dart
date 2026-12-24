// `clash://` and `mimox://` subscription links and `mimox://remote` router pairing links: a link only opens a
// confirmation; nothing is downloaded, saved or contacted before the user
// confirms.

import 'dart:async';
import 'dart:io' show Platform;

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';

import '../home/compact_window.dart';
import '../session/controller.dart';
import '../session/remote_devices.dart';
import 'incoming_import.dart';
import 'subscription_import.dart';

/// A subscription URL offered by a deep link, with its suggested name.
class LinkImport {
  const LinkImport({required this.url, this.name});

  final String url;
  final String? name;
}

/// Parses `clash://install-config?url=…&name=…` or
/// `mimox://install-config|import?url=…&name=…`. Returns null for any other
/// link, or one whose url is not http(s).
LinkImport? parseImportLink(String raw) {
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
  return LinkImport(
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

/// Where deep links and OS-level imports (desktop drag and drop, Android
/// Share / Open With) come from: the native runner's `mimox/app` channel.
abstract interface class LinkSource {
  /// Starts delivering raw links, incoming OS imports, and window activations;
  /// returns the link the app was launched with, if any.
  Future<String?> listen({
    required void Function(String link) onLink,
    required void Function() onActivate,
    void Function(IncomingImport payload)? onImport,
  });
}

class MethodChannelV3LinkSource implements LinkSource {
  const MethodChannelV3LinkSource();

  static const _channel = MethodChannel('mimox/app');

  /// The runners that implement `mimox/app`.
  static bool get supported => !Platform.isIOS;

  @override
  Future<String?> listen({
    required void Function(String link) onLink,
    required void Function() onActivate,
    void Function(IncomingImport payload)? onImport,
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
          final parsed = parseIncomingImport(call.arguments);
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
        final parsed = parseIncomingImport(raw);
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
/// [LinkImport]s, [RemoteDevice] pairings, and [IncomingImport] payloads.
class LinkQueue extends ChangeNotifier {
  final _pending = <Object>[];

  bool get isEmpty => _pending.isEmpty;

  /// Queues [raw] when it is a supported import or pairing link; ignores
  /// anything else.
  void add(String raw) {
    final Object? link = parseRemoteLink(raw) ?? parseImportLink(raw);
    if (link == null) return;
    _pending.add(link);
    notifyListeners();
  }

  /// Queues an OS-delivered import (desktop drag and drop or Android Share /
  /// Open With).
  void addImport(IncomingImport payload) {
    _pending.add(payload);
    notifyListeners();
  }

  Object take() => _pending.removeAt(0);
}

/// Shows one confirmation dialog per queued link over [child] (for a
/// subscription, the import dialog with its settings); only a confirmed
/// import reaches [AppController.importUrl], and only a confirmed
/// pairing reaches [onPair]. Pairing links are dropped without [onPair].
/// Also handles OS-delivered imports ([IncomingImport]) in arrival order.
class LinkImporter extends StatefulWidget {
  const LinkImporter({
    super.key,
    required this.controller,
    required this.links,
    required this.child,
    this.onPair,
    this.qrDecoder,
  });

  final AppController controller;
  final LinkQueue links;
  final Widget child;

  /// Asks the user to confirm a pairing link; saves and connects on yes.
  final Future<void> Function(BuildContext context, RemoteDevice device)?
  onPair;

  /// Optional QR image decoder override for tests.
  final Future<String?> Function(Uint8List bytes)? qrDecoder;

  @override
  State<LinkImporter> createState() => _LinkImporterState();
}

class _LinkImporterState extends State<LinkImporter> {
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
    try {
      await _import(widget.links.take());
    } finally {
      _open = false;
      if (mounted) _schedule();
    }
  }

  Future<void> _import(Object? next) async {
    if (next is RemoteDevice) {
      await widget.onPair?.call(context, next);
    } else if (next is LinkImport) {
      await _confirmImport(next);
    } else if (next is IncomingImport) {
      if (next is IncomingText) {
        final remote = parseRemoteLink(next.text);
        if (remote != null) {
          await widget.onPair?.call(context, remote);
        } else {
          final deep = parseImportLink(next.text);
          if (deep != null) {
            await _confirmImport(deep);
          } else {
            await handleIncomingImport(
              context,
              widget.controller,
              next,
              onPair: widget.onPair,
              qrDecoder: widget.qrDecoder,
            );
          }
        }
      } else {
        await handleIncomingImport(
          context,
          widget.controller,
          next,
          onPair: widget.onPair,
          qrDecoder: widget.qrDecoder,
        );
      }
    }
  }

  Future<void> _confirmImport(LinkImport link) => importSubscription(
    context,
    widget.controller,
    url: link.url,
    name: link.name,
  );

  @override
  Widget build(BuildContext context) => widget.child;
}
