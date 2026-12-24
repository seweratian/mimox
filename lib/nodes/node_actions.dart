import 'package:flutter/services.dart' show Clipboard, ClipboardData;
import 'package:material_ui/material_ui.dart';

import '../api/client.dart';
import '../api/errors.dart';
import '../l10n/l10n.dart';
import '../session/controller.dart';
import '../ui/common.dart' show confirm, snack;
import 'node_detail_page.dart';
import 'node_qr.dart';

/// Asks, then deletes [n]; false when it stays. Why it could not be deleted
/// goes to [onError].
Future<bool> confirmDeleteNode(
  BuildContext context,
  AppController c,
  CatalogNode n, {
  required ValueChanged<String> onError,
}) async {
  final yes = await confirm(
    context,
    tr('删除节点？'),
    tr('删除节点「{0}」，它在节点库和各个策略组里的引用也会删除。', [n.label]),
    ok: tr('删除'),
    danger: true,
  );
  if (!yes || !context.mounted) return false;
  if (await c.editor.deleteNode(n.id)) return true;
  onError(
    c.lastErrorCode == 'ProfileInUse'
        ? tr('这个节点正被连接使用，或当前部署还没重新加载：先断开连接，或重新应用配置后再删除。')
        : (c.displayError ?? tr('删除失败')),
  );
  return false;
}

/// Why a node could not be exported.
String nodeExportError(ApiException e) => e.notExportable
    ? tr('这个节点只有 Xray 出站，没有 mihomo 参数，不能导出为分享链接或 YAML')
    : describeError(e.toString());

/// What the user can do with a node in any list of the profiles page.
/// [context] is the page's: the row may be gone when an action ends.
class NodeActions {
  const NodeActions(this.context, this.c);
  final BuildContext context;
  final AppController c;

  /// Stars and drags wait while another command runs.
  bool get canPick => !c.busy && c.supports('library.pick');
  bool get canReorder => !c.busy && c.supports('library.reorder');
  bool get canOpen => c.editor.canEditNodes;
  bool get canExport => c.editor.canExportNodes;
  bool canDelete(CatalogNode n) =>
      c.editor.canDeleteNodes && (n.source == 'user' || n.stale);

  void _say(String text) {
    if (context.mounted) snack(context, text);
  }

  Future<void> add(CatalogNode n) async {
    await c.addToLibrary(n.id);
    if (c.displayError == null) _say(tr('已加入节点库：{0}', [n.label]));
  }

  Future<void> remove(CatalogNode n) async {
    await c.removeFromLibrary(n.id);
    if (c.displayError == null) _say(tr('已移出节点库：{0}', [n.label]));
  }

  Future<void> open(CatalogNode n) => Navigator.of(context)
      .push<bool>(MaterialPageRoute(builder: (_) => NodeDetailPage(c, n.id)));

  Future<void> copyLink(CatalogNode n) => _export(n, (exported) async {
    final link = exported.link;
    if (link == null) return _say(tr('这种节点没有通用的分享链接格式，可以复制 YAML'));
    await Clipboard.setData(ClipboardData(text: link));
    _say(tr('已复制分享链接'));
  });

  Future<void> copyYaml(CatalogNode n) => _export(n, (exported) async {
    await Clipboard.setData(ClipboardData(text: exported.yaml));
    _say(tr('已复制节点 YAML'));
  });

  Future<void> showQr(CatalogNode n) => _export(n, (exported) async {
    if (exported.link == null) {
      return _say(tr('这种节点没有通用的分享链接格式，可以复制 YAML'));
    }
    if (context.mounted) await showNodeQr(context, n.label, exported);
  });

  Future<void> _export(
    CatalogNode n,
    Future<void> Function(NodeExport) use,
  ) async {
    try {
      await use(await c.editor.exportNode(n.id));
    } on ApiException catch (e) {
      _say(nodeExportError(e));
    }
  }

  /// Asks, then deletes the [count] nodes of [p] that left its source.
  Future<void> cleanUp(Profile p, int count) async {
    final yes = await confirm(
      context,
      tr('清理已移除的节点？'),
      tr(
        '删除「{0}」里 {1} 个已从订阅移除的节点，连同它们的备注、修改和在节点库、策略组里的引用。要保留的节点，先在它的详情里转为本地节点。',
        [p.name, count],
      ),
      ok: tr('清理'),
      danger: true,
    );
    if (!yes) return;
    final done = await c.editor.cleanUpNodes(p.id);
    if (done == null) return;
    _say(
      [
        if (done.deleted > 0) tr('已清理 {0} 个节点', [done.deleted]),
        if (done.inUse > 0) tr('{0} 个正被当前连接使用，断开后再清理', [done.inUse]),
      ].join('；'),
    );
  }

  Future<void> delete(CatalogNode n) async {
    if (await confirmDeleteNode(context, c, n, onError: _say)) {
      _say(tr('已删除节点：{0}', [n.label]));
    }
  }
}
