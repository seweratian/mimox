'use strict';
'require view';
'require rpc';
'require ui';
'require poll';

// Status and control page. Every action is a ubus call that rpcd
// checks against luci-app-mimox.json before mimoxctl runs it.

function method(name, params) {
	return rpc.declare({ object: 'mimox', method: name, params: params || [] });
}
var callInspect = method('inspect');
var callProfiles = method('profiles');
var callProxies = method('proxies');
var callImport = method('import', [ 'url' ]);
var callRefresh = method('refresh', [ 'profile' ]);
var callStart = method('start', [ 'profile', 'gateway' ]);
var callSwitch = method('switch', [ 'profile' ]);
var callStop = method('stop');
var callSelect = method('select', [ 'profile', 'group', 'member' ]);
var callGroups = method('groups', [ 'profile' ]);
var callDelay = method('delay', [ 'profile', 'member' ]);
var callGateway = method('gateway', [ 'enabled' ]);
var callRepair = method('gateway_repair', [ 'action' ]);
var callDetail = method('detail', [ 'profile' ]);
var callArchive = method('archive', [ 'node' ]);
var callSettings = method('settings');
var callSettingsSet = method('settings_set', [ 'patch' ]);
var callPrepare = method('backup_prepare');
var callExport = method('backup_export', [ 'passphrase' ]);
var callRestore = method('backup_import', [ 'passphrase' ]);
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
// LuCI's own _() is not used. Wording follows lib/l10n/en.dart. check.sh
// keeps this table in step with the Chinese text below it.
var en = {
	'首页': 'Home',
	'订阅': 'Subscriptions',
	'代理端口': 'Proxy ports',
	'备份': 'Backup',
	'远程控制': 'Remote control',
	'语言 / Language': '语言 / Language',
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
	'未启用。在 /etc/config/mimox 把 gateway_enabled 设为 1，然后重启 mimox。': 'Not enabled. Set gateway_enabled to 1 in /etc/config/mimox, then restart mimox.',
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
	'保存后，重新连接才会生效。': 'Reconnect after saving to apply the changes.',
	'混合端口': 'Mixed port',
	'留空自动分配': 'Empty: automatic',
	'单独的 HTTP 端口': 'Separate HTTP port',
	'单独的 SOCKS5 端口': 'Separate SOCKS5 port',
	'留空不开启': 'Empty: off',
	'允许局域网连接（TCP，需要认证）': 'Allow LAN connections (TCP, with authentication)',
	'局域网 IPv4 地址': 'LAN IPv4 address',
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
	'未开启。在 /etc/config/mimox 把 remote_enabled 设为 1，把 remote_listen 设为路由器的局域网地址（例如 192.168.1.1:8443），然后重启 mimox。': "Off. In /etc/config/mimox, set remote_enabled to 1 and remote_listen to this router's LAN address (for example 192.168.1.1:8443), then restart mimox.",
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

var LANGUAGE = 'mimox.language', english = false;
try { english = window.localStorage.getItem(LANGUAGE) === 'en'; } catch (e) {}

function tr(zh, args) {
	return (english && en[zh] || zh).replace(/\{(\d)\}/g, function(m, i) { return args[i]; });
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
// What a failed start says about its cause.
var deployErrors = [
	[ /check: port-in-use:/, '监听端口已占用，请修改端口或退出其他代理。' ],
	[ /check: dns-config:/, 'DNS 配置无效，请检查订阅或覆写中的 dns 设置。' ],
	[ /check: geodata:/, '地理数据库异常，请更新地理数据。' ],
	[ /check: rule-provider:/, '规则集加载失败，请检查规则来源及网络。' ],
	[ /configuration check:/, '内核校验失败，请检查节点、策略组和规则。' ],
	[ /stock (mihomo|Xray) unavailable/, '找不到可用的内核文件，请检查安装是否完整。' ],
	[ /readiness|exited before/, '内核未能启动，请检查端口占用。' ]
];
// Errors without a code, from the bridge, mimoxctl or LuCI.
var plainErrors = [
	[ /^url must be/, '请输入有效的 http(s) 订阅链接' ],
	[ /^upload the backup/, '请先上传备份文件。' ],
	[ /^switch to this profile first/, '请先切换到这个配置。' ],
	[ /access denied|permission denied/i, '当前账号没有此操作权限。' ],
	[ /dial (unix|tcp)/, '暂时无法连接后台服务，请确认 mimox 已启动。' ],
	[ /timed? ?out|deadline exceeded/i, '等待超时，操作可能仍在进行，请稍后查看状态。' ]
];

function match(rules, raw) {
	for (var i = 0; i < rules.length; i++)
		if (rules[i][0].test(raw)) return rules[i][1];
}

// known returns the Chinese text for an error, or undefined.
function known(raw) {
	if (en[raw]) return raw;
	var code = (/^([A-Z]\w+): /.exec(raw) || [])[1];
	if (!code) return match(plainErrors, raw);
	for (var zh in errorCodes)
		if (errorCodes[zh].split(' ').indexOf(code) >= 0)
			return code === 'DeployFailed' && match(deployErrors, raw) || zh;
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

function report(e) {
	ui.addNotification(null, errorBody(e), 'error');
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

// The look of the other clients, scoped under .mimox (luci-mimox.css).
function stylesheet() {
	if (document.getElementById('mimox-css'))
		return Promise.resolve();
	return new Promise(function(done) {
		var link = E('link', { id: 'mimox-css', rel: 'stylesheet', href: L.resource('view/mimox/mimox.css') });
		link.onload = link.onerror = done;
		document.head.appendChild(link);
	});
}

// Dark when the first opaque background behind the page is dark, whichever
// LuCI theme or mode drew it.
function shade(page) {
	var dark = false;
	for (var node = page.parentNode; node && node.nodeType === 1; node = node.parentNode) {
		var c = getComputedStyle(node).backgroundColor.match(/[\d.]+/g);
		if (c && (c.length < 4 || +c[3] > 0.5)) {
			dark = 0.299 * c[0] + 0.587 * c[1] + 0.114 * c[2] < 128;
			break;
		}
	}
	page.classList.toggle('mx-dark', dark);
}

// Delay colours of the app (Mimo.delay in lib/ui/theme.dart).
function delayClass(ms) {
	return ms < 0 ? 'bad' : ms < 150 ? 'good' : ms <= 400 ? 'fair' : 'bad';
}

// --- Session wording (v3StatusLabel and friends in lib/v3/v3_widgets.dart) ---
var statusText = { Active: '已连接', Degraded: '部分可用', Recovering: '处理中', Idle: '未连接' };
var observedText = { on: '开启', off: '关闭', starting: '启动中', stopping: '停止中', unavailable: '不支持' };
var ownerText = { external: '其他程序', mixed: '混合（冲突）', none: '无' };
var roles = {
	admin: [ '管理员', '全部功能，包括配置、设置和备份' ],
	operator: [ '操作员', '连接、切换节点、网关接管和更新订阅' ],
	readonly: [ '只读', '只能查看状态、连接和流量' ]
};

function faultText(f) {
	return f.code + ': ' + f.message;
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
			: tr('未启用。在 /etc/config/mimox 把 gateway_enabled 设为 1，然后重启 mimox。');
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

return view.extend({
	load: function() {
		// A stopped service still gets a page that says so. A session without
		// the remote ACL simply has no remote section.
		var self = this;
		function offline(e) { self.offline = e; }
		function optional(call) { return call().then(result).catch(function() { return null; }); }
		return Promise.all([ callInspect().then(result).catch(offline), callProfiles().then(result).catch(offline),
			optional(callRemoteStatus), optional(callSettings),
			can('backup_export'), can('select'), can('settings_set'), can('remote_pair'), stylesheet() ]);
	},

	// run keeps the session controls disabled until the command ends and the
	// page shows the state it left.
	run: function(call) {
		this.busy = true;
		this.update();
		return call().then(result).catch(report).then(L.bind(this.refresh, this))
			.finally(L.bind(function() { this.busy = false; this.update(); }, this));
	},

	refresh: function() {
		var ticket = this.ticket = (this.ticket || 0) + 1;
		return callInspect().then(result).then(L.bind(function(s) {
			if (ticket !== this.ticket || !s) return;
			// Opened while the service was down: which tabs exist is only known now.
			if (!this.snap) return window.location.reload();
			var old = this.snap.active, now = s.active, back = this.offline;
			this.snap = s;
			this.offline = null;
			if (back) return this.reloadProfiles();
			if ((old && old.deploymentId) !== (now && now.deploymentId)) {
				// Follow a switch made elsewhere, unless another profile is being chosen.
				if (now && old && this.select.value === old.profileId)
					this.select.value = now.profileId;
				this.showGroups();
			}
			this.update();
		}, this)).catch(L.bind(function(e) {
			if (ticket !== this.ticket) return;
			this.offline = e;
			this.update();
		}, this));
	},

	// action is what the one main button does now. Disconnect also clears a
	// session that did not start or stop cleanly.
	action: function() {
		var s = this.snap, chosen = this.select.value;
		if (s && s.active)
			return chosen && chosen !== s.active.profileId ? 'switch' : 'stop';
		return s && s.status !== 'Idle' ? 'stop' : 'start';
	},

	update: function() {
		var s = this.snap || {}, res = s.resources || {}, proxy = res.systemProxy || {}, offline = this.offline;
		var busy = !!(this.busy || s.operation), working = busy || s.status === 'Recovering';
		var action = this.action(), empty = !this.profiles.length;
		var used = s.active && this.profiles.filter(function(p) { return p.id === s.active.profileId; })[0];

		this.hero.setAttribute('data-state', offline ? 'offline' : working ? 'recovering' : String(s.status).toLowerCase());
		this.status.textContent = tr(offline ? '服务未响应' : working ? '处理中' : statusText[s.status] || '状态未知');
		this.lead.textContent = offline ? explain(offline.message)
			: s.status === 'Recovering' ? tr('MimoX 正在核对实际状态')
			: s.status === 'Degraded' ? tr(res.core && res.core.observed === 'on' ? '代理仍在运行，但有一部分没有正常工作' : '代理内核没有正常运行')
			: s.active ? tr('正在使用「{0}」', [ used ? used.name : s.active.profileId ])
			: tr(empty ? '还没有配置，先导入订阅' : '选择一个配置，然后点「连接」');
		this.fault.textContent = !offline && s.fault ? explain(faultText(s.fault)) : '';

		show(this.select.parentNode, !empty);
		show(this.main, this.operate && (!empty || action === 'stop'));
		show(this.first, this.operate && empty && !offline);
		this.main.textContent = tr({ start: '连接', 'switch': '切换到此配置', stop: '断开' }[action]);
		this.main.classList.toggle('cbi-button-action', action !== 'stop');
		this.main.disabled = busy || !!offline;

		var on = proxy.observed === 'on' ? proxy.owner !== 'external'
			: proxy.observed !== 'off' && proxy.observed !== 'unavailable' && !!proxy.requested;
		show(this.gateway, !offline);
		show(this.toggle, s.capabilities && s.capabilities.systemProxySupported);
		this.gatewayNote.textContent = gatewayText(s, proxy);
		// While a command runs the switch keeps the position just chosen.
		if (!this.busy) this.toggle.setAttribute('aria-checked', on);
		this.toggle.disabled = !this.operate || busy || !s.active && !on;
		show(this.repair, this.operate && !offline && (proxy.owner === 'mixed' || proxy.owner === 'unknown'));

		var facts = [
			[ '会话', tr(statusText[s.status] || '状态未知') + (s.active && s.active.mixedPort ? ' · ' + tr('混合端口') + ' ' + s.active.mixedPort : '') ],
			[ '内核', resourceText(res.core) ],
			[ '网关接管', resourceText(res.systemProxy) ],
			[ '故障', offline ? offline.message : s.fault ? faultText(s.fault) : tr('无') ]
		];
		this.facts.replaceChildren();
		facts.forEach(function(f) {
			this.facts.appendChild(E('dt', {}, [ tr(f[0]) ]));
			this.facts.appendChild(E('dd', {}, [ f[1] ]));
		}, this);

		this.reconnects.forEach(function(b) {
			show(b, this.operate && s.active);
			b.disabled = busy || !!offline;
		}, this);
	},

	setProfiles: function(profiles) {
		var chosen = this.select.value, active = this.snap && this.snap.active;
		this.profiles = profiles || [];
		this.select.replaceChildren.apply(this.select, this.profiles.map(function(p) {
			return E('option', { 'value': p.id }, [ p.name ]);
		}));
		[ active && active.profileId, chosen ].forEach(function(id) {
			if (this.profiles.some(function(p) { return p.id === id; })) this.select.value = id;
		}, this);
		this.list.replaceChildren.apply(this.list, this.profiles.map(this.renderProfile, this));
		show(this.listCard, this.profiles.length);
	},

	reloadProfiles: function() {
		return callProfiles().then(result).then(L.bind(function(profiles) {
			this.setProfiles(profiles);
			this.update();
			return this.showGroups();
		}, this));
	},

	render: function(data) {
		var self = this;
		this.snap = data[0];
		this.preview = data[3];
		this.operate = data[5];
		this.admin = data[6];
		this.profiles = [];
		this.reconnects = [];

		// One task per tab. Hidden panels stay in the page with what was typed.
		var panels = [ [ '首页', this.renderHome() ], [ '订阅', this.renderProfiles() ] ];
		if (data[3] && data[6]) panels.push([ '代理端口', this.renderListeners(data[3]) ]);
		if (data[4]) panels.push([ '备份', this.renderBackup() ]);
		if (data[2]) panels.push([ '远程控制', this.renderRemote(data[2], data[7]) ]);
		panels.push([ '语言 / Language', this.renderLanguage() ]);
		var tabs = panels.map(function(p) {
			var tab = text('button', '', p[0]);
			tab.type = 'button';
			tab.onclick = function() { self.open(p[0]); };
			return tab;
		});
		this.open = function(title) {
			panels.forEach(function(p, i) {
				show(p[1], p[0] === title);
				tabs[i].setAttribute('aria-current', p[0] === title ? 'page' : 'false');
			});
		};
		this.open('首页');
		this.setProfiles(data[1]);

		var page = E('div', { 'class': 'cbi-map mimox' }, [ E('nav', { 'class': 'mx-tabs' }, tabs) ]
			.concat(panels.map(function(p) { return p[1]; })));
		live(page, function() {
			page.lang = english ? 'en' : 'zh-CN';
			self.update();
		});
		this.showGroups();
		poll.add(L.bind(this.refresh, this), 5);
		// The theme's colours are known once the page is in the document, and
		// after a theme in automatic mode has followed a system change.
		var follow = function() { requestAnimationFrame(function() { shade(page); }); };
		follow();
		if (window.matchMedia)
			window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', follow);
		return page;
	},

	renderHome: function() {
		var self = this;
		this.status = E('span', {});
		this.lead = E('p', { 'class': 'mx-lead' });
		this.fault = E('div', { 'class': 'mx-fault' });
		this.select = E('select', { 'class': 'cbi-input-select', 'change': function() {
			self.update();
			self.showGroups();
		} });
		live(this.select, function(n) { n.setAttribute('aria-label', tr('配置')); });
		this.main = E('button', { 'class': 'btn mx-main', 'type': 'button', 'click': function() {
			var action = self.action(), id = self.select.value;
			self.run(function() {
				return action === 'stop' ? callStop() : action === 'switch' ? callSwitch(id) : callStart(id, false);
			});
		} });
		this.first = button('导入订阅', function() { self.open('订阅'); }, 'mx-main cbi-button-action');

		this.toggle = E('button', { 'class': 'mx-switch', 'type': 'button', 'role': 'switch', 'click': function() {
			var on = self.toggle.getAttribute('aria-checked') !== 'true';
			self.toggle.setAttribute('aria-checked', on);
			self.run(function() { return callGateway(on); });
		} });
		live(this.toggle, function(n) { n.setAttribute('aria-label', tr('网关接管')); });
		this.gatewayNote = E('small', {});
		this.gateway = E('div', { 'class': 'mx-gateway' }, [
			E('div', {}, [ text('strong', '', '网关接管'), this.gatewayNote ]), this.toggle ]);
		function repair(action) {
			return function() { return self.run(function() { return callRepair(action); }); };
		}
		this.repair = E('div', { 'class': 'mx-alert' }, [ text('p', '', '请选择如何处理：'), row([
			button('移除 MimoX 的规则', repair('restore'), 'cbi-button-negative'), button('保留当前规则', repair('keep')) ]) ]);
		this.facts = E('dl', { 'class': 'mx-kv' });

		this.hero = E('div', { 'class': 'mx-card mx-hero' }, [
			E('div', { 'class': 'mx-hero-top' }, [
				E('div', { 'class': 'mx-logo' }, [ 'M' ]),
				E('div', {}, [ E('div', { 'class': 'mx-state' }, [ E('span', { 'class': 'mx-dot' }), this.status ]), this.lead ])
			]),
			this.fault,
			row([ E('span', { 'class': 'mx-grow' }, [ this.select ]), this.main, this.first ]),
			this.gateway, this.repair,
			E('details', {}, [ text('summary', '', '详情'), this.facts ])
		]);
		this.groups = E('div', {});
		return E('div', {}, [ this.hero, E('div', { 'class': 'mx-card' }, [
			E('div', { 'class': 'mx-head' }, [ text('h3', '', '策略组'), button('刷新', function() { return self.showGroups(); }) ]),
			this.groups ]) ]);
	},

	// Live groups of the running profile; otherwise the compiled preview, for
	// accounts that may read it.
	showGroups: function() {
		var self = this, ticket = this.revision = (this.revision || 0) + 1, profile = this.select.value;
		var active = this.snap && this.snap.active, running = !!active && active.profileId === profile;
		function fill(children) {
			if (ticket === self.revision) self.groups.replaceChildren.apply(self.groups, children);
		}
		function note(zh) { fill([ text('p', 'mx-hint', zh) ]); }
		if (!profile || !running && !this.preview) {
			note(active && profile ? '切换到此配置后显示策略组' : '连接后显示策略组');
			return Promise.resolve();
		}
		note('正在读取…');
		return (running ? callProxies() : callGroups(profile)).then(result).then(function(r) {
			r = r || {};
			var nodes = new Set((r.nodes || []).map(function(n) { return n.name; }));
			var groups = r.policyGroups || r.groups || [];
			if (groups.length) fill(groups.map(function(g) { return self.renderGroup(g, profile, running, nodes); }));
			else note('没有策略组');
		}).catch(function(e) { fill([ errorBody(e) ]); });
	},

	renderGroup: function(g, profile, running, nodes) {
		var self = this, usable = running || !(this.snap && this.snap.active);
		var manual = g.type === 'Selector', current = g.fixed || g.current, use = '', delay = '', tested = null;
		var options = E('select', { 'class': 'cbi-input-select', 'aria-label': g.name }, (g.options || []).map(function(name) {
			return E('option', { value: name }, [ name ]);
		}));
		options.value = current;
		if (this.operate && manual && usable)
			use = button('选用', function() {
				return callSelect(profile, g.name, options.value).then(result).then(function() { return self.showGroups(); });
			}, 'cbi-button-action');
		if (this.admin && usable)
			delay = live(button('测速', function() {
				var member = options.value;
				return callDelay(running ? 'live' : profile, member).then(result).then(function(r) { return r.delayMs; })
					.catch(function(e) {
						if (/^ProbeTimeout: /.test(e.message)) return -1;
						throw e;
					}).then(function(ms) {
						if (options.value !== member) return;
						tested = ms;
						delay.mxLive(delay);
					});
			}), function(n) {
				n.textContent = tested === null ? tr('测速') : tested < 0 ? tr('超时') : tested + ' ms';
				if (tested === null) n.removeAttribute('data-delay');
				else n.setAttribute('data-delay', delayClass(tested));
			});
		options.onchange = function() {
			if (use) show(use, options.value !== current);
			if (!delay) return;
			tested = null;
			delay.mxLive(delay);
			show(delay, running || nodes.has(options.value));
		};
		options.onchange();
		return E('div', { 'class': 'mx-item' }, [
			E('strong', {}, [ g.name, manual ? '' : text('span', 'mx-chip', '自动') ]), options, use, delay ]);
	},

	renderProfiles: function() {
		var self = this, url = input('password', '订阅链接'), done = E('span', { 'class': 'mx-done' });
		this.list = E('div', {});
		this.listCard = card('我的配置', [ this.list ].concat(this.operate
			? [ text('p', 'mx-hint', '正在使用的配置更新后，重新连接才会生效。'), this.reconnect() ] : []));
		return E('div', {}, [ this.operate ? card('导入订阅', [ row([ E('span', { 'class': 'mx-grow' }, [ url ]),
			button('导入', function() {
				return callImport(url.value.trim()).then(result).then(function() {
					url.value = '';
					flash(done, '已导入');
					return self.reloadProfiles();
				});
			}, 'cbi-button-action'), done ]) ]) : '', this.listCard ]);
	},

	renderProfile: function(p) {
		var self = this, stale = E('div', { 'class': 'mx-stale' }), done = E('span', { 'class': 'mx-done' });
		function removed() {
			return callDetail(p.id).then(result).then(function(d) {
				var nodes = (d.nodes || []).filter(function(n) { return n.stale; });
				stale.replaceChildren.apply(stale, nodes.length ? nodes.map(function(n) {
					return row([ E('span', {}, [ n.remark || n.name ]), button('保留为本地节点', function() {
						return callArchive(n.id).then(result).then(removed).then(function() { return self.showGroups(); });
					}) ]);
				}) : [ text('p', 'mx-hint', '没有已移除的节点') ]);
			});
		}
		return E('div', { 'class': 'mx-item' }, [ E('strong', {}, [ p.name ]), done,
			this.operate ? button('更新订阅', function() {
				return callRefresh(p.id).then(result).then(function() {
					flash(done, '已更新');
					stale.replaceChildren();
					return self.showGroups();
				});
			}) : '',
			this.admin ? button('已移除的节点', removed) : '', stale ]);
	},

	// reconnect applies saved ports or an updated subscription.
	reconnect: function() {
		var self = this, b = button('重新连接', function() {
			return self.run(function() { return callSwitch(self.snap.active.profileId); });
		});
		this.reconnects.push(b);
		return b;
	},

	renderListeners: function(s) {
		var done = E('span', { 'class': 'mx-done' });
		var mixed = input('number', '留空自动分配'), http = input('number', '留空不开启'), socks = input('number', '留空不开启');
		var share = input('checkbox'), addr = input('text'), user = input('text'), pass = input('password', '留空保留原密码');
		var lan = E('div', { 'class': 'mx-fields' }, [ field('局域网 IPv4 地址', addr), field('用户名', user), field('密码', pass) ]);
		share.onchange = function() { show(lan, share.checked); };
		function fill() {
			var adv = s.advanced || {};
			mixed.value = s.mixedPort || '';
			http.value = adv.port || '';
			socks.value = adv['socks-port'] || '';
			share.checked = !!s.allowLan;
			addr.value = s.lanAddress || (s.lanAddresses || [])[0] || '';
			user.value = s.lanUser || '';
			pass.value = '';
			share.onchange();
		}
		function save() {
			var advanced = Object.assign({}, s.advanced);
			delete advanced.port;
			delete advanced['socks-port'];
			if (http.value) advanced.port = Number(http.value);
			if (socks.value) advanced['socks-port'] = Number(socks.value);
			var patch = { mixedPort: Number(mixed.value), advanced: advanced, allowLan: share.checked,
				lanAddress: addr.value.trim(), lanUser: user.value.trim() };
			if (!share.checked || pass.value) patch.lanPassword = share.checked ? pass.value : null;
			return callSettingsSet(JSON.stringify(patch)).then(result).then(function() {
				flash(done, '已保存');
				return callSettings().then(result);
			}).then(function(saved) {
				s = saved;
				fill();
			});
		}
		fill();
		return card('代理端口', [
			text('p', 'mx-hint', '保存后，重新连接才会生效。'),
			E('div', { 'class': 'mx-fields' }, [ field('混合端口', mixed), field('单独的 HTTP 端口', http), field('单独的 SOCKS5 端口', socks) ]),
			E('label', { 'class': 'mx-check' }, [ share, text('span', '', '允许局域网连接（TCP，需要认证）') ]), lan,
			row([ button('保存', save, 'cbi-button-action'), this.reconnect(), done ])
		]);
	},

	renderBackup: function() {
		var path = '/var/run/mimox/backup/backup.mimoxbak';
		var password = input('password', '备份口令');
		function download() {
			if (!password.value) throw new Error('请先输入备份口令');
			return callExport(password.value).then(result).then(function() {
				var form = E('form', { method: 'post', action: L.env.cgi_base + '/cgi-download' });
				var args = { sessionid: rpc.getSessionID(), path: path, filename: 'MimoX.mimoxbak' };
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
			return callPrepare().then(result).then(function() { return ui.uploadFile(path, upload); })
				.then(function(file) {
					if (!file || !confirm(tr('恢复会先断开连接，并替换全部配置和设置。继续？'))) return;
					return callRestore(password.value).then(result).then(function() { window.location.reload(); });
				});
		});
		return card('备份', [ text('p', 'mx-hint', '备份里有订阅地址、节点密码和私钥，请妥善保管。'),
			row([ E('span', { 'class': 'mx-grow' }, [ password ]), button('导出备份', download, 'cbi-button-action'), upload ]) ]);
	},

	renderRemote: function(status, writable) {
		if (!status.enabled)
			return card('远程控制', [ text('p', 'mx-hint', '未开启。在 /etc/config/mimox 把 remote_enabled 设为 1，把 remote_listen 设为路由器的局域网地址（例如 192.168.1.1:8443），然后重启 mimox。') ]);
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
				output.replaceChildren(open,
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
	},

	renderLanguage: function() {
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
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
