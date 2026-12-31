'use strict';
'require baseclass';
'require rpc';
'require ui';
'require view.mimox.workspace as workspace';

// What the simple page (luci-status.js) and the full-screen panel
// (luci-panel.js) share. Every action is a ubus call that rpcd checks
// against luci-app-mimox.json before mimoxctl runs it.

// nobatch: a slow call must not hold back the replies of others.
function method(name, params, nobatch) {
	return rpc.declare({ object: 'mimox', method: name, params: params || [], nobatch: nobatch });
}
// epoch is the catalog this page's IDs come from. A restore replaces the
// catalog and can give an ID to something else, so calls about an ID state it.
var epoch = '';
function about(name, params, nobatch) {
	var call = method(name, params.concat('epoch'), nobatch);
	return function() {
		var args = params.map(function(p, i) { return this[i]; }, arguments);
		return call.apply(null, args.concat(epoch));
	};
}
var actions = {
	select_path: about('select_path', ['id', 'group', 'member']),
	unpin: about('unpin', ['id', 'group']),
	raw_full: about('raw_full', ['id']),
	profile_source: about('profile_source', ['body']),
	close_one: about('close_one', ['connection']),
	dns_probe: about('dns_probe', ['id']),
	library_ensure: about('library_ensure', ['body']),
	relay_save: about('relay_save', ['body']),
	relay_preview: about('relay_preview', ['body']),
	unpick: about('unpick', ['id']),
	exit_pick: about('exit_pick', ['body']),
	provider_copy: about('provider_copy', ['body']),
	locations: about('locations', []),
	diagnostics: about('diagnostics', []),
	raw_preview: about('raw_preview', ['id']),
	hello: about('hello', []),
	dns_guard: about('dns_guard', []),
	udp_health: about('udp_health', []),
	memory: about('memory', []),
	library_order: about('library_order', [ 'body' ]),
	rule_order: about('rule_order', [ 'body' ]),
	dav_restore: about('dav_restore', [ 'body' ]),
	dav_upload: about('dav_upload', [ 'body' ]),
	dav_list: about('dav_list', [ 'body' ]),
	dav_test: about('dav_test', [ 'body' ]),
	node_export: about('node_export', [ 'body' ]),
	node_detail: about('node_detail', [ 'body' ]),
	yaml_save: about('yaml_save', [ 'body' ]),
	override_content: about('override_content', [ 'body' ]),
	profile_yaml: about('profile_yaml', [ 'body' ]),
	dns_settings: about('dns_settings', []),
	connections: about('connections', []),
	logs: about('logs', []),
	runtime_rules: about('runtime_rules', []),
	providers: about('providers', []),
	traffic_days: about('traffic_days', []),
	versions: about('versions', []),
	geo_status: about('geo_status', []),
	rules: about('rules', []),
	preview: about('preview', [ 'id' ]),
	dns_query: about('dns_query', [ 'body' ]),
	import_content: about('import_content', [ 'body' ]),
	library_preview: about('library_preview', [ 'body' ]),
	library_import: about('library_import', [ 'body' ]),
	library_node: about('library_node', [ 'body' ]),
	profile_update: about('profile_update', [ 'body' ]),
	node_update: about('node_update', [ 'body' ]),
	rule_save: about('rule_save', [ 'body' ]),
	rule_delete: about('rule_delete', [ 'body' ]),
	override_save: about('override_save', [ 'body' ]),
	override_test: about('override_test', [ 'body' ]),
	override_delete: about('override_delete', [ 'body' ]),
	update_check: about('update_check', [ 'body' ]),
	geo_update: about('geo_update', [ 'body' ]),
	provider_update: about('provider_update', [ 'body' ]),
	library_pick: about('library_pick', [ 'body' ]),
	borrow_set: about('borrow_set', [ 'body' ]),
	addition_add: about('addition_add', [ 'body' ]),
	addition_delete: about('addition_delete', [ 'body' ]),
	profile_delete: about('profile_delete', [ 'id' ]),
	node_delete: about('node_delete', [ 'id' ]),
	node_cleanup: about('node_cleanup', [ 'id' ]),
	mode: about('mode', [ 'mode' ]),
	close_connection: about('close_connection', []),
};

function request(name, arg) {
	return actions[name](typeof arg === 'object' ? JSON.stringify(arg) : arg).then(result);
}

var callFeatures = method('gateway_features');
var callInspect = method('inspect');
var callWatch = method('watch', [ 'instance', 'after' ]);
var callAdditions = about('additions', [ 'id' ]);
var callProfiles = method('profiles');
var callProxies = method('proxies');
var callImport = method('import', [ 'url' ]);
var callRefresh = about('refresh', [ 'profile' ]);
var callStart = about('start', [ 'profile', 'gateway' ]);
var callSwitch = about('switch', [ 'profile' ]);
var callStop = method('stop');
var callSelect = about('select', [ 'profile', 'group', 'member' ]);
var callPrimary = about('primary', [ 'profile', 'group' ]);
var callGroups = about('groups', [ 'profile' ]);
var callDelay = about('delay', [ 'profile', 'member' ], true);
var callTraffic = method('traffic', [], true);
var callGateway = method('gateway', [ 'enabled' ]);
var callRepair = method('gateway_repair', [ 'action' ]);
var callDetail = about('detail', [ 'profile' ]);
var callArchive = about('archive', [ 'node' ]);
var callSolo = about('solo', [ 'profile', 'node' ]);
var callPlace = about('place', [ 'node', 'country', 'city', 'lat', 'lon' ]);
var callLocate = about('locate', [ 'profile', 'node', 'refresh' ], true);
var callTryXray = about('try_xray', [ 'profile', 'node' ], true);
var callSettings = method('settings');
var callSettingsSet = method('settings_set', [ 'patch' ]);
var callPrepare = method('backup_prepare');
var callExport = method('backup_export', [ 'passphrase' ]);
var callRestore = method('backup_import', [ 'file', 'passphrase' ]);
// Remote control: granted only by the separate luci-app-mimox-remote ACL.
var callRemoteStatus = method('remote_status');
var callRemoteTokens = method('remote_tokens');
var callRemotePair = method('remote_pair', [ 'role', 'name', 'addr' ]);
var callRemoteRevoke = method('remote_revoke', [ 'id' ]);

var access = rpc.declare({ object: 'session', method: 'access',
	params: [ 'scope', 'object', 'function' ], expect: { access: false } });

function can(method) {
	return access('ubus', 'mimox', method).catch(function() { return false; });
}

// --- Language ---
// Chinese is the source text and the default, whatever LuCI is set to, so
// LuCI's own _() is not used. Wording follows lib/l10n/en.dart. Texts only
// the panel shows are in its own table, added by strings(). check.sh keeps
// the tables in step with the Chinese texts in use.
var en = {
	'多级通配（** 匹配零至多层）': "Recursive wildcard (** matches zero or more labels)",
	'逐段通配（* 多字符，? 单字符）': "Per-label wildcard (* for any sequence, ? for one character)",
	'加入调度接口': "Add to steering",
	'域名与专用地址': "Domain and dedicated address",
	'子域名通配符': 'Wildcard subdomains',
	'会话检查 / 健康探测 / 调度发布': 'Session check / probes / publication',
	'域名旁路条件': "DNS bypass filters",
	'精确域名': "Exact host",
	'域名后缀匹配': "Domain suffix",
	'名称包含': "Contains",
	'禁止旁路': "Never bypass",
	'允许旁路': "Allow bypass",
	'加入绑定': "Add binding",
	'添加旁路条件': "Add filter",
	'专用 IPv4 或 IPv6': "Dedicated IPv4 or IPv6",
	'输入域名': "Enter host name",
	'仅用于独占地址，同一地址的全部流量均可能直连。按路由器本地 DNS 校验，排除优先。禁止填写共享 CDN 或 Fake-IP。': "Dedicated addresses only. All traffic to a verified IP may go direct. Local router DNS is required. Exclusions win. Never use shared CDNs or fake IPs.",
	'请检查域名和专用地址': "Check the host and dedicated IP address",

	'加入设备': "Add device",
	'添加进程策略': "Add process policy",
	'可多选，留空按全部健康节点分流': "Select multiple slots or leave blank for all healthy nodes",
	'优先节点序号': "Preferred slot",
	'逻辑接口或 @设备名，每行一个，留空使用 lan。最多 8 个接口和 16 个本机进程。可按自动组中从 1 开始的顺序指定首选节点，节点不可用时自动按健康权重分流。仅匹配新建套接字的本机进程。': "Logical interface or @device per line, default lan. Up to 8 interfaces and 16 router processes. Prefer a 1-based group slot, falling back to healthy weights. Applies only to newly created local sockets.",

	'按逻辑接口调度': "Logical interfaces",
	'本机进程名': "Router process names",
	'启用内核套接字交付': "Enable eBPF socket assignment",
	'请检查接口或进程名': "Check interface or process name",
	'直接交付按网段、MAC 和端口过滤。无法确认路由或内核不支持时使用 TPROXY。请先在自动策略中选择 eBPF。': "Socket assignment applies subnet, MAC and port filters. Missing routes or kernel support use TPROXY. Select eBPF in the automatic group first.",

	'启用 eBPF 逐连接调度': "Enable eBPF flow steering",
	'逐连接调度仅适用于局域网，需保留端口 19880 至 19887': "Flow steering requires LAN only and ports 19880 through 19887",

	'读取设备与接口': "Load hosts and interfaces",
	'加入直连名单': "Bypass this MAC",
	'加入接管名单': "Include this MAC",
	'按地址直连': "Bypass this address",
	'加入 LAN 网段': "Add LAN prefix",
	'设备与接口分流': "Client and interface routing",
	'保存来源规则': "Save source rule",
	'当前地址来自 DHCP、邻居表与接口快照。地址变化后请重新核对，勿选择外网接口。': "These are DHCP, neighbour and interface snapshots. Review after address changes and exclude WAN interfaces.",
	'未获取到设备信息，请检查权限或手动添加。': "No hosts available. Check permissions or enter an address manually.",
	'请选择设备或接口': "Choose a host or interface",
	'已填入，保存后生效': "Added to draft. Save to apply.",
	'来源地址': "Source address",

	'仅 TCP 重定向': 'TCP redirect only',
	'混合接管': 'Redirect + UDP',
	'所需组件齐全': 'Components found',
	'缺少组件': 'Missing components',
	'接管方案': 'Capture mode',
	'服务与权限': 'Service and privileges',
	'仅转发 TCP。UDP 除 DNS 外按原路由处理。': 'Only TCP is redirected. UDP follows the existing routes except captured DNS.',
	'TCP 使用重定向，UDP 使用 TPROXY。': 'TCP uses redirect, UDP uses TPROXY.',
	'TCP 和 UDP 都保留原始目标地址。': 'Both TCP and UDP use transparent sockets.',
	'TCP 和 UDP 通过 mx-tun 转发。优先使用 system，其他协议栈需要内核支持 gVisor。': 'Forward LAN traffic over mx-tun. Prefer system. Other stacks require a gVisor-enabled build.',
	'按协议分流': 'Protocol routing',
	'保存 TCP 出口': 'Save TCP outbound',
	'保存 UDP 出口': 'Save UDP outbound',
	'规则按顺序命中。这里更新首条相应的前置协议规则，保存后重连生效。': 'Updates the first matching prepended protocol rule. Earlier rules win. Reconnect to apply.',
	'节点健康检查': 'Node health',
	'读取策略组': 'Load groups',
	'最近十次平均': 'Last 10 average',
	'移动平均': 'Moving average',
	'最新延迟': 'Latest latency',
	'开始采样': 'Sample group',
	'停止采样': 'Stop sampling',
	'按当前排名选择': 'Select best result',
	'排名方式': 'Ranking',
	'仅手动采样，每轮最多 50 个候选，使用当前测速地址。记录保留到刷新页面。': 'Manual tests on up to 50 candidates per round, using your test URL. History resets on page reload.',
	'请重新读取策略组': 'Reload groups',
	'成功率': 'Success rate',
	'服务权限': 'Service privileges',
	'普通用户': 'Unprivileged',
	'特权用户': 'Root',
	'TPROXY 监听端口': 'TPROXY port',
	'TCP 也使用 TPROXY': 'Use TPROXY for TCP too',
	'局域网 TUN 接管': 'Capture LAN using TUN',
	'TUN 协议栈': 'TUN stack',
	'仅代理指定 UDP 端口': 'Include only these UDP ports',
	'直连 UDP 端口': 'Bypass UDP ports',
	'TPROXY 与 TUN 不能同时启用': 'TPROXY and TUN cannot run together',
	'启用 TCP 透明代理前请先设置 UDP 透明端口': 'Set a UDP transparent port before enabling TCP TPROXY',
	'仅接管局域网时请选择普通用户。高级接管共用一份 /usr/bin/mihomo，需要 ip-full、libcap-bin 和权限启动器。TUN 还需设备读写权限。': 'Use an unprivileged LAN service. Advanced modes require ip-full and libcap-bin, the launcher and one /usr/bin/mihomo. TUN also needs device access.',
	'切换后内核与服务将以 root 权限运行。只应使用可信配置。确定继续吗？': 'The daemon and engines will run as root. Only use trusted profiles. Continue?',
	'未检测到相应模块或 ip-full，请检查路由器组件和访问权限': 'Missing module or ip-full. Check components and permissions.',
	'同时加入策略组': 'Also add to groups',
	'不指定': 'None',
	'请选择目标策略组': 'Choose a destination group',
	'订阅选项': 'Subscription options',
	'打开节点库': 'Open library',
	'已选中节点库': 'Node library selected',
	'显示节点位置': 'Show locations',
	'编辑节点': 'Edit node',
	'节点参数覆写': 'Node patch',
	'导出节点': 'Export node',
	'上传备份': 'Upload backup',
	'列出备份': 'List backups',
	'测试连接': 'Test connection',
	'上移': 'Move up',
	'下移': 'Move down',
	'内容可能包含密码和私钥，请妥善保管。': 'This may contain passwords and private keys. Keep it private.',
	'DNS 未开启': 'DNS is disabled',
	'MATCH 之前': 'Before MATCH',
	'仅填写要修改的高级键（JSON），null 清除该键': 'Changed advanced keys only (JSON). Use null to clear a key.',
	'优先级': 'Priority',
	'使用配置自身规则': 'Use this profile’s rules',
	'保存 DNS': 'Save DNS',
	'保存高级设置': 'Save advanced settings',
	'修复节点域名解析': 'Repair proxy hostname resolution',
	'全局': 'Global',
	'关闭全部连接': 'Close all connections',
	'关闭时优先使用订阅自带的 DNS。保存后重新连接生效。': 'When off, subscription DNS takes precedence. Reconnect after saving.',
	'分享链接 / 批量节点': 'Share links / bulk import',
	'分流规则': 'Routing rules',
	'删除': 'Delete',
	'加入节点库': 'Add to library',
	'原样保留': 'Keep unchanged',
	'名称': 'Name',
	'启用': 'Enabled',
	'国内防劫持 DoH': 'China DoH',
	'备注': 'Remark',
	'导入配置与节点': 'Import profiles and nodes',
	'并发数': 'Concurrency',
	'恢复自动': 'Automatic',
	'我的全部节点': 'All my nodes',
	'搜索节点': 'Search nodes',
	'收藏': 'Favorite',
	'收起': 'Collapse',
	'日志': 'Logs',
	'显示更多': 'Show more',
	'更新': 'Update',
	'更新 GeoData': 'Update GeoData',
	'更新间隔（分钟）': 'Update interval (min)',
	'本地配置 / YAML': 'Local profile / YAML',
	'查询运行中的 DNS': 'Query active DNS',
	'每日流量': 'Daily traffic',
	'流量嗅探': 'Traffic sniffing',
	'测试脚本': 'Test script',
	'测速地址': 'Test URL',
	'海外 DoH': 'Overseas DoH',
	'添加覆写': 'Add override',
	'添加规则': 'Add rule',
	'清理已移除节点': 'Clean up removed nodes',
	'版本': 'Versions',
	'生效规则': 'Active rules',
	'留空不修改': 'Leave blank to keep',
	'留空保留原内容': 'Leave blank to keep content',
	'直连': 'Direct',
	'确认删除': 'Confirm deletion of',
	'确认导入': 'Import now',
	'管理配置与节点': 'Manage profile and nodes',
	'网络设置': 'Network settings',
	'自动更新': 'Automatic updates',
	'自建节点 · JSON': 'Custom node · JSON',
	'覆写': 'Overrides',
	'覆盖订阅自带的 DNS': 'Override subscription DNS',
	'规则': 'Rules',
	'规则与覆写': 'Rules and overrides',
	'规则来源': 'Rule source',
	'规则集': 'Rule providers',
	'订阅规则之前': 'Before subscription rules',
	'设置借用策略': 'Set borrowing policy',
	'请先选择文件或粘贴内容': 'Select a file or paste content first',
	'请稍后刷新日志': 'Refresh logs shortly',
	'请输入 DNS 配置': 'Enter a DNS configuration',
	'读取规则': 'Load rules',
	'超时（毫秒）': 'Timeout (ms)',
	'跟随主组': 'Follow main group',
	'跟随系统 / 路由器': 'System / router',
	'运行模式': 'Routing mode',
	'运行诊断': 'Diagnostics',
	'连接列表': 'Connections',
	'追加成员': 'Append member',
	'通过代理更新': 'Update through proxy',
	'配置名称': 'Profile name',
	'重试': 'Retry',
	'隐藏': 'Hidden',
	'预览节点': 'Preview nodes',
	'预览配置': 'Preview profile',
	'高级设置': 'Advanced settings',
	'首页': 'Home',
	'订阅': 'Subscriptions',
	'代理端口': 'Proxy ports',
	'备份': 'Backup',
	'远程控制': 'Remote control',
	'语言 / Language': '语言 / Language',
	'打开全屏面板': 'Open full-screen panel',
	'中文': '中文',
	'已连接': 'Connected',
	'部分可用': 'Partly available',
	'处理中': 'Working',
	'未连接': 'Not connected',
	'状态未知': 'Unknown status',
	'服务未响应': 'Service not responding',
	'开启': 'On',
	'关闭': 'Off',
	'启动中': 'Starting',
	'停止中': 'Stopping',
	'不支持': 'Not supported',
	'未知': 'Unknown',
	'其他程序': 'Another program',
	'混合（冲突）': 'Mixed (conflict)',
	'无': 'None',
	'无法确认': 'Unverified',
	'正在使用「{0}」': 'Using “{0}”',
	'选择一个配置，然后点「连接」': 'Choose a profile, then press Connect',
	'还没有配置，先导入订阅': 'No profiles yet; import a subscription first',
	'MimoX 正在核对实际状态': 'MimoX is checking the actual state',
	'代理仍在运行，但有一部分没有正常工作': 'The proxy is running, but part of it is not working',
	'代理内核没有正常运行': 'The proxy core is not running properly',
	'配置': 'Profile',
	'连接': 'Connect',
	'断开': 'Disconnect',
	'切换到此配置': 'Switch to this profile',
	'网关接管': 'Gateway takeover',
	'未启用。管理员可在路由器设置中检查网关组件。': 'Check gateway components in router settings.',
	'经过路由器的设备正在使用代理': 'Devices behind this router are using the proxy',
	'未开启，路由器下的设备直接上网': 'Off; devices behind this router connect directly',
	'连接后可以开启，让路由器下的设备使用代理': 'Connect first, then turn it on for devices behind this router',
	'接管已失效，重新打开开关可恢复': 'The takeover was lost; turn it on again to restore it',
	'其他程序改动了 MimoX 的网关规则': 'Another program changed the MimoX gateway rules',
	'发现不属于 MimoX 的网关规则': 'Found gateway rules that are not from MimoX',
	'无法确认网关规则的状态': 'The state of the gateway rules could not be verified',
	'正在开启…': 'Turning on…',
	'正在关闭…': 'Turning off…',
	'请选择如何处理：': 'Choose how to handle this:',
	'移除 MimoX 的规则': 'Remove the MimoX rules',
	'保留当前规则': 'Keep the current rules',
	'详情': 'Details',
	'内核': 'Core',
	'会话': 'Session',
	'归属': 'Owner',
	'目标': 'Target',
	'原因': 'Reason',
	'故障': 'Fault',
	'策略组': 'Proxy groups',
	'刷新': 'Refresh',
	'正在读取…': 'Loading…',
	'没有策略组': 'No proxy groups',
	'连接后显示策略组': 'Groups appear once connected',
	'切换到此配置后显示策略组': 'Groups appear once you switch to this profile',
	'自动': 'Automatic',
	'选用': 'Use',
	'测速': 'Test delay',
	'超时': 'Timeout',
	'导入订阅': 'Import subscription',
	'订阅链接': 'Subscription URL',
	'导入': 'Import',
	'已导入': 'Imported',
	'我的配置': 'My profiles',
	'更新订阅': 'Update subscription',
	'已更新': 'Updated',
	'正在使用的配置更新后，重新连接才会生效。': 'After updating the profile in use, reconnect to apply it.',
	'已移除的节点': 'Removed nodes',
	'没有已移除的节点': 'No removed nodes',
	'保留为本地节点': 'Keep as local node',
	'重新连接': 'Reconnect',
	'自建节点': 'Own nodes',
	'还没有自建节点': 'No own nodes yet',
	'单独使用': 'Use alone',
	'正在单独使用': 'Used alone',
	'恢复使用整个节点库': 'Use the whole library again',
	'已选用，点「连接」开始使用': 'Chosen; press Connect to use it',
	'「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行': '“{0}” did not answer through mihomo and runs on Xray from the next connect',
	'保存后，重新连接才会生效。': 'Reconnect after saving to apply the changes.',
	'混合端口': 'Mixed port',
	'留空自动分配': 'Empty: automatic',
	'单独的 HTTP 端口': 'Separate HTTP port',
	'单独的 SOCKS5 端口': 'Separate SOCKS5 port',
	'留空不开启': 'Empty: off',
	'允许局域网连接（TCP）': 'Allow LAN connections (TCP)',
	'局域网 IPv4 地址': 'LAN IPv4 address',
	'留空自动选择': 'Empty: automatic',
	'留空不需要密码': 'Empty: no password',
	'用户名': 'Username',
	'密码': 'Password',
	'留空保留原密码': 'Empty: keep the current one',
	'保存': 'Save',
	'已保存': 'Saved',
	'备份里有订阅地址、节点密码和私钥，请妥善保管。': 'The backup contains subscription URLs, node passwords and private keys. Keep it safe.',
	'备份口令': 'Backup passphrase',
	'导出备份': 'Export a backup',
	'恢复备份': 'Restore backup',
	'请先输入备份口令': 'Enter the backup passphrase first',
	'恢复会先断开连接，并替换全部配置和设置。继续？': 'Restoring disconnects first and replaces all profiles and settings. Continue?',
	'未开启。管理员可在路由器设置中配置局域网监听地址。': 'Enable remote control and choose a LAN address in router settings.',
	'配对新设备': 'Pair a new device',
	'用手机或电脑上的 MimoX 控制这台路由器。': 'Control this router from MimoX on a phone or computer.',
	'权限': 'Role',
	'管理员': 'Admin',
	'操作员': 'Operator',
	'只读': 'Read only',
	'全部功能，包括配置、设置和备份': 'Everything, including profiles, settings and backups',
	'连接、切换节点、网关接管和更新订阅': 'Connect, switch nodes, gateway takeover and update subscriptions',
	'只能查看状态、连接和流量': 'Only view status, connections and traffic',
	'设备名称，例如：我的手机': 'Device name, e.g. My phone',
	'生成配对链接': 'Generate pairing link',
	'在 MimoX 中打开': 'Open in MimoX',
	'也可以把链接复制到 MimoX「设置 → 远程设备」。链接含有这台设备的令牌，只能交给它本身。': "Or copy this link into MimoX → Settings → Remote devices. It contains the device's token: share it only with that device.",
	'已配对的设备': 'Paired devices',
	'还没有配对的设备': 'No paired devices',
	'设备': 'Device',
	'配对时间': 'Paired',
	'撤销': 'Revoke',
	'监听地址': 'Listening on',
	'证书 SHA-256': 'Certificate SHA-256',
	'这个页面的语言': 'Language of this page',
	'只保存在这个浏览器里，不改变 LuCI 的语言。': 'Saved in this browser only; LuCI keeps its own language.',
	'这个浏览器无法保存选择，刷新后会回到中文。': 'This browser cannot save the choice; reloading returns to Chinese.',
	// Errors.
	'操作失败': 'Operation failed',
	'等待超时，操作可能仍在进行，请稍后查看状态。': 'Timed out waiting. The operation may still be running; check the status shortly.',
	'暂时无法连接后台服务，请确认 mimox 已启动。': 'Cannot reach the service. Check that mimox is running.',
	'当前账号没有此操作权限。': 'Your account does not have permission.',
	'请输入有效的 http(s) 订阅链接': 'Enter a valid http(s) subscription URL',
	'请先上传备份文件。': 'Upload the backup file first.',
	'请先切换到这个配置。': 'Switch to this profile first.',
	'找不到可用的内核文件，请检查安装是否完整。': 'Engine files unavailable. Check your installation.',
	'监听端口已占用，请修改端口或退出其他代理。': 'Port in use. Change ports or quit other proxies.',
	'DNS 配置无效，请检查订阅或覆写中的 dns 设置。': 'Invalid DNS configuration. Check the dns section of the subscription or overrides.',
	'地理数据库异常，请更新地理数据。': 'Geographic database error. Update geographic data.',
	'规则集加载失败，请检查规则来源及网络。': 'Rule set loading failed. Check the source and network.',
	'内核校验失败，请检查节点、策略组和规则。': 'Core validation failed. Check nodes, groups and rules.',
	'内核未能启动，请检查端口占用。': 'Engine startup failed. Check for port conflicts.',
	'内核部署失败，请检查内核文件、端口和目录权限。': 'Engine deployment failed. Check files, ports and directory permissions.',
	'配置校验失败，请检查节点和规则。': 'Configuration validation failed. Check nodes and rules.',
	'无法确认内核的状态，请断开后重新连接。': 'The core could not be verified. Disconnect, then connect again.',
	'上次连接尚未完全释放。请再点一次「断开」，仍失败请重启路由器。': 'The previous connection has not fully closed. Press Disconnect again; if that fails, restart the router.',
	'没能恢复到之前的连接，请重新连接。': 'The previous connection could not be restored. Connect again.',
	'操作被服务重启中断，请重试。': 'A service restart interrupted the operation. Try again.',
	'无法保存数据，请检查路由器的存储空间。': "Could not save data. Check the router's storage.",
	'连接状态已变化，请刷新后重试。': 'Connection state changed. Refresh and retry.',
	'正在切换连接，请稍后重试。': 'Switching connections. Try again shortly.',
	'还没有连接，请先连接。': 'Not connected. Connect first.',
	'无法切换节点，请检查策略组中是否仍有该节点。': 'Cannot switch the node. Check that it is still in its group.',
	'节点已切换，但选择没有保存。': 'The node was switched, but the choice was not saved.',
	'测速失败，请稍后重试。': 'The delay test failed. Try again shortly.',
	'落地检测失败，请检查节点后重试。': 'The exit probe failed. Check the node and try again.',
	'订阅更新失败，请检查网址、网络和订阅内容。': 'Subscription update failed. Check the URL, network and content.',
	'无法下载订阅，请检查网址和网络。': 'Could not download the subscription. Check the URL and network.',
	'订阅内容无法识别。': 'The subscription content is not usable.',
	'这个订阅需要先连接，再通过代理更新。': 'This subscription updates through the proxy. Connect first.',
	'文件或内容太大。': 'The file or content is too large.',
	'口令不正确，或备份已损坏。': 'Wrong passphrase or damaged backup.',
	'这不是有效的 MimoX 备份。': 'This is not a valid MimoX backup.',
	'备份没有恢复。': 'The backup was not restored.',
	'恢复还没有完成，请重启 mimox。': 'The restore is not finished. Restart mimox.',
	'输入参数有误，请检查后重试。': 'Check your input and try again.',
	'找不到指定的项目，请刷新后重试。': 'Item not found. Refresh and try again.',
	'配对的设备太多，请先撤销不用的设备。': 'Too many paired devices. Revoke the ones you no longer use.',
	'网关助手 mimox-gateway 没有运行。': 'The gateway helper mimox-gateway is not running.',
	'网关助手的答复无法识别。': 'The gateway helper gave an unusable reply.',
	'上次加载网关规则时中断，结果未确认。': 'Loading the gateway rules was interrupted and the result is not confirmed.',
	'网关正在使用的设置与当前配置不同。': 'The loaded gateway uses different settings than this service.',
	'无法读取或核对网关规则。': 'The gateway rules could not be read or verified.',
	'网关规则没有加载成功。': 'The gateway rules were not loaded.',
	'网关规则没有移除成功。': 'The gateway rules were not removed.',
	'这台路由器无法使用网关接管。': 'Gateway takeover is not available on this router.'
};
// End of the language table.

if (typeof workspace !== 'undefined') Object.assign(en, workspace.en);

var LANGUAGE = 'mimox.language', english = false;
try { english = window.localStorage.getItem(LANGUAGE) === 'en'; } catch (e) {}

function strings(more) { Object.assign(en, more); }

function tr(zh, args) {
	return String(english && Object.prototype.hasOwnProperty.call(en, zh) ? en[zh] : zh || '').replace(/\{(\d)\}/g, function(m, i) { return args ? args[i] : m; });
}

// live marks a node whose text depends on the language. Switching runs
// update again in place, so typed input and open sections survive.
function live(node, update) {
	node.setAttribute('data-mx-live', '');
	node.mxLive = update;
	update(node);
	return node;
}

// LuCI's E() parses a bare string child as HTML. Names and errors come from
// outside, so text always goes through textContent or an array of children.
function text(tag, cls, zh) {
	return live(E(tag, { 'class': cls }), function(n) { n.textContent = tr(zh); });
}

function input(type, zh) {
	var node = E('input', { type: type, autocomplete: 'off' });
	return zh ? live(node, function(n) { n.placeholder = tr(zh); }) : node;
}

// --- Errors ---
var errorCodes = {
	'内核部署失败，请检查内核文件、端口和目录权限。': 'DeployFailed',
	'配置校验失败，请检查节点和规则。': 'CompileFailed CompileRejected PrepareFailed',
	'无法确认内核的状态，请断开后重新连接。': 'EngineUnconfirmed ObservationFailed ObserveFailed',
	'上次连接尚未完全释放。请再点一次「断开」，仍失败请重启路由器。': 'StopFailed StartupCleanupFailed CleanupFailed CleanupRequired EngineCleanupFailed',
	'没能恢复到之前的连接，请重新连接。': 'RecoveryFailed',
	'操作被服务重启中断，请重试。': 'Interrupted',
	'无法保存数据，请检查路由器的存储空间。': 'JournalFailed CatalogPersistFailed CatalogWriteFailed',
	'连接状态已变化，请刷新后重试。': 'RuntimeChanged StaleGeneration StaleEpoch RevisionConflict InvalidState Conflict',
	'正在切换连接，请稍后重试。': 'SessionBusy Busy',
	'还没有连接，请先连接。': 'SessionInactive',
	'无法切换节点，请检查策略组中是否仍有该节点。': 'SelectionFailed MemberMissing GroupMissing NotReachable',
	'节点已切换，但选择没有保存。': 'SelectionNotSaved',
	'测速失败，请稍后重试。': 'ProbeFailed ProbeBusy',
	'落地检测失败，请检查节点后重试。': 'ExitProbeFailed ExitProbeUnsupported LookupBusy',
	'等待超时，操作可能仍在进行，请稍后查看状态。': 'RequestTimeout',
	'订阅更新失败，请检查网址、网络和订阅内容。': 'RefreshFailed',
	'无法下载订阅，请检查网址和网络。': 'FetchFailed',
	'订阅内容无法识别。': 'SourceRejected',
	'这个订阅需要先连接，再通过代理更新。': 'RefreshProxyUnavailable',
	'文件或内容太大。': 'TooLarge',
	'口令不正确，或备份已损坏。': 'BadPassphrase',
	'这不是有效的 MimoX 备份。': 'ArchiveRejected',
	'备份没有恢复。': 'RestoreFailed',
	'恢复还没有完成，请重启 mimox。': 'RestoreCleanupFailed RecoveryRequired',
	'输入参数有误，请检查后重试。': 'InvalidRequest',
	'找不到指定的项目，请刷新后重试。': 'NotFound ProxyNotFound',
	'配对的设备太多，请先撤销不用的设备。': 'TooManyTokens',
	'其他程序改动了 MimoX 的网关规则': 'ExternalConflict',
	'网关助手 mimox-gateway 没有运行。': 'HelperUnavailable',
	'网关助手的答复无法识别。': 'HelperFailed',
	'上次加载网关规则时中断，结果未确认。': 'OwnershipUnresolved',
	'网关正在使用的设置与当前配置不同。': 'TargetMismatch',
	'无法读取或核对网关规则。': 'ReadbackFailed InvalidReceipt ReceiptConfirmFailed ReceiptWriteFailed ReceiptRemoveFailed',
	'网关规则没有加载成功。': 'ApplyFailed RulesetRejected',
	'网关规则没有移除成功。': 'ReleaseFailed',
	'这台路由器无法使用网关接管。': 'Unsupported SystemProxyUnsupported'
};
// What the reason of a failure says (session.ReasonOf); a position such as
// proxy[2] is a rejected configuration.
var reasons = {
	'监听端口已占用，请修改端口或退出其他代理。': 'port-in-use',
	'DNS 配置无效，请检查订阅或覆写中的 dns 设置。': 'dns-config',
	'地理数据库异常，请更新地理数据。': 'geodata',
	'规则集加载失败，请检查规则来源及网络。': 'rule-provider',
	'内核校验失败，请检查节点、策略组和规则。': 'rejected relay-unsupported group proxy rule',
	'找不到可用的内核文件，请检查安装是否完整。': 'engine-missing',
	'内核未能启动，请检查端口占用。': 'engine-not-ready'
};
// Errors without a code, from the bridge, mimoxctl or LuCI.
var plainErrors = [
	[ /^url must be/, '请输入有效的 http(s) 订阅链接' ],
	[ /^upload the backup/, '请先上传备份文件。' ],
	[ /^switch to this profile first/, '请先切换到这个配置。' ],
	[ /access denied|permission denied/i, '当前账号没有此操作权限。' ],
	[ /dial (unix|tcp)/, '暂时无法连接后台服务，请确认 mimox 已启动。' ],
	[ /timed? ?out|deadline exceeded/i, '等待超时，操作可能仍在进行，请稍后查看状态。' ]
];

// named finds the text of a table that lists word.
function named(texts, word) {
	for (var zh in texts)
		if (texts[zh].split(' ').indexOf(word) >= 0) return zh;
}

// known returns the Chinese text for an error, or undefined.
function known(raw) {
	if (en[raw]) return raw;
	var head = /^([A-Z]\w+)(?: \(([\w-]+)(?:\[\d+\])?\))?: /.exec(raw);
	if (head) {
		// The daemon words some deployment failures for the user, with the
		// cause and the way out. A general text must not cover that.
		var own = raw.slice(head[0].length);
		if (head[1] === 'DeployFailed' && !head[2] && /[\u4e00-\u9fff]/.test(own)) return own;
		return head[2] && named(reasons, head[2]) || named(errorCodes, head[1]);
	}
	for (var i = 0; i < plainErrors.length; i++)
		if (plainErrors[i][0].test(raw)) return plainErrors[i][1];
}

function explain(raw) {
	var zh = known(raw);
	return zh ? tr(zh) : tr('操作失败') + ': ' + raw;
}

// errorBody never drops the original message: an unknown one is shown as
// it is, a known one is kept behind Details.
function errorBody(e) {
	var raw = e.message, zh = known(raw);
	return E('div', {}, [
		live(E('p', {}), function(n) { n.textContent = explain(raw); }),
		zh && zh !== raw ? E('details', {}, [ text('summary', '', '详情'), E('code', {}, [ raw ]) ]) : ''
	]);
}

// The panel covers LuCI's notifications and shows errors itself.
var notify = function(body, type) { ui.addNotification(null, body, type); };
function onNotify(fn) { notify = fn; }

function report(e) {
	notify(errorBody(e), 'error');
}

// notice tells what MimoX did, without being an error.
function notice(zh, args) {
	notify(live(E('p', {}), function(n) { n.textContent = tr(zh, args); }), 'info');
}

// result unwraps a bridge reply. LuCI resolves a failed ubus call to its
// status number; mimoxctl may print a receipt before its error line.
function result(reply) {
	if (typeof reply === 'number' && reply)
		throw new Error(reply === 6 ? 'ubus: access denied' : reply === 7 ? 'ubus: timed out' : 'ubus: status ' + reply);
	if (reply && reply.error)
		throw new Error(reply.error.split('mimoxctl: ').pop().trim());
	return reply ? reply.result : null;
}

// --- Building blocks ---
function button(zh, action, cls) {
	return live(E('button', { 'class': 'btn ' + (cls || ''), 'type': 'button', 'click': function(ev) {
		var target = ev.currentTarget;
		target.disabled = true;
		return Promise.resolve().then(action).catch(report)
			.finally(function() { target.disabled = false; });
	} }), function(n) { n.textContent = tr(zh); });
}

function row(children) {
	return E('div', { 'class': 'mx-row' }, children);
}

function card(zh, children) {
	return E('div', { 'class': 'mx-card' }, [ text('h3', '', zh) ].concat(children));
}

function field(zh, control) {
	return E('label', { 'class': 'mx-field' }, [ text('span', '', zh), control ]);
}

function show(node, visible) {
	node.style.display = visible ? '' : 'none';
}

// flash says, next to its button, what an action did.
function flash(node, zh) {
	live(node, function(n) { n.textContent = '✓ ' + tr(zh); });
}

// The look of the other clients, scoped under .mimox.
function stylesheet(name) {
	return new Promise(function(done) {
		var link = E('link', { rel: 'stylesheet', href: L.resource('view/mimox/' + name) });
		link.onload = link.onerror = done;
		document.head.appendChild(link);
	});
}

// Dark when the first opaque background behind from is dark, whichever LuCI
// theme or mode drew it.
function shade(page, from) {
	var dark = false;
	for (var node = from.parentNode; node && node.nodeType === 1; node = node.parentNode) {
		var c = getComputedStyle(node).backgroundColor.match(/[\d.]+/g);
		if (c && (c.length < 4 || +c[3] > 0.5)) {
			dark = 0.299 * c[0] + 0.587 * c[1] + 0.114 * c[2] < 128;
			break;
		}
	}
	page.classList.toggle('mx-dark', dark);
}

// dress keeps the page's language and shade right. from sits where the LuCI
// theme puts a view.
function dress(page, from) {
	live(page, function() { page.lang = english ? 'en' : 'zh-CN'; });
	// The theme's colours are known once from is in the document, and after a
	// theme in automatic mode has followed a system change.
	function follow() { requestAnimationFrame(function() { shade(page, from); appearance(page); }); }
	window.addEventListener('mx-theme', follow);
	follow();
	if (window.matchMedia)
		window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', follow);
}

// Delay colours of the app (Mimo.delay in lib/ui/theme.dart).
function delayClass(ms) {
	return ms < 0 ? 'bad' : ms < 150 ? 'good' : ms <= 400 ? 'fair' : 'bad';
}

// --- Session wording (sessionStatusLabel and friends in lib/home/status_widgets.dart) ---
var statusText = { Active: '已连接', Degraded: '部分可用', Recovering: '处理中', Idle: '未连接' };
var observedText = { on: '开启', off: '关闭', starting: '启动中', stopping: '停止中', unavailable: '不支持' };
var ownerText = { external: '其他程序', mixed: '混合（冲突）', none: '无' };
var roles = {
	admin: [ '管理员', '全部功能，包括配置、设置和备份' ],
	operator: [ '操作员', '连接、切换节点、网关接管和更新订阅' ],
	readonly: [ '只读', '只能查看状态、连接和流量' ]
};

function faultText(f) {
	return f.code + (f.reason ? ' (' + f.reason + ')' : '') + ': ' + f.message;
}

// resourceText is the technical line behind Details.
function resourceText(r) {
	if (!r) return '-';
	return [ tr(observedText[r.observed] || '未知'),
		tr('归属') + ' ' + (r.owner === 'mimox' ? 'MimoX' : tr(ownerText[r.owner] || '无法确认')),
		r.target ? tr('目标') + ' ' + r.target : '',
		r.reason ? tr('原因') + ' ' + faultText(r.reason) : '' ].filter(Boolean).join(' · ');
}

function gatewayText(s, proxy) {
	var reason = proxy.reason;
	if (!s.capabilities || !s.capabilities.systemProxySupported)
		return reason && reason.code !== 'Unsupported' ? explain(faultText(reason))
			: tr('未启用。管理员可在路由器设置中检查网关组件。');
	if (reason) return explain(faultText(reason));
	if (proxy.owner === 'external') return tr('发现不属于 MimoX 的网关规则');
	if (proxy.owner === 'mixed') return tr('其他程序改动了 MimoX 的网关规则');
	if (proxy.observed === 'on' && proxy.owner === 'mimox') return tr('经过路由器的设备正在使用代理');
	if (proxy.observed === 'starting') return tr('正在开启…');
	if (proxy.observed === 'stopping') return tr('正在关闭…');
	if (proxy.observed !== 'off') return tr('无法确认网关规则的状态');
	return tr(!s.active ? '连接后可以开启，让路由器下的设备使用代理'
		: proxy.requested ? '接管已失效，重新打开开关可恢复' : '未开启，路由器下的设备直接上网');
}

// --- Session ---
// load reads what the account may see. A stopped service still gets a page
// that says so; a session without the remote ACL has no remote section.
function load(styles) {
	var offline = null;
	function down(e) { offline = e; }
	function optional(call) { return call().then(result).catch(function() { return null; }); }
	return Promise.all([ callInspect().then(result).catch(down), callProfiles().then(result).catch(down),
		optional(callRemoteStatus), optional(callSettings),
		can('backup_export'), can('select'), can('settings_set'), can('remote_pair'), access('uci', 'mimox', 'write').catch(function() { return false; }) ].concat(styles.map(stylesheet)))
		.then(function(d) { return session(d, offline); });
}

// session is the state behind a page and the commands that change it.
// Listeners hear 'state', 'profiles' or 'groups' when that part changed.
function session(d, offline) {
	var ticket = 0, listeners = [];
	var s = { snap: d[0], profiles: [], chosen: '', remote: d[2], settings: d[3], backup: d[4],
		operate: d[5], admin: d[6], pair: d[7], device: d[8], offline: offline, busy: false };

	function tell(what) { listeners.forEach(function(fn) { fn(what); }); }
	function has(id) { return s.profiles.some(function(p) { return p.id === id; }); }
	function setProfiles(list) {
		var now = s.active();
		s.profiles = list || [];
		if (!has(s.chosen))
			s.chosen = now && has(now.profileId) ? now.profileId : s.profiles.length ? s.profiles[0].id : '';
	}

	s.listen = function(fn) { listeners.push(fn); };
	s.active = function() { return (s.snap && s.snap.active) || null; };
	// running: the chosen profile is the one in use.
	s.running = function() { return !!s.active() && s.active().profileId === s.chosen; };
	s.working = function() { return !!(s.busy || s.snap && s.snap.operation); };
	s.name = function(id) {
		var found = s.profiles.filter(function(p) { return p.id === id; })[0];
		return found ? profileName(found) : id;
	};
	s.choose = function(id) {
		s.chosen = id;
		tell('state');
		tell('groups');
	};
	s.groupsChanged = function() { tell('groups'); };

	// refresh resolves to false when the service did not answer.
	s.refresh = function() {
		var mine = ++ticket;
		return callInspect().then(result).then(function(snap) {
			if (mine !== ticket || !snap) return;
			// Opened while the service was down: which sections exist is only
			// known now. After a restore elsewhere every ID here is old.
			if (!s.snap || snap.catalogEpoch !== s.snap.catalogEpoch) return window.location.reload();
			var old = s.snap.active, now = snap.active, back = s.offline;
			s.snap = snap;
			s.offline = null;
			if (back) return s.reloadProfiles();
			var moved = (old && old.deploymentId) !== (now && now.deploymentId);
			// Follow a switch made elsewhere, unless another profile is being chosen.
			if (moved && now && old && s.chosen === old.profileId) s.chosen = now.profileId;
			tell('state');
			if (moved) tell('groups');
		}).catch(function(e) {
			if (mine !== ticket) return;
			s.offline = e;
			tell('state');
			return false;
		});
	};
	// A state-changing command always calls refresh directly. Quiet pages
	// use the event cursor and still resync periodically after restores.
	var syncCount = 0;
	s.sync = function() {
		var old = s.snap;
		if (!old || s.offline || !old.instanceId || old.eventSeq == null || ++syncCount % 4 === 0) return s.refresh();
		return callWatch(old.instanceId, String(old.eventSeq)).then(result).then(function(events) {
			if (old === s.snap && (!Array.isArray(events) || events.length)) return s.refresh();
		}, function() { if (old === s.snap) return s.refresh(); });
	};
	// run keeps the session controls disabled until the command ends and the
	// page shows the state it left.
	s.run = function(call) {
		s.busy = true;
		tell('state');
		return call().then(result).catch(report).then(s.refresh)
			.finally(function() { s.busy = false; tell('state'); });
	};
	s.reloadProfiles = function() {
		return callProfiles().then(result).then(function(list) {
			setProfiles(list);
			tell('profiles');
			tell('state');
			tell('groups');
		});
	};

	// action is what the one main button does now. Disconnect also clears a
	// session that did not start or stop cleanly.
	s.action = function() {
		if (s.active()) return s.chosen && !s.running() ? 'switch' : 'stop';
		return s.snap && s.snap.status !== 'Idle' ? 'stop' : 'start';
	};
	s.act = function() {
		var action = s.action(), id = s.chosen;
		return s.run(function() {
			return action === 'stop' ? callStop() : action === 'switch' ? callSwitch(id) : callStart(id, false);
		});
	};

	// groups reads the live groups of the running profile; otherwise the
	// compiled preview, for accounts that may read it. Without either it
	// resolves to the reason: { note: text }.
	// known: from a compiled preview, by name, the ID of each node and what is
	// known of where it is, { country, city, lat, lon }; without a city only
	// the country.
	function known(r) {
		var nodes = r.nodes || [];
		return { ids: new Map(nodes.filter(function(n) { return n.id; }).map(function(n) { return [ n.name, n.id ]; })),
			places: new Map(nodes.filter(function(n) { return n.country; }).map(function(n) { return [ n.name, n ]; })) };
	}
	s.groups = function() {
		var profile = s.chosen, running = s.running();
		if (!profile || !running && !s.settings)
			return Promise.resolve({ note: s.active() && profile ? '切换到此配置后显示策略组' : '连接后显示策略组' });
		return (running ? callProxies() : callGroups(profile)).then(result).then(function(r) {
			r = r || {};
			return Object.assign(known(r), {
				profile: profile, running: running, providers: r.providers || {}, primary: r.primary, plan: r.planId,
				nodes: new Set((r.nodes || []).map(function(n) { return n.name; })),
				groups: (running ? r.groups : r.policyGroups) || []
			});
		});
	};
	// usable: choices and delays work live, or offline while nothing runs.
	s.usable = function(view) { return view.running || !s.active(); };
	s.select = function(view, group, member) {
		return callSelect(view.profile, group, member).then(result).then(s.groupsChanged);
	};
	s.unpin = function(view, group) {
		return actions.unpin(view.profile, group).then(result).then(s.groupsChanged);
	};
	s.selectPath = function(view, group, member) {
		return actions.select_path(view.profile, group, member).then(result).then(s.groupsChanged);
	};
	// bind makes group the one the home page controls.
	s.bind = function(view, group) { return callPrimary(view.profile, group).then(result).then(s.reloadProfiles); };
	// measure resolves to milliseconds, or -1 for a node that does not answer.
	s.measure = function(view, member) {
		return callDelay(view.running ? 'live' : view.profile, member).then(result)
			.then(function(r) { return r.delayMs; }, function(e) {
				if (/^(ProbeTimeout|ProbeFailed|RuntimeQueryFailed): /.test(e.message)) return -1;
				throw e;
			});
	};
	// tryXray tests a node that does not answer through Xray. When that works
	// it runs on Xray from the next connect, and this resolves to its
	// milliseconds; otherwise, or when it cannot be tried, to 0.
	s.tryXray = function(profile, node) {
		return callTryXray(profile, node).then(result).then(function(r) { return r.switched ? r.delayMs : 0; }, function() { return 0; });
	};
	// locate looks up where a node exits: { country, city, lat, lon, exitIp }.
	s.locate = function(profile, node, refresh) { return callLocate(profile, node, refresh).then(result); };
	// place puts a node on the map by hand; null leaves it to MimoX again.
	s.place = function(node, at) {
		function degrees(n) { return at.city ? n.toFixed(6) : ''; }
		return (at ? callPlace(node, at.country, at.city || '', degrees(at.lat), degrees(at.lon)) : callPlace(node, 'auto', '', '', '')).then(result);
	};
	s.reconnect = function() { return s.run(function() { return callSwitch(s.active().profileId); }); };
	// solo has the library run one own node alone, or with 'off' itself again.
	// Like any profile it starts now only where a session runs already.
	s.solo = function(library, node) {
		return callSolo(library, node).then(result).then(function() {
			if (s.active()) return s.run(function() { return callSwitch(library); });
			s.chosen = library;
		}).then(s.reloadProfiles);
	};
	s.traffic = function() { return callTraffic().then(result); };
	// readSettings: another client can change the run mode. An account that may
	// not read the settings has none; a failed read keeps the last ones.
	s.readSettings = function() {
		return s.settings ? callSettings().then(result).then(function(now) { s.settings = now; tell('settings'); }).catch(function() {}) : Promise.resolve();
	};
	// planOf: what only the compiled preview of a profile says: the IDs and
	// places of its nodes.
	s.planOf = function(profile) {
		return callGroups(profile).then(result).then(known);
	};

	epoch = s.snap && s.snap.catalogEpoch || '';
	setProfiles(d[1]);
	return s;
}

// controls builds the session controls both pages place: status, profile
// choice, main button, gateway switch and details.
function quickModes(s) {
	var keys = [ 'rule', 'global', 'direct' ], busy = false;
	var buttons = [ '规则', '全局', '直连' ].map(function(title, i) {
		return button(title, function() {
			if (busy || keys[i] === s.settings.mode) return;
			busy = true;
			update();
			return request('mode', keys[i]).finally(function() {
				return s.readSettings().then(function() { busy = false; s.groupsChanged(); update(); });
			});
		});
	});
	function update() {
		buttons.forEach(function(b, i) {
			b.setAttribute('aria-pressed', String(keys[i] === s.settings.mode));
			b.disabled = busy || s.working() || !!s.offline;
		});
	}
	s.listen(update);
	update();
	return E('div', { 'class': 'mx-segments mx-modes' }, buttons);
}

function profileName(p) {
	return p.kind === 'library' ? tr('节点库') : p.name;
}

function profilePicker(s) {
	var search = input('search', '搜索配置'), list = E('div', { 'class': 'mx-pick-list' });
	var dialog = E('dialog', { 'class': 'mx-picker' }, [
		row([ text('strong', 'mx-grow', '切换配置'), button('关闭', function() { dialog.close(); }) ]), search, list
	]);
	var trigger = E('button', { type: 'button', 'class': 'mx-pick', 'aria-haspopup': 'dialog', 'aria-label': tr('切换配置'), click: function() {
		search.value = '';
		render();
		if (dialog.showModal) dialog.showModal(); else dialog.setAttribute('open','');
		search.focus();
	} });
	if (!dialog.close) dialog.close = function() { dialog.removeAttribute('open'); };
	dialog.addEventListener('click', function(e) {
		if (e.target === dialog) {
			var r = dialog.getBoundingClientRect();
			if (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom) dialog.close();
		}
	});
	function parts(p, menu) {
		var kind = p.kind === 'library' ? '节点库' : p.kind === 'subscription' ? '订阅' : '本地配置';
		var active = s.active() && s.active().profileId === p.id;
		var meta = [ tr(kind === '节点库' ? '自建节点' : kind) ];
		if (p.nodeCount != null) meta.push(tr('{0} 个节点', [ p.nodeCount ]));
		if (active) meta.push(tr('运行中'));
		if (p.lastError) meta.push(tr('更新失败'));
		return [ E('span', { 'class': 'mx-pick-icon', 'data-kind': p.kind, 'aria-hidden': 'true' },
			[ kind === '节点库' ? '▦' : kind === '订阅' ? '◉' : '▤' ]),
			E('span', {}, [ E('strong', {}, [ profileName(p) ]), E('small', {}, [ meta.join(' · ') ]) ]),
			E('span', { 'aria-hidden': 'true' }, [ menu ? p.id === s.chosen ? '✓' : '' : '⌄' ]) ];
	}
	function render() {
		var term = search.value.trim().toLowerCase();
		list.replaceChildren();
		s.profiles.filter(function(p) { return profileName(p).toLowerCase().includes(term); }).forEach(function(p) {
			list.appendChild(E('button', { type: 'button', 'class': 'mx-pick', 'aria-pressed': String(p.id === s.chosen),
				click: function() { dialog.close(); s.choose(p.id); } }, parts(p, true)));
		});
		if (!list.childElementCount) list.appendChild(text('p', 'mx-hint', '没有匹配的配置'));
	}
	search.oninput = render;
	search.onkeydown = function(e) {
		if (e.key === 'Enter' && list.querySelector('button')) { e.preventDefault(); list.querySelector('button').click(); }
	};
	var previous;
	return { node: E('div', { 'class': 'mx-grow' }, [ trigger, dialog ]), update: function() {
		var p = s.profiles.find(function(item) { return item.id === s.chosen; });
		var key = [ s.chosen, s.active() && s.active().profileId, p && profileName(p), p && p.nodeCount, p && p.lastError, english ].join('|');
		trigger.disabled = s.working();
		if (key === previous) return;
		previous = key;
		trigger.replaceChildren.apply(trigger, p ? parts(p, false) : []);
		if (dialog.open) render();
	} };
}

function controls(s, openProfiles) {
	var c = {};
	c.status = E('span', {});
	c.lead = E('p', { 'class': 'mx-lead' });
	c.fault = E('div', { 'class': 'mx-fault' });
	var picker = profilePicker(s);
	c.main = E('button', { 'class': 'btn mx-main', 'type': 'button', 'click': s.act });
	var first = button('导入订阅', openProfiles, 'mx-main cbi-button-action');

	var toggle = E('button', { 'class': 'mx-switch', 'type': 'button', 'role': 'switch', 'click': function() {
		var on = toggle.getAttribute('aria-checked') !== 'true';
		toggle.setAttribute('aria-checked', on);
		s.run(function() { return callGateway(on); });
	} });
	live(toggle, function(n) { n.setAttribute('aria-label', tr('网关接管')); });
	var note = E('small', {});
	var gateway = E('div', { 'class': 'mx-gateway' }, [ E('div', {}, [ text('strong', '', '网关接管'), note ]), toggle ]);
	function repairBy(action) {
		return function() { return s.run(function() { return callRepair(action); }); };
	}
	var repair = E('div', { 'class': 'mx-alert' }, [ text('p', '', '请选择如何处理：'), row([
		button('移除 MimoX 的规则', repairBy('restore'), 'cbi-button-negative'), button('保留当前规则', repairBy('keep')) ]) ]);
	var facts = E('dl', { 'class': 'mx-kv' });

	var choice = picker.node;
	var modes = s.settings && s.admin ? quickModes(s) : '';
	c.card = E('div', { 'class': 'mx-card mx-hero' }, [
		E('div', { 'class': 'mx-hero-top' }, [
			E('div', { 'class': 'mx-logo' }, [ 'M' ]),
			E('div', {}, [ E('div', { 'class': 'mx-state' }, [ E('span', { 'class': 'mx-dot' }), c.status ]), c.lead ])
		]),
		c.fault, row([ choice, c.main, first ]), modes, gateway, repair,
		E('details', {}, [ text('summary', '', '详情'), facts ])
	]);

	function update() {
		var snap = s.snap || {}, res = snap.resources || {}, proxy = res.systemProxy || {}, offline = s.offline;
		var busy = s.working(), working = busy || snap.status === 'Recovering', action = s.action(), empty = !s.profiles.length;

		c.card.setAttribute('data-state', offline ? 'offline' : working ? 'recovering' : String(snap.status).toLowerCase());
		c.status.textContent = tr(offline ? '服务未响应' : working ? '处理中' : statusText[snap.status] || '状态未知');
		c.lead.textContent = offline ? explain(offline.message)
			: snap.status === 'Recovering' ? tr('MimoX 正在核对实际状态')
			: snap.status === 'Degraded' ? tr(res.core && res.core.observed === 'on' ? '代理仍在运行，但有一部分没有正常工作' : '代理内核没有正常运行')
			: snap.active ? tr('正在使用「{0}」', [ s.name(snap.active.profileId) ])
			: tr(empty ? '还没有配置，先导入订阅' : '选择一个配置，然后点「连接」');
		c.fault.textContent = !offline && snap.fault ? explain(faultText(snap.fault)) : '';

		picker.update();
		show(choice, !empty);
		show(c.main, s.operate && (!empty || action === 'stop'));
		show(first, s.operate && empty && !offline);
		c.main.textContent = tr({ start: '连接', 'switch': '切换到此配置', stop: '断开' }[action]);
		c.main.classList.toggle('cbi-button-action', action !== 'stop');
		c.main.disabled = busy || !!offline;

		var on = proxy.observed === 'on' ? proxy.owner !== 'external'
			: proxy.observed !== 'off' && proxy.observed !== 'unavailable' && !!proxy.requested;
		show(gateway, !offline);
		show(toggle, snap.capabilities && snap.capabilities.systemProxySupported);
		note.textContent = gatewayText(snap, proxy);
		// While a command runs the switch keeps the position just chosen.
		if (!s.busy) toggle.setAttribute('aria-checked', on);
		toggle.disabled = !s.operate || busy || !snap.active && !on;
		show(repair, s.operate && !offline && (proxy.owner === 'mixed' || proxy.owner === 'unknown'));

		facts.replaceChildren();
		[
			[ '会话', tr(statusText[snap.status] || '状态未知') + (snap.active && snap.active.mixedPort ? ' · ' + tr('混合端口') + ' ' + snap.active.mixedPort : '') ],
			[ '内核', resourceText(res.core) ],
			[ '网关接管', resourceText(res.systemProxy) ],
			[ '故障', offline ? offline.message : snap.fault ? faultText(snap.fault) : tr('无') ]
		].forEach(function(f) {
			facts.appendChild(E('dt', {}, [ tr(f[0]) ]));
			facts.appendChild(E('dd', {}, [ f[1] ]));
		});
	}
	s.listen(function(what) {
		if (what === 'profiles') picker.update();
		if (what === 'state') update();
	});
	live(c.card, update);
	return c;
}

// --- Sections shared by both pages ---
// reconnect applies saved ports or an updated subscription.
function reconnect(s) {
	var b = button('重新连接', s.reconnect);
	function update() {
		show(b, s.operate && s.active());
		b.disabled = s.working() || !!s.offline;
	}
	s.listen(update);
	update();
	return b;
}

// profiles: import, refresh, own and removed nodes. describe, when given, adds
// nodes about a profile to its row.
var sharedFeatures;
function features() {
	if (!sharedFeatures) sharedFeatures = workspace.build({ encodeText: encodeText, request: request, input: input, field: field, check: check, row: row,
		button: button, text: text, tr: tr, live: live, show: show, card: card, editor: editor, select: selectOf,
		notice: notice, report: report, pretty: pretty, reconnect: reconnect, savePatch: savePatch,
		detail: function(id) { return callDetail(id).then(result); } });
	return sharedFeatures;
}

function profiles(s, describe) {
	var auto = input('checkbox'), proxy = input('checkbox'), interval = input('number'), detect = input('checkbox');
	var limit = selectOf([ [ '10', '前 10 个' ], [ '30', '前 30 个' ], [ '0', '全部' ] ]);
	var subName = input('text', '配置名称'), userAgent = input('text', 'clash.meta');
	var url = input('password', '订阅链接'), done = E('span', { 'class': 'mx-done' }), list = E('div', {}), kept = {};
	var mine = card('我的配置', [ list ].concat(s.operate
		? [ text('p', 'mx-hint', '正在使用的配置更新后，重新连接才会生效。'), reconnect(s) ] : []));
	function update() {
		list.replaceChildren.apply(list, s.profiles.map(function(p) {
			kept[p.id] = kept[p.id] || { manage: E('div', { 'class': 'mx-stale' }), done: E('span', { 'class': 'mx-done' }), own: E('div', { 'class': 'mx-stale' }) };
			return profile(s, p, describe, kept[p.id]);
		}));
		show(mine, s.profiles.length);
	}
	s.listen(function(what) { if (what === 'profiles') update(); });
	update();
	return E('div', {}, [ s.operate ? card('导入订阅', [ s.admin ? E('details', {}, [ text('summary', '', '订阅选项'), row([ field('配置名称', subName), field('User-Agent', userAgent), button('clash.meta', function() { userAgent.value = 'clash.meta'; }), button('v2rayN', function() { userAgent.value = 'v2rayN'; }) ]),
			row([ check('自动更新', auto, true), check('通过代理更新', proxy), field('更新间隔（分钟）', interval) ]),
			row([ check('导入后检测落地', detect), limit ]), text('p', 'mx-hint', '检测会经由节点访问 Cloudflare。') ]) : '', row([ E('span', { 'class': 'mx-grow' }, [ url ]),
		button('导入', function() {
			var link = url.value.trim();
			if (/^(clash|mimox):\/\/install-config/i.test(link)) link = new URL(link).searchParams.get('url') || link;
			var more = { };
			if (s.admin && !auto.checked) more.autoUpdate = false;
			if (proxy.checked) more.useProxyUpdate = true;
			if (auto.checked && interval.value) more.updateIntervalMin = interval.value;
			var action = s.admin && (subName.value || userAgent.value || Object.keys(more).length || detect.checked) ?
				request('import_content', { url: link, name: subName.value.trim(), userAgent: userAgent.value.trim() }) : callImport(link).then(result);
			return action.then(async function(profile) {
				if (Object.keys(more).length) {
					try { await request('profile_update', Object.assign({ profileId: profile.id }, more)); }
					catch (e) { notice('订阅已导入，请在管理配置中重新设置更新选项。'); report(e); }
				}
				if (detect.checked) {
					try {
						var detail = result(await callDetail(profile.id)), nodes = detail.nodes || [], count = Number(limit.value) || nodes.length;
						for (var n of nodes.slice(0, count)) await s.locate(profile.id, n.id, false).catch(report);
					} catch (e) { report(e); }
				}
				subName.value = userAgent.value = '';
				url.value = '';
				flash(done, '已导入');
				return s.reloadProfiles();
			});
		}, 'cbi-button-action'), done ]) ]) : '', s.admin ? importTools(s, url) : '', mine ]);
}

// kept outlives the row, which a reload rebuilds: done tells the last result,
// own lists the library's own nodes once opened.
function profile(s, p, describe, kept) {
	var stale = E('div', { 'class': 'mx-stale' }), done = kept.done;
	function own() {
		return callDetail(p.id).then(result).then(function(d) {
			var alone = d.profile.soloNode, nodes = d.ownNodes || [];
			function use(zh, node) {
				return button(zh, function() {
					return s.solo(p.id, node).then(function() {
						if (!s.active()) flash(done, '已选用，点「连接」开始使用');
						return own();
					});
				});
			}
			// An empty library has nothing to run but a node alone.
			kept.own.replaceChildren.apply(kept.own, nodes.length ? nodes.map(function(n) {
				return row([ E('strong', {}, [ n.remark || n.name, n.id === alone ? text('span', 'mx-chip', '正在单独使用') : '' ]),
					n.id !== alone ? use('单独使用', n.id) : Number(p.nodeCount) ? use('恢复使用整个节点库', 'off') : '' ]);
			}) : [ text('p', 'mx-hint', '还没有自建节点') ]);
		});
	}
	function removed() {
		return callDetail(p.id).then(result).then(function(d) {
			var nodes = (d.nodes || []).filter(function(n) { return n.stale; });
			stale.replaceChildren.apply(stale, nodes.length ? nodes.map(function(n) {
				return row([ E('span', {}, [ n.remark || n.name ]), button('保留为本地节点', function() {
					return callArchive(n.id).then(result).then(removed).then(s.groupsChanged);
				}) ]);
			}) : [ text('p', 'mx-hint', '没有已移除的节点') ]);
		});
	}
	return E('div', { 'class': 'mx-item' }, [ E('strong', {}, [ profileName(p) ]), done,
		s.operate && p.kind === 'subscription' ? button('更新订阅', function() {
			return callRefresh(p.id).then(result).then(function() {
				flash(done, '已更新');
				return s.reloadProfiles();
			});
		}) : '',
		s.admin ? button('管理配置与节点', function() { return manageProfile(s, p, kept.manage); }) : '',
		s.admin && p.kind === 'library' ? button('自建节点', own) : '',
		s.admin ? button('已移除的节点', removed) : '' ].concat(describe ? describe(p) : [], [ kept.manage, kept.own, stale ]));
}


function selectOf(items, value, names) {
	var box = E('select', {}, items.map(function(item) {
		var option = E('option', { value: item[0] });
		if (names) option.textContent = item[1];
		else live(option, function(n) { n.textContent = tr(item[1]); });
		return option;
	}));
	if (value != null) box.value = value;
	return box;
}

function check(label, control, value) {
	control.checked = !!value;
	return E('label', { 'class': 'mx-check' }, [ control, text('span', '', label) ]);
}

function editor(lines) {
	return E('textarea', { 'class': 'mx-code', rows: lines, spellcheck: 'false', autocomplete: 'off' });
}

function pretty(value) { return JSON.stringify(value, null, 2); }

function savePatch(s, patch, done) {
	return callSettingsSet(JSON.stringify(patch)).then(result).then(function() {
		if (done) flash(done, '已保存'); else notice('已保存');
		return s.readSettings();
	});
}

function dns(s) {
	var done = E('span', { 'class': 'mx-done' });
	var area = editor(14), force = input('checkbox'), presets = E('div', { 'class': 'mx-row' });
	var name = input('text', 'example.org'), type = selectOf([ 'A', 'AAAA', 'CNAME', 'MX', 'NS', 'HTTPS', 'SRV', 'TXT' ].map(function(t) { return [ t, t ]; }));
	var answer = E('pre', { 'class': 'mx-output' }), changed = false, serial = 0;
	var form = features().dnsFields(area), extra = features().tree(area, '域名分流与过滤', 'dns');
	var labels = { system: '跟随系统 / 路由器', cnDoh: '国内防劫持 DoH', overseasDoh: '海外 DoH' };
	function fill(v) {
		area.value = pretty(v);
		form.refresh();
		area.oninput();
	}
	area.oninput = function() {
		changed = true; extra.refresh();
		done.textContent = '';
		Array.from(presets.children).forEach(function(b) { b.setAttribute('aria-pressed', 'false'); });
	};
	force.onchange = function() { done.textContent = ''; };
	function load() {
		var ticket = ++serial;
		return request('dns_settings').then(function(d) {
			if (ticket !== serial) return;
			if (!changed && d.config) { area.value = pretty(d.config); form.refresh(); extra.refresh(); }
			presets.replaceChildren();
			(d.presets || []).forEach(function(p) {
				var choice = button(labels[p.id] || p.id, function() {
					fill(p.config);
					Array.from(presets.children).forEach(function(b) { b.setAttribute('aria-pressed', String(b === choice)); });
				});
				choice.setAttribute('aria-pressed', String(!changed && p.id === d.current));
				presets.appendChild(choice);
				if (p.id === 'system') presets.appendChild(button('恢复默认', function() { force.checked = false; fill(p.config); }));
				if (p.id === 'cnDoh') presets.appendChild(button('修复节点域名解析', function() {
					var cfg = JSON.parse(area.value);
					cfg['proxy-server-nameserver'] = p.config['proxy-server-nameserver'];
					fill(cfg);
				}));
			});
		});
	}
	function save() {
		done.textContent = '';
		var value = area.value.trim();
		if (!value) throw new Error(tr('请输入 DNS 配置'));
		try { value = JSON.parse(value); } catch (_) { /* The daemon also reads YAML. */ }
		if (!value || Array.isArray(value) || ![ 'object', 'string' ].includes(typeof value))
			throw new Error(tr('请输入 DNS 配置'));
		var before = area.value, checked = force.checked;
		return savePatch(s, { dns: value, dnsForce: force.checked }, done).then(function() {
			if (area.value === before && checked === force.checked) changed = false;
			else done.textContent = '';
			return load();
		});
	}
	function query() {
		answer.textContent = '';
		return request('dns_query', { name: name.value.trim(), type: type.value }).then(function(d) {
			answer.textContent = d.dnsDisabled ? tr('DNS 未开启') : (d.answer || []).map(function(a) {
				return a.data;
			}).join('\n') || 'RCODE ' + d.rcode;
		});
	}
	if (s.settings.dns) { area.value = pretty(s.settings.dns); form.refresh(); }
	load().catch(function(e) { presets.replaceChildren(errorBody(e), button('重试', load)); });
	return card('DNS', [
		check('覆盖订阅自带的 DNS', force, s.settings.dnsForce),
		text('p', 'mx-hint', '关闭时优先使用订阅自带的 DNS。保存后重新连接生效。'),
		presets, features().tabs([ [ 'form', '上游服务器', E('div', {}, [ form.node, extra ]) ], [ 'raw', 'JSON / YAML', field('DNS · JSON / YAML', area) ] ]),
		row([ button('保存 DNS', save, 'cbi-button-action'), reconnect(s), done ]),
		row([ name, type, button('查询运行中的 DNS', query) ]), answer, text('h3', '', 'DNS 防护'), features().probe(null, s)
	]);
}

function network(s) {
	var st = s.settings, own = selectOf([ [ 'library', '沿用节点库规则' ] ].concat(features().templates), s.settings.ownNodeRules || 'library'), ipv6 = input('checkbox'), sniff = input('checkbox');
	var url = input('text'), timeout = input('number'), count = input('number'), patch = editor(4);
	url.value = st.delayTestUrl || 'https://www.gstatic.com/generate_204';
	timeout.value = st.delayTimeoutMs || 5000;
	count.value = st.delayConcurrency || 8;
	function save() {
		return savePatch(s, { ownNodeRules: own.value || null, ipv6: ipv6.checked, sniffer: sniff.checked, delayTestUrl: url.value.trim(),
			delayTimeoutMs: Number(timeout.value), delayConcurrency: Number(count.value) });
	}
	var current = E('pre', { 'class': 'mx-output' }, [ pretty(st.advanced || {}) ]);
	return card('网络设置', [
		text('strong', '', '运行模式'), quickModes(s),
		row([ check('IPv6', ipv6, st.ipv6), check('流量嗅探', sniff, st.sniffer) ]),
		field('单独使用节点时的规则', own), field('测速地址', url), row([ field('超时（毫秒）', timeout), field('并发数', count) ]),
		row([ button('保存', save, 'cbi-button-action'), reconnect(s) ]),
		E('details', {}, [ text('summary', '', 'JSON'), current, field('仅填写要修改的高级键（JSON），null 清除该键', patch),
			button('保存高级设置', function() {
				var fields = JSON.parse(patch.value), edits = {};
				if (!fields || Array.isArray(fields) || typeof fields !== 'object') throw new Error('JSON object required');
				Object.keys(fields).forEach(function(k) { edits['advanced.' + k] = fields[k]; });
				return savePatch(s, edits).then(function() { current.textContent = pretty(s.settings.advanced || {}); });
			}) ])
	]);
}

function importTools(s, url) {
	var file = input('file'), source = editor(6), name = input('text'), preview = E('pre', { 'class': 'mx-output' });
	var kind = selectOf([ [ 'links', '分享链接 / 批量节点' ], [ 'config', '本地配置 / YAML' ], [ 'node', '自建节点 · JSON' ] ]);
	var pick = input('checkbox'), options = check('加入节点库', pick, true);
	var title = field('配置名称', name);
	var dest = E('select', {}), groupList = E('div', { 'class': 'mx-row' }), checks = [], pending = false;
	var destBox = E('details', {}, [ text('summary', '', '同时加入策略组'), dest, groupList ]);
	function destinations() {
		var old = dest.value;
		dest.replaceChildren(text('option', '', '不指定'));
		dest.firstChild.value = '';
		s.profiles.forEach(function(item) { dest.appendChild(E('option', { value: item.id }, [ profileName(item) ])); });
		dest.value = s.profiles.some(function(item) { return item.id === old; }) ? old : '';
		if (!dest.value) { checks = []; groupList.replaceChildren(); }
	}
	destinations();
	s.listen(function(what) { if (what === 'profiles') destinations(); });
	dest.onchange = function() {
		var id = dest.value;
		checks = [];
		groupList.replaceChildren();
		pending = !!id;
		if (!id) return;
		callDetail(id).then(result).then(function(d) {
			if (id !== dest.value) return;
			(d.groups || []).forEach(function(g) {
				var ctrl = input('checkbox');
				checks.push({ group: g.name, ctrl: ctrl });
				groupList.appendChild(E('label', { 'class': 'mx-check' }, [ ctrl, E('span', {}, [ g.name ]) ]));
			});
		}).catch(report).finally(function() { if (id === dest.value) pending = false; });
	};
	var inspect = button('预览节点', function() {
		return request('library_preview', { content: source.value }).then(function(r) { preview.textContent = pretty(r); });
	});
	function update() {
		show(options, kind.value !== 'config');
		show(title, kind.value === 'config');
		show(inspect, kind.value === 'links');
		show(destBox, kind.value === 'links');
		preview.textContent = '';
		source.placeholder = kind.value === 'node' ? '{"name":"Home","type":"socks5","server":"192.168.1.2","port":1080}' :
			kind.value === 'config' ? 'proxies:\n  - …' : 'ss://…\nvless://…';
	}
	kind.onchange = update;
	source.oninput = function() { preview.textContent = ''; };
	file.onchange = function() {
		var selected = file.files[0];
		if (!selected) return;
		if (/\.ya?ml$/i.test(selected.name)) kind.value = 'config';
		else if (/\.(ovpn|conf|txt)$/i.test(selected.name)) kind.value = 'links';
		source.value = '';
		update();
		selected.text().then(function(value) {
			if (file.files[0] === selected) source.value = value;
		}).catch(report);
	};
	function save() {
		var data = source.value.trim(), send;
		if (!data) throw new Error(tr('请先选择文件或粘贴内容'));
		if (kind.value === 'config') {
			send = request('import_content', { name: name.value.trim(), content: encodeText(source.value) });
		} else if (kind.value === 'node') {
			send = request('library_node', { mihomoSpec: JSON.parse(data), pick: pick.checked });
		} else {
			var groups = checks.filter(function(c) { return c.ctrl.checked; }).map(function(c) { return c.group; });
			if (dest.value && (pending || !groups.length)) throw new Error(tr('请选择目标策略组'));
			send = request('library_import', { content: data, pick: pick.checked,
				profileId: groups.length ? dest.value : undefined, groups: groups.length ? groups : undefined });
		}
		return send.then(function(r) {
			preview.textContent = (r.warnings || []).join('\n');
			source.value = name.value = file.value = '';
			notice('已导入');
			return s.reloadProfiles();
		});
	}
	update();
	var target = E('div', {}, [ row([ kind, file ]), title, source, options, destBox,
		row([ inspect, button('确认导入', save, 'cbi-button-action') ]), preview ]);
	var tabs = features().tabs([ [ 'paste', '文件与粘贴', target ], [ 'form', '手动添加', features().nodeForm(s) ], [ 'batch', '批量导入', features().batches(s) ] ]);
	function scanned(value) {
		var data = value.trim();
		if (/^(clash|mimox):\/\/install-config/i.test(data)) data = new URL(data).searchParams.get('url') || data;
		if (/^https?:\/\/\S+$/i.test(data) && s.operate) {
			url.value = data;
			url.focus();
			return;
		}
		tabs.querySelector('button').click();
		kind.value = 'links';
		update();
		source.value = data;
		source.focus();
	}
	return card('导入配置与节点', [ tabs, features().scan(scanned), row([ button('打开节点库', function() {
		return request('library_ensure', {}).then(function(r) {
			return s.reloadProfiles().then(function() { s.choose(r.libraryId); notice('已选中节点库'); });
		});
	}) ]) ]);
}

function removeItem(label, action) {
	return button('删除', function() {
		if (window.confirm(tr('确认删除') + ' ' + label + '？')) return action();
	});
}

function manageProfile(s, p, target) {
	function open() {
		return callDetail(p.id).then(result).then(function(d) {
			var meta = d.profile, name = input('text'), url = input('password', '留空不修改');
			var agent = input('text', '留空不修改'), auto = input('checkbox'), proxy = input('checkbox'), interval = input('number');
			name.value = meta.name;
			interval.value = meta.updateIntervalMin || '';
			function save() {
				var patch = { profileId: p.id, name: name.value.trim() };
				if (p.kind === 'subscription') {
					patch.autoUpdate = auto.checked;
					patch.useProxyUpdate = proxy.checked;
					patch.updateIntervalMin = interval.value || null;
					if (url.value) patch.url = url.value.trim();
					if (agent.value) patch.userAgent = agent.value.trim();
				}
				return request('profile_update', patch).then(s.reloadProfiles).then(open).then(function() { notice('已保存'); });
			}
			function reload() { return s.reloadProfiles().then(open); }
			var filter = selectOf([ [ '', '全部' ], [ 'favorite', '收藏' ], [ 'hidden', '隐藏' ], [ 'stale', '已移除的节点' ], [ 'needsReview', '待检查' ] ]);
			var nodes = (d.nodes || []).concat(d.ownNodes || []), search = input('text', '搜索节点'), list = E('div', {});
			function draw() {
				var seen = new Set(), found = nodes.filter(function(n) {
					if (seen.has(n.id) || filter.value && !n[filter.value]) return false;
					seen.add(n.id);
					return (n.name + ' ' + (n.remark || '')).toLowerCase().includes(search.value.toLowerCase());
				});
				list.replaceChildren();
				var offset = 0;
				function more() {
					found.slice(offset, offset + 30).forEach(function(n) {
						var remark = input('text', '备注'), fav = input('checkbox'), hide = input('checkbox');
						remark.value = n.remark || '';
						var extra = E('div', { 'class': 'mx-stale' });
						list.appendChild(row([ E('strong', {}, [ n.name, n.needsReview ? text('span', 'mx-chip', '待检查') : '', places[n.id] ? E('small', { 'class': 'mx-chip' }, [ places[n.id].city || places[n.id].country ]) : '' ]), remark, check('收藏', fav, n.favorite), check('隐藏', hide, n.hidden),
							button('保存', function() {
								var patch = { nodeId: n.id, remark: remark.value || null, favorite: fav.checked, hidden: hide.checked };
								return request('node_update', patch).then(function() {
									Object.assign(n, patch);
									s.groupsChanged();
									notice('已保存');
								});
							}), !n.inLibrary && n.source === 'user' ? button('加入节点库', function() {
								return request('library_pick', { nodeId: n.id }).then(reload);
							}) : '', n.source === 'user' || n.stale ? removeItem(n.name, function() {
								return request('node_delete', n.id).then(reload);
							}) : '', p.kind === 'library' && n.inLibrary ? button('移出节点库', function() {
								return request('unpick', n.id).then(reload);
							}) : '', s.operate ? button('设为出口', function() {
								if (s.active() && s.active().profileId === p.id) {
									return s.groups().then(function(view) {
										if (!view.running || view.profile !== p.id) throw new Error(tr('配置已变化，请刷新'));
										return s.selectPath(view, s.settings && s.settings.mode === 'global' ? 'GLOBAL' : view.primary || p.primaryGroup, n.name);
									});
								}
								return request('exit_pick', { profileId: p.id, nodeId: n.id }).then(s.groupsChanged).then(function() { notice('已保存'); });
							}) : '', s.backup ? button('编辑节点', function() { return nodeEditor(n, extra, reload); }) : '',
							p.kind === 'library' && n.inLibrary ? moveButtons(d.nodes, n, function(ids) {
								return request('library_order', { nodeIds: ids }).then(reload);
							}) : '', extra ]));
					});
					offset += 30;
					if (offset < found.length) {
						var next = button('显示更多', function() { next.remove(); more(); });
						list.appendChild(next);
					}
				}
				more();
			}
			filter.onchange = search.oninput = draw;
			var places = {};
			var locations = button('显示节点位置', function() {
				return request('locations').then(function(v) { places = v.locations || {}; draw(); });
			});
			draw();
			var preview = E('pre', { 'class': 'mx-output' });
			target.replaceChildren(E('div', {}, [
				p.kind !== 'library' ? E('div', {}, [ row([ field('配置名称', name) ]), p.kind === 'subscription' ? row([ field('订阅链接', url), field('User-Agent', agent) ]) : '',
					p.kind === 'subscription' ? row([ check('自动更新', auto, meta.autoUpdate), check('通过代理更新', proxy, meta.useProxyUpdate),
						field('更新间隔（分钟）', interval) ]) : '', row([ button('保存', save), removeItem(p.name, function() {
							return request('profile_delete', p.id).then(s.reloadProfiles);
						}) ]) ]) : '',
				row([ button('预览配置', function() { return request('preview', p.id).then(function(v) { preview.textContent = pretty(v); }); }),
					button('清理已移除节点', function() {
						if (window.confirm(tr('清理已移除节点') + '？')) return request('node_cleanup', p.id).then(reload);
					}), button('收起', function() { target.replaceChildren(); }) ]), preview, features().profileTools(s, p), s.backup && p.kind === 'local_yaml' ? yamlEditor(p, reload) : '', row([ search, filter, locations ]), list
			]));
		});
	}
	return open();
}

function policy(s) {
	var scope = E('select', {}), body = E('div', {}), serial = 0;
	function update() {
		var id = scope.value;
		scope.replaceChildren(live(E('option', { value: '' }), function(n) { n.textContent = tr('全局'); }));
		s.profiles.forEach(function(p) { scope.appendChild(E('option', { value: p.id }, [ profileName(p) ])); });
		scope.value = s.profiles.some(function(p) { return p.id === id; }) ? id : '';
		if (scope.value !== id) { serial++; body.replaceChildren(); }
	}
	update();
	s.listen(function(what) { if (what === 'profiles') update(); });
	function load() {
		var ticket = ++serial, id = scope.value, ref = id || s.chosen;
		body.replaceChildren();
		return Promise.all([ request('rules'), ref ? callDetail(ref).then(result) : null, id ? callAdditions(id).then(result).catch(function(){ return null; }) : null ]).then(function(data) {
			if (ticket !== serial) return;
			var detail = data[1] || {}, targets = (detail.groups || []).map(function(g) { return g.name; });
			if (data[2] && Array.isArray(data[2].additions)) detail.additions = data[2].additions;
			function changed() { s.groupsChanged(); notice('已保存'); return load(); }
			var rules = (data[0].rules || []).filter(here);
			function rule(r) {
				var value = input('text', 'DOMAIN-SUFFIX,example.org,DIRECT'), enabled = input('checkbox');
				var pos = selectOf([ [ 'prepend', '订阅规则之前' ], [ 'append', 'MATCH 之前' ] ], r.position || 'append');
				value.value = r.raw || '';
				var unreachable = r.id && rules.slice(0, rules.indexOf(r)).some(function(prev) {
					return prev.enabled && prev.position === r.position && /^MATCH,/i.test(prev.raw);
				});
				return E('div', { 'class': 'mx-tree' }, [ unreachable ? text('p', 'mx-alert', '在 MATCH 之后，永远不会命中') : '',
					features().ruleFields(value, targets), row([ pos, check('启用', enabled, r.enabled !== false),
					button(r.id ? '保存' : '添加规则', function() {
						return request('rule_save', { id: r.id, profileId: id || null, position: pos.value,
							raw: value.value.trim(), enabled: enabled.checked }).then(changed);
					}), r.id ? moveButtons(rules.filter(function(x) { return x.position === r.position; }), r, function(ids) {
						return request('rule_order', { ids: ids, profileId: id || null, position: r.position }).then(changed);
					}) : '', r.id ? removeItem(r.raw, function() { return request('rule_delete', { id: r.id }).then(changed); }) : '' ]) ]);
			}
			function override(o) {
				var name = input('text', '名称'), priority = input('number'), enabled = input('checkbox'), content = editor(5);
				name.value = o.name || '';
				priority.value = o.priority || '0';
				content.placeholder = o.id ? tr('留空保留原内容') : '';
				var kind = selectOf([ [ 'visual', '可视化' ], [ 'yaml_merge', 'YAML 合并' ], [ 'script', 'JavaScript' ] ], o.kind || 'visual');
				function draft() {
					return { id: o.id, profileId: id || undefined, name: name.value, priority: priority.value,
						content: content.value || undefined };
				}
				var log = E('pre', { 'class': 'mx-output' });
				var test = button('测试脚本', function() {
					return request('override_test', Object.assign(draft(), { profileId: ref })).then(function(v) {
						log.textContent = v.error || (v.output || []).join('\n') || 'OK';
					});
				});
				var visual = features().tree(content, '可视化覆写', 'visual', false, targets);
				var merge = features().tree(content, '合并配置', 'config', true, targets);
				var raw = E('details', {}, [ text('summary', '', '覆写原文'), content ]);
				var previous = kind.value, drafts = {};
				kind.onchange = function() {
					drafts[previous] = content.value;
					previous = kind.value;
					content.value = drafts[previous] || '';
					visual.open = kind.value === 'visual';
					merge.open = kind.value === 'yaml_merge';
					show(visual, visual.open); show(merge, merge.open);
					raw.open = kind.value === 'script';
					show(test, ref && raw.open);
				};
				kind.onchange();
				return E('details', {}, [ E('summary', {}, [ o.name || tr('添加覆写') ]),
					row([ name, kind, field('优先级', priority), check('启用', enabled, o.enabled !== false) ]),
					o.id && s.backup ? button('读取原内容', function() {
						if (content.value && !window.confirm(tr('放弃当前编辑？'))) return;
						return request('override_content', { id: o.id }).then(function(data) {
							kind.value = o.kind; kind.onchange();
							content.value = data.content;
							content.dispatchEvent(new Event('input'));
						});
					}) : o.id ? text('p', 'mx-hint', '服务不返回原内容。留空保留，填写后整体替换。') : '', visual, merge, raw,
					row([ button('保存', function() {
						return request('override_save', Object.assign(draft(), { kind: kind.value, enabled: enabled.checked })).then(changed);
					}), test, o.id ? removeItem(o.name, function() { return request('override_delete', { id: o.id }).then(changed); }) : '' ]), log ]);
			}
			function here(r) { return (r.profileId || '') === id; }
			body.appendChild(card('分流规则', rules.concat({}).map(rule)));
			var names = Array.from(new Set(['DIRECT','REJECT'].concat(targets,(detail.nodes || []).map(function(n){return n.name;})))).filter(function(n){return n && !n.includes(',');});
			body.appendChild(card('设备与接口分流',[inventory(null,names,function(raw){
				return request('rule_save',{profileId:id||null,raw:raw,position:'prepend',enabled:true}).then(changed);
			})]));
			function routeProtocol(proto) {
				var prefix = 'NETWORK,' + proto + ',';
				var existing = rules.find(function(r){ return r.position === 'prepend' && r.raw.toUpperCase().startsWith(prefix); });
				var chosen = existing && existing.raw.slice(prefix.length);
				var to = selectOf((chosen && !names.includes(chosen) ? names.concat(chosen) : names).map(function(n){return [n,n];}),chosen,true);
				return row([field(proto,to),button(proto==='UDP'?'保存 UDP 出口':'保存 TCP 出口',function(){
					return request('rule_save',{id:existing && existing.id,profileId:id||null,raw:prefix+to.value,position:'prepend',enabled:true}).then(changed);
				})]);
			}
			body.appendChild(card('自动选点与故障切换',[features().automaticGroup(id,detail,changed)]));
			body.appendChild(card('按协议分流',[text('p','mx-hint','规则按顺序命中。这里更新首条相应的前置协议规则，保存后重连生效。'),routeProtocol('TCP'),routeProtocol('UDP')]));
			body.appendChild(card('覆写', (detail.overrides || []).filter(here).concat({}).map(override)));
			if (id && detail.profile) body.appendChild(composition(s, detail, changed));
		});
	}
	scope.onchange = function() { load().catch(report); };
	return E('div', {}, [ card('规则与覆写', [ row([ scope, button('读取规则', load), reconnect(s) ]),
		text('p', 'mx-hint', '保存后，重新连接才会生效。') ]), body ]);
}

function composition(s, d, changed) {
	var id = d.profile.id, source = selectOf([ [ '', '使用配置自身规则' ] ].concat(features().templates.map(function(t) { return [ t[0], tr(t[1]) ]; }), s.profiles.filter(function(p) {
		return p.id !== id && p.kind !== 'library';
	}).map(function(p) { return [ 'borrow:' + p.id, p.name ]; })), d.profile.ruleSource || '', true);
	var rows = [ row([ field('规则来源', source), button('保存', function() {
		return request('profile_update', { profileId: id, ruleSource: source.value || null }).then(s.reloadProfiles).then(changed);
	}) ]) ];
	var groups = d.groups || [], nodes = (d.nodes || []).concat(d.ownNodes || []);
	if (groups.length) {
		var group = selectOf(groups.map(function(g) { return [ g.name, g.name ]; }), null, true);
		var node = selectOf(nodes.map(function(n) { return [ n.id, n.name ]; }), null, true);
		var origin = selectOf([ [ '', tr('当前配置') ] ].concat(s.profiles.filter(function(p) { return p.id !== id; })
			.map(function(p) { return [ p.id, profileName(p) ]; })), '', true);
		origin.onchange = function() {
			var selected = origin.value;
			node.replaceChildren();
			(selected ? callDetail(selected).then(result) : Promise.resolve(d)).then(function(src) {
				if (origin.value !== selected) return;
				(src.nodes || []).concat(src.ownNodes || []).forEach(function(n) {
					node.appendChild(E('option', { value: n.id }, [ n.remark || n.name ]));
				});
			}).catch(report);
		};
		rows.push(row([ field('来源配置', origin), field('策略组', group), field('节点', node), button('追加成员', function() {
			if (!node.value) throw new Error(tr('请选择节点'));
			return request('addition_add', { profileId: id, groupName: group.value, member: { node: node.value }, position: 'tail' }).then(changed);
		}) ]));
	}
	(d.additions || []).forEach(function(a) {
		var member = nodes.find(function(n) { return n.id === a.member.node; });
		rows.push(row([ E('span', {}, [ a.groupName, ' · ', member ? member.name : pretty(a.member) ]),
			removeItem(a.groupName, function() { return request('addition_delete', { id: a.id }).then(changed); }) ]));
	});
	if (/^borrow:/.test(d.profile.ruleSource)) rows.push(features().borrow(d, changed));
	return card('策略组', rows);
}

function tools(s) {
	var host=E('div',{}), serial=0;
	var history=new Map();
	function load() {
		var ticket=++serial;
		return s.groups().then(function(view) {
			if(ticket!==serial)return;
			if(view.note){host.replaceChildren(text('p','mx-hint',view.note));return;}
			var groups=view.groups.filter(function(g){return g.type==='Selector' && g.options && g.options.length;});
			if(!groups.length){host.replaceChildren(text('p','mx-hint','暂无匹配数据'));return;}
			var group=selectOf(groups.map(function(g){return [g.name,g.name];}),view.primary,true);
			if(group.selectedIndex<0)group.selectedIndex=0;
			var metric=selectOf([['avg','最近十次平均'],['ema','移动平均'],['last','最新延迟']],'avg');
			var list=E('div',{'class':'mx-results'}), info=E('small',{'class':'mx-hint'});
			var pick=button('按当前排名选择',function(){
				var top=rank()[0];
				if(!top || !top.ok || view.profile!==s.chosen || view.running!==s.running())throw new Error(tr('请重新读取策略组'));
				if(window.confirm(tr('按当前排名选择') + ' · '+top.name))return s.select(view,group.value,top.name).then(load);
			});
			function entries() {
				var g=groups.find(function(it){return it.name===group.value;});
				return g.options.filter(function(name){return !['DIRECT','REJECT','REJECT-DROP','PASS'].includes(name);}).slice(0,50).map(function(name){
					var key=JSON.stringify([view.profile,view.plan,group.value,name]);
					if(!history.has(key))history.set(key,{name:name,values:[]});
					return history.get(key);
				});
			}
			function rank() {
				return entries().filter(function(x){return x.values.length;}).map(function(x){
					var valid=x.values.filter(function(n){return n>=0;});
					var avg=valid.reduce(function(a,b){return a+b;},0)/Math.max(1,valid.length);
					var ema=valid.reduce(function(a,b){return a==null?b:(a*0.7+b*0.3);},null);
					var last=x.values[x.values.length-1];
					return {name:x.name,ok:last>=0,rate:Math.round(100*valid.length/x.values.length),ms:Math.round(metric.value==='last'?last:metric.value==='ema'?ema:avg)};
				}).sort(function(a,b){return Number(b.ok)-Number(a.ok)||a.ms-b.ms;});
			}
			function draw() {
				var rows=rank();
				pick.disabled=!rows.length || !rows[0].ok || !s.operate;
				list.replaceChildren.apply(list,rows.map(function(x){return E('div',{'class':'mx-record'},[
					E('strong',{},[x.name]),E('small',{},[tr('成功率')+' '+x.rate+'%']),E('span',{'class':'mx-chip'},[x.ok?x.ms+' ms':tr('超时')])]);}));
			}
			metric.onchange=draw;
			group.onchange=function(){serial++;info.textContent='';draw();};
			var start=button('开始采样',async function(){
				var token=++serial,items=entries();
				for(var j=0;j<items.length;j++){
					if(token!==serial||view.profile!==s.chosen||view.running!==s.running())break;
					info.textContent=(j+1)+' / '+items.length;
					var ms=await s.measure(view,items[j].name);
					if(token!==serial)break;
					items[j].values.push(Number(ms));
					if(items[j].values.length>10)items[j].values.shift();
					draw();
				}
			});
			host.replaceChildren(row([field('策略组',group),field('排名方式',metric)]),row([start,button('停止采样',function(){serial++;}),pick,info]),list);
			draw();
		});
	}
	return E('div',{'class':'mx-stack'},[features().monitor(s),card('节点健康检查',[text('p','mx-hint','仅手动采样，每轮最多 50 个候选，使用当前测速地址。记录保留到刷新页面。'),button('读取策略组',load),host])]);
}

function moveButtons(items, item, save) {
	var index = items.indexOf(item);
	if (index < 0) return '';
	function move(by) {
		var ids = items.map(function(x) { return x.id; });
		ids.splice(index, 1);
		ids.splice(index + by, 0, item.id);
		return save(ids);
	}
	return E('span', {}, [ index ? button('上移', function() { return move(-1); }) : '',
		index < items.length - 1 ? button('下移', function() { return move(1); }) : '' ]);
}

function encodeText(value) {
	var bytes = new TextEncoder().encode(value), raw = '';
	for (var i = 0; i < bytes.length; i += 8192)
		raw += String.fromCharCode.apply(null, bytes.subarray(i, i + 8192));
	return btoa(raw);
}

function yamlEditor(p, reload) {
	var target = E('div', {});
	return E('div', {}, [ button('可视化编辑配置', function() {
		return request('profile_yaml', { profileId: p.id }).then(function(data) {
			var area = editor(16);
			area.value = new TextDecoder('utf-8', { fatal: true }).decode(Uint8Array.from(atob(data.content), function(c) {
				return c.charCodeAt(0);
			}));
			var form = features().tree(area, '配置内容', 'config', true);
			form.open = true;
			target.replaceChildren(text('p', 'mx-hint', '内容可能包含密码和私钥，请妥善保管。'), form,
				E('details', {}, [ text('summary', '', 'YAML'), area ]),
				row([ button('保存', function() {
					return request('yaml_save', { profileId: p.id, revision: data.revision, content: encodeText(area.value) })
						.then(reload).then(function() { notice('已保存'); });
				}), button('收起', function() { target.replaceChildren(); }) ]));
		});
	}), target ]);
}

function nodeEditor(n, target, reload) {
	var ref = { nodeId: n.id };
	return request('node_detail', ref).then(function(d) {
		var patch = editor(6), output = E('pre', { 'class': 'mx-output' });
		var engine = selectOf([ 'auto' ].concat(d.usableEngines || []).map(function(k) { return [ k, k ]; }), d.engine);
		patch.value = d.userPatch ? pretty(d.userPatch) : '';
		target.replaceChildren(text('p', 'mx-hint', '内容可能包含密码和私钥，请妥善保管。'),
			E('details', {}, [ text('summary', '', '详情'), E('pre', { 'class': 'mx-output' }, [ pretty(d.mihomoSpec || d.xrayOutbound) ]) ]),
			features().patchFields(d, patch), features().probe(n.id), row([ engine, button('保存', function() {
				return request('node_update', { nodeId: n.id, engine: engine.value || d.engine,
					userPatch: patch.value.trim() ? JSON.parse(patch.value) : null }).then(reload);
			}), d.needsReview ? button('标记已检查', function() {
				return request('node_update', { nodeId: n.id, needsReview: false }).then(reload);
			}) : '', button('导出节点', function() {
				return request('node_export', ref).then(function(data) { output.replaceChildren(E('code', {}, [ [ data.link, data.yaml ].filter(Boolean).join('\n') ]));
					if (data.link) output.appendChild(features().qr(data.link)); });
			}), button('收起', function() { target.replaceChildren(); }) ]), output);
	});
}

function webdav(passphrase) {
	var url = input('text', 'https://…/'), user = input('text', '用户名'), password = input('password', '密码');
	var name = input('text', 'MimoX.mimoxbak'), files = E('div', {});
	function account() { return { url: url.value.trim(), username: user.value, password: password.value }; }
	function transfer(file, restore) {
		if (!passphrase.value) throw new Error(tr('请先输入备份口令'));
		if (restore && !window.confirm(tr('恢复会先断开连接，并替换全部配置和设置。继续？'))) return;
		return request(restore ? 'dav_restore' : 'dav_upload', Object.assign(account(), { name: file, passphrase: passphrase.value }))
			.then(function() {
				passphrase.value = '';
				if (restore) window.location.reload(); else notice('已保存');
			});
	}
	function clear() { files.replaceChildren(); }
	url.oninput = user.oninput = password.oninput = clear;
	function list() {
		var credentials = account();
		return request('dav_list', credentials).then(function(data) {
			if (pretty(credentials) !== pretty(account())) return;
			clear();
			(data.names || []).forEach(function(file) {
				files.appendChild(row([ E('span', {}, [ file ]), button('恢复备份', function() { return transfer(file, true); }) ]));
			});
		});
	}
	return E('details', {}, [ E('summary', {}, [ 'WebDAV' ]), field('URL', url), row([ user, password ]),
		row([ button('测试连接', function() { return request('dav_test', account()).then(function() { notice('OK'); }); }),
			button('列出备份', list) ]), files,
		row([ name, button('上传备份', function() { return transfer(name.value.trim() || 'MimoX.mimoxbak', false); }) ]) ]);
}
function listeners(s) {
	var saved = s.settings, done = E('span', { 'class': 'mx-done' });
	var mixed = input('number', '留空自动分配'), http = input('number', '留空不开启'), socks = input('number', '留空不开启');
	var share = input('checkbox'), addr = input('text', '留空自动选择'), user = input('text', '留空不需要密码'), pass = input('password', '留空保留原密码');
	var lan = E('div', { 'class': 'mx-fields' }, [ field('局域网 IPv4 地址', addr), field('用户名', user), field('密码', pass) ]);
	share.onchange = function() { show(lan, share.checked); };
	function fill() {
		var adv = saved.advanced || {};
		mixed.value = saved.mixedPort || '';
		http.value = adv.port || '';
		socks.value = adv['socks-port'] || '';
		share.checked = !!saved.allowLan;
		addr.value = saved.lanAddress || '';
		user.value = saved.hasLanPassword && saved.lanUser || '';
		pass.value = '';
		share.onchange();
	}
	function save() {
		var patch = { mixedPort: Number(mixed.value), allowLan: share.checked,
			'advanced.port': http.value ? Number(http.value) : null,
			'advanced.socks-port': socks.value ? Number(socks.value) : null,
			lanAddress: addr.value.trim(), lanUser: user.value.trim() || null };
		if (!patch.lanUser || pass.value) patch.lanPassword = patch.lanUser ? pass.value : null;
		return callSettingsSet(JSON.stringify(patch)).then(result).then(function() {
			flash(done, '已保存');
			return callSettings().then(result);
		}).then(function(now) {
			saved = s.settings = now;
			fill();
		});
	}
	s.resetPorts = function() { saved = s.settings; fill(); };
	fill();
	return card('代理端口', [
		text('p', 'mx-hint', '保存后，重新连接才会生效。'),
		E('div', { 'class': 'mx-fields' }, [ field('混合端口', mixed), field('单独的 HTTP 端口', http), field('单独的 SOCKS5 端口', socks) ]),
		E('label', { 'class': 'mx-check' }, [ share, text('span', '', '允许局域网连接（TCP）') ]), lan,
		row([ button('保存', save, 'cbi-button-action'), reconnect(s), done ])
	]);
}

function backup() {
	var staged = '/var/run/mimox/backup/';
	var password = input('password', '备份口令');
	function download() {
		if (!password.value) throw new Error('请先输入备份口令');
		return callExport(password.value).then(result).then(function(name) {
			var form = E('form', { method: 'post', action: L.env.cgi_base + '/cgi-download' });
			var args = { sessionid: rpc.getSessionID(), path: staged + name, filename: 'MimoX.mimoxbak' };
			Object.keys(args).forEach(function(key) {
				form.appendChild(E('input', { type: 'hidden', name: key, value: args[key] }));
			});
			document.body.appendChild(form);
			form.submit();
			form.remove();
			password.value = '';
		});
	}
	var upload = button('恢复备份', function() {
		return callPrepare().then(result).then(function(name) {
			return ui.uploadFile(staged + name, upload).then(function(file) {
				if (!file || !confirm(tr('恢复会先断开连接，并替换全部配置和设置。继续？'))) return;
				return callRestore(name, password.value).then(result).then(function() { window.location.reload(); });
			});
		});
	});
	return card('备份', [ text('p', 'mx-hint', '备份里有订阅地址、节点密码和私钥，请妥善保管。'),
		row([ E('span', { 'class': 'mx-grow' }, [ password ]), button('导出备份', download, 'cbi-button-action'), upload ]), webdav(password) ]);
}

function remote(status, writable) {
	if (!status.enabled)
		return card('远程控制', [ text('p', 'mx-hint', '未开启。管理员可在路由器设置中配置局域网监听地址。') ]);
	var role = E('select', { 'class': 'cbi-input-select' }, Object.keys(roles).map(function(id) {
		var option = text('option', '', roles[id][0]);
		option.value = id;
		return option;
	}));
	var scope = live(E('p', { 'class': 'mx-hint' }), function(n) { n.textContent = tr(roles[role.value][1]); });
	role.onchange = function() { scope.mxLive(scope); };
	var label = input('text', '设备名称，例如：我的手机');
	label.maxLength = 64;
	var output = E('div', { 'class': 'mx-pair' }), list = E('div', {});
	function showTokens() {
		return callRemoteTokens().then(result).then(function(r) {
			var tokens = (r && r.tokens) || [];
			list.replaceChildren.apply(list, tokens.length ? tokens.map(function(t) {
				var paired = new Date(t.createdAt);
				return E('div', { 'class': 'mx-item' }, [
					E('strong', {}, [ t.name, roles[t.role] ? text('span', 'mx-chip', roles[t.role][0]) : ' ' + t.role ]),
					live(E('small', {}), function(n) {
						n.textContent = tr('配对时间') + ' ' + (isNaN(paired) ? t.createdAt : paired.toLocaleString(english ? 'en' : 'zh-CN'));
					}),
					writable ? button('撤销', function() {
						return callRemoteRevoke(t.id).then(result).then(showTokens);
					}, 'cbi-button-negative') : '' ]);
			}) : [ text('p', 'mx-hint', '还没有配对的设备') ]);
		}).catch(report);
	}
	function pair() {
		return callRemotePair(role.value, label.value.trim() || 'MimoX client', '').then(result).then(function(r) {
			// Open in MimoX hands the link to the app, which asks before adding the router.
			var open = text('a', 'btn cbi-button-action', '在 MimoX 中打开');
			open.href = r.link;
			output.replaceChildren(open, features().qr(r.link),
				text('p', 'mx-hint', '也可以把链接复制到 MimoX「设置 → 远程设备」。链接含有这台设备的令牌，只能交给它本身。'),
				E('textarea', { 'readonly': true, 'rows': 3, 'click': function(ev) { ev.target.select(); } }, [ r.link ]));
			return showTokens();
		});
	}
	showTokens();
	return E('div', {}, [
		writable ? card('配对新设备', [ text('p', 'mx-hint', '用手机或电脑上的 MimoX 控制这台路由器。'),
			E('div', { 'class': 'mx-fields' }, [ field('设备', label), field('权限', role) ]), scope,
			button('生成配对链接', pair, 'cbi-button-action'), output ]) : '',
		card('已配对的设备', [ list, E('details', {}, [ text('summary', '', '详情'), E('dl', { 'class': 'mx-kv' }, [
			text('dt', '', '监听地址'), E('dd', {}, [ status.listen ]),
			text('dt', '', '证书 SHA-256'), E('dd', {}, [ E('code', {}, [ status.certSha256 ]) ]) ]) ]) ])
	]);
}


// Read only the same router facts available to a LuCI administrator.
// Keep logical interface names for display and submit typed prefixes only.
function inventory(fields, destinations, saveRule) {
	var hosts = rpc.declare({ object:'luci-rpc', method:'getHostHints', params:[] });
	var networks = rpc.declare({ object:'network.interface', method:'dump', params:[] });
	var content=E('div',{'class':'mx-stack'}), seen=0;
	function append(key,value){
		var ctrl=fields[key], values=ctrl.value.split(/[\s,]+/).filter(Boolean);
		if(!values.some(function(v){return v.toLowerCase()===value.toLowerCase();}))values.push(value);
		ctrl.value=values.join('\n');
		ctrl.dispatchEvent(new Event('input'));notice('已填入，保存后生效');
	}
	function load(){
		var ticket=++seen;
		return Promise.all([hosts().catch(function(){return {}; }),networks().catch(function(){return {}; })]).then(function(res){
			if(ticket!==seen)return;
			var hints=res[0]||{}, entries=[], sources=[];
			function valid(addr){return typeof addr==='string' && /^(?:[0-9.]+|[0-9a-f:]+)$/i.test(addr) && !/^(?:fe[89ab]|::1$|127\.|0\.0\.0\.0$)/i.test(addr);}
			Object.keys(hints).sort().forEach(function(mac){
				if(!/^[\da-f][02468ace](:[\da-f]{2}){5}$/i.test(mac))return;
				var hint=hints[mac]||{}, title=(hint.name||hint.hostname||'')+' · '+mac;
				var ips=[].concat(hint.ipaddrs||hint.ipaddr||[],hint.ip6addrs||hint.ip6addr||[]).filter(valid);
				ips.forEach(function(ip){sources.push([ip+(ip.includes(':')?'/128':'/32'),(hint.name||mac)+' · '+ip]);});
				if(!fields)return;
				var actions=[button('加入直连名单',function(){append('bypass_mac',mac);}),button('加入接管名单',function(){append('only_mac',mac);})];
				if(ips.length){
					var pick=selectOf(ips.map(function(ip){return [ip,ip];}),ips[0],true);
					actions.push(pick,button('按地址直连',function(){append('bypass_clients',pick.value);}));
				}
				entries.push(E('div',{'class':'mx-tree'},[E('strong',{},[title]),row(actions)]));
			});
			((res[1]||{}).interface||[]).forEach(function(net){
				if(!net.up || net.interface==='loopback' || /^wan[0-9]*$/i.test(net.interface))return;
				if((net.route||[]).some(function(r){return Number(r.mask)===0 && (r.target==='0.0.0.0'||r.target==='::');}))return;
                if(fields && fields.flow.checked)entries.push(row([E('strong',{},[net.interface+' · '+(net.l3_device||net.device||'')]),button('加入调度接口',function(){append('interfaces',net.interface);}),button('加入设备',function(){var d=net.l3_device||net.device;if(d)append('interfaces','@'+d);})]));
				[].concat(net['ipv4-address']||[],net['ipv6-address']||[],net['ipv6-prefix-assignment']||[]).forEach(function(item){
					if(!valid(item.address)||!Number.isInteger(item.mask)||item.mask<=0)return;
					var cidr=item.address+'/'+item.mask, desc=net.interface+' · '+(net.l3_device||net.device||'')+' · '+cidr;
					sources.push([cidr,desc]);
					if(fields)entries.unshift(row([E('strong',{},[desc]),button('加入 LAN 网段',function(){append('lan',cidr);})]));
				});
			});
			if(saveRule && sources.length){
				var source=selectOf([['',tr('请选择设备或接口')]].concat(sources),'',true);
				var to=selectOf(destinations.map(function(k){return [k,k];}),'DIRECT',true);
				entries.push(row([field('来源地址',source),field('目标策略',to),button('保存来源规则',function(){
					if(!source.value)throw Error(tr('请选择设备或接口'));
					return saveRule('SRC-IP-CIDR,'+source.value+','+to.value);
				})]));
			}
			if(!entries.length)entries.push(text('p','mx-hint','未获取到设备信息，请检查权限或手动添加。'));
			content.replaceChildren.apply(content,entries);
		});
	}
	return E('div',{'class':'mx-stack'},[text('p','mx-hint','当前地址来自 DHCP、邻居表与接口快照。地址变化后请重新核对，勿选择外网接口。'),button('读取设备与接口',load),content]);
}

function deviceSettings() {
	var area = E('div', {'class':'mx-device'});
	function load() {
		if (!ui.changes || !ui.changes.init || !ui.changes.apply) throw new Error(tr('当前 LuCI 不支持应用设备设置'));
		return Promise.all([ L.require('uci'), callFeatures().then(result) ]).then(function(modules) {
			var uci = modules[0], caps = modules[1], capable = caps.helper && caps.fw4 && caps.nft;
			return uci.load('mimox').then(function() {
				var bindings = [], fields = {};
				function section(id, defs) {
					return E('div', { 'class': 'mx-fields' }, defs.map(function(item) {
						var key = item[0], kind = item[2], original = uci.get('mimox', id, key);
						var ctrl = kind === 'list' ? editor(3) : kind === 'choice' ? selectOf(item[3]) : input(kind || 'checkbox');
						if (original == null && item[4] != null) original = item[4];
						fields[key] = ctrl;
						if (key === 'gateway_enabled' && !capable && original !== '1') ctrl.disabled = true;
						var start = original == null ? '' : Array.isArray(original) ? original.join('\n') : String(original);
						if (kind) ctrl.value = start;
						if (kind === 'number') { ctrl.min = key === 'mtu' ? 1280 : key === 'dns_port' || key === 'tproxy_port' ? 0 : 1; ctrl.max = key === 'mtu' ? 9000 : 65535; }
						bindings.push(function() {
							var value = kind ? ctrl.value.trim() : ctrl.checked ? '1' : '0';
							if (value === start || (!kind && !start && value === '0')) return;
							if (!ctrl.checkValidity() || kind === 'number' && !value) throw new Error(tr('请检查端口'));
							if (kind === 'list') {
								value = Array.from(new Set(value.split(/[\s,]+/).filter(Boolean)));
								if (value.length > (/(tcp|udp)$/.test(key) ? 256 : (key==='pins'||key==='matchers'?128:64))) throw new Error(tr('条目过多'));
								value = value.map(function(v) {
									if(key==='pins'||key==='matchers'){
                                        if(value.length>128||!(key==='pins'?validPin(v):validMatcher(v)))throw Error(tr('请检查域名和专用地址'));
                                        return v;
                                    }
                                    if(key==='interfaces'||key==='processes'){
                                        if(value.length>(key==='interfaces'?8:16)||!(key==='interfaces'?/^@?[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$/:/^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}(=[1-8]{1,8})?$/).test(v)||(v.includes('=')&&new Set(v.split('=')[1]).size!==v.split('=')[1].length)||['lo','loopback','mihomo','xray','mimoxd','mimox-gateway','mx-tun'].includes(v.replace(/^@/,'').split('=')[0])||value.filter(function(y){return y.replace(/^@/,'').split('=')[0]===v.replace(/^@/,'').split('=')[0];}).length>1)throw Error(tr('请检查接口或进程名'));
                                        return v;
                                    }
                                    if (/_mac$/.test(key)) {
										if (!/^[\da-f][02468ace](:[\da-f]{2}){5}$/i.test(v) || v === '00:00:00:00:00:00') throw new Error(tr('请检查设备 MAC 地址'));
										return v.toLowerCase();
									}
									if (/(_tcp|_udp|_port)$/.test(key)) {
										if (!/^\d+$/.test(v) || +v < 1 || +v > 65535) throw new Error(tr('请检查端口'));
										return String(+v);
									}
									var parts = v.split('/'), ip = parts[0], v6 = ip.includes(':'), limit = v6 ? 128 : 32;
									var valid = /^(0|[1-9]\d{0,2})(\.(0|[1-9]\d{0,2})){3}$/.test(ip) && ip.split('.').every(function(n) { return +n < 256; });
									if (v6 && /^[\da-f:]+$/i.test(ip)) {
										try { valid = !!new URL('http://[' + ip + ']/').hostname; } catch (_) { valid = false; }
									}
									if (!valid || parts.length > 2 || parts.length === 2 && (!/^\d+$/.test(parts[1]) || +parts[1] > limit))
										throw new Error(tr('请检查 IP 地址和网段'));
									return ip + '/' + (parts.length === 2 ? Number(parts[1]) : limit);
								});
							}
							if (key === 'lan' && !value.length) throw new Error(tr('请填写局域网网段'));
							return function() {
								if (value.length) uci.set('mimox', id, key, value);
								else uci.unset('mimox', id, key);
							};
						});
						return kind ? field(item[1], ctrl) : check(item[1], ctrl, start === '1');
					}));
				}
				var user = uci.get('mimox','main','run_user') || 'mimox';
				var users = [ [ 'mimox','普通用户' ], [ 'root','特权用户' ] ];
				if (user !== 'mimox' && user !== 'root') users.unshift([user,user]);
				var main = section('main', [ [ 'run_user','服务权限','choice',users,user ], [ 'enabled','启用服务' ], [ 'auto_reconnect','重启后自动重连' ],
					[ 'gateway_enabled','启用网关功能' ], [ 'remote_enabled','启用远程控制' ],
					[ 'remote_listen','局域网监听地址与端口','text' ] ]);
				var gateway = section('gateway', [ [ 'ipv4','IPv4' ], [ 'ipv6','IPv6' ], [ 'router_self','接管路由器本机' ],
					[ 'lan','局域网网段','list' ], [ 'exclude','排除网段','list' ], [ 'management_port','管理端口','list' ],
					[ 'dns_port','DNS 端口（0 关闭）','number' ], [ 'redirect_port','重定向端口','number' ], [ 'mark','路由标记','text' ] ]);
				var advanced = section('gateway', [
					[ 'tproxy_port','TPROXY 监听端口','number',null,'0' ], [ 'tproxy_tcp','TCP 也使用 TPROXY' ], [ 'flow','启用 eBPF 逐连接调度' ],
                    ['interfaces','按逻辑接口调度','list'],['processes','本机进程名','list'],['native','启用内核套接字交付'],['pins','域名与专用地址','list'],['matchers','域名旁路条件','list'],
					[ 'tun','局域网 TUN 接管' ], [ 'stack','TUN 协议栈','choice',[ ['system','system'],['mixed','mixed'],['gvisor','gVisor'] ],'system' ],
					[ 'mtu','MTU','number',null,'1500' ]
				]);
				var choices = [ ['仅 TCP 重定向','仅转发 TCP。UDP 除 DNS 外按原路由处理。',capable],
					['混合接管','TCP 使用重定向，UDP 使用 TPROXY。',capable && caps.policy && caps.tproxy],
					['TPROXY','TCP 和 UDP 都保留原始目标地址。',capable && caps.policy && caps.tproxy],
					['TUN','TCP 和 UDP 通过 mx-tun 转发。优先使用 system，其他协议栈需要内核支持 gVisor。',capable && caps.policy && caps.tun && caps.forward && caps.input] ];
				var note=E('p',{'class':'mx-hint'}),lastPort=fields.tproxy_port.value;
				var flowHelp=text('p','mx-hint','逻辑接口或 @设备名，每行一个，留空使用 lan。最多 8 个接口和 16 个本机进程。可按自动组中从 1 开始的顺序指定首选节点，节点不可用时自动按健康权重分流。仅匹配新建套接字的本机进程。'),nativeHelp=text('p','mx-hint','直接交付按网段、MAC 和端口过滤。无法确认路由或内核不支持时使用 TPROXY。请先在自动策略中选择 eBPF。');
                var appName=input('text'), slotChecks=[];
                appName.maxLength=15; appName.placeholder=tr('本机进程名');
                var pref=E('div',{'class':'mx-actions'},[text('span','mx-hint','优先节点序号')]);
                for(var pos=1;pos<=8;pos++){
                    var cb=input('checkbox');slotChecks.push(cb);pref.appendChild(check(String(pos),cb,false));
                }
                pref.appendChild(text('span','mx-hint','可多选，留空按全部健康节点分流'));
                var policies=row([appName,pref,button('添加进程策略',function(){
                    var name=appName.value.trim();
                    if(!/^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$/.test(name)){appName.focus();return;}
                    var list=fields.processes.value.split(/[\s,]+/).filter(function(v){return v&&v.split('=')[0]!==name;});
                    var selected=slotChecks.map(function(c,i){return c.checked?String(i+1):'';}).join('');list.push(name+(selected?'='+selected:''));
                    fields.processes.value=list.join('\n');
                    appName.value='';slotChecks.forEach(function(c){c.checked=false;});
                })]);
                function hostOK(s){
                    return s.length<=253 && s.includes('.')&&!/^[\d.]+$/.test(s)&&s.split('.').every(function(v){return /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(v);});
                }
                function validPin(s){
                    var a=s.split('='),ip=a[1];
                    if(a.length!==2||!hostOK(a[0])||!ip)return false;
                    if(ip.includes(':')){
                        try{return /^[a-f0-9:]+$/i.test(ip)&&!!new URL('http://['+ip+']/').hostname;}catch(e){return false;}
                    }
                    return ip.split('.').length===4&&ip.split('.').every(function(n){return /^(0|[1-9]\d{0,2})$/.test(n)&&+n<=255;});
                }
                function validMatcher(s){
                    var parts=s.replace(/^!/,'').split(':');
                    if(parts.length===2&&['glob','tree'].includes(parts[0]))return hostOK(parts[1].replace(/[?*]/g,'a'));
                    if(parts.length===2&&parts[0]==='wildcard')return parts[1].startsWith('*.')&&hostOK(parts[1].slice(2));
                    return parts.length===2&&['exact','suffix','keyword'].includes(parts[0])&&hostOK((parts[0]==='keyword'?'k.':'')+parts[1]);
                }
                var host=input('text','输入域名'),address=input('text','专用 IPv4 或 IPv6'),pattern=input('text','匹配内容');
                var mode=selectOf([['exact','精确域名'],['suffix','域名后缀匹配'],['keyword','名称包含'],['wildcard','子域名通配符'],['glob','逐段通配（* 多字符，? 单字符）'],['tree','多级通配（** 匹配零至多层）']],'exact');
                mode.addEventListener('change',function(){pattern.placeholder=mode.value==='wildcard'?'*.example.com':mode.value==='tree'?'edge-??.**.example.com':mode.value==='glob'?'edge-??.cdn*.example.com':tr('匹配内容');});
                var action=selectOf([['','允许旁路'],['!','禁止旁路']],'');
                var warning=text('p','mx-hint','仅用于独占地址，同一地址的全部流量均可能直连。按路由器本地 DNS 校验，排除优先。禁止填写共享 CDN 或 Fake-IP。');
                function addRule(key,val,ok,ctrl){
                    ctrl.setCustomValidity(ok?'':tr('请检查域名和专用地址'));
                    if(!ok){ctrl.reportValidity();return;}
                    var lines=fields[key].value.split(/[\s,]+/).filter(Boolean);
                    if(!lines.includes(val))lines.push(val);
                    fields[key].value=lines.join('\n');
                    ctrl.value='';
                }
                address.oninput=pattern.oninput=function(){this.setCustomValidity('');};
                var domainBox=E('div',{'class':'mx-fields'},[warning,row([host,address,button('加入绑定',function(){
                    var val=host.value.trim().toLowerCase()+'='+address.value.trim();
                    addRule('pins',val,validPin(val),address);
                })]),row([action,mode,pattern,button('添加旁路条件',function(){
                    var val=action.value+mode.value+':'+pattern.value.trim().toLowerCase();
                    addRule('matchers',val,validMatcher(val),pattern);
                })])]);
                advanced.appendChild(domainBox);
                advanced.appendChild(policies);
                advanced.appendChild(flowHelp);advanced.appendChild(nativeHelp);
                function flowFields(){
                    var active=fields.flow.checked&&fields.tproxy_tcp.checked;
                    ['interfaces','processes','native','pins','matchers'].forEach(function(key){show(fields[key].parentNode,active);});
                    show(domainBox,active);show(policies,active);show(flowHelp,active);show(nativeHelp,active&&fields.native.checked);
                }
                fields.flow.onchange=flowFields;fields.native.onchange=flowFields;
                function choose(index,update) {
					if (update) {
						if (+fields.tproxy_port.value) lastPort=fields.tproxy_port.value;
						fields.tun.checked=index===3;
						fields.tproxy_tcp.checked=index===2;
						if(index!==2)fields.flow.checked=false;
						fields.tproxy_port.value=index===1 || index===2 ? (+lastPort?lastPort:'7893') : '0';
					}
					modes.forEach(function(b,j){b.setAttribute('aria-pressed',String(j===index));});
					note.textContent=tr(choices[index][1]);
					show(fields.flow.parentNode,index===2);flowFields();
					show(fields.tun.parentNode,false);show(fields.tproxy_tcp.parentNode,false);
					show(fields.tproxy_port.parentNode,index===1 || index===2);
					show(fields.mtu.parentNode,index===3);show(fields.stack.parentNode,index===3);
					show(advanced,index!==0);
					show(fields.only_udp.parentNode,index!==0);show(fields.bypass_udp.parentNode,index!==0);
					show(info,index!==0);
				}
				var modes=choices.map(function(c,j){
					var b=button(c[0],function(){choose(j,true);});
					b.disabled=!c[2];return b;
				});
				var badges=E('div',{'class':'mx-features'},[
					['fw4 / nft',capable],['ip-full',caps.policy],['TPROXY',caps.tproxy],['TUN',caps.tun && caps.forward && caps.input],['NET_RAW',caps.tpEngine],['NET_ADMIN',caps.tunEngine]
				].map(function(pair){
					return E('span',{'class':pair[1]?'ready':'missing','title':tr(pair[1]?'所需组件齐全':'缺少组件')},[(pair[1]?'✓ ':'− ')+pair[0]]);
				}));
				var info = text('p','mx-hint','仅接管局域网时请选择普通用户。高级接管共用一份 /usr/bin/mihomo，需要 ip-full、libcap-bin 和权限启动器。TUN 还需设备读写权限。');
				var access = section('gateway', [
					[ 'only_udp','仅代理指定 UDP 端口','list' ], [ 'bypass_udp','直连 UDP 端口','list' ],
					[ 'bypass_clients', '直连设备 IP 或网段', 'list' ], [ 'bypass_mac', '直连设备 MAC', 'list' ],
					[ 'only_mac', '仅接管指定 MAC', 'list' ], [ 'only_tcp', '仅代理指定 TCP 端口', 'list' ],
					[ 'bypass_tcp', '直连 TCP 端口', 'list' ]
				]);
				var hint = text('p','mx-hint','每行一项。仅接管列表留空表示不限。设备直连优先，包含 DNS。端口过滤仅影响局域网转发的 TCP 和 UDP。');
				var filters = E('div', { 'class': 'mx-tree' }, [ text('h3','','访问控制'), hint, inventory(fields), access ]);
				choose(fields.tun.checked?3:fields.tproxy_tcp.checked?2:+fields.tproxy_port.value?1:0,false);
				area.replaceChildren(badges, text('h3','','接管方案'),E('div',{'class':'mx-segments'},modes),note,info,advanced,text('h3','','服务与权限'),main, capable ? '' : text('p', 'mx-hint', '无法确认网关助手、fw4 和 nft，请使用基础代理或检查组件权限。'), text('h3', '', '网关接管'), gateway, filters,
					text('p','mx-hint','网段与管理端口每行一项。接管本机要求服务已有相应权限。请使用局域网地址开启远程控制。'),
					button('保存并应用', function() {
						var edits = bindings.map(function(read) { return read(); }).filter(Boolean);
						if (fields.gateway_enabled.checked) {
							var ports = [ 22, 80, 443 ].concat(fields.management_port.value.split(/[\s,]+/).filter(Boolean).map(Number));
							var dns = +fields.dns_port.value, redir = +fields.redirect_port.value;
							var tp = +fields.tproxy_port.value, tun = fields.tun.checked;
							if (modes.slice(1,3).some(function(b){return b.getAttribute('aria-pressed')==='true';}) && !tp) throw new Error(tr('请检查端口'));
							if(fields.flow.checked && (fields.router_self.checked || [tp,dns,redir].some(function(n){return n>=19880&&n<=19887;})))throw Error(tr('逐连接调度仅适用于局域网，需保留端口 19880 至 19887'));
                            if (tp && tun) throw new Error(tr('TPROXY 与 TUN 不能同时启用'));
							if (!tp && fields.tproxy_tcp.checked) throw new Error(tr('启用 TCP 透明代理前请先设置 UDP 透明端口'));
							if (fields.router_self.checked !== (fields.run_user.value === 'root')) throw new Error(info.textContent);
							if (!fields.router_self.checked && (tp && !caps.tpEngine || tun && !caps.tunEngine)) throw new Error(info.textContent);
							if ((tp || tun) && (!caps.policy || tp && !caps.tproxy || tun && (!caps.tun || !caps.forward || !caps.input)))
								throw new Error(tr('未检测到相应模块或 ip-full，请检查路由器组件和访问权限'));
							if (tp && (tp === dns || tp === redir || ports.includes(tp))) throw new Error(tr('请检查端口'));
							if (!redir || dns === redir || ports.includes(redir) || dns && (ports.includes(dns) || ports.includes(53)))
								throw new Error(tr('请检查端口'));
							if (!fields.ipv4.checked && !fields.ipv6.checked) throw new Error(tr('至少选择 IPv4 或 IPv6'));
							if (!fields.router_self.checked && !fields.lan.value.trim()) throw new Error(tr('请填写局域网网段'));
							[ 'lan','exclude','bypass_clients' ].forEach(function(key) {
								if (fields[key].value.split(/[\s,]+/).some(function(ip) { return ip && !(ip.includes(':') ? fields.ipv6 : fields.ipv4).checked; }))
									throw new Error(tr('地址与启用的 IP 版本不匹配'));
							});
						}
						if (fields.remote_enabled.checked && !fields.remote_listen.value.trim()) throw new Error(tr('请填写远程控制监听地址'));
						if (!fields.gateway_enabled.checked && fields.run_user.value === 'root') throw new Error(info.textContent);
						if (user !== 'root' && fields.run_user.value === 'root' && !window.confirm(tr('切换后内核与服务将以 root 权限运行。只应使用可信配置。确定继续吗？'))) return;
						if (!edits.length || !window.confirm(tr('将应用 LuCI 所有待处理更改并重启服务，连接可能中断。继续吗？'))) return;
						edits.forEach(function(edit) { edit(); });
						return uci.save().then(function() { return ui.changes.init(); }).then(function() { return ui.changes.apply(true); });
					}, 'cbi-button-action'));
			});
		});
	}
	return E('div',{'class':'mx-stack'},[card('路由器', [ button('读取设备设置', load), area ])]);
}

function appearance(page) {
	function get(key) { try { return window.localStorage.getItem('mx-' + key); } catch (_) { return null; } }
	var theme = get('theme') || 'auto', color = get('color') || 'purple', view = get('view') || 'earth';
	if (page) {
		if (theme !== 'auto' || page.classList.contains('mxp')) {
			page.classList.toggle('mx-dark', theme === 'dark' || theme === 'auto' && window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
		}
		if (view === 'pro' && page.dataset.view !== view) {
			var facts = page.querySelector('.mx-hero > details');
			if (facts) facts.open = true;
		}
		page.dataset.color = color;
		page.dataset.view = view;
		return;
	}
	function choice(key, title, items, current) {
		var ctrl = selectOf(items, current);
		ctrl.onchange = function() {
			try { window.localStorage.setItem('mx-' + key, ctrl.value); }
			catch (_) { return notice('这个浏览器无法保存选择，刷新后会回到中文。'); }
			window.dispatchEvent(new Event('mx-theme'));
			window.dispatchEvent(new Event('resize'));
		};
		return field(title, ctrl);
	}
	return card('外观', [ row([
		choice('theme', '主题模式', [ [ 'auto','跟随系统' ], [ 'light','浅色' ], [ 'dark','深色' ] ], theme),
		choice('color', '配色方案', [ [ 'purple','极光紫' ], [ 'teal','松石绿' ], [ 'blue','海洋蓝' ] ], color),
		choice('view', '独立面板首页', [ [ 'earth','地球' ], [ 'simple','标准' ], [ 'pro','高级' ] ], view)
	]) ]);
}


function aboutPanel(s) {
	var status = E('span', { 'class': 'mx-hint' }), automatic = input('checkbox');
	function checkVersion() {
		return request('update_check', { currentVersion: '3.1.1' }).then(function(info) {
			status.textContent = info.available ? tr('发现新版') + ' ' + info.tag : tr('未发现更新');
			try { window.localStorage.setItem('mx-checked', Date.now()); } catch (_) {}
		});
	}
	function auto() {
		try {
			if (automatic.checked && s.active() && Date.now() - Number(window.localStorage.getItem('mx-checked')) > 21600000) {
				window.localStorage.setItem('mx-checked', Date.now());
				checkVersion().catch(function() { status.textContent = tr('读取失败'); });
			}
		} catch (_) {}
	}
	var opt = check('连接时检查更新', automatic, false);
	try { automatic.checked = window.localStorage.getItem('mx-auto') === '1'; } catch (_) {}
	automatic.onchange = function() { window.localStorage.setItem('mx-auto', automatic.checked ? '1' : '0'); auto(); };
	s.listen(auto); auto();
	return card('关于', [ E('strong', {}, [ 'MimoX · OpenWrt 3.1.1' ]),
		row([ button('检查更新', checkVersion), status ]), opt,
		text('p','mx-hint','面板打开时每六小时最多查询一次 GitHub，仅提示版本。') ]);
}

function language() {
	var saved = true;
	function choice(label, value) {
		return live(button(label, function() {
			english = value;
			try {
				window.localStorage.setItem(LANGUAGE, value ? 'en' : 'zh');
				saved = true;
			} catch (e) { saved = false; }
			// The whole document: notifications sit outside the page.
			document.querySelectorAll('[data-mx-live]').forEach(function(n) { n.mxLive(n); });
		}), function(n) {
			n.textContent = label;
			n.classList.toggle('cbi-button-action', english === value);
			n.setAttribute('aria-pressed', english === value);
		});
	}
	return card('这个页面的语言', [ row([ choice('中文', false), choice('English', true) ]),
		live(E('p', { 'class': 'mx-hint' }), function(n) {
			n.textContent = tr(saved ? '只保存在这个浏览器里，不改变 LuCI 的语言。' : '这个浏览器无法保存选择，刷新后会回到中文。');
		}) ]);
}

return baseclass.extend({
	tr: tr, strings: strings, english: function() { return english; }, live: live, text: text, input: input,
	errorBody: errorBody, report: report, notice: notice, onNotify: onNotify, button: button, show: show,
	delayClass: delayClass, dress: dress, load: load, controls: controls,
	features: features, dns: dns, network: network, policy: policy, tools: tools,
	profiles: profiles, listeners: listeners, backup: backup, remote: remote, language: language, appearance: appearance, deviceSettings: deviceSettings, aboutPanel: aboutPanel
});
