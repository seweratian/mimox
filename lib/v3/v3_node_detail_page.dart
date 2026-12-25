// One node, as 1.0.x's node page showed it, on mimoxd's node API: what it
// is and who runs it, its remark, its parameters (the editor), the engine
// choice the daemon allows, the 待确认 flag, export as a share link and
// YAML, and deletion of an own node.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/adaptive.dart';
import '../ui/common.dart';
import '../ui/theme.dart';
import '../ui/widgets.dart' show SettingsGroup;
import 'v3_client.dart';
import 'v3_controller.dart';
import 'v3_errors.dart';
import 'v3_node_builder_page.dart';
import 'v3_node_draft.dart';
import 'v3_node_qr.dart';

class V3NodeDetailPage extends StatefulWidget {
  const V3NodeDetailPage(this.c, this.nodeId, {super.key});

  final V3Controller c;
  final String nodeId;

  @override
  State<V3NodeDetailPage> createState() => _V3NodeDetailPageState();
}

class _V3NodeDetailPageState extends State<V3NodeDetailPage> {
  V3NodeDetail? _detail;
  String? _loadError;
  V3NodeExport? _export;
  String? _exportError;

  /// The last refused action's message, shown on this page.
  String? _actionError;

  V3Controller get c => widget.c;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    if (!c.editor.canEditNodes) {
      _loadError = tr('需要管理员在节点编辑器里确认');
      return;
    }
    try {
      final d = await c.editor.nodeDetail(widget.nodeId);
      if (!mounted) return;
      setState(() {
        _detail = d;
        _loadError = null;
      });
    } on V3ApiException catch (e) {
      if (mounted) setState(() => _loadError = v3ErrorText(e.toString()));
    }
  }

  /// Runs a guarded change, then reads the node again; a refusal stays on
  /// this page.
  Future<void> _apply(Future<bool> Function() change) async {
    if (!c.editor.canEditNodes) return;
    final ok = await change();
    if (!mounted) return;
    setState(() => _actionError = ok ? null : c.displayError);
    if (ok) {
      _export = null;
      await _load();
    }
  }

  Future<void> _editRemark(V3Node n) async {
    if (!c.editor.canEditNodes) return;
    final v = await promptText(
      context,
      tr('备注'),
      initial: n.remark ?? '',
      hint: n.name,
    );
    if (v == null || !mounted) return;
    await _apply(
      () => v.trim().isEmpty
          ? c.editor.updateNode(n.id, clearRemark: true)
          : c.editor.updateNode(n.id, remark: v.trim()),
    );
  }

  Future<void> _editParams(V3NodeDetail d) async {
    if (!c.editor.canEditNodes) return;
    final saved = await Navigator.of(context).push<bool>(
      MaterialPageRoute(builder: (_) => V3NodeBuilderPage(c, editing: d)),
    );
    if (saved == true && mounted) {
      _export = null;
      await _load();
    }
  }

  Future<void> _editChainProxy(V3NodeDetail d) async {
    if (!c.editor.canEditNodes || d.mihomoSpec == null) return;
    final edit = V3NodeEdit(d);
    final picked = await showV3ChainTargetPicker(
      context,
      controller: c,
      current: edit.draft.dialerProxy.trim(),
      requireUdp: edit.draft.requiresUdpFront,
      excludeNodeId: d.node.id,
      ownerProfileId: d.node.ownerProfileId,
    );
    if (picked == null || !mounted) return;
    edit.draft
      ..dialerProxy = picked.trim()
      ..legacyFrontProxy = null
      ..normalize();
    await _apply(
      () => c.editor.updateNode(d.node.id, userPatch: (value: edit.patch())),
    );
  }

  Future<void> _exportNode() async {
    if (!c.editor.canExportNodes) return;
    try {
      final e = await c.editor.exportNode(widget.nodeId);
      if (!mounted) return;
      setState(() {
        _export = e;
        _exportError = null;
      });
    } on V3ApiException catch (e) {
      if (!mounted) return;
      setState(() {
        _export = null;
        _exportError = e.notExportable
            ? tr('这个节点只有 Xray 出站，没有 mihomo 参数，不能导出为分享链接或 YAML')
            : v3ErrorText(e.toString());
      });
    }
  }

  Future<void> _delete(V3Node n) async {
    if (!c.editor.canDeleteNodes) return;
    final yes = await confirm(
      context,
      tr('删除节点？'),
      tr('删除节点「{0}」，它在节点库和各个策略组里的引用也会删除。', [n.label]),
      ok: tr('删除'),
      danger: true,
    );
    if (!yes || !mounted) return;
    if (await c.editor.deleteNode(n.id)) {
      if (!mounted) return;
      Navigator.pop(context, true);
      snack(context, tr('已删除节点：{0}', [n.label]));
      return;
    }
    if (!mounted) return;
    setState(
      () => _actionError = c.lastErrorCode == 'ProfileInUse'
          ? tr('这个节点正被连接使用，或当前部署还没重新加载：先断开连接，或重新应用配置后再删除。')
          : c.displayError,
    );
  }

  @override
  Widget build(BuildContext context) {
    final d = _detail;
    return Scaffold(
      appBar: AppBar(title: Text(d?.node.label ?? tr('节点'))),
      body: d == null
          ? (_loadError == null
                ? const Center(child: CircularProgressIndicator())
                : Empty(
                    Icons.error_outline,
                    _loadError!,
                    action: FilledButton(
                      key: const Key('v3-node-detail-retry'),
                      onPressed: _load,
                      child: Text(tr('重试')),
                    ),
                  ))
          : AdaptiveListView(
              key: const Key('v3-node-detail'),
              padding: const EdgeInsets.only(top: 8, bottom: 24),
              children: _sections(context, d),
            ),
    );
  }

  List<Widget> _sections(BuildContext context, V3NodeDetail d) {
    final n = d.node;
    final m = Mimo.of(context);
    final effective = d.mihomoSpec == null
        ? null
        : mergePatch(d.mihomoSpec!, d.userPatch);
    final dialer = effective?['dialer-proxy'];
    final front = effective?['x-front-proxy'];
    final dialerText = dialer is String && dialer.trim().isNotEmpty
        ? dialer.trim()
        : null;
    final busy = c.busy;
    return [
      Padding(
        padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
        child: Wrap(
          spacing: 6,
          runSpacing: 6,
          children: [
            Tag(n.type),
            if (n.ipFamily.isNotEmpty) Tag(n.ipFamily),
            Tag(n.source == 'user' ? tr('自建') : tr('订阅节点')),
            Tag(
              engineLabel(n.engine),
              color: Theme.of(context).colorScheme.primary,
            ),
            if (n.needsReview) Tag(_reviewLabel(d), color: m.fair),
            if (n.stale) Tag(tr('已从订阅移除'), color: m.muted),
            if (d.userPatch != null) Tag(tr('有你的修改')),
          ],
        ),
      ),
      if (_actionError != null)
        Padding(
          padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
          child: Text(
            _actionError!,
            key: const Key('v3-node-action-error'),
            style: TextStyle(color: Theme.of(context).colorScheme.error),
          ),
        ),
      if (n.needsReview) _review(d),
      SettingsGroup(
        title: tr('备注'),
        children: [
          ListTile(
            key: const Key('v3-node-remark'),
            title: Text(n.remark ?? tr('未设置（显示原名「{0}」）', [n.name])),
            trailing: c.editor.canEditNodes
                ? const Icon(Icons.edit_outlined)
                : null,
            enabled: c.editor.canEditNodes && !busy,
            onTap: c.editor.canEditNodes ? () => _editRemark(n) : null,
          ),
        ],
      ),
      SettingsGroup(
        title: tr('编辑'),
        children: [
          ListTile(
            key: const Key('v3-node-edit-params'),
            leading: const Icon(Icons.tune_rounded),
            title: Text(tr('编辑参数')),
            subtitle: Text(
              d.mihomoSpec == null
                  ? tr('这个节点只有 Xray 出站，不能按 mihomo 参数编辑')
                  : n.source == 'user'
                  ? tr('直接修改节点')
                  : tr('修改会单独保存，订阅更新后依然生效'),
            ),
            enabled: c.editor.canEditNodes && d.mihomoSpec != null && !busy,
            onTap: c.editor.canEditNodes ? () => _editParams(d) : null,
          ),
          ListTile(
            key: const Key('v3-node-front'),
            leading: const Icon(Icons.account_tree_outlined),
            title: Text(tr('链式代理')),
            subtitle: Text(
              dialerText ??
                  (front is Map
                      ? '${front['type']}${front['tls'] == true ? ' (TLS)' : ''} '
                            '${front['server']}:${front['port']}'
                      : tr('未使用；点击选择前置节点或策略组')),
            ),
            enabled: c.editor.canEditNodes && d.mihomoSpec != null && !busy,
            onTap: c.editor.canEditNodes && d.mihomoSpec != null && !busy
                ? () => _editChainProxy(d)
                : null,
          ),
          if (d.userPatch != null && c.editor.canEditNodes)
            ListTile(
              key: const Key('v3-node-revert'),
              leading: const Icon(Icons.restore_rounded),
              title: Text(tr('还原为订阅原始值')),
              enabled: !busy,
              onTap: () => _apply(
                () => c.editor.updateNode(n.id, userPatch: (value: null)),
              ),
            ),
        ],
      ),
      if (dialerText != null ||
          front is Map ||
          d.userPatch?[chainDnsKey] != null)
        _chainDns(d),
      _engine(d),
      if (c.editor.canExportNodes) _exportGroup(m),
      if (n.stale && c.supports('node.archive'))
        SettingsGroup(
          children: [
            ListTile(
              key: const Key('v3-node-archive'),
              leading: const Icon(Icons.archive_outlined),
              title: Text(tr('转为本地节点')),
              subtitle: Text(tr('移入节点库，保留备注、收藏和自定义参数')),
              enabled: !busy,
              onTap: () async {
                await c.editor.archiveNode(n.id);
                if (!context.mounted) return;
                if (c.displayError != null) {
                  setState(() => _actionError = c.displayError);
                  return;
                }
                Navigator.pop(context, true);
                snack(context, tr('已移入节点库'));
              },
            ),
          ],
        ),
      if ((n.source == 'user' || n.stale) && c.editor.canDeleteNodes)
        SettingsGroup(
          children: [
            ListTile(
              key: const Key('v3-node-delete'),
              leading: Icon(
                Icons.delete_outline,
                color: Theme.of(context).colorScheme.error,
              ),
              title: Text(
                tr('删除'),
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
              enabled: !busy,
              onTap: () => _delete(n),
            ),
          ],
        ),
    ];
  }

  /// An own OpenVPN node imported without credentials cannot run until
  /// they are added.
  bool _needsCredentials(V3NodeDetail d) =>
      d.node.source == 'user' &&
      d.node.type == 'openvpn' &&
      d.mihomoSpec != null &&
      !V3NodeDraft.fromSpec(mergePatch(d.mihomoSpec!, d.userPatch)).ovpnHasAuth;

  String _reviewLabel(V3NodeDetail d) =>
      _needsCredentials(d) ? tr('待补凭证') : tr('待确认');

  Widget _review(V3NodeDetail d) {
    if (!c.editor.canEditNodes) {
      return SettingsGroup(
        title: _reviewLabel(d),
        children: [
          ListTile(
            title: Text(tr('需要管理员在节点编辑器里确认')),
            key: const Key('v3-node-review-readonly'),
          ),
        ],
      );
    }
    final missing = _needsCredentials(d);
    return SettingsGroup(
      title: _reviewLabel(d),
      children: [
        ListTile(
          leading: const Icon(Icons.rule_rounded),
          title: Text(
            missing
                ? tr('导入的 .ovpn 只要求了用户名和密码：先在「编辑参数」里填写用户名（或客户端证书和私钥），保存时再确认。')
                : tr('订阅更新改动了你修改过的节点，看一下参数，没问题就确认。'),
          ),
        ),
        if (missing)
          ListTile(
            key: const Key('v3-node-review-edit'),
            leading: const Icon(Icons.edit_outlined),
            title: Text(tr('去填写凭证')),
            enabled: !c.busy,
            onTap: () => _editParams(d),
          )
        else
          ListTile(
            key: const Key('v3-node-review-confirm'),
            leading: const Icon(Icons.check_circle_outline),
            title: Text(tr('确认无误')),
            enabled: !c.busy,
            onTap: () => _apply(
              () => c.editor.updateNode(d.node.id, needsReview: false),
            ),
          ),
      ],
    );
  }

  /// The chain DNS setting, read from the user's patch only: a copy in
  /// the upstream spec is not the user's (chain DNS design §3.2).
  Widget _chainDns(V3NodeDetail d) {
    final setting = readChainDns(d.userPatch?[chainDnsKey]);
    final upstreams = setting.upstreams;
    return SettingsGroup(
      title: tr('落地域名解析'),
      children: [
        ListTile(
          key: const Key('v3-node-chain-dns'),
          leading: const Icon(Icons.dns_outlined),
          title: Text(
            setting.enabled == true ? tr('经前置代理解析落地域名：开') : tr('经前置代理解析落地域名：关'),
          ),
          subtitle: Text(
            upstreams == null
                ? tr('默认上游：{0}', [chainDnsDefaults.join(tr('、'))])
                : [
                    for (final u in upstreams)
                      u.tlsName.isEmpty
                          ? u.url
                          : tr('{0}（证书名称 {1}）', [u.url, u.tlsName]),
                  ].join('\n'),
          ),
          enabled: c.editor.canEditNodes && d.mihomoSpec != null && !c.busy,
          onTap: c.editor.canEditNodes && d.mihomoSpec != null
              ? () => _editParams(d)
              : null,
        ),
      ],
    );
  }

  /// The engine choices the daemon allows this node: automatic, or one of
  /// [V3NodeDetail.usableEngines].
  Widget _engine(V3NodeDetail d) {
    final current = d.node.engine.startsWith('auto') ? 'auto' : d.node.engine;
    final choices = ['auto', ...d.usableEngines];
    if (!choices.contains(current)) choices.add(current);
    return RadioGroup<String>(
      groupValue: current,
      onChanged: (v) {
        if (!c.editor.canEditNodes || c.busy || v == null || v == current) {
          return;
        }
        _apply(() => c.editor.updateNode(d.node.id, engine: v));
      },
      child: SettingsGroup(
        title: tr('运行内核'),
        children: [
          for (final e in choices)
            RadioListTile<String>(
              key: Key('v3-node-engine-$e'),
              value: e,
              enabled:
                  c.editor.canEditNodes &&
                  !c.busy &&
                  (e == 'auto' || d.usableEngines.contains(e)),
              title: Text(engineLabel(e)),
              subtitle: e == 'auto'
                  ? Text(tr('由 MimoX 按节点参数选择内核'))
                  : d.usableEngines.contains(e)
                  ? null
                  : Text(tr('这个内核不能运行它现在的参数')),
            ),
        ],
      ),
    );
  }

  Widget _exportGroup(Mimo m) {
    final e = _export;
    return SettingsGroup(
      title: tr('导出'),
      children: [
        if (e == null)
          ListTile(
            key: const Key('v3-node-export'),
            leading: const Icon(Icons.ios_share_rounded),
            title: Text(tr('生成分享链接和 YAML')),
            subtitle: _exportError == null
                ? null
                : Text(
                    _exportError!,
                    key: const Key('v3-node-export-error'),
                    style: TextStyle(color: m.bad),
                  ),
            onTap: _exportNode,
          ),
        if (e != null) ...[
          if (e.link != null)
            ListTile(
              key: const Key('v3-node-export-link'),
              leading: const Icon(Icons.link_rounded),
              title: Text(tr('分享链接')),
              subtitle: Text(
                e.link!,
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
              ),
              trailing: const Icon(Icons.copy_rounded),
              onTap: () => copyText(context, e.link!, what: tr('链接')),
            ),
          if (e.link != null)
            ListTile(
              key: const Key('v3-node-export-qr'),
              leading: const Icon(Icons.qr_code_rounded),
              title: Text(tr('显示二维码')),
              subtitle: Text(tr('用另一台手机上的 MimoX 扫码导入')),
              onTap: () =>
                  showNodeQr(context, _detail?.node.label ?? tr('节点'), e),
            )
          else
            ListTile(
              leading: const Icon(Icons.link_off_rounded),
              title: Text(tr('这种节点没有通用的分享链接格式，可以复制 YAML')),
            ),
          if (e.lostFields.isNotEmpty)
            ListTile(
              key: const Key('v3-node-export-lost'),
              leading: Icon(Icons.warning_amber_rounded, color: m.fair),
              title: Text(
                tr('链接里放不下这些字段，对方导入后会缺失：{0}。需要完整信息请用 YAML。', [
                  e.lostFields.join(tr('、')),
                ]),
              ),
            ),
          ListTile(
            key: const Key('v3-node-export-yaml'),
            leading: const Icon(Icons.description_outlined),
            title: Text(tr('复制为 YAML')),
            subtitle: SelectableText(
              e.yaml,
              style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
            ),
            trailing: IconButton(
              key: const Key('v3-node-export-yaml-copy'),
              tooltip: tr('复制'),
              icon: const Icon(Icons.copy_rounded),
              onPressed: () => copyText(context, e.yaml, what: 'YAML'),
            ),
          ),
        ],
      ],
    );
  }
}
