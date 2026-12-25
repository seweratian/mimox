import '../api/client.dart';
import 'controller.dart';

/// The user's changes to profiles, their rules and nodes. Each reads again
/// what it changed; a refused one leaves its reason in the controller.
class CatalogEditor {
  CatalogEditor(this._c);

  final AppController _c;
  DaemonApi get _api => _c.api;

  /// Whether this client may open, edit, create, delete or export nodes:
  /// a remote viewer or operator is not offered what it would be refused.
  bool get canEditNodes =>
      _c.supports('node.detail') && _c.supports('node.update');
  bool get canCreateNodes => _c.supports('library.node');
  bool get canDeleteNodes => _c.supports('node.delete');
  bool get canCleanUpNodes => _c.supports('node.cleanup');
  bool get canExportNodes => _c.supports('node.export');
  bool get canMigrateRelay => _c.supports('profile.migrateRelay');

  /// Runs [edit] as one command; whether it succeeded.
  Future<bool> _done(Future<void> Function() edit) async {
    var ok = false;
    await _c.run(() async {
      await edit();
      ok = true;
    });
    return ok;
  }

  bool _refused(bool allowed, String operation) {
    if (!allowed) _c.refuse(operation);
    return !allowed;
  }

  // Profiles.

  /// Saves [fields] of a profile just imported; false when that failed,
  /// which leaves the profile as imported and shows no error.
  Future<bool> saveImported(
    String profileId,
    Map<String, Object?> fields,
  ) async {
    try {
      await _api.updateProfile(profileId, fields);
    } catch (_) {
      return false;
    }
    await _c.run(_c.reloadShown);
    return true;
  }

  Future<bool> updateProfile(String profileId, Map<String, Object?> fields) =>
      _done(() async {
        await _api.updateProfile(profileId, fields);
        await _c.reloadShown();
      });

  /// Binds the group the home page controls (null: none), without touching
  /// a running deployment.
  Future<bool> setPrimaryGroup(String profileId, String? group) =>
      updateProfile(profileId, {'primaryGroup': group});

  Future<bool> setRuleSource(String profileId, String? source) =>
      _done(() async {
        await _api.updateProfile(profileId, {'ruleSource': source});
        await _reloadRunning(profileId);
      });

  Future<bool> setBorrow({
    required String profileId,
    String? sourceProfileId,
    required String group,
    String? mode,
    List<String>? nodeIds,
    bool? userSet,
    bool remove = false,
  }) => _done(() async {
    await _api.setBorrow(
      profileId: profileId,
      sourceProfileId: sourceProfileId,
      group: group,
      mode: mode,
      nodeIds: nodeIds,
      userSet: userSet,
      remove: remove,
    );
    await _reloadRunning(profileId);
  });

  /// Shows the change, and applies it where [profileId] is what runs.
  Future<void> _reloadRunning(String profileId) async {
    await _c.reloadShown();
    await _c.reapply(profileId);
  }

  /// Replaces the text of a local YAML profile; how many of its rules come
  /// after MATCH, null when it was not saved. What followed, such as applying
  /// it to the session, can still have failed.
  Future<int?> saveYaml(String profileId, String revision, String text) async {
    int? unreachable;
    await _c.run(() async {
      unreachable = await _api.saveProfileYaml(profileId, revision, text);
      await _reloadRunning(profileId);
    });
    return unreachable;
  }

  /// What migrating [id]'s relay groups would do; null when the preview
  /// failed.
  Future<RelayMigration?> previewRelayMigration(String id) async {
    RelayMigration? result;
    await _c.run(() async => result = await _api.previewRelayMigration(id));
    return result;
  }

  /// Saves [id]'s migrated relay groups as a new profile named [name] and
  /// selects it; [id] itself is not changed. Null when the daemon refused
  /// it, the engine's check included.
  Future<Profile?> saveRelayMigration(String id, String name) async {
    Profile? saved;
    await _c.run(() async {
      saved = await _api.saveRelayMigration(id, name: name);
      await _c.showNewProfile(saved!.id);
    });
    return saved;
  }

  // Overrides and rules.

  Future<bool> saveOverride({
    String? id,
    String? profileId,
    required String name,
    required String kind,
    String? content,
    bool enabled = true,
    int priority = 0,
  }) => _done(() async {
    await _api.upsertOverride(
      id: id,
      profileId: profileId,
      name: name,
      kind: kind,
      content: content,
      enabled: enabled,
      priority: priority,
    );
    await _c.reloadShown();
  });

  Future<bool> deleteOverride(String id) => _done(() async {
    await _api.deleteOverride(id);
    await _c.reloadShown();
  });

  /// Runs [changes], each a transaction of its own at the daemon. Returns
  /// how many were committed, so that the page can reload and report a
  /// partial success without repeating them.
  Future<int> _each(
    String operation,
    Iterable<Future<void> Function()> changes,
  ) async {
    if (_refused(_c.supports(operation), operation)) return 0;
    var count = 0;
    await _c.run(() async {
      for (final change in changes) {
        if (_c.disposed) break;
        await change();
        count++;
        _c.preview = null;
      }
    });
    return count;
  }

  /// Programs on this machine, to pick for a process rule.
  bool get canScanPrograms => !_c.remote && _c.supports('apps.scan');
  Future<List<LocalProgram>> scanPrograms(String kind) {
    if (!canScanPrograms) throw ApiException(403, 'Forbidden', 'Local only');
    return _api.scanApps(kind, icons: true);
  }

  Future<int> saveRules(RuleSet set, List<CatalogRule> rows, {bool? active}) =>
      _each('${set.operation}.upsert', [
        for (final row in rows) () => _api.saveRule(set, row, active: active),
      ]);

  Future<int> deleteRule(RuleSet set, String id) =>
      _each('${set.operation}.delete', [() => _api.deleteRule(set, id)]);

  Future<int> reorderRules(RuleSet set, List<CatalogRule> rows) =>
      _each('${set.operation}.reorder', [
        () => _api.orderRules(
          set,
          [for (final row in rows) row.id!],
          profileId: rows.first.profileId,
          position: rows.first.position,
        ),
      ]);

  Future<int> addMembers(
    String profileId,
    String group,
    String kind,
    List<String> values,
    String position,
  ) => _each('addition.add', [
    for (final value in values)
      () => _api.addMember(profileId, group, kind, value, position),
  ]);

  Future<int> removeMember(String id) =>
      _each('addition.delete', [() => _api.removeMember(id)]);

  // Nodes.

  /// For the node editor; a failure reaches the caller.
  Future<NodeDetail> nodeDetail(String nodeId) async {
    if (_refused(canEditNodes, 'node.detail')) {
      throw ApiException(403, 'Forbidden', 'node.detail is not permitted');
    }
    return _api.nodeDetail(nodeId);
  }

  /// `409 NotExportable` reaches the caller for an Xray-only node.
  Future<NodeExport> exportNode(String nodeId) async {
    if (_refused(canExportNodes, 'node.export')) {
      throw ApiException(403, 'Forbidden', 'node.export is not permitted');
    }
    return _api.exportNode(nodeId);
  }

  Future<bool> updateNode(
    String nodeId, {
    String? remark,
    bool clearRemark = false,
    bool? favorite,
    bool? hidden,
    ({Map<String, Object?>? value})? userPatch,
    String? engine,
    bool? needsReview,
  }) async {
    if (_refused(canEditNodes, 'node.update')) return false;
    Object? reloadError;
    final ok = await _done(() async {
      await _api.updateNode(
        nodeId,
        remark: remark,
        clearRemark: clearRemark,
        favorite: favorite,
        hidden: hidden,
        userPatch: userPatch,
        engine: engine,
        needsReview: needsReview,
      );
      // A failed read must not report a committed write as failed: the
      // caller must not repeat what the daemon already saved.
      try {
        await _c.loadProfiles();
      } catch (e) {
        reloadError = e;
      }
    });
    if (reloadError != null) _c.fail('RefreshFailed', '$reloadError');
    return ok;
  }

  /// Stores a node filled in by hand ([pick]: also in the library); false on
  /// failure.
  Future<bool> createNode(
    Map<String, Object?> spec, {
    String? engine,
    required bool pick,
  }) async {
    if (_refused(canCreateNodes, 'library.node')) return false;
    var ok = false;
    await _c.editCatalog(library: pick, () async {
      await _api.createLibraryNode(spec, engine: engine, pick: pick);
      ok = true;
    });
    return ok;
  }

  Future<void> archiveNode(String nodeId) =>
      _c.editCatalog(library: true, () => _api.archiveNode(nodeId));

  /// Deletes an own or stale node; false on failure (`ProfileInUse` while a
  /// session holds it).
  Future<bool> deleteNode(String nodeId) async {
    if (_refused(canDeleteNodes, 'node.delete')) return false;
    var ok = false;
    await _c.editCatalog(() async {
      await _api.deleteNode(nodeId);
      ok = true;
    });
    return ok;
  }

  /// Deletes the nodes [profileId]'s source no longer has; null on failure.
  Future<({int deleted, int inUse})?> cleanUpNodes(String profileId) async {
    if (_refused(canCleanUpNodes, 'node.cleanup')) return null;
    ({int deleted, int inUse})? result;
    await _c.editCatalog(() async {
      result = await _api.cleanUpNodes(profileId);
    });
    return result;
  }

  /// Available policy groups and nodes that can serve as a `dialer-proxy`
  /// front hop. Leaves out [excludeNodeId], hidden/stale/review nodes, and
  /// HTTP-only nodes when [requireUdp] is true.
  Future<
    ({
      List<String> groups,
      List<({String name, String type, String source})> nodes,
    })
  >
  dialerTargets({
    String? excludeNodeId,
    String? ownerProfileId,
    bool requireUdp = false,
  }) async {
    final groups = <String>{for (final g in _c.proxyGroups) g.name.trim()};
    final nodes = <String, ({String name, String type, String source})>{};
    final owner = ownerProfileId ?? _c.selectedProfileId;
    final byId = {for (final p in _c.profiles) p.id: p};
    // A name found twice belongs to the first of these.
    final order = {
      ownerProfileId,
      _c.library?.id,
      _c.selectedProfileId,
      ...byId.keys,
    };
    for (final profile in order.map((id) => byId[id]).nonNulls) {
      final detail = await _detailOf(profile.id);
      if (detail == null) continue;
      if (profile.id == owner) {
        groups.addAll(detail.groups.map((g) => g.trim()));
      }
      for (final n in [...detail.ownNodes, ...detail.nodes]) {
        if (n.id == excludeNodeId) continue;
        if (n.hidden || n.stale || n.needsReview) continue;
        if (requireUdp && n.type.toLowerCase() == 'http') continue;
        final name = n.label.trim();
        if (name.isEmpty) continue;
        nodes[name] ??= (name: name, type: n.type, source: profile.name);
      }
    }
    groups.removeAll(const ['', 'GLOBAL']);
    return (groups: groups.toList(), nodes: nodes.values.toList());
  }

  /// The detail of a profile as shown, else read now; null when it cannot be.
  Future<ProfileDetail?> _detailOf(String id) async {
    for (final shown in [
      _c.selectedProfileDetail,
      _c.libraryDetail,
      _c.nodeLists[id],
    ]) {
      if (shown?.profile.id == id) return shown;
    }
    if (!_c.allows('profile.detail')) return null;
    try {
      return await _api.profileDetail(id);
    } catch (_) {
      return null;
    }
  }
}
