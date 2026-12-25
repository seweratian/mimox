// What the home views read from a AppController: the primary selector group
// (or real Mihomo GLOBAL in global mode), its members and the nodes it can
// reach, the current selection chain, and the connect toggle.
//
// Rules:
// - The primary group is the bound one, or with none bound the target of the
//   first MATCH rule when the daemon reports it as `auto`; never GLOBAL, the
//   first Selector or the first group.
// - A reachable node deeper than a direct member is selected by the daemon
//   along the shortest path (`select` with `path`), live only.
// - Distinguish offline static preview from live Mihomo runtime state.

import '../api/client.dart';
import '../l10n/l10n.dart';
import 'controller.dart';

extension PolicyView on AppController {
  /// Connected and serving (the system proxy may still be degraded).
  bool get running => serving;

  /// A command is running, or the daemon is starting or stopping one.
  bool get working => busy || sessionSnapshot?.operation != null;

  /// The profile currently active in the session, or selected while idle.
  Profile? get currentProfile {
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

  /// Primary group status for non-GLOBAL modes: `"bound"`, `"auto"` (none
  /// bound; the target of the first MATCH rule), `"unset"`, `"missing"` or
  /// `"invalid_type"`.
  String get primaryGroupStatus {
    final byName = _groupsByName;
    if (policy != null) {
      final st = policy!.primaryGroupStatus;
      if (st == 'missing' || st == 'invalid_type' || st == 'unset') {
        return st;
      }
      if ((st == 'bound' || st == 'auto') && policy!.primaryGroup.isNotEmpty) {
        final g = byName[policy!.primaryGroup];
        if (g == null) {
          return isLiveGroups && st == 'bound' ? 'missing' : 'unset';
        }
        if (!g.selectable) return st == 'bound' ? 'invalid_type' : 'unset';
        return st;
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
  /// - In `rule`/`direct` mode: the bound Selector group (or built-in library
  ///   template primary group), or the automatic MATCH target. Returns null
  ///   when unset, missing, or invalid_type.
  /// Of a running deployment the daemon says which it is; a 3.0.x one does
  /// not, and it is worked out here as for a preview.
  ProxyGroup? get primaryGroup {
    final byName = _groupsByName;
    if (isLiveGroups) {
      if (liveGroups.primary case final name?) return byName[name];
    }
    if (runMode == 'global') {
      return byName['GLOBAL'];
    }
    final status = primaryGroupStatus;
    if (status != 'bound' && status != 'auto') return null;
    final name = savedPrimaryGroupName;
    if (name.isEmpty) return null;
    final g = byName[name];
    return g != null && g.selectable ? g : null;
  }

  /// All Selector groups that the user may explicitly bind as `primary_group`.
  /// Excludes Mihomo's runtime-synthesized GLOBAL unless declared by the profile.
  List<ProxyGroup> get selectablePrimaryGroups {
    final declaredGlobal = policy?.groups.contains('GLOBAL') ?? false;
    return [
      for (final g in proxyGroups)
        if (g.selectable && (g.name != 'GLOBAL' || declaredGlobal)) g,
    ];
  }

  /// Whether the home page shows which group its nodes belong to: a profile
  /// with several groups to choose from, in rule mode. A built-in template
  /// brings its own primary group, bound with nothing saved, which its other
  /// groups follow: there it would say nothing. Rules the library borrows
  /// come with the subscription's groups and show it.
  bool get showsHomeGroup =>
      runMode == 'rule' &&
      primaryGroup != null &&
      !(primaryGroupStatus == 'bound' &&
          (currentProfile?.primaryGroup ?? '').isEmpty) &&
      selectablePrimaryGroups.length > 1;

  /// The groups whose choices end at DIRECT now, in the profile's order. Some
  /// are meant to; the user judges that.
  List<ProxyGroup> get directGroups => [
    for (final g in selectablePrimaryGroups)
      if (chainOf(g.name).lastOrNull == 'DIRECT') g,
  ];

  /// How many groups have each group as their current choice.
  Map<String, int> get groupFollowers {
    final out = <String, int>{};
    for (final g in proxyGroups) {
      if (g.name != 'GLOBAL') out[g.current] = (out[g.current] ?? 0) + 1;
    }
    return out;
  }

  Map<String, ProxyGroup> get _groupsByName => {
    for (final g in proxyGroups) g.name: g,
  };

  /// Look up any policy group by name in the current (live or preview) set.
  ProxyGroup? groupNamed(String name) => _groupsByName[name];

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
  Map<String, CatalogNode> get _previewNodes {
    if (live) return {};
    final id = selectedProfileId;
    final d = id == null || id == libraryDetail?.profile.id
        ? libraryDetail
        : selectedProfileDetail?.profile.id == id
        ? selectedProfileDetail
        : nodeLists[id];
    if (d == null) return {};
    final nodes = <String, CatalogNode>{};
    final lib = library;
    final solo = d.profile.id == lib?.id ? soloNodeOf(lib!) : null;
    for (final n in solo == null ? d.nodes : [solo]) {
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

  /// Direct members of [primaryGroup] (direct nodes, sub-groups and built-ins
  /// such as DIRECT/REJECT), as its picker lists them.
  List<String> get homeMembers {
    final g = primaryGroup;
    if (g != null) return g.options;
    if (_isIdleUncompiledPreview) return _previewNodes.keys.toList();
    return const [];
  }

  /// Every node (not a group, not a built-in) [primaryGroup] can reach
  /// through its groups: used for globe region markers and node delay
  /// probes. The members of a load balancing group are all in use, so they
  /// are listed but cannot be chosen; see [canSelectLeaf].
  List<String> get homeLeaves => _leaves(balanced: true);

  List<String> _leaves({required bool balanced}) {
    final g = primaryGroup;
    if (g == null) {
      return _isIdleUncompiledPreview ? _previewNodes.keys.toList() : const [];
    }
    final byName = _groupsByName;
    final out = <String>[];
    final seen = <String>{};
    void walk(String name) {
      if (!seen.add(name)) return;
      final group = byName[name];
      if (group == null) {
        if (!builtinProxies.contains(name)) out.add(name);
      } else if (balanced || !group.isLoadBalance) {
        group.options.forEach(walk);
      }
    }

    walk(g.name);
    return out;
  }

  /// True when tapping the home exit control should open either the
  /// direct-member picker or the primary-group binding picker.
  bool get canOpenHomePicker =>
      homeMembers.isNotEmpty ||
      (runMode != 'global' && selectablePrimaryGroups.isNotEmpty);

  String get homePlaceholder {
    if (isDirect) return tr('直连 · 不经过节点');
    if (chosenNode == 'DIRECT') return tr('直连 · 未选择节点');
    final root = primaryGroup;
    final end = root == null
        ? null
        : _groupsByName[chainOf(root.name).lastOrNull];
    if (end != null && end.isLoadBalance) return tr('负载均衡 · 多个出口');
    if (end != null && !running) return tr('连接后由内核自动选择');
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
      if (g.options.contains(label)) {
        return canSelectDirectMember(g.name, label);
      }
      // A deeper node switches several groups: the daemon does it, live only.
      return isLiveGroups &&
          allows('session.submit') &&
          _leaves(balanced: false).contains(label);
    }
    return false;
  }

  /// Whether [pickLibraryNode] could act.
  bool get canPickLibraryNode {
    final lib = library;
    if (working || lib == null || !canActivateProfile(lib)) return false;
    return sessionSnapshot?.active?.profileId == lib.id
        ? allows('session.submit')
        : supports('selection.exit');
  }

  /// Makes [n] the exit of the node library, with the library's rules: what
  /// a tap inside the library does. An own node run alone is
  /// [useProfile] with a soloNode.
  Future<void> pickLibraryNode(CatalogNode n) async {
    final running = sessionSnapshot?.active?.profileId == library?.id;
    if (!running || library?.soloNode != null) {
      await useLibraryNode(n.id);
      if (!running || displayError != null) return;
    }
    final name = policy?.nodeIds.entries
        .where((e) => e.value == n.id)
        .firstOrNull
        ?.key;
    if (name != null && chosenNode != name) await selectLeaf(name);
  }

  /// No traffic takes a node: direct mode, where the groups keep their
  /// choices but carry nothing, or global mode with DIRECT as its exit.
  bool get isDirect =>
      runMode == 'direct' || runMode == 'global' && chosenNode == 'DIRECT';

  /// The node in use: [chosenNode], or null in direct mode and while
  /// [primaryGroup] is on DIRECT, where many subscriptions start out.
  String? get exitNode =>
      isDirect || chosenNode == 'DIRECT' ? null : chosenNode;

  /// The live or preview node resolved along [primaryGroup]'s current choice
  /// chain, or the own node an uncompiled library runs alone.
  /// Returns null when primaryGroup is unbound/missing/invalid_type, or when
  /// the chain ends at a group: LoadBalance uses several exits, and an
  /// automatic group has none before the core chose.
  String? get chosenNode {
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
    final last = chainOf(g.name).lastOrNull;
    return _groupsByName.containsKey(last) ? null : last;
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

  /// Makes [member] the exit of [primaryGroup]: a direct member with one
  /// native PUT, a deeper node by the daemon along the shortest path.
  Future<bool> selectLeaf(String member) async {
    final root = primaryGroup;
    if (root == null) return false;
    if (root.options.contains(member)) {
      return selectDirectMember(root.name, member);
    }
    if (!canSelectLeaf(member)) return false;
    await selectThrough(root.name, member);
    final chain = chainOf(root.name);
    return chain.isNotEmpty && chain.last == member;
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
      probes.delays.containsKey(name) ? (probes.delays[name] ?? -1) : null;

  /// Probes every node in [names].
  Future<void> testMany(Iterable<String> names) => probes.testAll(names);
}
