import 'dart:async';

import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart';
import '../ui/desktop_visibility.dart';

String redactLog(String s) {
  var out = s;
  // user-info in URLs
  out = out.replaceAllMapped(
    RegExp(r'(://)([^@/?#\s]+)@'),
    (m) => '${m[1]}***@',
  );
  // sensitive query or semicolon-separated plugin parameters
  out = out.replaceAllMapped(
    RegExp(
      r'([?&;](?:token|key|password|pass|pwd|auth|uuid|id|pbk|sid|obfs-password|presharedkey|pre-shared-key|privatekey|private-key|secret|sub|u)=)[^&#;\s]*',
      caseSensitive: false,
    ),
    (m) => '${m[1]}***',
  );
  // vmess://<base64 json> (even embedded or multi-line)
  out = out.replaceAllMapped(
    RegExp(r'(vmess://)[^\s#]+', caseSensitive: false),
    (m) => '${m[1]}***',
  );
  // legacy ss://<base64> (no @)
  out = out.replaceAllMapped(
    RegExp(r'(ss://)([^@/?#\s]+)(?=$|[\s#])', caseSensitive: false),
    (m) => '${m[1]}***',
  );
  out = out.replaceAllMapped(
    RegExp(r'(?:bearer|basic)\s+\S+', caseSensitive: false),
    (_) => '***',
  );
  return out.replaceAllMapped(
    RegExp(
      r'((?:password|passwd|uuid|token|secret|authorization|private-key|api-key|cookie)["\s]*[:=]\s*)[^\r\n]+',
      caseSensitive: false,
    ),
    (m) => '${m[1]}***',
  );
}

/// F-MON-3: live core log with level filter, search, pause; copying /
/// exporting redacts credentials and query secrets.
class LogsPage extends StatefulWidget {
  const LogsPage(this.c, {super.key});
  final AppController c;
  @override
  State<LogsPage> createState() => _LogsPageState();
}

class _LogsPageState extends State<LogsPage> {
  static const _max = 2000;
  final _lines = <LogLine>[];

  String _q = '', _level = 'info', _cursor = '0';
  String? _error, _deployment;
  bool _paused = false, _fetching = false;
  Timer? _timer;
  @override
  void initState() {
    super.initState();
    widget.c.addListener(_sync);
    desktopWindowHidden.addListener(_syncPolling);
    _sync();
    _syncPolling();
  }

  void _syncPolling() {
    _timer?.cancel();
    _timer = null;
    if (desktopWindowHidden.value || _paused) return;
    _timer = Timer.periodic(const Duration(seconds: 1), (_) => _poll());
  }

  void _sync() {
    final active = widget.c.serving
        ? widget.c.sessionSnapshot?.active?.id
        : null;
    if (active == _deployment) return;
    setState(() {
      _lines.clear();
      _cursor = '0';
      _deployment = active;
      _error = null;
    });
    _poll();
  }

  Future<void> _poll() async {
    final id = _deployment;
    if (!mounted ||
        desktopWindowHidden.value ||
        _fetching ||
        id == null ||
        _paused ||
        widget.c.paused ||
        !widget.c.supports('session.logs')) {
      return;
    }
    _fetching = true;
    try {
      final page = await widget.c.api.logs(_cursor);
      if (!mounted ||
          desktopWindowHidden.value ||
          _paused ||
          page.deployment != id ||
          id != _deployment) {
        return;
      }
      setState(() {
        if (page.reset) _lines.clear();
        _cursor = page.next;
        _lines.addAll(page.entries);
        if (_lines.length > _max) _lines.removeRange(0, _lines.length - _max);
        _error = page.failed ? tr('日志流已断开，正在重试') : null;
      });
    } catch (_) {
      if (mounted &&
          !desktopWindowHidden.value &&
          !_paused &&
          id == _deployment) {
        setState(() => _error = tr('日志流已断开，正在重试'));
      }
    } finally {
      _fetching = false;
    }
  }

  @override
  void dispose() {
    _timer?.cancel();
    desktopWindowHidden.removeListener(_syncPolling);
    widget.c.removeListener(_sync);
    super.dispose();
  }

  String _export(List<LogLine> lines) => [
    for (final l in lines)
      '${l.time.toIso8601String()} [${l.level}] ${redactLog(l.payload)}',
  ].join('\n');

  @override
  Widget build(BuildContext context) {
    final q = _q.toLowerCase();
    const levels = ['debug', 'info', 'warning', 'error'];
    final shown = [
      for (final l in _lines.reversed)
        if (levels.indexOf(l.level) >= levels.indexOf(_level) &&
            (q.isEmpty || l.payload.toLowerCase().contains(q)))
          l,
    ];
    final cs = Theme.of(context).colorScheme;
    return Scaffold(
      appBar: AppBar(
        title: Text(tr('日志')),
        actions: [
          PopupMenuButton<String>(
            tooltip: tr('级别'),
            icon: const Icon(Icons.filter_list),
            initialValue: _level,
            onSelected: (v) {
              _level = v;
              setState(() {});
            },
            itemBuilder: (_) => [
              for (final l in const ['info', 'warning', 'error'])
                PopupMenuItem(value: l, child: Text(l)),
            ],
          ),
          IconButton(
            tooltip: _paused ? tr('继续') : tr('暂停'),
            icon: Icon(_paused ? Icons.play_arrow : Icons.pause),
            onPressed: () {
              setState(() => _paused = !_paused);
              _syncPolling();
            },
          ),
          IconButton(
            tooltip: tr('清空'),
            icon: const Icon(Icons.delete_sweep_outlined),
            onPressed: () => setState(_lines.clear),
          ),
          IconButton(
            tooltip: tr('复制（已脱敏）'),
            icon: const Icon(Icons.copy),
            onPressed: shown.isEmpty
                ? null
                : () => copyText(
                    context,
                    _export(shown.reversed.toList()),
                    what: tr('日志（已脱敏）'),
                  ),
          ),
        ],
      ),
      body: !widget.c.serving
          ? Empty(Icons.link_off, tr('连接后显示内核日志'))
          : Column(
              children: [
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
                  child: TextField(
                    decoration: InputDecoration(
                      prefixIcon: const Icon(Icons.search),
                      hintText: tr('搜索 · 级别 {0}', [_level]),
                      isDense: true,
                    ),
                    onChanged: (v) => setState(() => _q = v.trim()),
                  ),
                ),
                if (_error != null)
                  Padding(
                    padding: const EdgeInsets.all(8),
                    child: Text(_error!),
                  ),
                Expanded(
                  child: shown.isEmpty
                      ? Empty(Icons.article_outlined, tr('暂时没有日志'))
                      : ListView.builder(
                          itemCount: shown.length,
                          itemBuilder: (context, i) {
                            final l = shown[i];
                            final color = switch (l.level) {
                              'error' => cs.error,
                              'warning' => cs.tertiary,
                              'debug' => cs.outline,
                              _ => null,
                            };
                            return Padding(
                              padding: const EdgeInsets.symmetric(
                                horizontal: 12,
                                vertical: 2,
                              ),
                              child: Text.rich(
                                TextSpan(
                                  children: [
                                    TextSpan(
                                      text:
                                          '${l.time.hour.toString().padLeft(2, '0')}:${l.time.minute.toString().padLeft(2, '0')}:${l.time.second.toString().padLeft(2, '0')} ',
                                      style: TextStyle(color: cs.outline),
                                    ),
                                    TextSpan(
                                      text: '${l.level.toUpperCase()} ',
                                      style: TextStyle(
                                        color: color,
                                        fontWeight: FontWeight.w600,
                                      ),
                                    ),
                                    TextSpan(text: l.payload),
                                  ],
                                ),
                                style: const TextStyle(
                                  fontFamily: 'monospace',
                                  fontSize: 11.5,
                                ),
                              ),
                            );
                          },
                        ),
                ),
              ],
            ),
    );
  }
}
