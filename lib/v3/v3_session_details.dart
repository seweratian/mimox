// The session in detail, under the dashboard: connection controls, the
// resources, the privileged capture and the system proxy with its repair.

import 'package:material_ui/material_ui.dart';

import '../l10n/l10n.dart';
import '../ui/common.dart' show fmtBytes, fmtRate;
import 'v3_client.dart';
import 'v3_controller.dart';
import 'takeover_modes.dart';
import 'v3_widgets.dart';

class V3SessionDetails extends StatelessWidget {
  const V3SessionDetails(this.c, {super.key});

  final V3Controller c;

  @override
  Widget build(BuildContext context) {
    final s = c.sessionSnapshot;
    if (s == null) return Center(child: Text(tr('正在读取会话...')));
    final active = s.active;
    final proxy = s.systemProxy;
    final privileged = s.privileged;
    final privCaps = c.localCapture;
    final supported = c.capabilities.systemProxySupported;
    final profile = c.profiles.where((p) => p.id == active?.profileId);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        V3Section(
          title: tr('连接'),
          children: [
            Text(
              v3StatusLabel(s.status),
              key: const Key('v3-status'),
              style: Theme.of(context).textTheme.headlineSmall,
            ),
            if (active != null) ...[
              const SizedBox(height: 4),
              Text(
                tr('配置：{0}', [
                  profile.isEmpty ? active.profileId : profile.first.name,
                ]),
              ),
              Text(tr('本机代理：127.0.0.1:{0}', [active.mixedPort])),
              if (c.telemetry.traffic != null ||
                  c.telemetry.connections != null)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Wrap(
                    key: const Key('v3-overview-traffic'),
                    spacing: 16,
                    runSpacing: 4,
                    children: [
                      Text(
                        tr('速率：↑ {0}  ↓ {1}', [
                          fmtRate(c.telemetry.traffic?.upBytes ?? 0),
                          fmtRate(c.telemetry.traffic?.downBytes ?? 0),
                        ]),
                      ),
                      Text(
                        tr('累计流量：↑ {0}  ↓ {1}', [
                          fmtBytes(
                            c.telemetry.connections?.uploadTotalBytes ?? 0,
                          ),
                          fmtBytes(
                            c.telemetry.connections?.downloadTotalBytes ?? 0,
                          ),
                        ]),
                      ),
                    ],
                  ),
                ),
            ],
            if (s.fault != null) ...[
              const SizedBox(height: 4),
              Text(
                '${s.fault!.code}: ${s.fault!.message}',
                style: TextStyle(color: Theme.of(context).colorScheme.error),
              ),
            ],
            const SizedBox(height: 12),
            _ConnectControls(c),
          ],
        ),
        if (s.pendingApply)
          Card(
            margin: const EdgeInsets.only(bottom: 12),
            child: ListTile(
              leading: const Icon(Icons.system_update_alt),
              title: Text(tr('订阅已更新，应用后生效')),
              trailing: FilledButton.tonal(
                onPressed: c.busy || !c.allows('session.submit')
                    ? null
                    : c.applyPending,
                child: Text(tr('立即应用')),
              ),
            ),
          ),
        Wrap(
          spacing: 12,
          runSpacing: 12,
          children: [
            V3ResourceCard(title: tr('内核'), resource: s.core),
            V3ResourceCard(
              key: const Key('v3-sysproxy-card'),
              title: c.forceSystemProxy
                  ? tr('VPN 接管')
                  : c.remote
                  ? tr('网关接管 / 系统代理')
                  : tr('系统代理'),
              resource: proxy,
            ),
            if (privileged != null)
              V3ResourceCard(
                key: const Key('v3-privileged-card'),
                title: tr('特权流量接管'),
                resource: privileged,
              ),
          ],
        ),
        const SizedBox(height: 12),
        if (privCaps != null &&
            (privCaps.canTun ||
                privCaps.canProxify ||
                privileged?.requested == true))
          _PrivilegedSection(
            key: const Key('v3-privileged-section'),
            controller: c,
            caps: privCaps,
            resource: privileged,
            active: active != null,
          ),
        if ((supported &&
                !c.forceSystemProxy &&
                c.allows('session.setSystemProxy')) ||
            proxy.needsRepair)
          V3Section(
            title: c.forceSystemProxy
                ? tr('VPN 接管')
                : c.remote
                ? tr('网关接管 / 系统代理')
                : tr('系统代理'),
            children: [
              SwitchListTile(
                key: const Key('v3-sysproxy-switch'),
                contentPadding: EdgeInsets.zero,
                title: Text(c.remote ? tr('开启路由器的网关接管') : tr('设置为系统代理')),
                subtitle: Text(
                  c.forceSystemProxy
                      ? tr('Android VPN 模式下自动接管系统流量')
                      : c.remote && supported
                      ? tr('作用于远程路由器，不影响本机')
                      : supported
                      ? tr('连接后让浏览器等程序经由 MimoX')
                      : tr('这个平台暂不支持由 MimoX 设置系统代理'),
                ),
                value: proxy.requested,
                onChanged:
                    c.forceSystemProxy ||
                        !supported ||
                        active == null ||
                        c.busy ||
                        !c.allows('session.setSystemProxy')
                    ? null
                    : c.setSystemProxy,
              ),
              if (proxy.needsRepair || s.fault?.code == 'ExternalConflict') ...[
                const SizedBox(height: 8),
                Text(
                  c.forceSystemProxy
                      ? tr('VPN 权限被其他应用接管或已撤销，请选择如何处理：')
                      : tr('另一个程序修改了系统代理，MimoX 没有覆盖它。请选择如何处理：'),
                ),
                const SizedBox(height: 8),
                Wrap(
                  spacing: 8,
                  runSpacing: 8,
                  children: [
                    FilledButton(
                      key: const Key('v3-repair-restore'),
                      onPressed:
                          c.busy || !c.allows('session.repairSystemProxy')
                          ? null
                          : () => c.repairSystemProxy(restore: true),
                      child: Text(
                        c.forceSystemProxy ? tr('释放 VPN') : tr('恢复原代理'),
                      ),
                    ),
                    OutlinedButton(
                      key: const Key('v3-repair-keep'),
                      onPressed:
                          c.busy || !c.allows('session.repairSystemProxy')
                          ? null
                          : () => c.repairSystemProxy(restore: false),
                      child: Text(tr('保留当前')),
                    ),
                  ],
                ),
              ],
            ],
          ),
      ],
    );
  }
}

class _PrivilegedSection extends StatelessWidget {
  const _PrivilegedSection({
    super.key,
    required this.controller,
    required this.caps,
    required this.resource,
    required this.active,
  });

  final V3Controller controller;
  final V3PrivilegedCapabilities caps;
  final V3Resource? resource;
  final bool active;

  String _reasonHint(String code) => switch (code) {
    'ServiceNotInstalled' => tr('未安装或未运行 mimox-svc 特权服务'),
    'AccessDenied' => tr('无权访问 mimox-svc 管道（请以安装服务的账户运行）'),
    'ProtocolMismatch' => tr('mimox-svc 协议版本不兼容，请更新服务'),
    'DriverUnavailable' => tr('未检测到 Windows Packet Filter (NDIS) 驱动'),
    _ => code,
  };

  @override
  Widget build(BuildContext context) {
    final current = v3PrivilegedMode(resource);
    final scheme = Theme.of(context).colorScheme;
    final canOff = active || current != 'off';
    final modes = [
      ('off', tr('关闭'), canOff),
      if (caps.canTun) ('tun', tr('全局 TUN'), active),
      if (caps.canTun) ('tun_only', tr('仅规则进程 TUN'), active),
      if (caps.canProxify) ('proxify', tr('进程代理 (NDIS)'), active),
    ];
    return V3Section(
      title: tr('特权流量接管'),
      children: [
        Text(
          caps.serviceAvailable
              ? tr('服务状态：已连接（协议 v{0}）', [
                  caps.serviceVersion.isEmpty ? '?' : caps.serviceVersion,
                ])
              : tr('服务状态：不可用（{0}）', [_reasonHint(caps.reason)]),
        ),
        if (caps.canProxify) Text(tr('NDIS 驱动：已就绪')),
        if (caps.reason.isNotEmpty && caps.serviceAvailable)
          Text(_reasonHint(caps.reason), style: TextStyle(color: scheme.error)),
        if (resource?.reason != null &&
            resource!.reason!.code != caps.reason) ...[
          const SizedBox(height: 4),
          Text(
            '${resource!.reason!.code}: ${resource!.reason!.message}',
            style: TextStyle(color: scheme.error),
          ),
        ],
        const SizedBox(height: 8),
        Wrap(
          spacing: 8,
          runSpacing: 8,
          children: [
            for (final (mode, label, enabled) in modes)
              ChoiceChip(
                key: Key('v3-priv-$mode'),
                label: Text(label),
                selected: current == mode,
                onSelected:
                    enabled &&
                        !controller.busy &&
                        mode != current &&
                        controller.allows('session.set_privileged')
                    ? (_) => controller.setPrivilegedMode(mode)
                    : null,
              ),
          ],
        ),
        if (!active && caps.serviceAvailable) ...[
          const SizedBox(height: 6),
          Text(tr('连接后再切换特权模式'), style: Theme.of(context).textTheme.bodySmall),
        ],
      ],
    );
  }
}

class _ConnectControls extends StatefulWidget {
  const _ConnectControls(this.c);

  final V3Controller c;

  @override
  State<_ConnectControls> createState() => _ConnectControlsState();
}

class _ConnectControlsState extends State<_ConnectControls> {
  bool _withProxy = false;

  @override
  Widget build(BuildContext context) {
    final c = widget.c;
    final s = c.sessionSnapshot!;
    final live = s.active != null;
    final runnable = c.profiles.where(c.isRunnable).toList();
    final target = runnable
        .where((p) => p.id == c.selectedProfileId)
        .firstOrNull
        ?.id;
    final supported = c.capabilities.systemProxySupported;
    final canSubmit = c.allows('session.submit');
    return Wrap(
      spacing: 12,
      runSpacing: 8,
      crossAxisAlignment: WrapCrossAlignment.center,
      children: [
        if (runnable.isEmpty)
          Text(tr('先在“配置”页导入订阅或文件'))
        else
          DropdownButton<String>(
            value: target,
            onChanged: c.busy ? null : (id) => c.selectProfile(id!),
            items: [
              for (final p in runnable)
                DropdownMenuItem(value: p.id, child: Text(p.name)),
            ],
          ),
        if (!live && supported && !c.forceSystemProxy)
          FilterChip(
            label: Text(tr('同时设为系统代理')),
            selected: _withProxy,
            onSelected: (v) => setState(() => _withProxy = v),
          ),
        FilledButton.icon(
          key: const Key('v3-connect'),
          icon: Icon(live ? Icons.swap_horiz : Icons.power_settings_new),
          label: Text(live ? tr('切换') : tr('连接')),
          onPressed: target == null || c.busy || !canSubmit
              ? null
              : () => c.connect(
                  target,
                  systemProxy: c.forceSystemProxy
                      ? true
                      : (!live && _withProxy ? true : null),
                ),
        ),
        if (live || s.status != 'Idle')
          OutlinedButton.icon(
            key: const Key('v3-disconnect'),
            icon: const Icon(Icons.stop_circle_outlined),
            label: Text(tr('断开')),
            onPressed: c.busy || !canSubmit ? null : c.disconnect,
          ),
      ],
    );
  }
}
