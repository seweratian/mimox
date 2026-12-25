import '../l10n/l10n.dart';

/// What a session.Fault reason says; null for none or an unknown one.
String? _causeText(String reason) {
  final at = RegExp(r'^(proxy|group|rule)\[(\d+)\]$').firstMatch(reason);
  if (at != null) {
    final kind = switch (at[1]) {
      'proxy' => tr('节点'),
      'group' => tr('策略组'),
      _ => tr('规则'),
    };
    return tr('Mihomo 校验失败，请检查第 {0} 项{1}。', [int.parse(at[2]!) + 1, kind]);
  }
  return switch (reason) {
    'port-in-use' => tr('监听端口已占用，请修改端口或退出其他代理。'),
    'engine-missing' => tr('找不到可用的内核文件，请检查安装是否完整。'),
    'engine-not-ready' => tr('内核未能启动，请检查端口占用和安全软件拦截记录。'),
    'check-timeout' => tr('配置检查超时，请检查地理数据库和远程规则集能否下载。'),
    'selection-lost' => tr('无法恢复节点选择，请检查策略组中是否仍有该节点。'),
    'lan-address' => tr('请在局域网设置中选择本机的 IPv4 地址。'),
    'plan-rejected' => tr('配置编译失败，请在配置页预览编译结果。'),
    'relay-unsupported' => tr('配置含已移除的 relay 策略组，请在配置菜单中迁移 Relay 并另存为新配置。'),
    'dns-config' => tr('DNS 配置无效，请检查订阅或覆写中的 dns 设置。'),
    'geodata' => tr('地理数据库异常，请在设置中更新地理数据。'),
    'rule-provider' => tr('规则集加载失败，请检查规则来源及网络。'),
    'group' => tr('策略组校验失败，请检查组成员和借用映射。'),
    'rejected' => tr('内核校验失败，请检查节点、策略组和规则。'),
    _ => null,
  };
}

/// Translate at render time so switching language also updates a visible error.
String describeError(String error) {
  if (error.contains('reality-opts.public-key')) {
    return tr('Reality 公钥格式无效，请检查 reality-opts.public-key。');
  }
  // "Code (reason): message", as ApiException writes it.
  final head = RegExp(r'^(\w+)(?: \(([^)]+)\))?').firstMatch(error);
  final code = head?[1] ?? '';
  final cause = _causeText(head?[2] ?? '');
  if (cause != null) return cause;
  return switch (code) {
    'ModeApplyFailed' || 'ModeApplyTimeout' => tr('模式已保存，但当前连接未切换。请重新连接。'),
    'NothingToMigrate' => tr('这个配置的源文件中没有 relay 策略组。'),
    'RelayNotMigratable' => tr('有 relay 策略组无法等价迁移，请查看预览中的原因。'),
    'ProfileInUse' => tr('连接仍在运行或切换中，请先断开再删除。'),
    'Transport' => tr('暂时无法连接后台服务，请稍后重试。'),
    'RefreshFailed' => tr('订阅更新失败，请检查网址、网络和订阅内容。'),
    'PermissionDenied' => tr('未获得 VPN 授权，请允许后重试。'),
    'Forbidden' || 'Unauthorized' => tr('当前账号没有此操作权限。'),
    'LibraryEmpty' => tr('节点库已空，请添加节点或断开连接。'),
    'RuntimeChanged' ||
    'StaleGeneration' ||
    'StaleEpoch' ||
    'Conflict' => tr('连接状态已变化，请刷新后重试。'),
    'SessionBusy' || 'Busy' => tr('正在切换连接，请稍后重试。'),
    'ProviderNodeRefused' => tr('这个动态节点不能单独复制：它要经过别的节点，或者它的来源 MimoX 读不了。'),
    'InvalidDNS' => tr('请检查 DNS 格式，必须为键值对且不能禁用 DNS'),
    'InvalidRequest' || 'invalidEdit' => tr('输入参数有误，请检查后重试。'),
    'InvalidResponse' => tr('后台返回的数据异常，请刷新重试。'),
    'InvalidSource' => tr('内容无法使用：{0}', [
      error.substring(head!.end).replaceFirst(': ', ''),
    ]),
    'SourceChanged' => tr('内容已在别处修改，请重新打开后再试。'),
    'FetchFailed' => tr('无法下载订阅，请检查网址和网络。'),
    'DeployFailed' => tr('内核部署失败，请检查内核文件、端口和目录权限。'),
    'CompileFailed' || 'PrepareFailed' => tr('配置校验失败，请检查节点和规则。'),
    'StartFailed' || 'ActivateFailed' => tr('启动失败，请检查配置和 VPN 权限。'),
    'StopFailed' ||
    'StartupCleanupFailed' ||
    'CleanupFailed' ||
    'CleanupRequired' => tr('上次连接尚未完全释放。请再点一次开关尝试断开，仍失败请重启设备。'),
    'NotFound' => tr('找不到指定的项目，请刷新后重试。'),
    _ =>
      L10n.english
          ? error
          : RegExp(r'[一-龥]').hasMatch(error)
          ? error.split(': ').last
          : tr('操作失败，请重试（{0}）', [
              RegExp(r'^[A-Za-z0-9_]{1,48}$').hasMatch(code) ? code : '—',
            ]),
  };
}
