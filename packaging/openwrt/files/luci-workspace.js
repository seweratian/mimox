'use strict';
'require baseclass';

// Shared by the compact LuCI view and the full-screen panel.
var en = {
	'独立调度 · TCP IPv4': "Independent steering · TCP IPv4",
	'独立调度 · TCP IPv6': "Independent steering · TCP IPv6",
	'独立调度 · UDP IPv4': "Independent steering · UDP IPv4",
	'独立调度 · UDP IPv6': "Independent steering · UDP IPv6",
	'先建默认 eBPF 组，再按协议和地址族添加独立组。共用默认组的周期，最多 4 组、8 个不同节点。每个协议和地址族只可指定一次。独立组不改写普通分流规则。': "Create the default eBPF group first. Add groups by protocol and IP family using the same interval. Up to four groups and eight distinct nodes. Each protocol and family pair can be assigned once. Ordinary rules are unchanged.",
	'内核套接字交付已启用': "Native socket assignment enabled",
	'调度租约已过期，正在等待重新验证': "Lease expired. Waiting for revalidation.",
	'调度租约有效至': "Lease valid until",

	'通过 TPROXY 交付': "Using TPROXY for socket delivery",

	'eBPF 逐连接调度': "eBPF flow steering",
	'在路由器设置中选择 TPROXY 并开启 eBPF。规则模式下，所选接口接管范围内的新连接按节点延迟分配。每 10 至 60 秒分别通过 TCP 和 UDP 查询 DNS 的 53 端口。该协议全部探测失败或系统不支持 TCX 时使用普通策略组。': "Enable TPROXY and eBPF in router settings. Rule mode distributes new captured interface flows by latency. DNS port 53 is tested over TCP and UDP separately every 10–60 s. If a transport has no healthy targets or TCX is unavailable the normal group applies.",
	'已下发调度表，显示各协议的权重份额': "Schedule installed. Transport weights below",
	'未启用网关调度，使用普通策略组': "Gateway steering disabled. Using the normal group",
	'无法挂载或更新 TCX，使用普通策略组': "TCX unavailable. Using the normal group",

	'UDP 选点依据': "UDP selection metric",
	'近期加权平均': "Recent weighted average",
	'最近一次延迟': "Latest latency",
	'按勾选顺序优先': "Prefer selection order",

	'UDP 实测与动态调度': "UDP probes and adaptive selection",
	'UDP 探测服务器': "UDP probe resolver",
	'每个配置最多四组，可用默认 eBPF 组搭配协议独立组。每组选择 2 至 8 个支持 UDP 的节点。经节点向指定 DNS 查询 example.com，连续失败两轮会切换，全部失败保留原选择。只影响新流量。': "Up to four groups per profile, including a default eBPF group and protocol-specific groups, with 2–8 UDP capable nodes. Queries example.com via each node. Two misses trigger failover. All failed keeps the current path. Only new traffic changes.",
	'查看 UDP 探测结果': "Show UDP samples",
	'当前连接没有可用的 UDP 样本': "No UDP samples for the current connection",
	'本轮选择': "Choice before probe",
	'建议出口': "Preferred exit",
	'超时或响应无效': "Timeout or invalid response",
	'连续失败': "Consecutive misses",
	'平滑延迟': "Smoothed delay",
	'请检查 UDP 周期、容差、组数及候选数量': "Check UDP interval, margin, group count and members",

	'自动选点与故障切换': "Automatic selection and failover",
	'检测周期（秒）': "Interval (seconds)",
	'切换容差（毫秒）': "Tolerance (ms)",
	'新策略组名称': "New group name",
	'定时选择低延迟节点': "Select by latency",
	'按顺序故障切换': "Fail over in order",
	'仅添加策略组': "Only add group",
	'全部流量': "All traffic",
	'应用范围': "Apply to",
	'创建自动策略': "Create automatic policy",
	'请检查名称、测速地址、周期和候选节点': "Check name, URL, interval and candidates",
	'请选择具体配置后创建自动策略。': "Select a profile before adding an automatic policy.",
	'保存为当前配置的覆写，重新连接后由内核持续检测。关闭浏览器不影响检测。选择流量范围会添加前置规则。': "Stored as a profile override. After reconnecting the engine probes even with the browser closed. A traffic scope adds a priority rule.",
	'候选节点按勾选顺序排列': "Candidates in selection order",
	'切换方式': "Switch policy",

	'匹配条件': "Condition",
	'请只保留一个条件': "Keep only one condition for NOT",
	'将替换当前条件组，继续吗？': "Replace this condition group?",
	'移除条件': "Remove condition",
	'添加条件': "Add condition",
	'复制项目': "Duplicate item",
	'键名': "Key",
	'重命名字段': "Rename field",

	'出口测速观察': 'Live outbound rates',
	'活跃代理链': 'Active chains',
	'再次刷新可查看速率，仅计算两次采样时都在传输列表中的连接。': 'Refresh again for rates. Only connections present in both samples are counted.',
	'等待采样': 'Waiting for samples',
	'设备流量': 'Client traffic',
	'活跃来源': 'Active sources',
	'设备分流': 'Route device',
	'仅汇总当前连接的字节数，连接断开后移出统计。': 'Only bytes from current connections are counted.',
	'条目过多': 'Too many entries',
	'请检查设备 MAC 地址': 'Check the client MAC address',
	'请检查 IP 地址和网段': 'Check IP addresses and prefixes',
	'直连设备 IP 或网段': 'Bypass client IPs or subnets',
	'直连设备 MAC': 'Bypass client MACs',
	'仅接管指定 MAC': 'Include only these MACs',
	'仅代理指定 TCP 端口': 'Include only these TCP ports',
	'直连 TCP 端口': 'Bypass TCP ports',
	'每行一项。仅接管列表留空表示不限。设备直连优先，包含 DNS。端口过滤仅影响局域网转发的 TCP 和 UDP。': 'One per line. Empty include lists allow all. Client bypass takes priority and includes DNS. Port filters affect forwarded LAN TCP and UDP only.',
	'访问控制': 'Access control',
	'至少选择 IPv4 或 IPv6': 'Choose IPv4 or IPv6',
	'地址与启用的 IP 版本不匹配': 'Address family disabled',
	'请填写远程控制监听地址': 'Enter the remote listen address',
	'读取原内容': 'Load saved content',
	'放弃当前编辑？': 'Discard current edits?',
	'请求方法': 'Request method',
	'添加请求头': 'Add header',
	'请求头名称': 'Header name',
	'请求头内容': 'Header value',
	'请检查请求头，Host 请使用单独的输入框': 'Check the headers and use the dedicated Host field',
	'HTTP 伪装': 'HTTP camouflage',
	'1 到 65535，不能与其他端口重复，留空关闭': "1\u201365535, unique. Leave blank to disable.",
	'DNS 查询遵循规则': "DNS follows rules",
	'DNS 端口（0 关闭）': "DNS port (0 disables)",
	'DNS 请求也按分流规则走代理或直连（需同时设置节点域名 DNS）': "DNS queries also go proxy or direct by the rules (needs proxy server DNS)",
	'DNS 返回 IPv6': "DNS returns IPv6",
	'DNS 防护': "DNS protection",
	'DoH 优先 HTTP/3': "Prefer HTTP/3 for DoH",
	'DoH 服务器支持时用 HTTP/3': "Use HTTP/3 when the DoH server supports it",
	'Fake-IP 网段': "Fake-IP range",
	'GEO 更新间隔（小时）': "GEO update interval (h)",
	'GeoIP 下载地址': "GeoIP URL",
	'GeoIP 使用 dat 格式': "GeoIP in dat format",
	'GeoSite 下载地址': "GeoSite URL",
	'HTTP 嗅探端口': "HTTP sniff ports",
	'HTTP 选项': "HTTP options",
	'HTTP/2 选项': "HTTP/2 options",
	'MMDB 下载地址': "MMDB URL",
	'QUIC 嗅探端口': "QUIC sniff ports",
	'Reality 选项': "Reality options",
	'TCP Keep-Alive 探测的间隔': "Interval between TCP keep-alive probes",
	'TCP 并发连接': "Concurrent TCP",
	'TLS 加密': "TLS encryption",
	'TLS 嗅探端口': "TLS sniff ports",
	'UDP 会话多久没有数据就关闭': "Close a UDP session after this long without data",
	'UDP 会话超时（秒）': "UDP session timeout (s)",
	'UDP 转发': "UDP forwarding",
	'WebSocket 选项': "WebSocket options",
	'XHTTP 选项': "XHTTP options",
	'YAML 合并': "YAML merge",
	'dat 格式': "dat format",
	'debug 会产生大量日志': "debug produces a lot of logs",
	'fake-ip 更快、防污染；redir-host 返回真实 IP，兼容性更好': "fake-ip is faster and pollution-proof; redir-host returns real IPs for better compatibility",
	'gRPC 选项': "gRPC options",
	'mmdb 格式': "mmdb format",
	'{0} 个节点': "{0} node(s)",
	'不解析域名': "No DNS lookup",
	'专门解析节点服务器的域名': "Resolves the node servers' domains",
	'主机映射': "Host mappings",
	'主要的 DNS 服务器，可写 https:// tls:// 等': "Main resolvers, including https:// or tls://",
	'主题模式': "Theme mode",
	'优先 HTTP/3': "Prefer HTTP/3",
	'使用系统 hosts': "Use system hosts",
	'保存 Fake-IP 映射': "Store fake-IP mapping",
	'保存并应用': "Save and apply",
	'保活空闲（秒）': "Keep-alive idle (s)",
	'保活间隔（秒）': "Keep-alive interval (s)",
	'允许的地址': "Allowed addresses",
	'全部': "All",
	'全部恢复默认': "Reset all",
	'公钥': "Public key",
	'关于': "About",
	'关闭 TCP 保活': "Disable TCP keep-alive",
	'关闭后使用系统 DNS（不建议，分流可能失效）': "Disabling this uses system DNS and may break routing",
	'关闭后只返回 IPv4 地址': "When off only IPv4 addresses are returned",
	'关闭时用 mmdb（更小）': "When off, mmdb is used (smaller)",
	'内核日志级别': "Core log level",
	'出口网卡': "Outbound interface",
	'出站连接使用嗅探到的域名': "Outbound connections use the sniffed domain",
	'分配给 fake-ip 的地址段': "Address range handed out as fake IPs",
	'切换配置': "Switch profile",
	'列表': "List",
	'前 10 个': "First 10",
	'前 30 个': "First 30",
	'前置规则': "Prepend rules",
	'匹配内容': "Pattern",
	'发现新版': "New release",
	'只匹配路由器本机进程，无法获知局域网设备上的应用。': "Only processes running on this router can be matched.",
	'只用来解析其他 DNS 服务器的域名，必须是 IP': "IP addresses used to bootstrap other DNS servers",
	'可视化': "Visual",
	'可视化编辑配置': "Edit profile visually",
	'可视化覆写': "Visual override",
	'合并配置': "Merge configuration",
	'启用内置 DNS': "Built-in DNS",
	'启用服务': "Enable service",
	'启用网关功能': "Enable gateway",
	'启用远程控制': "Enable remote control",
	'嗅探纯 IP 连接': "Sniff pure IP",
	'在 MATCH 之后，永远不会命中': "After MATCH, never matches",
	'地球': "Earth",
	'域名分流': "Domain routing",
	'域名分流与过滤': "Domain routing and filtering",
	'域名解析出多个 IP 时同时连接，用最快的那个': "Race IP addresses and use the fastest connection",
	'备用解析过滤': "Fallback filter",
	'外观': "Appearance",
	'字段名为空或已存在': "Empty or duplicate field name",
	'字段名称': "Field name",
	'客户端指纹': "Client fingerprint",
	'对 redir-host 的结果也做嗅探': "Also sniff redir-host results",
	'对象': "Object",
	'导入后检测落地': "Probe exits after import",
	'导入选中项': "Import selected",
	'将应用 LuCI 所有待处理更改并重启服务，连接可能中断。继续吗？': "Apply all pending LuCI changes and restart the service? Connections may drop.",
	'局域网监听地址与端口': "LAN listen address and port",
	'局域网网段': "LAN subnets",
	'工具箱': "Toolbox",
	'开关': "Switch",
	'强制 DNS 映射': "Force DNS mapping",
	'当前 LuCI 不支持应用设备设置': "This LuCI version cannot apply device settings",
	'当前配置': "Current profile",
	'恢复默认': "Reset to default",
	'所有出站连接绑定到这块网卡（如 eth0、WLAN）': "Bind outbound connections to this interface",
	'批量导入': "Batch import",
	'排除网段': "Excluded subnets",
	'排除虚拟地址': "Fake IP exclusions",
	'接管路由器本机': "Include the router",
	'搜索配置': "Search profiles",
	'改善部分游戏和 P2P 的 UDP 连通性，略增开销': "Improves UDP connectivity for some games and P2P at a small cost",
	'数字': "Number",
	'文件重名': "Duplicate file name",
	'文本': "text",
	'无效文件路径': "Invalid file path",
	'无法确认网关助手、fw4 和 nft，请使用基础代理或检查组件权限。': "Cannot verify the gateway helper, fw4 and nft. Check permissions or use basic proxy mode.",
	'无法读取配置，请检查原文': "Cannot parse configuration. Check source.",
	'更新失败': "Update failed",
	'最多 256 个文件，合计 8 MiB': "Up to 256 files and 8 MiB total",
	'服务不返回原内容。留空保留，填写后整体替换。': "The service omits the original content. Leave blank to keep it or supply a full replacement.",
	'服务名称': "Service name",
	'未发现更新': "No updates found",
	'本地配置': "Local profile",
	'来源配置': "Source profile",
	'松石绿': "Teal",
	'极光紫': "Aurora",
	'查看编译配置': "View compiled configuration",
	'标准': "Standard",
	'检查更新': "Check for updates",
	'检测会经由节点访问 Cloudflare。': "Location checks contact Cloudflare through the nodes.",
	'没有匹配的配置': "No matching profiles",
	'没有可导入的文件': "No importable files",
	'没有域名的连接也尝试嗅探': "Also sniff connections without a domain",
	'浅色': "Light",
	'测速时扣除握手往返，各协议的延迟可以直接比较': "Exclude handshake time for comparable latency",
	'海洋蓝': "Ocean",
	'深色': "Dark",
	'添加字段': "Add field",
	'添加项目': "Add item",
	'清除所有高级设置，包括独立代理端口？': "Clear advanced settings including separate listener ports?",
	'独立面板首页': "Panel home",
	'生成规则': "Create rule",
	'用嗅探结果覆盖目标': "Override destination",
	'由内核定期下载 GeoIP / GeoSite': "The core downloads GeoIP / GeoSite periodically",
	'疑似劫持': "Possible DNS hijack",
	'目标策略': "Target policy",
	'直连 DNS': "Direct DNS",
	'直连出站的域名用它解析（国内 DNS）': "Resolves domains that go direct (domestic DNS)",
	'省电，但部分网络下长连接可能被中断': "Saves power but may interrupt long connections",
	'短标识': "Short ID",
	'私钥': "Private key",
	'移除策略组': "Remove groups",
	'移除节点': "Remove nodes",
	'移除规则': "Remove rules",
	'端口或范围': "Ports or ranges",
	'端口或范围，如 80、8080-8880': "Ports or ranges, e.g. 80, 8080-8880",
	'端点无关 NAT': "Endpoint-independent NAT",
	'管理端口': "Management ports",
	'类型': "Type",
	'系统解析失败': "System lookup failed",
	'统一延迟': "Unified delay",
	'编辑': "Edit",
	'缺少或无法读取配套文件': "Missing or unreadable companion file",
	'网关模式下由接管服务管理。': "Managed by the gateway when enabled.",
	'网段与管理端口每行一项。接管本机要求服务已有相应权限。请使用局域网地址开启远程控制。': "One subnet or management port per line. Router capture requires privileges. Use a LAN address for remote control.",
	'自动更新 GEO 数据': "Auto-update GEO data",
	'自动更新的间隔': "Interval between automatic updates",
	'自定义字段': "Custom field",
	'节点': "Node",
	'节点域名 DNS': "Proxy server DNS",
	'节点库': "Node library",
	'节点提供商': "Proxy providers",
	'虚拟地址': "Fake IP",
	'虚拟地址范围': "Fake IP range",
	'覆写原文': "Override source",
	'覆盖订阅的嗅探开关': "Override the subscription's sniffing",
	'规则原文': "Rule source",
	'规则提供商': "Rule providers",
	'规则类型': "Rule type",
	'解析时先查系统的 hosts 文件': "Check the system hosts file first",
	'解析结果一致': "The results match",
	'解析结果不同': "Results differ",
	'订阅已导入，请在管理配置中重新设置更新选项。': "Subscription imported. Set update options again in profile management.",
	'订阅自带嗅探设置时，也按这里开或关': "Override the subscription sniffer setting",
	'该节点无需检测': "No probe required for this node",
	'请先读取节点，再选择要检测的节点': "Load and select a node to check",
	'请填写局域网网段': "Enter LAN subnets",
	'请检查端口': "Check the ports",
	'请求头': "Headers",
	'请选择配置': "Select a profile",
	'读取系统 Hosts': "Read system hosts",
	'读取节点': "Load nodes",
	'读取设备设置': "Load device settings",
	'跟随系统': "System",
	'路径': "Path",
	'路由器': "Router",
	'路由标记': "Routing mark",
	'运行中': "Live",
	'进程匹配': "Process matching",
	'远程 DNS': "Remote DNS",
	'连接时检查更新': "Check for updates when connecting",
	'连接空闲多久后开始保活探测': "Idle time before keep-alive probes start",
	'追加规则': "Append rules",
	'选择多个配置或 ZIP，OpenVPN 证书、私钥和认证文件与配置一起选择。': "Choose multiple profiles or a ZIP. Include OpenVPN certificates, keys and credentials.",
	'遵循分流规则': "Respect rules",
	'配置内容': "Profile content",
	'配色方案': "Color scheme",
	'重启后 fake-ip 地址不变': "Fake IPs stay the same across restarts",
	'重启后自动重连': "Reconnect after reboot",
	'重定向端口': "Redirect port",
	'链式解析': "Chain DNS",
	'面板打开时每六小时最多查询一次 GitHub，仅提示版本。': "While open, check GitHub at most once every six hours for release notices.",
	'高级': "Advanced",
	'默认 DNS': "Default DNS",
	'请检查覆写 JSON': 'Check the JSON override',
	'恢复订阅参数': 'Restore original parameters',
	'指定节点': 'Pick nodes',
	'请选择节点': 'Select a node',
	'标记已检查': 'Mark reviewed',
	'待检查': 'Review needed',
	'YAML 保存后可切换到表单编辑。': 'Save YAML to edit it in the form.',
	'上传优先': 'Highest upload',
	'上传速率': 'Upload rate',
	'上游地址与可选 TLS 名称，每行一组': 'One upstream and optional TLS name per line',
	'上游服务器': 'Upstream servers',
	'下载 YAML': 'Download YAML',
	'下载优先': 'Highest download',
	'下载速率': 'Download rate',
	'仅代理 GFW 列表': 'GFW list only',
	'从图片识别二维码': 'Scan QR image',
	'传输方式': 'Transport',
	'保存图片': 'Save image',
	'保存节点': 'Save node',
	'停止扫描': 'Stop scanning',
	'全局代理': 'Global proxy',
	'内存': 'Memory',
	'内容过长，无法生成二维码': 'Too much data for a QR code',
	'前置代理': 'Front proxy',
	'协议': 'Protocol',
	'协议版本': 'Protocol version',
	'单独使用节点时的规则': 'Rules for a single node',
	'去广告 + 绕过大陆': 'Block ads and bypass mainland China',
	'取消固定': 'Unpin',
	'另存为新配置': 'Save as new profile',
	'合计': 'Total',
	'含密钥 YAML': 'YAML with secrets',
	'固定节点': 'Pin node',
	'增强模式': 'Enhanced mode',
	'备用解析': 'Fallback',
	'复制到节点库': 'Copy to library',
	'安全层': 'Security',
	'导出诊断包': 'Export diagnostics',
	'将把节点域名发送给 Google DoH 进行对比，继续吗？': 'Compare the node hostname with Google DoH?',
	'引导解析': 'Bootstrap',
	'手动添加': 'Add manually',
	'搜索域名、规则或日志': 'Filter domains, rules or logs',
	'文件与粘贴': 'File or text',
	'显示二维码': 'Show QR code',
	'显示订阅链接': 'Show subscription URL',
	'暂无匹配数据': 'No matching data',
	'更多参数': 'More options',
	'最新连接': 'Most recent',
	'服务器': 'Server',
	'服务能力': 'Capabilities',
	'未识别到二维码': 'No QR code found',
	'检查 DNS': 'Check DNS',
	'每行一个上游，留空移除该项。': 'One upstream per line. Leave blank to remove this setting.',
	'没有可迁移的链式组': 'No relay groups to migrate',
	'沿用节点库规则': 'Use library rules',
	'直连解析': 'Direct',
	'相机扫码': 'Scan with camera',
	'相机扫码需要 HTTPS，可直接选择图片。': 'Camera access needs HTTPS. You can select an image instead.',
	'移出节点库': 'Remove from library',
	'端口': 'Port',
	'端口范围': 'Port range',
	'精细分流': 'Fine-grained routing',
	'累计上传': 'Total upload',
	'累计下载': 'Total download',
	'绕过大陆': 'Bypass mainland China',
	'继承': 'Inherit',
	'脱敏 YAML': 'Redacted YAML',
	'自动刷新': 'Auto refresh',
	'节点域名解析': 'Proxy hostnames',
	'解析选项': 'Resolver options',
	'设为出口': 'Use as exit',
	'请检查服务器和端口': 'Check the server and port',
	'读取中…': 'Loading…',
	'读取失败': 'Could not load',
	'跳跃间隔': 'Hop interval',
	'跳过证书验证': 'Skip certificate verification',
	'迁移 Relay': 'Migrate Relay',
	'运行状态': 'Status',
	'运行详情': 'Session details',
	'连接数': 'Connections',
	'连接选项': 'Connection options',
	'选择上方工具查看数据': 'Choose a tool above to view data',
	'通过前置解析域名': 'Resolve through front proxy',
	'配置已变化，请刷新': 'Configuration changed. Refresh the page.',
	'链式代理': 'Proxy chain',
	'默认解析': 'Default resolver',
};
// End of the language table.

function build(mx) {
	var request = mx.request, text = mx.text, tr = mx.tr, live = mx.live, show = mx.show, button = mx.button,
		card = mx.card, row = mx.row, input = mx.input, check = mx.check, field = mx.field, select = mx.select,
		reconnect = mx.reconnect, pretty = mx.pretty, notice = mx.notice, editor = mx.editor;

	function box(cls, children) { return E('div', { 'class': 'mx-' + cls }, children); }
	function label(value, cls) { return E('span', { 'class': cls || '' }, [ String(value == null ? '—' : value) ]); }
	function fold(title, children) { return E('details', {}, [ text('summary', '', title) ].concat(children)); }
	function options(keys, value) { return select(keys.map(function(k) { return [ k, k ]; }), value, true); }
	function bytes(n) {
		var units = [ 'B', 'KiB', 'MiB', 'GiB', 'TiB' ], i = 0;
		n = Number(n) || 0;
		while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
		return n.toFixed(i ? 1 : 0) + ' ' + units[i];
	}
	function download(name, data, type) {
		var link = E('a', { download: name }), url = URL.createObjectURL(new Blob([ data ], { type: type }));
		link.href = url;
		document.body.appendChild(link);
		link.click();
		link.remove();
		setTimeout(function() { URL.revokeObjectURL(url); }, 30000);
	}
	function choices(items, choose) {
		var controls = items.map(function(it, i) {
			return button(it[1], function() { return activate(i); });
		});
		function activate(i) {
			controls.forEach(function(b, j) { b.setAttribute('aria-pressed', String(j === i)); });
			return choose(items[i][0]);
		}
		return { node: box('segments', controls), activate: activate };
	}
	function tabs(entries) {
		var tabs = choices(entries, function(key) {
			entries.forEach(function(it) { show(it[2], key === it[0]); });
		});
		tabs.activate(0);
		return box('stack', [ tabs.node ].concat(entries.map(function(it) { return it[2]; })));
	}
	function qr(value) {
		var target = box('qr');
		return box('qr-wrap', [ button('显示二维码', function() {
			if (target.childNodes.length) { target.replaceChildren(); return; }
			return L.require('view.mimox.qr').then(function(lib) {
				var code = lib.create(0, 'M');
				code.addData(value);
				try { code.make(); } catch (_) { throw new Error(tr('内容过长，无法生成二维码')); }
				var size = code.getModuleCount(), scale = 6, canvas = E('canvas', {});
				canvas.width = canvas.height = (size + 8) * scale;
				var ctx = canvas.getContext('2d');
				ctx.fillStyle = '#fff';
				ctx.fillRect(0, 0, canvas.width, canvas.height);
				ctx.fillStyle = '#0b1023';
				for (var y = 0; y < size; y++) for (var x = 0; x < size; x++)
					if (code.isDark(y, x)) ctx.fillRect((x + 4) * scale, (y + 4) * scale, scale, scale);
				target.replaceChildren(canvas, button('保存图片', function() {
					canvas.toBlob(function(blob) { download('MimoX.png', blob, 'image/png'); });
				}));
			});
		}), target ]);
	}
	function scan(accept) {
		var file = input('file'), video = E('video', { autoplay: true, muted: true, playsinline: true });
		var canvas = E('canvas', {}), ctx = canvas.getContext('2d', { willReadFrequently: true });
		var stream, timer, token = 0;
		file.accept = 'image/*';
		function decode(lib, src, width, height) {
			var factor = Math.min(1, 1800 / Math.max(width, height));
			canvas.width = width * factor; canvas.height = height * factor;
			ctx.drawImage(src, 0, 0, canvas.width, canvas.height);
			var image = ctx.getImageData(0, 0, canvas.width, canvas.height);
			return lib.read(image.data, image.width, image.height);
		}
		function stop() {
			token++;
			clearTimeout(timer);
			if (stream) stream.getTracks().forEach(function(track) { track.stop(); });
			stream = video.srcObject = null;
			show(video, false);
			show(cancel, false);
		}
		var cancel = button('停止扫描', stop);
		stop();
		file.onchange = function() {
			var image = file.files[0];
			if (!image) return;
			stop();
			var mine = token;
			file.value = '';
			Promise.all([ L.require('view.mimox.qr'), createImageBitmap(image) ]).then(function(values) {
				var bitmap = values[1], found;
				try { found = decode(values[0], bitmap, bitmap.width, bitmap.height); } finally { bitmap.close(); }
				if (mine !== token) return;
				if (!found) throw new Error(tr('未识别到二维码'));
				accept(found.data);
			}).catch(mx.report);
		};
		function camera() {
			stop();
			var mine = token;
			show(cancel, true);
			return L.require('view.mimox.qr').then(function(lib) {
				return navigator.mediaDevices.getUserMedia({ video: { facingMode: 'environment' } }).then(function(media) {
					if (token !== mine) { media.getTracks().forEach(function(t) { t.stop(); }); return; }
					stream = video.srcObject = media;
					show(video, true);
					function frame() {
						if (mine !== token) return;
						if (document.hidden || !video.getClientRects().length) { stop(); return; }
						try {
							var result = video.readyState >= 2 && decode(lib, video, video.videoWidth, video.videoHeight);
							if (result) { stop(); accept(result.data); return; }
						} catch (e) { stop(); mx.report(e); return; }
						timer = setTimeout(frame, 250);
					}
					frame();
				});
			}).catch(function(e) { if (mine === token) stop(); throw e; });
		}
		window.addEventListener('pagehide', stop);
		document.addEventListener('visibilitychange', function() { if (document.hidden) stop(); });
		return box('scan', [ field('从图片识别二维码', file), navigator.mediaDevices && navigator.mediaDevices.getUserMedia ?
			button('相机扫码', camera) : text('small', 'mx-hint', '相机扫码需要 HTTPS，可直接选择图片。'), cancel, video ]);
	}

	var templates = [ [ 'template:bypass_cn', '绕过大陆' ], [ 'template:bypass_cn_adblock', '去广告 + 绕过大陆' ],
		[ 'template:gfw', '仅代理 GFW 列表' ], [ 'template:fine', '精细分流' ], [ 'template:global', '全局代理' ] ];


	// Keep the daemon's rule syntax at the boundary. Preserve nonstandard
	// expressions until the operator explicitly replaces them.
	// Decode only the editor's grammar. Other expressions remain untouched.
	function ruleFields(value, groups) {
		var leaves = 'DOMAIN-SUFFIX DOMAIN DOMAIN-KEYWORD DOMAIN-REGEX GEOSITE IP-CIDR IP-CIDR6 IP-SUFFIX GEOIP IP-ASN SRC-IP-CIDR SRC-IP-SUFFIX SRC-GEOIP SRC-IP-ASN DST-PORT SRC-PORT IN-PORT IN-TYPE IN-NAME IN-USER DSCP NETWORK RULE-SET PROCESS-NAME PROCESS-PATH PROCESS-NAME-REGEX PROCESS-PATH-REGEX UID'.split(' ');
		var operators = ['AND','OR','NOT'], root = box('stack'), raw = fold('规则原文',[value]), writing = false;
		function split(str) {
			var list=[], level=0, from=0;
			for(var i=0;i<str.length;i++){
				if(str[i]==='\\'){i++; continue;}
				if(str[i]==='(')level++;
				if(str[i]===')' && --level<0)throw Error();
				if(str[i]===','&&!level){list.push(str.slice(from,i));from=i+1;}
			}
			if(level)throw Error();
			return list.concat(str.slice(from));
		}
		function unwrap(str) {
			if(!str || str[0]!=='(' || str.slice(-1)!==')')throw Error();
			return str.slice(1,-1);
		}
		function parse(str,depth){
			if(depth>8)throw Error();
			var a=split(str), type=a.shift(), skip=a[a.length-1]==='no-resolve';
			if(skip)a.pop();
			var target=depth?'':a.pop(), node={type:type,skip:skip,target:target};
			if(!depth && !target)throw Error();
			if(type==='MATCH' && !depth && !a.length && !skip)return node;
			if(a.length!==1)throw Error();
			if(operators.includes(type)){
				if(skip)throw Error();
				node.children=split(unwrap(a[0])).map(function(x){return parse(unwrap(x),depth+1);});
				if(type==='NOT' && node.children.length!==1)throw Error();
			}else if(leaves.includes(type))node.payload=a[0];
			else throw Error();
			return node;
		}
		function encode(node) {
			var a=[node.type];
			if(operators.includes(node.type))a.push('('+node.children.map(function(c){return '('+encode(c)+')';}).join(',')+')');
			else if(node.type!=='MATCH')a.push((node.payload||'').trim());
			if(node.target)a.push(node.target);
			if(node.skip && leaves.includes(node.type))a.push('no-resolve');
			return a.join(',');
		}
		function blank(){return {type:leaves[0],payload:''};}
		function render(){
			var model;
			try{model=value.value?parse(value.value,0):Object.assign(blank(),{target:'DIRECT'});}
			catch(_){root.replaceChildren();raw.open=true;return;}
			function save(){
				writing=true;
				try{value.value=encode(model); value.dispatchEvent(new Event('input'));}
				finally{writing=false;}
			}
			function draw(node,depth){
				var group=operators.includes(node.type), kinds=leaves.concat(depth>=8?[]:operators,depth?[]:['MATCH']);
				var kind=options(kinds,node.type), pane=box('fields',[field(depth?'匹配条件':'规则类型',kind)]), result=box('stack',[pane]);
				kind.onchange=function(){
					if(node.children && kind.value==='NOT' && node.children.length>1){kind.value=node.type;throw Error(tr('请只保留一个条件'));}
					if(group && leaves.includes(kind.value) && !window.confirm(tr('将替换当前条件组，继续吗？'))){kind.value=node.type;return;}
					node.type=kind.value;
					if(operators.includes(node.type)){
						if(!node.children)node.children=[blank()];
						if(node.type!=='NOT' && node.children.length===1)node.children.push({type:'NETWORK',payload:'tcp'});
					}
					if(node.type==='NETWORK' && !node.payload)node.payload='tcp';
					save();paint();
				};
				if(!group && node.type!=='MATCH'){
					var inputBox=node.type==='NETWORK'?options(Array.from(new Set(['tcp','udp',node.payload||'tcp'])),node.payload||'tcp'):input('text','example.org');
					inputBox.value=node.payload||'';
					inputBox.onchange=inputBox.oninput=function(){node.payload=inputBox.value;save();};
					pane.appendChild(field('匹配内容',inputBox));
					var flag=input('checkbox');
					flag.onchange=function(){node.skip=flag.checked;save();};
					pane.appendChild(check('不解析域名',flag,node.skip));
				}
				if(!depth){
					var names=Array.from(new Set(['DIRECT','REJECT'].concat(groups||[],model.target)));
					var dest=options(names,model.target);
					dest.onchange=function(){model.target=dest.value;save();};
					pane.appendChild(field('目标策略',dest));
				}
				if(group){
					node.children.forEach(function(child,index){
						var part=box('tree',[draw(child,depth+1)]);
						if(node.children.length>1)part.appendChild(button('移除条件',function(){node.children.splice(index,1);save();paint();}));
						result.appendChild(part);
					});
					if(node.type!=='NOT')result.appendChild(button('添加条件',function(){node.children.push(blank());save();paint();}));
				}
				return result;
			}
			function paint(){root.replaceChildren(draw(model,0));}
			paint();
		}
		value.addEventListener('input',function(){if(!writing)render();});
		render();
		return box('stack',[root,raw]);
	}

	var captions = {
		'tls': 'TLS 加密', server: '服务器', port: '端口', name: '名称', type: '类型', username: '用户名', password: '密码',
		'dialer-proxy': '前置代理', headers: '请求头', path: '路径', 'ws-opts': 'WebSocket 选项', 'reality-opts': 'Reality 选项',
		'grpc-opts': 'gRPC 选项', 'grpc-service-name': '服务名称', 'public-key': '公钥', 'short-id': '短标识',
		'private-key': '私钥', 'skip-cert-verify': '跳过证书验证', 'client-fingerprint': '客户端指纹', 'x-mimox-chain-dns': '链式解析',
		'proxy-groups': '策略组', proxies: '节点', 'proxy-providers': '节点提供商', 'rule-providers': '规则提供商', rules: '分流规则',
		hosts: '主机映射', 'nameserver-policy': '域名分流', 'fallback-filter': '备用解析过滤', 'fake-ip-filter': '排除虚拟地址',
		'fake-ip-range': '虚拟地址范围', 'respect-rules': '遵循分流规则', 'prefer-h3': '优先 HTTP/3', 'use-system-hosts': '读取系统 Hosts',
		nameserver: '默认解析', fallback: '备用解析', 'direct-nameserver': '直连解析', 'proxy-server-nameserver': '节点域名解析',
		'default-nameserver': '引导解析', 'enhanced-mode': '增强模式', 'ipv6': 'IPv6', enable: '启用', enabled: '启用',
		prependRules: '前置规则', appendRules: '追加规则', deleteRules: '移除规则', deleteGroups: '移除策略组', deleteProxies: '移除节点',
		method: '请求方法', 'http-opts': 'HTTP 选项', 'xhttp-opts': 'XHTTP 选项', 'h2-opts': 'HTTP/2 选项', 'network': '传输方式',
		'allowed-ips': '允许的地址', 'udp': 'UDP 转发', 'sniffer': '流量嗅探', 'mode': '运行模式', 'dns': 'DNS'
	};
	var suggestions = {
		visual: 'prependRules:a appendRules:a deleteRules:a deleteProxies:a deleteGroups:a hosts:o',
		dns: 'nameserver-policy:o fallback-filter:o fake-ip-filter:a fake-ip-range:s use-hosts:b enable:b ipv6:b respect-rules:b nameserver:a default-nameserver:a proxy-server-nameserver:a direct-nameserver:a fallback:a',
		'proxy-entry':'name:s type:s server:s port:n username:s password:s uuid:s cipher:s alterId:n network:s tls:b sni:s servername:s udp:b alpn:a client-fingerprint:s dialer-proxy:s skip-cert-verify:b reality-opts:o ws-opts:o grpc-opts:o http-opts:o h2-opts:o xhttp-opts:o smux:o plugin:s plugin-opts:o',
		'group-entry':'name:s type:s proxies:a use:a url:s interval:n tolerance:n lazy:b strategy:s filter:s exclude-filter:s include-all:b disable-udp:b',
		'provider-entry':'type:s url:s path:s interval:n proxy:s behavior:s format:s payload:a health-check:o filter:s exclude-filter:s override:o header:o',
		'health-check':'enable:b url:s interval:n timeout:n lazy:b expected-status:s',
		sniffer:'enable:b force-dns-mapping:b parse-pure-ip:b override-destination:b sniff:o force-domain:a skip-domain:a skip-src-address:a skip-dst-address:a',
		sniff:'HTTP:o TLS:o QUIC:o', HTTP:'ports:a override-destination:b', TLS:'ports:a', QUIC:'ports:a',
		'xhttp-opts':'path:s host:s mode:s extra:o', 'h2-opts':'host:a path:s',
		smux:'enabled:b protocol:s max-connections:n min-streams:n max-streams:n padding:b brutal-opts:o',
		'brutal-opts':'enabled:b up:s down:s',
		'plugin-opts':'mode:s host:s path:s tls:b skip-cert-verify:b headers:o',
		node: 'network:s servername:s sni:s flow:s cipher:s uuid:s password:s smux:o plugin:s plugin-opts:o ws-opts:o grpc-opts:o reality-opts:o h2-opts:o http-opts:o xhttp-opts:o x-mimox-chain-dns:o tls:b skip-cert-verify:b udp:b alpn:a client-fingerprint:s dialer-proxy:s',
		config: 'append-proxy-groups:a prepend-rules:a append-rules:a proxy-groups:a proxies:a rules:a rule-providers:o proxy-providers:o dns:o hosts:o sniffer:o ipv6:b mode:s',
		'http-opts': 'method:s path:a headers:o', 'ws-opts': 'path:s headers:o', 'reality-opts': 'public-key:s short-id:s', 'grpc-opts': 'grpc-service-name:s',
		'fallback-filter': 'geoip:b geoip-code:s ipcidr:a domain:a geosite:a', 'x-mimox-chain-dns': 'enabled:b nameservers:a'
	};

	// Work on the syntax tree so comments, quoted strings, aliases and
	// untouched mapping entries survive changes to a local profile.
	function tree(area, title, scope, yaml, groups) {
		var view = box('stack'), root = fold(title, [ view ]), last, version = 0, writing = false;
		root.className = 'mx-tree';
		function render() {
			if (!root.open || last === area.value) return;
			var id = ++version;
			L.require('view.mimox.formats').then(function(lib) {
				if (id !== version) return;
				var api = lib.codec, raw = area.value.trim() || '{}';
				if (!yaml) JSON.parse(raw);
				var doc = api.parseDocument(raw, { prettyErrors: false });
				if (doc.errors.length || !api.isMap(doc.contents)) throw new Error(tr('无法读取配置，请检查原文'));
				last = area.value;
				function commit() {
					last = area.value = yaml ? doc.toString({ lineWidth: 0 }) : pretty(doc.toJS({ maxAliasCount: 30 }));
					writing = true;
					try { area.dispatchEvent(new Event('input')); } finally { writing = false; }
				}
				function draw(node, key, depth) {
					var host = box('stack'), map = api.isMap(node), limit = 30;
					function refresh() {
						host.replaceChildren();
						node.items.slice(0, limit).forEach(function(pair, index) {
							var k = map ? String(api.isScalar(pair.key) ? pair.key.value : pair.key) : index, v = map ? pair.value : pair;
							var title = map ? Object.prototype.hasOwnProperty.call(captions, k) ? captions[k] : k : '#' + (index + 1);
							var action = button('删除', function() {
								node.items.splice(index, 1); commit(); refresh();
							});
							var actions = [ action ];
							if (!map && v && typeof v.clone==='function' && !v.anchor && !api.isAlias(v)) actions.push(button('复制项目',function(){
								node.items.splice(index+1,0,v.clone());commit();refresh();
							}));
							if(map && ['headers','hosts','nameserver-policy','proxy-providers','rule-providers','header'].includes(key) && api.isScalar(pair.key)){
								var rename=input('text');rename.value=k;
								actions.push(field('键名',rename),button('重命名字段',function(){
									var name=rename.value.trim();
									if(!name||node.has(name)||['__proto__','prototype','constructor'].includes(name))throw Error(tr('字段名为空或已存在'));
									pair.key.value=name;commit();refresh();
								}));
							}
							if (!map) [ -1, 1 ].forEach(function(step) {
								if (!node.items[index + step]) return;
								actions.push(button(step < 0 ? '上移' : '下移', function() {
									node.items.splice(index + step, 0, node.items.splice(index, 1)[0]); commit(); refresh();
								}));
							});
							if (api.isMap(v) || api.isSeq(v)) {
								var nested = box('stack'), hint = api.isMap(v) && v.get('name');
								var item = fold(title + (hint ? ' · ' + hint : '') + '  (' + v.items.length + ')', [ nested, row(actions) ]);
								item.className = 'mx-tree';
								item.ontoggle = function() {
									if (item.open && !nested.childElementCount) nested.appendChild(draw(v, api.isMap(v) && ['proxy-providers','rule-providers'].includes(key)?'provider-entry':
										!map && api.isMap(v) && key==='proxies'?'proxy-entry':!map && api.isMap(v) && ['proxy-groups','append-proxy-groups','prepend-proxy-groups'].includes(key)?'group-entry':k, depth + 1));
								};
								host.appendChild(item);
							} else if (api.isAlias(v)) {
								host.appendChild(row([ label(title + ' → ' + v.source) ].concat(actions)));
							} else {
								var val = v && v.value, type = typeof val;
								var ctrl = type === 'boolean' ? select([ [ 'true', '启用' ], [ 'false', '关闭' ] ]) :
									typeof val === 'string' && val.includes('\n') ? editor(4) :
									input(type === 'number' ? 'number' : /secret|password|private-key|uuid|token/i.test(k) ? 'password' : 'text');
								var choices = k==='type' && key==='group-entry'?['select','url-test','fallback','load-balance','relay']:
									k==='network' && ['node','proxy-entry'].includes(key)?['tcp','http','ws','grpc','h2','xhttp']:
									k==='type' && key==='provider-entry'?['http','file','inline']:
									k==='behavior'?['domain','ipcidr','classical']:k==='format'?['yaml','text','mrs']:
									k==='enhanced-mode'?['fake-ip','redir-host']:k==='strategy' && key==='group-entry'?['consistent-hashing','round-robin','sticky-sessions']:null;
								if(choices && type==='string')ctrl=options(Array.from(new Set([val].concat(choices))),val);
								ctrl.value = val == null ? '' : String(val);
								ctrl.addEventListener('input', function() {
									var next = type === 'number' ? ctrl.valueAsNumber : type === 'boolean' ? ctrl.value === 'true' : ctrl.value;
									if (type === 'number' && !Number.isFinite(next)) return;
									if (v) v.value = next; else { v = doc.createNode(next); node.set(k, v); }
									commit();
								});
								var isRule = !map && [ 'rules', 'prepend-rules','append-rules','prependRules', 'appendRules', 'deleteRules' ].includes(key);
								if (isRule) host.appendChild(ruleFields(ctrl, groups));
								host.appendChild(row((isRule ? [] : [ field(title, ctrl) ]).concat(actions)));
							}
						});
						if (node.items.length > limit) host.appendChild(button('显示更多', function() { limit += 30; refresh(); }));
						var presets = (Object.prototype.hasOwnProperty.call(suggestions, key) ? suggestions[key] : '').split(' ').filter(Boolean).map(function(t) { return t.split(':'); })
							.filter(function(t) { return !node.has(t[0]); });
						var types = [ [ 's', '文本' ], [ 'n', '数字' ], [ 'b', '开关' ], [ 'a', '列表' ], [ 'o', '对象' ] ];
						var pick = select([ [ '', '自定义字段' ] ].concat(presets.map(function(t) { return [ t[0], captions[t[0]] || t[0] ]; })), '', true);
						var name = input('text', '字段名称'), kind = select(types);
						function choose() {
							var preset = presets.find(function(t) { return t[0] === pick.value; });
							if (preset) kind.value = preset[1];
							show(name, !preset); kind.disabled = !!preset;
						}
						pick.onchange = choose;
						if (presets.length) { pick.value = presets[0][0]; choose(); }
						if (map && ['proxy-providers','rule-providers'].includes(key))kind.value='o';
						if (map && key === 'headers' && scope === 'node' && doc.get('http-opts') && node === doc.getIn([ 'http-opts', 'headers' ])) kind.value = 'a';
						if (!map && [ 'proxies','proxy-groups','nameservers' ].includes(key) && depth === 1) kind.value = 'o';
						var add = button(map ? '添加字段' : '添加项目', function() {
							var prop = pick.value || name.value.trim();
							if (map && (!prop || node.has(prop) || ['__proto__','constructor','prototype'].includes(prop))) throw new Error(tr('字段名为空或已存在'));
							var value = { s: '', n: 0, b: true, a: [], o: {} }[kind.value];
							if (!map && key === 'proxy-groups' && kind.value === 'o') value = { name: '', type: 'select', proxies: [] };
							if (!map && key === 'proxies' && kind.value === 'o') value = { name: '', type: 'socks5', server: '', port: 1080 };
							if (map) node.set(prop, doc.createNode(value)); else node.add(doc.createNode(value));
							limit = Math.max(limit, node.items.length); commit(); refresh();
							var added = host.children[host.children.length - 2];
							if (added && added.tagName === 'DETAILS') added.open = true;
						});
						host.appendChild(row((map ? (presets.length ? [ pick, name ] : [ name ]) : []).concat([ kind, add ])));
					}
					refresh();
					return host;
				}
				view.replaceChildren(draw(doc.contents, scope, 0));
			}).catch(function() { last = undefined; view.replaceChildren(text('p', 'mx-hint', '无法读取配置，请检查原文')); });
		}
		root.ontoggle = render;
		area.addEventListener('input', function() { if (!writing) render(); });
		root.refresh = render;
		return root;
	}


	function dnsFields(area) {
		var keys = [ [ 'nameserver', '默认解析' ], [ 'proxy-server-nameserver', '节点域名解析' ],
			[ 'direct-nameserver', '直连解析' ], [ 'default-nameserver', '引导解析' ], [ 'fallback', '备用解析' ] ];
		var mode = select([ [ '', '继承' ], [ 'fake-ip', 'Fake IP' ], [ 'redir-host', 'Redir Host' ] ]);
		var fields = box('fields', []), toggles = box('fields', [ field('增强模式', mode) ]);
		var controls = [], message = text('p', 'mx-hint', 'YAML 保存后可切换到表单编辑。');
		function bind(key, ctrl, parse, format) {
			controls.push({ key: key, ctrl: ctrl, format: format });
			ctrl.oninput = function() {
				var doc = JSON.parse(area.value), value = parse(ctrl.value);
				if (value === undefined) delete doc[key]; else doc[key] = value;
				area.value = pretty(doc);
				area.oninput();
			};
		}
		bind('enhanced-mode', mode, function(v) { return v || undefined; });
		[ 'ipv6', 'respect-rules', 'prefer-h3', 'use-system-hosts' ].forEach(function(k) {
			var toggle = select([ [ '', '继承' ], [ 'true', '启用' ], [ 'false', '关闭' ] ]);
			toggles.appendChild(field(captions[k] || k, toggle));
			bind(k, toggle, function(v) { return v ? v === 'true' : undefined; });
		});
		keys.forEach(function(item) {
			var list = editor(3);
			list.placeholder = item[0];
			fields.appendChild(field(item[1], list));
			bind(item[0], list, function(v) {
				var lines = v.split('\n').map(function(line) { return line.trim(); }).filter(Boolean);
				return lines.length ? lines : undefined;
			}, function(v) { return Array.isArray(v) ? v.join('\n') : v; });
		});
		function refresh() {
			var doc;
			try { doc = JSON.parse(area.value); } catch (_) { doc = null; }
			var valid = doc && typeof doc === 'object' && !Array.isArray(doc);
			show(message, !valid);
			controls.forEach(function(c) {
				c.ctrl.disabled = !valid;
				var value = valid ? doc[c.key] : null;
				c.ctrl.value = value == null ? '' : c.format ? c.format(value) : String(value);
			});
		}
		area.addEventListener('input', refresh);
		refresh();
		return { node: box('resolvers', [ message, text('p', 'mx-hint', '每行一个上游，留空移除该项。'), fields,
			fold('解析选项', [ toggles ]) ]), refresh: refresh };
	}

	function advanced(s) {
		var titles = {
		  'unified-delay': '统一延迟',
		  'tcp-concurrent': 'TCP 并发连接',
		  'keep-alive-interval': '保活间隔（秒）',
		  'keep-alive-idle': '保活空闲（秒）',
		  'disable-keep-alive': '关闭 TCP 保活',
		  'find-process-mode': '进程匹配',
		  'interface-name': '出口网卡',
		  'routing-mark': '路由标记',
		  'dns.enable': '启用内置 DNS',
		  'dns.enhanced-mode': '增强模式',
		  'dns.fake-ip-range': 'Fake-IP 网段',
		  'dns.ipv6': 'DNS 返回 IPv6',
		  'dns.default-nameserver': '默认 DNS',
		  'dns.nameserver': '远程 DNS',
		  'dns.direct-nameserver': '直连 DNS',
		  'dns.proxy-server-nameserver': '节点域名 DNS',
		  'dns.respect-rules': 'DNS 查询遵循规则',
		  'dns.use-system-hosts': '使用系统 hosts',
		  'dns.prefer-h3': 'DoH 优先 HTTP/3',
		  'sniffer.enable': '覆盖订阅的嗅探开关',
		  'sniffer.override-destination': '用嗅探结果覆盖目标',
		  'sniffer.parse-pure-ip': '嗅探纯 IP 连接',
		  'sniffer.force-dns-mapping': '强制 DNS 映射',
		  'sniffer.sniff.HTTP.ports': 'HTTP 嗅探端口',
		  'sniffer.sniff.TLS.ports': 'TLS 嗅探端口',
		  'sniffer.sniff.QUIC.ports': 'QUIC 嗅探端口',
		  'port': '单独的 HTTP 端口',
		  'socks-port': '单独的 SOCKS5 端口',
		  'tun.endpoint-independent-nat': '端点无关 NAT',
		  'tun.udp-timeout': 'UDP 会话超时（秒）',
		  'geodata-mode': 'GeoIP 使用 dat 格式',
		  'geo-auto-update': '自动更新 GEO 数据',
		  'geo-update-interval': 'GEO 更新间隔（小时）',
		  'geox-url.geoip': 'GeoIP 下载地址',
		  'geox-url.geosite': 'GeoSite 下载地址',
		  'geox-url.mmdb': 'MMDB 下载地址',
		  'log-level': '内核日志级别',
		  'profile.store-fake-ip': '保存 Fake-IP 映射'
		};
		var hints = {
		  'unified-delay': '测速时扣除握手往返，各协议的延迟可以直接比较',
		  'tcp-concurrent': '域名解析出多个 IP 时同时连接，用最快的那个',
		  'keep-alive-interval': 'TCP Keep-Alive 探测的间隔',
		  'keep-alive-idle': '连接空闲多久后开始保活探测',
		  'disable-keep-alive': '省电，但部分网络下长连接可能被中断',
		  'find-process-mode': '只匹配路由器本机进程，无法获知局域网设备上的应用。',
		  'interface-name': '所有出站连接绑定到这块网卡（如 eth0、WLAN）',
		  'routing-mark': '网关模式下由接管服务管理。',
		  'dns.enable': '关闭后使用系统 DNS（不建议，分流可能失效）',
		  'dns.enhanced-mode': 'fake-ip 更快、防污染；redir-host 返回真实 IP，兼容性更好',
		  'dns.fake-ip-range': '分配给 fake-ip 的地址段',
		  'dns.ipv6': '关闭后只返回 IPv4 地址',
		  'dns.default-nameserver': '只用来解析其他 DNS 服务器的域名，必须是 IP',
		  'dns.nameserver': '主要的 DNS 服务器，可写 https:// tls:// 等',
		  'dns.direct-nameserver': '直连出站的域名用它解析（国内 DNS）',
		  'dns.proxy-server-nameserver': '专门解析节点服务器的域名',
		  'dns.respect-rules': 'DNS 请求也按分流规则走代理或直连（需同时设置节点域名 DNS）',
		  'dns.use-system-hosts': '解析时先查系统的 hosts 文件',
		  'dns.prefer-h3': 'DoH 服务器支持时用 HTTP/3',
		  'sniffer.enable': '订阅自带嗅探设置时，也按这里开或关',
		  'sniffer.override-destination': '出站连接使用嗅探到的域名',
		  'sniffer.parse-pure-ip': '没有域名的连接也尝试嗅探',
		  'sniffer.force-dns-mapping': '对 redir-host 的结果也做嗅探',
		  'sniffer.sniff.HTTP.ports': '端口或范围，如 80、8080-8880',
		  'sniffer.sniff.TLS.ports': '端口或范围',
		  'sniffer.sniff.QUIC.ports': '端口或范围',
		  'port': '1 到 65535，不能与其他端口重复，留空关闭',
		  'socks-port': '1 到 65535，不能与其他端口重复，留空关闭',
		  'tun.endpoint-independent-nat': '改善部分游戏和 P2P 的 UDP 连通性，略增开销',
		  'tun.udp-timeout': 'UDP 会话多久没有数据就关闭',
		  'geodata-mode': '关闭时用 mmdb（更小）',
		  'geo-auto-update': '由内核定期下载 GeoIP / GeoSite',
		  'geo-update-interval': '自动更新的间隔',
		  'geox-url.geoip': 'dat 格式',
		  'geox-url.geosite': 'dat 格式',
		  'geox-url.mmdb': 'mmdb 格式',
		  'log-level': 'debug 会产生大量日志',
		  'profile.store-fake-ip': '重启后 fake-ip 地址不变'
		};
		var changes = {}, controls = [];
		var catalog = [
			[ '连接选项', 'unified-delay tcp-concurrent keep-alive-interval:# keep-alive-idle:# disable-keep-alive find-process-mode:off,strict,always interface-name:* routing-mark:#' ],
			[ 'DNS', 'dns.enable dns.enhanced-mode:fake-ip,redir-host dns.fake-ip-range:* dns.ipv6 dns.default-nameserver:+ dns.nameserver:+ dns.direct-nameserver:+ dns.proxy-server-nameserver:+ dns.respect-rules dns.use-system-hosts dns.prefer-h3' ],
			[ '流量嗅探', 'sniffer.enable sniffer.override-destination sniffer.parse-pure-ip sniffer.force-dns-mapping sniffer.sniff.HTTP.ports:+ sniffer.sniff.TLS.ports:+ sniffer.sniff.QUIC.ports:+' ],
			[ 'GeoData', 'geodata-mode geo-auto-update geo-update-interval:# geox-url.geoip:* geox-url.geosite:* geox-url.mmdb:*' ],
			[ '日志', 'log-level:silent,error,warning,info,debug profile.store-fake-ip' ]
		];
		var items = catalog.map(function(pair) {
			var section = fold(pair[0], [ box('advanced', pair[1].split(' ').map(function(def) {
				var parts = def.split(':'), key = parts[0], kind = parts[1], end = key.split('.').pop();
				var ctrl = !kind ? select([ [ '', '继承' ], [ 'true', '启用' ], [ 'false', '关闭' ] ]) :
					kind === '#' ? input('number') : kind === '*' ? input('text') : kind === '+' ? editor(3) :
					select([ [ '', '继承' ] ].concat(kind.split(',').map(function(v) { return [ v, v ]; })));
				function fill() {
					var value = key.split('.').reduce(function(at, k) { return at == null ? undefined : at[k]; }, s.settings.advanced);
					ctrl.value = value == null ? '' : Array.isArray(value) ? value.join('\n') : String(value);
				}
				fill();
				controls.push(fill);
				ctrl.oninput = function() {
					var raw = ctrl.value.trim();
					changes['advanced.' + key] = !raw ? null : kind === '#' ? Number(raw) : kind === '+' ?
						raw.split(/[\s,]+/) : !kind ? raw === 'true' : raw;
				};
				var item = field(titles[key] || captions[end] || end, ctrl);
				if (hints[key]) item.insertBefore(text('small', 'mx-hint', hints[key]), ctrl);
				ctrl.placeholder = tr('继承');
				return item;
			})) ]);
			section.className = 'mx-section';
			section.open = true;
			return section;
		});
		return card('高级设置', [ box('columns', items), row([ button('保存高级设置', function() {
			var pending = changes;
			changes = {};
			return mx.savePatch(s, pending).then(function() {
				if (!Object.keys(changes).length) controls.forEach(function(fill) { fill(); });
			}, function(e) { changes = Object.assign(pending, changes); throw e; });
		}, 'cbi-button-action'), button('全部恢复默认', function() {
			if (!window.confirm(tr('清除所有高级设置，包括独立代理端口？'))) return;
			return mx.savePatch(s, { advanced: {} }).then(function() {
				changes = {}; controls.forEach(function(fill) { fill(); });
				if (s.resetPorts) s.resetPorts();
			});
		}), reconnect(s) ]) ]);
	}

	// Only the visible protocol fields are serialized. The final spec and
	// engine choice are validated by the same daemon as the mobile editor.
	function nodeForm(s) {
		var protocols = [ [ 'vless', 'VLESS' ], [ 'vmess', 'VMess' ], [ 'trojan', 'Trojan' ], [ 'ss', 'Shadowsocks' ],
			[ 'hysteria2', 'Hysteria2' ], [ 'tuic', 'TUIC v5' ], [ 'anytls', 'AnyTLS' ], [ 'wireguard', 'WireGuard' ],
			[ 'openvpn', 'OpenVPN' ], [ 'socks5', 'SOCKS5' ], [ 'http', 'HTTP' ] ];
		var kind = select(protocols), name = input('text'), server = input('text', 'example.org'), port = input('number');
		var pick = input('checkbox'), engine = options([ 'auto', 'mihomo', 'xray' ]), udp = input('checkbox');
		var pane = box('fields'), params = [], more = editor(3), dial = input('text');
		var chain = select([ [ '', '继承' ], [ 'true', '启用' ], [ 'false', '关闭' ] ]), resolvers = editor(2);
		var net = select([ [ 'tcp', 'TCP' ], [ 'ws','WebSocket' ], [ 'httpupgrade','HTTPUpgrade' ], [ 'grpc','gRPC' ],
			[ 'http','HTTP 伪装' ], [ 'h2','HTTP/2' ], [ 'xhttp','XHTTP' ] ]);
		var method = options([ '', 'GET', 'POST', 'HEAD', 'PUT' ]), methodRow = field('请求方法', method);
		var headers = box('stack'), custom = box('stack', [ methodRow, headers, button('添加请求头', function() {
			var entry = row([ field('请求头名称', input('text')), field('请求头内容', input('text')), button('删除', function() { entry.remove(); }) ]);
			headers.appendChild(entry);
		}) ]);
		var sec = options([ 'none', 'tls', 'reality' ]), host = input('text'), path = input('text'), service = input('text');
		var pub = input('text'), short = input('text'), sni = input('text'), fp = input('text'), alpn = input('text');
		var verify = input('checkbox'), transport = field('传输方式', net), security = field('安全层', sec);
		var route = box('fields', [ field('Host', host), field('Path', path) ]), grpc = field('gRPC Service', service);
		var reality = box('fields', [ field('Reality Public Key', pub), field('Short ID', short) ]);
		var tls = box('fields', [ field('SNI', sni), field('ALPN', alpn), field('Client Fingerprint', fp), check('跳过证书验证', verify) ]);
		var pickFlag = check('加入节点库', pick, true), udpFlag = check('UDP', udp, true);
		port.value = 443; port.min = '1'; port.max = '65535';
		function add(key, label, type, initial) {
			var ctrl = Array.isArray(type) ? options(type) : type === 'multi' ? editor(3) : input(type || 'text');
			if (initial != null) ctrl.value = initial;
			params.push({ key: key, ctrl: ctrl, type: type });
			pane.appendChild(field(label, ctrl));
		}
		function update() {
			var t = kind.value, trans = [ 'vless', 'vmess', 'trojan' ].includes(t);
			show(transport, trans);
			show(security, [ 'vless', 'vmess', 'socks5', 'http' ].includes(t));
			show(grpc, trans && net.value === 'grpc');
			show(custom, trans && [ 'ws', 'httpupgrade', 'http' ].includes(net.value));
			show(methodRow, net.value === 'http');
			show(route, trans && ![ 'tcp', 'grpc' ].includes(net.value));
			show(tls, sec.value !== 'none');
			show(reality, sec.value === 'reality');
			show(udpFlag, ![ 'http', 'openvpn', 'wireguard' ].includes(t));
		}
		function protocol() {
			var t = kind.value;
			params = [];
			pane.replaceChildren();
			net.value = 'tcp';
			method.value = ''; headers.replaceChildren();
			sec.replaceChildren();
			var modes = t === 'vless' ? [ 'none', 'tls', 'reality' ] : t === 'vmess' ? [ 'none', 'tls' ] :
				[ 'trojan', 'anytls', 'tuic', 'hysteria2' ].includes(t) ? [ 'tls' ] :
				[ 'socks5', 'http' ].includes(t) ? [ 'none', 'tls' ] : [ 'none' ];
			modes.forEach(function(k) { sec.appendChild(E('option', { value: k }, [ k.toUpperCase() ])); });
			verify.checked = false;
			if ([ 'vless', 'vmess', 'tuic' ].includes(t)) add('uuid', 'UUID');
			if ([ 'socks5', 'http', 'openvpn' ].includes(t)) add('username', '用户名');
			if (![ 'vless', 'vmess', 'wireguard' ].includes(t)) add('password', '密码', 'password');
			if (t === 'vless') add('flow', 'Flow', [ '', 'xtls-rprx-vision' ]);
			if (t === 'vmess') {
				add('cipher', 'Cipher', [ 'auto', 'aes-128-gcm', 'chacha20-poly1305', 'none', 'zero' ]);
				add('alterId', 'Alter ID', 'number', 0);
			}
			if (t === 'ss') add('cipher', 'Cipher', [ 'aes-256-gcm', 'aes-128-gcm', 'aes-192-gcm', 'chacha20-ietf-poly1305',
				'xchacha20-ietf-poly1305', '2022-blake3-aes-128-gcm', '2022-blake3-aes-256-gcm', '2022-blake3-chacha20-poly1305', 'none' ]);
			if (t === 'tuic') {
				add('congestion-controller', 'Congestion', [ 'bbr', 'cubic', 'new_reno' ]);
				add('udp-relay-mode', 'UDP Relay', [ 'native', 'quic' ]);
			}
			if (t === 'hysteria2') {
				add('ports', '端口范围'); add('hop-interval', '跳跃间隔'); add('obfs-password', 'Salamander', 'password');
				add('up', '上传速率'); add('down', '下载速率');
			}
			if (t === 'wireguard') {
				add('private-key', 'Private Key', 'password'); add('public-key', 'Public Key'); add('pre-shared-key', 'PSK', 'password');
				add('ip', 'IPv4'); add('ipv6', 'IPv6'); add('allowed-ips', 'Allowed IPs', 'text', '0.0.0.0/0,::/0');
				add('mtu', 'MTU', 'number'); add('persistent-keepalive', 'Keepalive', 'number'); add('reserved', 'Reserved');
			}
			if (t === 'openvpn') {
				add('proto', 'Protocol', [ 'udp', 'tcp' ]); add('cipher', 'Cipher', 'text', 'AES-256-GCM');
				add('auth', 'Auth', 'text', 'SHA256');
				[ 'ca', 'cert', 'key', 'tls-auth', 'tls-crypt' ].forEach(function(k) { add(k, k, 'multi'); });
				add('key-direction', 'Key direction', 'number'); add('mtu', 'MTU', 'number');
			}
			update();
		}
		kind.onchange = protocol;
		net.onchange = sec.onchange = update;
		protocol();
		function spec() {
			var t = kind.value, obj = { type: t, name: name.value.trim() || server.value.trim() + ':' + port.value,
				server: server.value.trim(), port: Number(port.value) };
			if (!obj.server || !Number.isInteger(obj.port) || obj.port < 1 || obj.port > 65535) throw new Error(tr('请检查服务器和端口'));
			if (udp.checked && udpFlag.style.display !== 'none') obj.udp = true;
			params.forEach(function(p) {
				var v = p.type === 'password' ? p.ctrl.value : p.ctrl.value.trim();
				if (v === '') return;
				if (p.key === 'allowed-ips') v = v.split(/\s*,\s*/);
				if (p.key === 'reserved') v = v.split(',').map(Number);
				obj[p.key] = p.type === 'number' ? Number(v) : v;
			});
			if (obj['obfs-password']) obj.obfs = 'salamander';
			if (net.value !== 'tcp') {
				var n = net.value === 'httpupgrade' ? 'ws' : net.value, opts = {};
				obj.network = n;
				if (n === 'grpc') opts['grpc-service-name'] = service.value;
				else {
					if (path.value) opts.path = n === 'http' ? [ path.value ] : path.value;
					if (host.value && [ 'ws', 'http' ].includes(n)) opts.headers = { Host: n === 'ws' ? host.value : [ host.value ] };
					else if (host.value) opts.host = n === 'h2' ? [ host.value ] : host.value;
					if (n === 'http' && method.value) opts.method = method.value;
					if ([ 'ws', 'http' ].includes(n)) {
						var keys = new Set([ 'host', '__proto__', 'prototype', 'constructor' ]);
						Array.from(headers.children).forEach(function(entry) {
							var pair = entry.querySelectorAll('input'), key = pair[0].value.trim(), value = pair[1].value;
							if (!key && !value) return;
							if (!/^[a-z0-9_-]+$/i.test(key) || keys.has(key.toLowerCase()) || /[\r\n]/.test(value))
								throw new Error(tr('请检查请求头，Host 请使用单独的输入框'));
							keys.add(key.toLowerCase());
							if (!opts.headers) opts.headers = {};
							opts.headers[key] = n === 'http' ? [ value ] : value;
						});
					}
					if (net.value === 'httpupgrade') opts['v2ray-http-upgrade'] = true;
					if (n === 'xhttp') opts.mode = 'auto';
				}
				obj[n + '-opts'] = opts;
			}
			if (sec.value !== 'none') {
				if ([ 'vmess', 'vless', 'socks5', 'http' ].includes(t)) obj.tls = true;
				if (sni.value) obj[[ 'vless', 'vmess' ].includes(t) ? 'servername' : 'sni'] = sni.value;
				if (fp.value) obj['client-fingerprint'] = fp.value;
				if (alpn.value) obj.alpn = alpn.value.split(/\s*,\s*/);
				if (sec.value === 'reality') obj['reality-opts'] = { 'public-key': pub.value, 'short-id': short.value };
				else if (verify.checked) obj['skip-cert-verify'] = true;
			}
			if (dial.value) obj['dialer-proxy'] = dial.value.trim();
			if (chain.value) {
				var policy = { enabled: chain.value === 'true' };
				if (resolvers.value.trim()) policy.nameservers = resolvers.value.trim().split('\n').map(function(line) {
					var parts = line.trim().split(/\s+/);
					return { url: parts[0], 'tls-name': parts[1] };
				});
				obj['x-mimox-chain-dns'] = policy;
			}
			if (!more.value.trim()) return obj;
			var extra = JSON.parse(more.value);
			if (!extra || typeof extra !== 'object' || Array.isArray(extra)) throw new Error('JSON object required');
			return Object.fromEntries(Object.entries(obj).concat(Object.entries(extra)));
		}
		var draft = E('pre', { 'class': 'mx-output' });
		function save() {
			return request('library_node', { mihomoSpec: spec(), engine: engine.value, pick: pick.checked }).then(function() {
				protocol();
				[ name, server, more, host, path, service, pub, short, sni, fp, alpn, dial, resolvers, chain ].forEach(function(i) { i.value = ''; });
				draft.textContent = '';
				notice('已导入');
				return s.reloadProfiles();
			});
		}
		return box('stack', [ box('fields', [ field('协议', kind), field('名称', name), field('服务器', server), field('端口', port) ]),
			pane, box('fields', [ transport, security, field('内核', engine) ]), route, custom, grpc, reality, tls,
			fold('链式代理', [ box('fields', [ field('前置代理', dial), field('通过前置解析域名', chain) ]),
				field('上游地址与可选 TLS 名称，每行一组', resolvers) ]), tree(more, '更多参数', 'node'), fold('JSON', [ more ]),
			row([ udpFlag, pickFlag ]), row([ button('保存节点', save, 'cbi-button-action'),
				button('预览节点', function() { draft.textContent = draft.textContent ? '' : pretty(spec()); }) ]), draft ]);
	}


	// Only read files selected by the user. Never fetch a referenced path.
	function batches(s) {
		var files = input('file'), result = box('stack'), seq = 0;
		files.multiple = true;
		function clean(name) {
			name = name.replace(/\\/g, '/').replace(/^(\.\/)+/, '');
			if (/^\/|(^|\/)\.\.(\/|$)|:|\0/.test(name)) throw new Error(tr('无效文件路径'));
			return name;
		}
		function inline(path, data) {
			var dir = path.slice(0, path.lastIndexOf('/') + 1), blocks = [], active = '';
			var body = data.get(path).split(/\r?\n/).map(function(line) {
				if (active) { if (line.trim().toLowerCase() === '</' + active + '>') active = ''; return line; }
				var tag = line.trim().match(/^<([\w-]+)>$/);
				if (tag && tag[1] !== 'connection') active = tag[1].toLowerCase();
				var ref = line.trim().match(/^(ca|cert|key|tls-auth|tls-crypt|tls-crypt-v2|auth-user-pass|extra-certs|crl-verify)\s+(?:"([^"]+)"|'([^']+)'|(\S+))(?:\s+([01]))?/i);
				if (!ref) return line;
				var key = ref[1].toLowerCase(), file = clean(ref[2] || ref[3] || ref[4]);
				if (file === '[inline]') return line;
				var text = data.get(dir + file);
				if (!text || text.toLowerCase().includes('</' + key + '>')) throw new Error(tr('缺少或无法读取配套文件') + ' ' + file);
				blocks.push('<' + key + '>\n' + text.trim() + '\n</' + key + '>');
				return key === 'tls-auth' && ref[5] ? 'key-direction ' + ref[5] : '';
			});
			return body.concat(blocks).join('\n');
		}
		async function read() {
			var ticket = ++seq, data = new Map(), size = 0, count = 0, selected = Array.from(files.files);
			result.replaceChildren();
			function limit(n) {
				size += n;
				if (++count > 256 || size > 8 * 1024 * 1024) throw new Error(tr('最多 256 个文件，合计 8 MiB'));
			}
			function add(name, bytes) {
				name = clean(name);
				if (data.has(name)) throw new Error(tr('文件重名') + ' ' + name);
				data.set(name, new TextDecoder('utf-8', { fatal: true }).decode(bytes));
			}
			for (var f of selected) {
				limit(f.size);
				var buf = new Uint8Array(await f.arrayBuffer());
				if (/\.zip$/i.test(f.name)) {
					var lib = await L.require('view.mimox.formats');
					var names = new Set();
					var entries = lib.codec.unzipSync(buf, { filter: function(item) {
						if (!/\.(ovpn|conf|key|crt|cert|pem|ca|txt|auth|tls|json|ya?ml)$/i.test(item.name)) return false;
						limit(item.originalSize);
						var path = clean(item.name);
						if (names.has(path)) throw new Error(tr('文件重名') + ' ' + path);
						names.add(path);
						return true;
					} });
					Object.keys(entries).forEach(function(k) { add(f.name + '/' + k, entries[k]); });
				} else add(f.name, buf);
			}
			if (ticket !== seq) return;
			var jobs = [];
			data.forEach(function(value, name) {
				var config = /\.ya?ml$/i.test(name);
				if (!config && !/\.(ovpn|conf|json)$/i.test(name) && !(/\.txt$/i.test(name) && /^\w+:\/\//m.test(value))) return;
				var selected = input('checkbox'), state = label('');
				selected.checked = true;
				try {
					if (/\.ovpn$/i.test(name) || /^remote\s+/mi.test(value)) value = inline(name, data);
					jobs.push(async function() {
						if (!selected.checked || selected.disabled) return;
						try {
							var reply = await request(config ? 'import_content' : 'library_import', config ?
								{ name: name.split('/').pop(), content: mx.encodeText(value) } : { content: value, pick: true });
							selected.checked = false; selected.disabled = true;
							state.textContent = [ tr('已导入') ].concat(reply.warnings || []).join(' · ');
						} catch (e) { state.textContent = e.message; }
					});
				} catch (e) { state.textContent = e.message; selected.disabled = true; selected.checked = false; }
				result.appendChild(row([ selected, label(name), state ]));
			});
			if (!jobs.length) result.appendChild(text('p','mx-hint','没有可导入的文件'));
			else result.appendChild(button('导入选中项', async function() {
				for (var job of jobs) { if (ticket !== seq) break; await job(); }
				await s.reloadProfiles();
			}));
		}
		files.onchange = function() { read().catch(mx.report); };
		return box('stack', [ text('p','mx-hint','选择多个配置或 ZIP，OpenVPN 证书、私钥和认证文件与配置一起选择。'), files, result ]);
	}


	function monitor(s) {
		var compose = box('stack'), output = box('results'), summary = box('metrics'), status = text('span', 'mx-hint', '选择上方工具查看数据');
		var search = input('text', '搜索域名、规则或日志'), liveToggle = input('checkbox'), active = '', pending = false;
		var serial = 0, timer, cache, limit = 80, level = options([ 'ALL', 'DEBUG', 'INFO', 'WARNING', 'ERROR' ]);
		var sort = select([ [ 'start', '最新连接' ], [ 'download', '下载优先' ], [ 'upload', '上传优先' ] ]);
		function metric(key, value) { return box('metric', [ text('small', '', key), E('strong', {}, [ value ]) ]); }
		function line(title, detail, right) {
			return box('record', [ box('record-main', [ E('strong', {}, [ title ]), E('small', {}, [ detail || '' ]) ]), right || '' ]);
		}
		function matches(value) {
			return !search.value || String(value).toLowerCase().includes(search.value.trim().toLowerCase());
		}
		function rows(list, draw) {
			var visible = list.slice(0, limit).map(draw);
			if (!visible.length) visible.push(text('p', 'mx-zero', '暂无匹配数据'));
			if (list.length > limit) visible.push(button('显示更多', function() { limit += 80; paint(); }));
			output.replaceChildren.apply(output, visible);
		}
		var previous, rates;
		function sample(data) {
			var now = performance.now(), totals = new Map(), before = previous;
			rates = new Map();
			(data.connections || []).forEach(function(c) {
				var key = JSON.stringify([ c.id, c.chains ]), old = before && before.totals.get(key);
				totals.set(key, c);
				if (!old || data.deploymentId !== before.id || now <= before.time || !c.id) return;
				var factor = 0.008 / (now - before.time);
				rates.set(c, [ 'download', 'upload' ].map(function(k) {
					return Math.max(0, Number(c[k] || 0) - Number(old[k] || 0)) * factor;
				}));
			});
			previous = { time: now, totals: totals, id: data.deploymentId };
		}
		function paint() {
			if (!cache) return;
			var v = cache, items;
			if (active === 'paths') {
				var paths = new Map();
				(v.connections || []).forEach(function(c) {
					if (!matches([ c.host, c.destinationIP, c.sourceIP, c.rule, c.chains ])) return;
					var key = JSON.stringify(c.chains || []), rate = rates.get(c);
					var g = paths.get(key) || { name: (c.chains || []).join(' / ') || '—', hits:0, count:0, down:0, up:0, rules:new Set() };
					g.hits++;
					if (c.rule) g.rules.add(c.rule);
					if (rate) { g.count++; g.down += rate[0]; g.up += rate[1]; }
					paths.set(key, g);
				});
				summary.replaceChildren(metric('活跃代理链', String(paths.size)));
				rows(Array.from(paths.values()).sort(function(a,b) { return b.down-a.down; }), function(g) {
					return line(g.name, tr('连接数') + ' ' + g.hits + ' · ' + Array.from(g.rules).join(' / '),
						label(g.count ? '↓ ' + g.down.toFixed(2) + '  ↑ ' + g.up.toFixed(2) + ' Mbps' : tr('等待采样')));
				});
				status.textContent = tr('再次刷新可查看速率，仅计算两次采样时都在传输列表中的连接。');
			} else if (active === 'clients') {
				var clients = new Map();
				(v.connections || []).forEach(function(c) {
					var ip = c.sourceIP || '—';
					if (!matches([ ip, c.host, c.destinationIP, c.chains ])) return;
					var group = clients.get(ip) || { ip: ip, upload: 0, download: 0, hits: 0, targets: new Set() };
					group.upload += Number(c.upload || 0);
					group.download += Number(c.download || 0);
					group.hits++;
					(c.chains || []).forEach(function(name) { group.targets.add(name); });
					clients.set(ip, group);
				});
				summary.replaceChildren(metric('活跃来源', String(clients.size)), metric('连接数', String(Array.from(clients.values()).reduce(function(n,c) { return n+c.hits; },0))));
				rows(Array.from(clients.values()).sort(function(a,b) { return b.download-a.download; }), function(c) {
					return line(c.ip, tr('连接数') + ' ' + c.hits + ' · ' + Array.from(c.targets).join(' / '),
						row([ label('↓ ' + bytes(c.download) + '   ↑ ' + bytes(c.upload)), c.ip === '—' ? '' : button('设备分流', function() {
							var ref = s.active() && s.active().profileId;
							if (!ref) throw new Error(tr('请选择配置'));
							return mx.detail(ref).then(function(d) {
								var raw = input('text');
								raw.value = 'SRC-IP-CIDR,' + c.ip + (c.ip.includes(':') ? '/128' : '/32') + ',DIRECT';
								compose.replaceChildren(label(s.name(ref)), ruleFields(raw, (d.groups || []).map(function(g) { return g.name; })),
									row([ button('添加规则', function() {
										return request('rule_save', { profileId:ref, raw:raw.value, enabled:true, position:'prepend' }).then(function() {
											compose.replaceChildren(); s.groupsChanged(); notice('已保存');
										});
									}), button('收起',function() { compose.replaceChildren(); }) ]));
							});
						}) ]));
				});
				output.prepend(text('small','mx-hint','仅汇总当前连接的字节数，连接断开后移出统计。'));
			} else if (active === 'connections') {
				items = (v.connections || []).filter(function(c) {
					return matches([ c.host, c.destinationIP, c.sourceIP, c.processPath, c.rule, c.rulePayload, c.chains ]);
				}).sort(function(a, b) {
					return sort.value === 'start' ? String(b.start).localeCompare(String(a.start)) : Number(b[sort.value]) - Number(a[sort.value]);
				});
				summary.replaceChildren(metric('连接数', String(items.length)), metric('累计下载', bytes(v.downloadTotal)), metric('累计上传', bytes(v.uploadTotal)));
				rows(items, function(c) {
					return line((c.host || c.destinationIP) + ':' + c.destinationPort, [ c.sourceIP, c.network, c.rule,
						c.rulePayload, (c.chains || []).join(' → '), c.processPath ].filter(Boolean).join(' · '),
						row([ label('↓ ' + bytes(c.download) + '  ↑ ' + bytes(c.upload)), button('生成规则', function() {
							var ref = s.active() && s.active().profileId || s.chosen;
							if (!ref) throw new Error(tr('请选择配置'));
							return mx.detail(ref).then(function(d) {
								var raw = input('text'), address = c.destinationIP || '';
								raw.value = (c.host ? 'DOMAIN,' + c.host : address.includes(':') ? 'IP-CIDR6,' + address + '/128' : 'IP-CIDR,' + address + '/32') + ',DIRECT';
								compose.replaceChildren(label(s.name(ref)), ruleFields(raw, (d.groups || []).map(function(g) { return g.name; })),
									row([ button('添加规则', function() {
										return request('rule_save', { profileId: ref, raw: raw.value, enabled: true, position: 'append' }).then(function() {
											compose.replaceChildren(); s.groupsChanged(); notice('已保存');
										});
									}), button('收起', function() { compose.replaceChildren(); }) ]));
							});
						}), button('断开', function() {
							return request('close_one', c.id).then(function() { if (active === 'connections') return refresh(); });
						}) ]));
				});
			} else if (active === 'traffic_days') {
				items = (v.days || []).slice().sort(function(a, b) { return b.day.localeCompare(a.day); });
				var up = 0, down = 0, max = 1;
				items.forEach(function(d) { up += +d.upload; down += +d.download; max = Math.max(max, +d.upload + +d.download); });
				summary.replaceChildren(metric('累计下载', bytes(down)), metric('累计上传', bytes(up)), metric('合计', bytes(up + down)));
				rows(items, function(d) {
					var from = E('i', {}), to = E('i', {});
					from.style.width = 100 * d.download / max + '%';
					to.style.width = 100 * d.upload / max + '%';
					return box('day', [ label(d.day), box('bar', [ from, to ]), label('↓ ' + bytes(d.download) + '    ↑ ' + bytes(d.upload)) ]);
				});
			} else if (active === 'logs') {
				items = (v.entries || []).filter(function(l) {
					return matches(l.message) && (level.value === 'ALL' || level.value === l.level.toUpperCase());
				}).reverse();
				rows(items, function(l) {
					return box('log', [ label(new Date(Number(l.timeMs)).toLocaleTimeString()), label(l.level, 'mx-chip'), label(l.message) ]);
				});
				if (v.streamFailed || !items.length) status.textContent = tr('请稍后刷新日志');
			} else if (active === 'runtime_rules') {
				rows((v.rules || []).filter(function(r) { return matches([ r.type, r.payload, r.proxy ]); }), function(r) {
					return line(r.payload || r.type, '#' + r.index + ' · ' + r.type + ' · ' + (r.hitCount || 0), label(r.proxy, 'mx-chip'));
				});
			} else if (active === 'providers') {
				rows((v.providers || []).filter(function(p) { return matches(p.name); }), function(p) {
					return line(p.name, [ p.vehicleType, p.ruleCount, p.updatedAt ].filter(Boolean).join(' · '), button('更新', function() {
						return request('provider_update', { name: p.name }).then(refresh);
					}));
				});
			} else if (active === 'geo_status') {
				rows(v.files || [], function(f) {
					return line(f.name, f.exists ? bytes(f.size) + ' · ' + new Date(+f.modifiedMs).toLocaleString() : '—',
						row([ label(f.valid ? '✓' : '!', 'mx-chip'), button('更新', function() { return geo(f.name); }) ]));
				});
			} else if (active === 'versions') {
				rows(Object.keys(v.engines || {}), function(k) { return line(k, v.engines[k], label((v.installed || {})[k])); });
			} else if (active === 'system') {
				var meta = v[0], snap = s.snap || {}, mem = v[1];
				summary.replaceChildren(metric('运行状态', snap.status || '—'), metric('内存', mem ? bytes(mem.inUse) : '—'),
					metric('协议版本', String(meta.version || meta.apiVersion || '—')));
				output.replaceChildren(fold('运行详情', [ E('pre', { 'class': 'mx-output' }, [ pretty(snap) ]) ]),
					fold('服务能力', [ E('pre', { 'class': 'mx-output' }, [ pretty(meta) ]) ]));
			}
		}
		function schedule() {
			clearTimeout(timer);
			if (!liveToggle.checked || ![ 'connections', 'clients', 'paths', 'logs', 'system' ].includes(active)) return;
			timer = setTimeout(function() {
				if (document.hidden || !output.closest('.mx-card') || !output.closest('.mx-card').getClientRects().length) {
					liveToggle.checked = false;
					return;
				}
				refresh().catch(mx.report);
			}, 3000);
		}
		function refresh() {
			if (pending || !active) return;
			var ticket = ++serial;
			pending = true;
			status.textContent = tr('读取中…');
			var data = active === 'system' ? Promise.all([ request('hello'), s.active() ? request('memory') : null ]) : request(active === 'clients' || active === 'paths' ? 'connections' : active);
			return data.then(function(value) {
				if (ticket !== serial) return;
				if (active === 'paths') sample(value);
				cache = value;
				status.textContent = new Date().toLocaleTimeString();
				paint();
			}).catch(function(e) {
				if (ticket !== serial) return;
				liveToggle.checked = false;
				status.textContent = tr('读取失败');
				throw e;
			}).finally(function() { if (ticket === serial) { pending = false; schedule(); } });
		}
		function geo(name) {
			return request('geo_update', name ? { name: name } : {}).then(refresh);
		}
		var close = button('关闭全部连接', function() {
			if (window.confirm(tr('关闭全部连接') + '？')) return request('close_connection').then(refresh);
		});
		var geoAll = button('更新 GeoData', function() { return geo(); });
		var automatic = check('自动刷新', liveToggle);
		var entries = [ [ 'system', '运行状态' ], [ 'connections', '连接列表' ], [ 'clients', '设备流量' ], [ 'paths', '出口测速观察' ], [ 'traffic_days', '每日流量' ], [ 'logs', '日志' ],
			[ 'runtime_rules', '生效规则' ], [ 'providers', '规则集' ], [ 'versions', '版本' ], [ 'geo_status', 'GeoData' ] ];
		var nav = choices(entries, function(key) {
			serial++;
			active = key; previous = rates = null; pending = false; cache = null; limit = 80;
			clearTimeout(timer);
			search.value = ''; liveToggle.checked = false;
			output.replaceChildren(); summary.replaceChildren(); compose.replaceChildren();
			show(search, [ 'connections', 'clients', 'paths', 'logs', 'runtime_rules', 'providers' ].includes(key));
			show(level, key === 'logs'); show(sort, key === 'connections'); show(close, key === 'connections');
			show(geoAll, key === 'geo_status'); show(automatic, [ 'connections', 'clients', 'paths', 'logs', 'system' ].includes(key));
			show(toolbar, true);
			return refresh();
		});
		liveToggle.onchange = schedule;
		level.onchange = sort.onchange = search.oninput = paint;
		var toolbar = row([ search, level, sort, automatic, button('刷新', refresh), close, geoAll ]);
		show(toolbar, false);
		var diag = button('导出诊断包', function() {
			return request('diagnostics').then(function(data) {
				download('MimoX-diagnostics.zip', Uint8Array.from(atob(data.data), function(c) { return c.charCodeAt(0); }), 'application/zip');
			});
		});
		return card('工具箱', [ nav.node, toolbar, summary, compose, output, row([ status, diag, button('查看编译配置', function() {
			var ref = s.chosen;
			if (!ref) throw new Error(tr('请选择配置'));
			return request('raw_preview', ref).then(function(v) {
				if (v.profileId !== ref || !v.redacted) throw new Error(tr('配置已变化，请刷新'));
				compose.replaceChildren(E('pre', { 'class': 'mx-output' }, [ v.yaml ]), button('收起', function() { compose.replaceChildren(); }));
			});
		}) ]) ]);
	}

	function profileTools(s, p) {
		var view = box('stack');
		function display(value) {
			view.replaceChildren(E('pre', { 'class': 'mx-output' }, [ value ]), button('收起', function() { view.replaceChildren(); }));
		}
		function yaml(raw) {
			return request(raw ? 'raw_full' : 'raw_preview', p.id).then(function(v) {
				if (v.profileId !== p.id || v.redacted !== !raw) throw new Error(tr('配置已变化，请刷新'));
				display(v.yaml);
				view.appendChild(button('下载 YAML', function() { download('MimoX.yaml', v.yaml, 'text/yaml'); }));
			});
		}
		function migration() {
			return request('relay_preview', { profileId: p.id }).then(function(r) {
				var name = input('text', '配置名称');
				view.replaceChildren();
				(r.migrated || []).forEach(function(g) { view.appendChild(row([ label(g.group), label(g.hops.join(' → ')), label(g.exit) ])); });
				(r.refused || []).forEach(function(g) { view.appendChild(row([ label(g.group), label(g.reason), label(g.member || '') ])); });
				if (!r.migrated || !r.migrated.length) view.appendChild(text('p', 'mx-hint', '没有可迁移的链式组'));
				else view.appendChild(row([ name, button('另存为新配置', function() {
					return request('relay_save', { profileId: p.id, name: name.value || undefined }).then(s.reloadProfiles)
						.then(function() { notice('已保存'); view.replaceChildren(); });
				}) ]));
			});
		}
		return box('stack', [ row([ button('脱敏 YAML', function() { return yaml(false); }),
			s.backup ? button('含密钥 YAML', function() {
				if (window.confirm(tr('内容可能包含密码和私钥，请妥善保管。'))) return yaml(true);
			}) : '', s.backup && p.kind === 'subscription' ? button('显示订阅链接', function() {
				return request('profile_source', { profileId: p.id }).then(function(v) { display(v.url); view.appendChild(qr(v.url)); });
			}) : '', p.kind !== 'library' ? button('迁移 Relay', migration) : '' ]), view ]);
	}

	function probe(id, session) {
		var result = label(''), node = select([]), choices = box('stack');
		if (session) choices.appendChild(button('读取节点', function() {
			if (!session.chosen) throw new Error(tr('请选择配置'));
			return mx.detail(session.chosen).then(function(d) {
				node.replaceChildren();
				(d.nodes || []).concat(d.ownNodes || []).forEach(function(n) {
					node.appendChild(E('option', { value: n.id }, [ n.remark || n.name ]));
				});
				choices.replaceChildren(node);
			});
		}));
		return row([ choices, button('检查 DNS', function() {
			var target = id || node.value;
			if (target && !window.confirm(tr('将把节点域名发送给 Google DoH 进行对比，继续吗？'))) return;
			return request(target ? 'dns_probe' : 'dns_guard', target || undefined).then(function(v) {
				result.textContent = tr(({ consistent: '解析结果一致', inconclusive: '无法确认', system_failed: '系统解析失败',
					not_applicable: '该节点无需检测', different: '解析结果不同', fake_ip: '虚拟地址', suspected_hijack: '疑似劫持',
					not_probed: '请先读取节点，再选择要检测的节点' })[v.status] || v.status);
			});
		}), result ]);
	}

	function groupActions(s, view, group) {
		var buttons = [];
		if (s.operate && view.running && group.fixed)
			buttons.push(button('取消固定', function() { return s.unpin(view, group.name); }));
		if (s.admin && view.running) {
			var names = (group.options || []).filter(function(n) { return Object.hasOwn(view.providers || {}, n); });
			if (names.length) {
				var list = options(names);
				buttons.push(list, button('复制到节点库', function() {
					return request('provider_copy', { name: list.value, provider: view.providers[list.value] }).then(s.reloadProfiles)
						.then(function() { notice('已导入'); });
				}));
			}
		}
		if (buttons.length) return row(buttons);
		return '';
	}

	// Only fields the user edits become overrides. The JSON editor remains
	// synchronized with the nested form and preserves unknown keys.
	function patchFields(d, patch) {
		var base = d.mihomoSpec, fields = box('fields'), bindings = [], warning = text('p', 'mx-hint', '请检查覆写 JSON');
		if (!base) return box('stack', [ tree(patch, '节点参数覆写', 'node'), fold('JSON', [ patch ]) ]);
		var baseKeys = [ 'server', 'port', 'dialer-proxy' ];
		if ([ 'socks5', 'http', 'openvpn' ].includes(base.type)) baseKeys.push('username', 'password');
		var keys = Array.from(new Set(baseKeys.concat(Object.keys(base), Object.keys(d.userPatch || {}))));
		function current() {
			if (!patch.value.trim()) return {};
			var data = JSON.parse(patch.value);
			if (!data || Array.isArray(data) || typeof data !== 'object') throw new Error(tr('请检查覆写 JSON'));
			return data;
		}
		function update() {
			var data;
			try { data = current(); } catch (_) { data = null; }
			show(warning, !data);
			bindings.forEach(function(b) {
				var value = data && Object.hasOwn(data, b.key) ? data[b.key] : base[b.key];
				b.ctrl.value = value == null ? '' : String(value);
				b.ctrl.disabled = !data || (value != null && typeof value === 'object');
			});
		}
		keys.forEach(function(k) {
			if ([ 'type', '__proto__', 'constructor', 'prototype' ].includes(k)) return;
			var v = base[k] == null ? (d.userPatch || {})[k] : base[k];
			if (v != null && typeof v === 'object') return;
			var num = typeof v === 'number' || k === 'port', flag = typeof v === 'boolean';
			var control = flag ? options([ '', 'true', 'false' ]) : input(num ? 'number' : /password|key|uuid|token/i.test(k) ? 'password' : 'text');
			bindings.push({ key: k, ctrl: control });
			control.oninput = function() {
				var obj = current(), value = !control.value ? null : flag ? control.value === 'true' : num ? Number(control.value) : control.value;
				if (value === base[k] || value === null && !Object.hasOwn(base, k)) delete obj[k];
				else obj[k] = value;
				patch.value = pretty(obj); patch.dispatchEvent(new Event('input'));
			};
			fields.appendChild(E('label', { 'class': 'mx-field' }, [ label(captions[k] || k), control ]));
		});
		patch.addEventListener('input', update);
		update();
		var nested = Object.keys(base).filter(function(k) { return base[k] && typeof base[k] === 'object'; }).map(function(k) {
			return button(tr('编辑') + ' ' + (captions[k] || k), function() {
				var obj = current();
				if (!Object.hasOwn(obj, k)) obj[k] = base[k];
				patch.value = pretty(obj);
				structure.open = true;
				patch.dispatchEvent(new Event('input'));
			});
		});
		var structure = tree(patch, '节点参数覆写', 'node');
		return box('stack', [ fields, warning, row(nested), structure, fold('JSON', [ patch ]), button('恢复订阅参数', function() {
			patch.value = ''; patch.dispatchEvent(new Event('input'));
		}) ]);
	}

	// Emit a normal merge override. The existing compiler and the active
	// engine own the group, health checks and switching after LuCI closes.
	function automaticGroup(id,detail,changed){
		if(!id)return text('p','mx-hint','请选择具体配置后创建自动策略。');
		var name=input('text'),url=input('url'),period=input('number'),tolerance=input('number');
		name.value='Auto-LAN';url.value='https://www.gstatic.com/generate_204';period.value=300;tolerance.value=50;
		var kind=select([['url-test','定时选择低延迟节点'],['fallback','按顺序故障切换'],['udp','UDP 实测与动态调度']]);
		var scope=select([['','仅添加策略组'],['TCP','TCP'],['UDP','UDP'],['MATCH','全部流量']]);
		var choices=Array.from(new Set((detail.nodes||[]).filter(function(n){return !n.stale && !n.hidden;}).map(function(n){return n.name;}).filter(Boolean)));
		var selected=new Set(), seq=label(''), optionsBox=box('fields');
		choices.forEach(function(n){
			var cb=input('checkbox');
			cb.onchange=function(){if(cb.checked)selected.add(n);else selected.delete(n);seq.textContent=Array.from(selected).join(' → ');};
			optionsBox.appendChild(E('label',{'class':'mx-check'},[cb,label(n)]));
		});
		var range=field('切换容差（毫秒）',tolerance);
		var resolver=select(['1.1.1.1','8.8.8.8','223.5.5.5','119.29.29.29'].map(function(x){return [x,x];}));
		var strategy=select([['moving','近期加权平均'],['latest','最近一次延迟'],['priority','按勾选顺序优先'],['flow','eBPF 逐连接调度'],['flow-tcp4','独立调度 · TCP IPv4'],['flow-udp4','独立调度 · UDP IPv4'],['flow-tcp6','独立调度 · TCP IPv6'],['flow-udp6','独立调度 · UDP IPv6']]);
		var metric=field('UDP 选点依据',strategy);
		var laneHelp=text('p','mx-hint','先建默认 eBPF 组，再按协议和地址族添加独立组。共用默认组的周期，最多 4 组、8 个不同节点。每个协议和地址族只可指定一次。独立组不改写普通分流规则。');
        var flowHelp=text('p','mx-hint','在路由器设置中选择 TPROXY 并开启 eBPF。规则模式下，所选接口接管范围内的新连接按节点延迟分配。每 10 至 60 秒分别通过 TCP 和 UDP 查询 DNS 的 53 端口。该协议全部探测失败或系统不支持 TCX 时使用普通策略组。');
        strategy.onchange=function(){
            var udp=kind.value==='udp',flow=udp&&strategy.value.indexOf('flow')===0;
            show(flowHelp,flow);show(laneHelp,flow);show(help,udp&&!flow);show(range,kind.value!=='fallback'&&(!udp||strategy.value!=='priority'&&!flow));
            scope.disabled=flow;
 if(udp)scope.value=flow?(strategy.value==='flow'?'MATCH':''):(detail.overrides||[]).some(function(o){return o.enabled&&o.name.indexOf('UDP-DNS · ')===0;})?'':'UDP';
        };
		var dns=field('UDP 探测服务器',resolver),testURL=field('测速地址',url),output=box('stack');
		var help=text('p','mx-hint','每个配置最多四组，可用默认 eBPF 组搭配协议独立组。每组选择 2 至 8 个支持 UDP 的节点。经节点向指定 DNS 查询 example.com，连续失败两轮会切换，全部失败保留原选择。只影响新流量。');
		kind.onchange=function(){
			var udp=kind.value==='udp';
			show(range,kind.value!=='fallback'&&(!udp||strategy.value!=='priority'));show(testURL,!udp);show(dns,udp);show(metric,udp);show(help,udp);
			scope.value=udp?'UDP':'';scope.disabled=udp;period.value=udp?10:300;strategy.onchange();
		};
		kind.onchange();
		return box('stack',[text('p','mx-hint','保存为当前配置的覆写，重新连接后由内核持续检测。关闭浏览器不影响检测。选择流量范围会添加前置规则。'),
			box('fields',[field('新策略组名称',name),field('切换方式',kind),testURL,dns,metric,field('检测周期（秒）',period),range,field('应用范围',scope)]),
			help,flowHelp,laneHelp,text('p','mx-hint','候选节点按勾选顺序排列'),optionsBox,seq,
			button('创建自动策略',function(){
				var udp=kind.value==='udp',title=name.value.trim(), sec=Number(period.value), diff=Number(tolerance.value);
				if(!title||/[,\r\n]/.test(title)||choices.includes(title)||['DIRECT','GLOBAL','REJECT','PASS'].includes(title)||
					(detail.groups||[]).some(function(g){return g.name===title;})||(detail.overrides||[]).some(function(o){return o.name===title;})||
					(!udp&&(!/^https?:\/\//i.test(url.value)||!url.checkValidity()))||!Number.isInteger(sec)||sec<(udp?10:30)||sec>86400||
					!Number.isInteger(diff)||diff<0||diff>60000||selected.size<2)throw Error(tr('请检查名称、测速地址、周期和候选节点'));
				var group={name:title,type:kind.value,proxies:Array.from(selected),url:url.value,interval:sec,lazy:false};
				if(kind.value==='url-test')group.tolerance=diff;
				if(udp){
					if(selected.size>8||sec>3600||strategy.value.indexOf('flow')===0&&sec>60||diff>1000||(detail.overrides||[]).filter(function(o){return o.enabled&&o.name.indexOf('UDP-DNS · ')===0;}).length>=4||(detail.overrides||[]).some(function(o){return o.name==='UDP-DNS · '+title;}))throw Error(tr('请检查 UDP 周期、容差、组数及候选数量'));
					group.type='select';group.url='dns://'+resolver.value+'#'+strategy.value;group.tolerance=diff;delete group.lazy;
				}
				var obj={'append-proxy-groups':[group]};
				if(udp&&strategy.value==='flow')obj['prepend-rules']=['NETWORK,UDP,'+title,'NETWORK,TCP,'+title];
				else if(scope.value)obj['prepend-rules']=[(scope.value==='MATCH'?'MATCH':'NETWORK,'+scope.value)+','+title];
				return request('override_save',{profileId:id,name:udp?'UDP-DNS · '+title:title,kind:'yaml_merge',content:pretty(obj),priority:'0',enabled:true}).then(changed);
			}),button('查看 UDP 探测结果',function(){
				return request('udp_health').then(function(data){
					output.replaceChildren();
					if(!data||!data.Group||!data.Samples)return output.appendChild(text('p','mx-hint','当前连接没有可用的 UDP 样本'));
					[data].concat(data.Additional||[]).forEach(function(data){
 output.appendChild(label(data.Group+(data.Flow&&/^flow-/.test(data.Preferred)?' · '+data.Preferred.slice(5).toUpperCase():'')+' · '+data.Resolver+' · '+new Date(data.Time*1000).toLocaleTimeString()));
					if(data.Flow)output.appendChild(text('p','mx-hint',data.Flow==='active'?'已下发调度表，显示各协议的权重份额':data.Flow==='expired'?'调度租约已过期，正在等待重新验证':data.Flow==='fallback'?'未启用网关调度，使用普通策略组':'无法挂载或更新 TCX，使用普通策略组'));
                    else output.appendChild(label(tr('本轮选择')+' '+data.Current+'  →  '+tr('建议出口')+' '+data.Preferred));
					if(data.InspectMS!=null)output.appendChild(label(tr('会话检查 / 健康探测 / 调度发布')+' · '+[data.InspectMS,data.ProbeMS,data.PublishMS].join(' / ')+' ms'));
                    if(data.ValidUntil && data.Flow==='active')output.appendChild(label(tr('调度租约有效至')+' '+new Date(data.ValidUntil*1000).toLocaleTimeString()));
                    if(data.Forward)output.appendChild(text('p','mx-hint',data.Forward==='native'?'内核套接字交付已启用':'通过 TPROXY 交付'));
                    data.Samples.forEach(function(x){
						if(data.Flow){
                            function metric(proto,ms,share){return label(proto+' '+(ms?ms+' ms':'—')+(data.Flow==='active'?' · '+share+'/64':''));}
                            output.appendChild(row([label(x.Node+' · IPv4'),metric('TCP',x.TCP,x.TCPShare),metric('UDP',x.RTT,x.UDPShare)]));
                            if(data.Resolver6)output.appendChild(row([label(x.Node+' · IPv6'),metric('TCP',x.TCP6,x.TCP6Share),metric('UDP',x.UDP6,x.UDP6Share)]));
                            return;
                        }
                        output.appendChild(row([label(x.Node),label(x.RTT?x.RTT+' ms · '+tr('平滑延迟')+' '+x.Average+' ms':tr('超时或响应无效')+' · '+tr('连续失败')+' '+x.Failures)]));
                    });
					});
				});
			}),output]);
	}

	function borrow(d, changed) {
		var lender = d.profile.ruleSource.slice(7), dest = box('stack');
		mx.detail(lender).then(function(other) {
			var groups = other.groups || [];
			groups.forEach(function(g) {
				var previous = (d.borrow || []).find(function(b) { return b.group === g.name; });
				var mode = select([ [ 'auto', '恢复自动' ], [ 'all_nodes', '我的全部节点' ], [ 'as_is', '原样保留' ],
					[ 'follow_main', '跟随主组' ], [ 'pick', '指定节点' ] ], previous ? previous.mode : 'auto');
				var picks = E('select', { multiple: true, size: 6 });
				(d.nodes || []).forEach(function(n) {
					var option = E('option', { value: n.id }, [ n.name ]);
					option.selected = !!(previous && (previous.nodeIds || []).includes(n.id));
					picks.appendChild(option);
				});
				mode.onchange = function() { show(picks, mode.value === 'pick'); };
				mode.onchange();
				dest.appendChild(box('stack', [ row([ label(g.name, 'mx-grow'), mode, button('设置借用策略', function() {
					var ids = Array.from(picks.selectedOptions).map(function(o) { return o.value; });
					if (mode.value === 'pick' && !ids.length) throw new Error(tr('请选择节点'));
					return request('borrow_set', { profileId: d.profile.id, sourceProfileId: lender, group: g.name,
						mode: mode.value === 'auto' ? undefined : mode.value, nodeIds: mode.value === 'pick' ? ids : undefined,
						remove: mode.value === 'auto', userSet: true }).then(changed);
				}) ]), picks ]));
			});
		}).catch(mx.report);
		return dest;
	}

	return { automaticGroup:automaticGroup, batches: batches, tree: tree, ruleFields: ruleFields, patchFields: patchFields, borrow: borrow, tabs: tabs, scan: scan, qr: qr, nodeForm: nodeForm, templates: templates, advanced: advanced,
		monitor: monitor, dnsFields: dnsFields, profileTools: profileTools, probe: probe, groupActions: groupActions };
}

return baseclass.extend({ build: build, en: en });
