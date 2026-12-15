// What the home views read from a V3Controller: the explicitly bound primary
// selector group (or real Mihomo GLOBAL in global mode), its direct members
// (Plan A), the current selection chain, and the connect toggle.
//
// Native-First rules:
// - Never guess a primary group from GLOBAL, first Selector, or first group.
// - Never recursively flatten nested groups into leaves or batch-edit them via BFS.
// - Distinguish offline static preview from live Mihomo runtime state.

import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';

/// mihomo's own outbounds: never shown as proxy nodes on the globe.
const _builtin = {'DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'COMPATIBLE'};

extension V3Home on V3Controller {
  /// Connected and serving (the system proxy may still be degraded).
  bool get running => serving;

  /// A command is running, or the daemon is starting or stopping one.
  bool get working => busy || sessionSnapshot?.operation != null;

  /// The profile currently active in the session, or selected while idle.
  V3Profile? get currentProfile {
    final id = sessionSnapshot?.active?.profileId ?? selectedProfileId;
    if (id == null) return null;
    return profiles.where((p) => p.id == id).firstOrNull;
  }

  /// Saved primary group name from preview or profile metadata (even if
  /// currently missing or invalid_type so the UI can explain why it broke).
  String get savedPrimaryGroupName {
    if (policy != null && policy!.primaryGroup.isNotEmpty) {
      return policy!.primaryGroup;
    }
    return currentProfile?.primaryGroup ?? '';
  }

  /// Four-state primary group binding status for non-GLOBAL modes:
  /// `"bound"` | `"unset"` | `"missing"` | `"invalid_type"`.
  String get primaryGroupStatus {
    final byName = _groupsByName;
    if (policy != null) {
      final st = policy!.primaryGroupStatus;
      if (st == 'missing' || st == 'invalid_type' || st == 'unset') {
        return st;
      }
      if (st == 'bound' && policy!.primaryGroup.isNotEmpty) {
        final g = byName[policy!.primaryGroup];
        if (g == null) return isLiveGroups ? 'missing' : 'unset';
        if (!g.selectable) return 'invalid_type';
        return 'bound';
      }
      return 'unset';
    }
    final saved = currentProfile?.primaryGroup;
    if (saved == null || saved.isEmpty) return 'unset';
    final g = byName[saved];
    if (g == null) return proxyGroups.isEmpty ? 'unset' : 'missing';
    if (!g.selectable) return 'invalid_type';
    return 'bound';
  }

  /// The group controlled by the home page:
  /// - In `global` mode: the real Mihomo `GLOBAL` group (never confused with primary_group).
  /// - In `rule`/`direct` mode: ONLY the explicitly bound Selector group (or
  ///   built-in library template primary group). Returns null when unset,
  ///   missing, or invalid_type — NEVER guesses.
  V3ProxyGroup? get primaryGroup {
    final byName = _groupsByName;
    if (runMode == 'global') {
      return byName['GLOBAL'];
    }
    if (primaryGroupStatus != 'bound') return null;
    final name = savedPrimaryGroupName;
    if (name.isEmpty) return null;
    final g = byName[name];
    return g != null && g.selectable ? g : null;
  }

  /// All Selector groups that the user may explicitly bind as `primary_group`.
  /// Excludes Mihomo's runtime-synthesized GLOBAL unless declared by the profile.
  List<V3ProxyGroup> get selectablePrimaryGroups {
    final declaredGlobal = policy?.groups.contains('GLOBAL') ?? false;
    return [
      for (final g in proxyGroups)
        if (g.selectable && (g.name != 'GLOBAL' || declaredGlobal)) g,
    ];
  }

  Map<String, V3ProxyGroup> get _groupsByName => {
    for (final g in proxyGroups) g.name: g,
  };

  /// Look up any policy group by name in the current (live or preview) set.
  V3ProxyGroup? groupNamed(String name) => _groupsByName[name];

  /// Follows [group]'s current choice down to a leaf/built-in
  /// ("节点选择 → 自动选择 → 香港 01"). Distinct from `/connections` actual
  /// connection chains. Stops cleanly on LoadBalance (no single current exit).
  List<String> chainOf(String group) {
    final byName = _groupsByName;
    final out = <String>[];
    final root = byName[group];
    if (root == null || root.isLoadBalance) return out;
    String? cur = root.current;
    while (cur != null && cur.isNotEmpty && !out.contains(cur)) {
      out.add(cur);
      final next = byName[cur];
      if (next == null || next.isLoadBalance) break;
      cur = next.current;
    }
    return out;
  }

  // Before the engine starts and when no compiled policy groups exist yet
  // (e.g., idle node library preview), expose the library's nodes by name.
  Map<String, V3Node> get _previewNodes {
    if (live) return {};
    final id = selectedProfileId;
    final d = id == null || id == libraryDetail?.profile.id
        ? libraryDetail
        : selectedProfileDetail?.profile.id == id
        ? selectedProfileDetail
        : nodeLists[id];
    if (d == null) return {};
    final nodes = <String, V3Node>{};
    for (final n in [
      ...d.nodes,
      ...d.ownNodes.where(
        (n) => d.nodes.isEmpty || n.id == d.profile.soloNode && !n.inLibrary,
      ),
    ]) {
      if (n.hidden || n.stale || n.needsReview) continue;
      var label = n.name;
      while (nodes.containsKey(label)) {
        label = '$label (#${n.id})';
      }
      nodes[label] = n;
    }
    return nodes;
  }

  /// True when disconnected and no compiled policy groups exist yet (pre-compile
  /// catalog preview or daemon without `compile.preview`). Never used when
  /// compiled policy groups exist with an unbound/missing/invalid primaryGroup.
  bool get _isIdleUncompiledPreview =>
      !live && primaryGroup == null && policy == null && proxyGroups.isEmpty;

  /// Plan A direct members of [primaryGroup] (includes direct nodes, sub-groups,
  /// and built-ins such as DIRECT/REJECT). Never recursively flattens sub-groups.
  List<String> get homeMembers {
    final g = primaryGroup;
    if (g != null) return g.options;
    if (_isIdleUncompiledPreview) return _previewNodes.keys.toList();
    return const [];
  }

  /// Direct node members of [primaryGroup] (excluding sub-groups and built-ins),
  /// used for globe region markers and node-level delay probes. Never flattens
  /// nested groups.
  List<String> get homeLeaves {
    final g = primaryGroup;
    if (g == null) {
      return _isIdleUncompiledPreview ? _previewNodes.keys.toList() : const [];
    }
    final byName = _groupsByName;
    return [
      for (final m in g.options)
        if (!_builtin.contains(m) && !byName.containsKey(m)) m,
    ];
  }

  /// True when tapping the home exit control should open either the Plan A
  /// direct-member picker or the primary-group binding picker.
  bool get canOpenHomePicker =>
      homeMembers.isNotEmpty ||
      (runMode != 'global' && selectablePrimaryGroups.isNotEmpty);

  String get homePlaceholder {
    if (runMode == 'global') {
      return running ? 'GLOBAL' : tr('连接后操作 GLOBAL');
    }
    switch (primaryGroupStatus) {
      case 'missing':
        return tr('主组「{0}」已失效', [savedPrimaryGroupName]);
      case 'invalid_type':
        return tr('主组「{0}」不可手动选择', [savedPrimaryGroupName]);
      case 'unset':
        if (_isIdleUncompiledPreview) {
          final count = _previewNodes.length;
          return count == 0 ? tr('连接后显示') : tr('{0} 个节点', [count]);
        }
        return selectablePrimaryGroups.isNotEmpty
            ? tr('点击绑定首页控制组')
            : tr('未绑定首页控制组');
      default:
        if (running) return '-';
        final count = homeMembers.length;
        return count == 0 ? tr('连接后显示') : tr('{0} 个选项', [count]);
    }
  }

  /// Whether [member] can be selected directly in [groupName] via a single
  /// native Mihomo PUT /proxies/{groupName} (or offline Catalog remember).
  bool canSelectDirectMember(String groupName, String member) {
    if (working) return false;
    final g = _groupsByName[groupName];
    if (g == null || !g.options.contains(member)) return false;
    if (g.isLoadBalance) return false;
    if (g.isAutoGroup) {
      // Pinning automatic groups (URLTest/Fallback) requires a live Mihomo engine.
      return isLiveGroups && allows('session.submit');
    }
    if (!g.selectable) return false;
    return allows(live ? 'session.submit' : 'selection.set');
  }

  bool canSelectLeaf(String label) {
    if (working) return false;
    final g = primaryGroup;
    if (g != null) {
      return canSelectDirectMember(g.name, label);
    }
    if (!_isIdleUncompiledPreview) return false;
    final n = _previewNodes[label];
    return n != null &&
        n.source == 'user' &&
        library != null &&
        canActivateProfile(library!, soloNode: n.id);
  }

  /// The live or preview exit resolved along [primaryGroup]'s current choice
  /// chain, or an explicitly selected own node for an uncompiled library.
  /// Returns null when primaryGroup is unbound/missing/invalid_type or
  /// LoadBalance.
  String? get exitNode {
    final g = primaryGroup;
    if (g == null) {
      if (!_isIdleUncompiledPreview) return null;
      if (selectedProfileId != null && selectedProfileId != library?.id) {
        return null;
      }
      final solo = library?.soloNode;
      if (solo == null) return null;
      return _previewNodes.entries
          .where((e) => e.value.id == solo)
          .firstOrNull
          ?.key;
    }
    final chain = chainOf(g.name);
    return chain.isEmpty ? null : chain.last;
  }

  /// Selects a single direct member of [groupName] via native Mihomo API
  /// (never modifies other groups or traverses BFS paths).
  Future<bool> selectDirectMember(String groupName, String member) async {
    if (!canSelectDirectMember(groupName, member)) return false;
    await selectProxy(groupName, member);
    final updated = _groupsByName[groupName];
    return updated != null &&
        (updated.current == member || updated.fixed == member);
  }

  /// Selects a direct member of [primaryGroup] (Plan A), or picks an own node
  /// for an uncompiled idle library. Never flattens or batch-modifies nested
  /// groups via BFS.
  Future<bool> selectLeaf(String member) async {
    final root = primaryGroup;
    if (root == null) {
      if (!canSelectLeaf(member)) return false;
      final id = _previewNodes[member]!.id;
      await useProfile(library!.id, soloNode: id);
      return library?.soloNode == id;
    }
    return selectDirectMember(root.name, member);
  }

  /// Null while it cannot act: a command runs, nothing to start, or this
  /// client's role may not submit.
  void Function()? get togglePower {
    if (working || !allows('session.submit')) return null;
    final s = sessionSnapshot;
    if (s != null && (s.active != null || s.status != 'Idle')) {
      return disconnect;
    }
    final target = profiles
        .where((p) => p.id == selectedProfileId && isRunnable(p))
        .firstOrNull;
    if (target == null) return null;
    return () => connect(target.id);
  }

  /// A node's delay as the pills show it: null untested, -1 failed.
  int? delayOf(String name) =>
      delays.containsKey(name) ? (delays[name] ?? -1) : null;

  /// Probes every node in [names].
  Future<void> testMany(Iterable<String> names) => testBatch(names);
}
