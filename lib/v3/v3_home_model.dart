// What the home views read from a V3Controller: the exit group, the node it
// leads to, and the connect toggle. Read-only, except [selectLeaf] and
// [togglePower], which go through the controller's own commands.

import 'dart:collection';

import '../l10n/l10n.dart';
import 'v3_client.dart';
import 'v3_controller.dart';

/// mihomo's own outbounds: never shown as nodes.
const _builtin = {'DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'COMPATIBLE'};

extension V3Home on V3Controller {
  /// Connected and serving (the system proxy may still be degraded).
  bool get running => serving;

  /// A command is running, or the daemon is starting or stopping one.
  bool get working => busy || sessionSnapshot?.operation != null;

  /// The group the home page shows as the exit: the first one the user can
  /// choose in, after mihomo's synthetic GLOBAL.
  V3ProxyGroup? get primaryGroup {
    final byName = _groupsByName;
    if (!live && policy != null && runMode != 'global') {
      final root = byName[policy!.primary];
      if (root != null) return root;
    }
    final global = byName['GLOBAL'];
    if (global != null) {
      // The API sorts by name. Mihomo's GLOBAL members retain profile order.
      final target = byName[global.current];
      if (runMode == 'global') {
        return target != null && target.selectable ? target : global;
      }
      if (hostBridge != null && target != null && target.selectable) {
        return target;
      }
      for (final name in global.options) {
        final group = byName[name];
        if (group != null && group.selectable && name != 'GLOBAL') return group;
      }
    }
    final groups = proxyGroups.where((g) => g.name != 'GLOBAL');
    return groups.where((g) => g.selectable).firstOrNull ?? groups.firstOrNull;
  }

  Map<String, V3ProxyGroup> get _groupsByName => {
    for (final g in proxyGroups) g.name: g,
  };

  /// Follows [group]'s current choice down to a node
  /// ("节点选择 → 自动选择 → 香港 01").
  List<String> chainOf(String group) {
    final byName = _groupsByName;
    final out = <String>[];
    String? cur = byName[group]?.current;
    while (cur != null && cur.isNotEmpty && !out.contains(cur)) {
      out.add(cur);
      cur = byName[cur]?.current;
    }
    return out;
  }

  // Before the engine starts, use the detail of the selected profile only.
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

  List<String> get homeLeaves {
    final g = primaryGroup;
    return g == null ? _previewNodes.keys.toList() : leavesOf(g.name);
  }

  String get homePlaceholder {
    if (running) return '-';
    final count = homeLeaves.length;
    return count == 0 ? tr('连接后显示') : tr('{0} 个节点', [count]);
  }

  bool canSelectLeaf(String label) {
    if (working) return false;
    if (primaryGroup != null) {
      return allows(live ? 'session.submit' : 'selection.set');
    }
    final n = _previewNodes[label];
    return n != null &&
        n.source == 'user' &&
        library != null &&
        canActivateProfile(library!, soloNode: n.id);
  }

  /// The live exit, or an explicitly selected own node before connection.
  String? get exitNode {
    final g = primaryGroup;
    if (g == null) {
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

  /// Every node (not a group, not DIRECT / REJECT) reachable from [group].
  List<String> leavesOf(String group) {
    final byName = _groupsByName;
    final out = <String>[];
    final seen = <String>{};
    void walk(String name) {
      if (!seen.add(name)) return;
      final g = byName[name];
      if (g == null) {
        if (!_builtin.contains(name)) out.add(name);
        return;
      }
      g.options.forEach(walk);
    }

    walk(group);
    return out;
  }

  /// Makes [leaf] the primary group's exit, choosing along the shortest path
  /// of groups that leads to it ("节点选择 → 香港 → HK 01"). Groups that take
  /// no manual choice are left as they are.
  Future<bool> selectLeaf(String leaf) async {
    final root = primaryGroup;
    if (root == null) {
      if (!canSelectLeaf(leaf)) return false;
      final id = _previewNodes[leaf]!.id;
      await useProfile(library!.id, soloNode: id);
      return library?.soloNode == id;
    }
    final byName = _groupsByName;
    final prev = <String, String>{};
    final queue = Queue<String>()..add(root.name);
    final seen = {root.name};
    while (queue.isNotEmpty) {
      final cur = queue.removeFirst();
      if (cur == leaf) break;
      final g = byName[cur]!;
      // An automatic group can only route to its actual current member.
      for (final m in g.selectable ? g.options : [g.current]) {
        if (!seen.add(m)) continue;
        prev[m] = cur;
        if (byName.containsKey(m) || m == leaf) queue.add(m);
      }
    }
    if (!prev.containsKey(leaf)) return false;
    final steps = <(String, String)>[];
    for (var n = leaf; prev[n] != null; n = prev[n]!) {
      final parent = prev[n]!;
      if (byName[parent]!.current != n) steps.add((parent, n));
    }
    // Innermost first. A failed step aborts the entire command.
    if (steps.isNotEmpty) await selectPath(steps);
    return exitNode == leaf;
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
