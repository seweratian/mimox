'use strict';
// Checks of luci-panel.js that need no browser: its model and the region
// markers of its home page, on stubs. Run by check.sh.
const assert = require('assert');
const fs = require('fs');
const path = require('path');

let pins = [], shown = [], notices = [];
const node = () => ({ appendChild() {}, replaceChildren() {}, setAttribute() {}, addEventListener() {}, querySelectorAll: () => [], getContext: () => null });
// Anything of luci-common.js the code under test does not depend on.
const mx = new Proxy({
	notice: (zh, args) => notices.push([ zh, args[0] ]),
	tr: s => s, english: () => false, strings() {}, live: n => n,
	delayClass: ms => ms < 0 ? 'bad' : 'good',
	controls: () => ({ card: node() }), text: node
}, { get: (o, k) => k in o ? o[k] : () => node() });
const regions = {};
const file = name => fs.readFileSync(path.join(__dirname, 'files', name), 'utf8');
const baseclass = { extend: o => o };
const earth = new Function('baseclass', file('luci-earth.js'))(baseclass);
const { cityName } = new Function('baseclass', 'earth', file('luci-globe.js'))(baseclass, earth);
for (const [ country, city, zh, en ] of [ [ 'HK', 'Hong Kong', '香港', 'Hong Kong' ], [ 'DE', 'Frankfurt am Main', '法兰克福', 'Frankfurt' ],
	[ 'US', 'Draper', '德雷珀', 'Draper' ], [ 'JP', '大阪', '大阪', 'Osaka' ], [ 'US', 'Nowhere', 'Nowhere', 'Nowhere' ] ]) {
	assert.strictEqual(cityName(country, city, false), zh);
	assert.strictEqual(cityName(country, city, true), en);
}
const globe = {
	regions, cityName,
	create: () => ({ set(v) { pins = v.pins; }, active() {} }),
	// One object per region, as in luci-globe.js.
	regionOf: name => regions[name.slice(0, 2)] ||= { code: name.slice(0, 2), zh: name.slice(0, 2), lat: 0, lon: 0 }
};
const source = fs.readFileSync(path.join(__dirname, 'files', 'luci-panel.js'), 'utf8');
// E keeps each strong element: the first one of home() is the current node.
const E = tag => { const n = node(); if (tag === 'strong') shown.push(n); return n; };
const { model, home } = new Function('mx', 'globe', 'E', 'ResizeObserver', 'view', 'window', 'document',
	source.replace('return view.extend(', 'return { model, home }; view.extend('))(mx, globe, E, class { observe() {} }, {}, {}, {});

const settle = () => new Promise(resolve => setImmediate(resolve));

// session stands in for the one of luci-common.js; its probes stay open
// until the test answers them.
function session(members) {
	const s = {
		chosen: '1', snap: { deploymentId: 'd1' }, settings: { mode: 'rule' }, profiles: [], probes: {}, places: [],
		active: () => s.snap, running: () => true, listen() {},
		groups: () => Promise.resolve({ profile: s.chosen, running: true, primary: 'Main', groups: [ { name: 'Main', type: 'Selector', options: members, current: members[0] } ] }),
		readSettings: () => Promise.resolve(), planOf: () => Promise.resolve({ places: new Map(s.places) }),
		measure: (view, name) => new Promise(resolve => { s.probes[name] = resolve; })
	};
	return s;
}

async function lateDelay() {
	const s = session([ 'JP' ]), m = model(s);
	await settle();
	m.measure('JP');
	s.chosen = '2';
	m.load();
	await settle();
	s.probes.JP(35);
	await settle();
	assert.strictEqual(m.delays.has('JP'), false, 'a delay of the old profile reached the new one');
	m.measure('JP');
	s.probes.JP(50);
	await settle();
	assert.strictEqual(m.delays.get('JP'), 50);
}

// An update of a profile that does not run keeps its ID; its plan tells.
async function updatedProfile() {
	const s = session([ 'JP' ]);
	let plan = 'p1';
	s.snap = null;
	s.running = () => false;
	s.groups = () => Promise.resolve({ profile: '1', running: false, primary: 'Main', plan, groups: [ { name: 'Main', type: 'Selector', options: [ 'JP' ], current: 'JP' } ] });
	const m = model(s);
	await settle();
	assert.deepStrictEqual(m.leaves(), [ 'JP' ]);
	m.measure('JP');
	s.probes.JP(35);
	await settle();
	await m.load();
	assert.strictEqual(m.delays.get('JP'), 35, 'a reload without a change lost the delay');
	m.measure('JP');
	plan = 'p2';
	await m.load();
	assert.strictEqual(m.delays.has('JP'), false, 'the delay of the old node stayed');
	s.probes.JP(40);
	await settle();
	assert.strictEqual(m.delays.has('JP'), false, 'a late delay of the old node arrived');
}

// Every member of a load balancing group can be the exit; none is the one.
async function balanced() {
	const s = session([ 'Auto', 'US' ]);
	s.groups = () => Promise.resolve({ profile: '1', running: true, primary: 'Main', groups: [
		{ name: 'Main', type: 'LoadBalance', options: [ 'Auto', 'US' ], current: 'US' },
		{ name: 'Auto', type: 'LoadBalance', options: [ 'JP', 'US' ] }
	] });
	const m = model(s);
	await settle();
	assert.deepStrictEqual(m.leaves(), [ 'JP', 'US' ]);
	assert.deepStrictEqual(m.chain(), []);
}

// A Selector on a load balancing group has no one exit either, whatever the
// group is called.
async function nestedBalance() {
	const s = session([ 'HK-LB' ]);
	s.groups = () => Promise.resolve({ profile: '1', running: true, primary: 'Main', groups: [
		{ name: 'Main', type: 'Selector', options: [ 'HK-LB', 'US' ], current: 'HK-LB' },
		{ name: 'HK-LB', type: 'LoadBalance', options: [ 'HK 1', 'JP 1' ], current: 'HK 1' }
	] });
	const m = model(s);
	shown = [];
	home(s, m, () => {}, () => {});
	await m.load();
	assert.strictEqual(m.exit(), undefined);
	assert.strictEqual(shown[0].textContent, '负载均衡 · 多个出口');
	assert.deepStrictEqual(pins.map(p => [ p.code, p.selected ]), [ [ 'HK', false ], [ 'JP', false ], [ 'US', false ] ]);
}

// A bound group that an update removed or retyped is not followed.
async function boundGroup() {
	for (const running of [ true, false ]) {
		for (const [ type, primary ] of [ [ 'Selector', 'Auto' ], [ 'URLTest', '' ], [ null, '' ] ]) {
			const s = session([]);
			s.profiles = [ { id: '1', primaryGroup: 'Auto' } ];
			s.running = () => running;
			s.groups = () => Promise.resolve({ profile: '1', running, primary, groups: [ { name: 'Other', type: 'Selector', options: [ 'US' ], current: 'US' } ]
				.concat(type ? [ { name: 'Auto', type, options: [ 'HK' ], current: 'HK' } ] : []) });
			const m = model(s);
			await settle();
			assert.strictEqual(m.primary, primary, type + ' ' + running);
			assert.strictEqual(m.exit(), primary ? 'HK' : undefined);
		}
	}
}

// Between several groups the user chooses, and none is shown until then. The
// one group of a built-in template, primary with nothing bound, leaves nothing
// to choose; neither does global mode.
async function groupChoice() {
	for (const [ primary, bound, mode, choices ] of [ [ '', undefined, 'rule', [ 'Rest', 'Main' ] ], [ 'Main', 'Main', 'rule', [ 'Rest', 'Main' ] ],
		[ '', 'Gone', 'rule', [ 'Rest', 'Main' ] ], [ 'Main', undefined, 'rule', [] ], [ 'GLOBAL', undefined, 'global', [] ] ]) {
		const s = session([]);
		s.settings = { mode };
		s.profiles = [ { id: '1', primaryGroup: bound } ];
		s.groups = () => Promise.resolve({ profile: '1', running: true, primary, groups: [ 'Rest', 'Main', 'GLOBAL' ].map(name =>
			({ name, type: 'Selector', options: [ 'JP' ], current: 'JP' })).concat({ name: 'Auto', type: 'URLTest', options: [ 'JP' ], current: 'JP' }) });
		const m = model(s);
		shown = [];
		home(s, m, () => {}, () => {});
		await settle();
		assert.deepStrictEqual(m.choices, choices);
		assert.strictEqual(shown[0].textContent, primary ? 'JP' : bound ? '主组「{0}」已失效' : '还没选分组');
	}
}

// The exit follows the run mode, also when another client changes it.
async function runModes() {
	const s = session([]);
	let mode = 'rule', global = 'US';
	s.settings = { mode };
	s.readSettings = async () => { s.settings = { mode }; };
	s.groups = () => Promise.resolve({ profile: '1', running: true, primary: mode === 'global' ? 'GLOBAL' : 'Main', groups: [
		{ name: 'GLOBAL', type: 'Selector', options: [ 'DIRECT', 'US' ], current: global },
		{ name: 'Main', type: 'Selector', options: [ 'JP' ], current: 'JP' }
	] });
	const m = model(s);
	shown = [];
	home(s, m, () => {}, () => {});
	for (const [ next, exit, text, selected ] of [ [ 'rule', 'JP', 'JP', true ], [ 'direct', undefined, '直连 · 不经过节点', false ],
		[ 'global', 'US', 'US', true ], [ 'rule', 'JP', 'JP', true ], [ 'global', 'DIRECT', '直连 · 未选择节点', false ] ]) {
		mode = next;
		if (exit === 'DIRECT') global = exit;
		await m.load();
		assert.strictEqual(m.exit(), exit, next);
		assert.strictEqual(shown[0].textContent, text);
		assert.deepStrictEqual(pins.map(p => p.selected), [ selected ]);
	}
}

// The IDs and places of the nodes are read once per deployment, and again
// after a failed read. The primary group does not wait for them.
async function planRetry() {
	const s = session([ 'JP' ]);
	let reads = 0, answer = () => Promise.reject(new Error('busy'));
	s.planOf = () => { reads++; return answer(); };
	const m = model(s);
	await settle();
	assert.deepStrictEqual([ m.primary, m.idOf('JP') ], [ 'Main', undefined ]);
	answer = () => Promise.resolve({ ids: new Map([ [ 'JP', '7' ] ]) });
	await m.load();
	await m.load();
	assert.deepStrictEqual([ m.primary, m.idOf('JP'), reads ], [ 'Main', '7', 2 ]);
	s.snap = { deploymentId: 'd2' };
	await m.load();
	assert.strictEqual(reads, 3);
}

async function bestDelay() {
	const s = session([ 'JP 1', 'JP 2', 'JP 3' ]), m = model(s);
	const color = async delays => {
		m.delays.clear();
		delays.forEach((ms, i) => { if (ms !== null) m.delays.set('JP ' + (i + 1), ms); });
		await m.load();
		return pins[0].color;
	};
	home(s, m, () => {}, () => {});
	await settle();
	const untested = await color([ null, null, null ]), good = await color([ 35, null, null ]), bad = await color([ -1, -1, -1 ]);
	assert.strictEqual(new Set([ untested, good, bad ]).size, 3);
	assert.strictEqual(await color([ -1, 35, 50 ]), good, 'a timeout hid the nodes that answered');
	assert.strictEqual(await color([ 35, -1, null ]), good);
	assert.strictEqual(await color([ null, -1, null ]), bad);
}

// A country the router knows beats the one in the name, live as offline.
async function knownCountry() {
	for (const running of [ true, false ]) {
		const s = session([ 'JP 1', 'US 1' ]), read = s.groups;
		s.running = () => running;
		s.places = [ [ 'JP 1', { country: 'US' } ] ];
		globe.regionOf('US 1');
		s.groups = () => read().then(v => Object.assign(v, { running, primary: 'Main', places: new Map(running ? [] : s.places) }));
		const m = model(s);
		home(s, m, () => {}, () => {});
		await m.load();
		assert.deepStrictEqual(pins.map(p => [ p.code, p.label ]), [ [ 'US', 'US 2' ] ]);
	}
}

// Nodes whose city is known get their own mark, the others their country's.
async function knownCity() {
	const s = session([ 'JP 1', 'JP 2', 'JP 3', 'JP 4' ]), tokyo = { country: 'JP', city: 'Tokyo', lat: 35.7, lon: 139.7 };
	s.places = [ [ 'JP 1', tokyo ], [ 'JP 2', tokyo ], [ 'JP 3', { country: 'JP', city: 'Osaka', lat: 34.7, lon: 135.5 } ] ];
	globe.regionOf('JP 1');
	const m = model(s);
	home(s, m, () => {}, () => {});
	await m.load();
	assert.deepStrictEqual(pins.map(p => [ p.code, p.label, p.lat, p.selected ]),
		[ [ 'JP', 'JP 东京 2', 35.7, true ], [ 'JP', 'JP 大阪 1', 34.7, false ], [ 'JP', 'JP 1', 0, false ] ]);
}

// A node that does not answer is tried on Xray. Only where it is the one in
// use does the session restart, once the tests are over.
async function onXray() {
	for (const [ running, name, answer, reconnects, text ] of [
		[ true, 'JP', 80, 1, '「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行' ],
		[ true, 'US', 80, 0, '「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行' ],
		[ false, 'JP', 80, 0, '「{0}」用 mihomo 连不上，已自动改由 Xray 内核运行' ],
		[ true, 'JP', 0, 0, undefined ]
	]) {
		const s = session([ 'JP', 'US' ]), read = s.groups, ids = new Map([ [ 'JP', '7' ], [ 'US', '8' ] ]), tried = [];
		let restarts = 0, plan = 'p1';
		notices = [];
		s.running = () => running;
		s.working = () => false;
		s.groups = () => read().then(v => Object.assign(v, { running, primary: 'Main', plan, ids }));
		s.planOf = () => Promise.resolve({ ids });
		s.tryXray = async (profile, id) => { tried.push([ profile, id ]); return answer; };
		s.reconnect = () => { restarts++; };
		const m = model(s);
		await settle();
		const test = m.measure(name);
		s.probes[name](-1);
		await test;
		assert.deepStrictEqual([ tried, restarts ], [ [ [ '1', ids.get(name) ] ], 0 ]);
		m.settle();
		m.settle();
		assert.strictEqual(restarts, reconnects, name + ' ' + running);
		assert.deepStrictEqual(notices, text ? [ [ text, name ] ] : []);
		// Offline the plan is new only in who runs the node.
		plan = 'p2';
		if (!running) await m.load();
		assert.strictEqual(m.delays.get(name), running ? -1 : answer);
	}
}

// The node in use is tested once after a connect, not on opening the page.
async function checkedExit() {
	const s = session([ 'JP' ]), asked = [];
	s.admin = true;
	s.planOf = () => Promise.resolve({ ids: new Map([ [ 'JP', '7' ] ]) });
	s.measure = async (view, name) => { asked.push(name); return 35; };
	const m = model(s);
	await settle();
	await m.load();
	assert.deepStrictEqual(asked, []);
	s.snap = { deploymentId: 'd2' };
	await m.load();
	await m.load();
	assert.deepStrictEqual(asked, [ 'JP' ]);
}

// A failure is told by its reason, else by its code.
function failures() {
	const known = new Function('baseclass', 'rpc', 'ui', 'window', 'E', 'document',
		file('luci-common.js').replace('return baseclass.extend(', 'return known; baseclass.extend('))(
		baseclass, { declare: () => () => {} }, {}, { localStorage: { getItem() {} } }, node, {});
	for (const [ raw, zh ] of [
		[ 'DeployFailed (port-in-use): listen', '监听端口已占用，请修改端口或退出其他代理。' ],
		[ 'DeployFailed (proxy[2]): bad', '内核校验失败，请检查节点、策略组和规则。' ],
		[ 'DeployFailed (new-one): x', known('DeployFailed: x') ],
		[ 'DeployFailed: 当前 mihomo 编译时未包含 gVisor（with_gvisor）', '当前 mihomo 编译时未包含 gVisor（with_gvisor）' ],
		[ 'DeployFailed: 远程规则集 "a" 未加载', '远程规则集 "a" 未加载' ],
		[ 'dial unix /x', '暂时无法连接后台服务，请确认 mimox 已启动。' ],
		[ 'Nonsense: x', undefined ]
	]) assert.strictEqual(known(raw), zh, raw);
	assert(known('DeployFailed: x'));
}

// Calls about an ID state the page's catalog; a restore elsewhere reloads it.
async function replacedCatalog() {
	const calls = [], answers = { inspect: { catalogEpoch: '4', status: 'Idle' } };
	let reloads = 0;
	const rpc = { declare: d => (...args) => {
		calls.push([ d.method, Object.fromEntries((d.params || []).map((p, i) => [ p, args[i] ])) ]);
		return Promise.resolve({ result: answers[d.method] || {} });
	} };
	const start = new Function('baseclass', 'rpc', 'ui', 'window', 'E', 'document',
		file('luci-common.js').replace('return baseclass.extend(', 'return session; baseclass.extend('))(
		baseclass, rpc, {}, { location: { reload() { reloads++; } }, localStorage: { getItem() {} } }, node, {});
	const s = start([ answers.inspect, [ { id: '1', name: 'Old' } ] ], null);
	await s.locate('1', '7');
	assert.deepStrictEqual(calls.pop(), [ 'locate', { profile: '1', node: '7', refresh: undefined, epoch: '4' } ]);
	await s.refresh();
	assert.strictEqual(reloads, 0);
	answers.inspect = { catalogEpoch: '5', status: 'Idle' };
	await s.refresh();
	assert.strictEqual(reloads, 1);
	await s.solo('1', '7').catch(() => {});
	assert.strictEqual(calls.find(c => c[0] === 'solo')[1].epoch, '4', 'an old ID was sent as one of the new catalog');
}

// The port form names only the values it shows: the others of the advanced
// settings may have changed since the page read them.
async function savedPorts() {
	const sent = [], made = [];
	const element = (tag, attrs, children) => Object.assign(node(), attrs, { tag, children, style: {}, classList: { toggle() {}, add() {}, remove() {} } });
	const E = (...args) => { const e = element(...args); made.push(e); return e; };
	const rpc = { declare: d => (...args) => {
		if (d.method === 'settings_set') sent.push(JSON.parse(args[0]));
		return Promise.resolve({ result: {} });
	} };
	const listeners = new Function('baseclass', 'rpc', 'ui', 'window', 'E', 'document', 'setTimeout',
		file('luci-common.js').replace('return baseclass.extend(', 'return listeners; baseclass.extend('))(
		baseclass, rpc, {}, { localStorage: { getItem() {} } }, E, { body: node(), addEventListener() {} }, () => {});
	listeners({ settings: { mixedPort: 7890, advanced: { port: 8080, 'tun.x': 1, 'routing-mark': 5 } }, listen() {}, working: () => false, active: () => null });
	const save = made.find(e => e.tag === 'button' && e.textContent === '保存');
	await save.click({ currentTarget: save, preventDefault() {} });
	assert.deepStrictEqual([ sent[0]['advanced.port'], sent[0]['advanced.socks-port'], 'advanced' in sent[0] ], [ 8080, null, false ]);
}

async function dnsSettings() {
	const calls = [], made = [];
	const E = (tag, attrs) => {
		const e = Object.assign(node(), attrs, { tag, style: {}, children: [] });
		made.push(e);
		return e;
	};
	const config = { enable: true, nameserver: [ 'system' ] };
	const doh = { enable: true, nameserver: [ 'https://example.org/dns-query' ] };
	const rpc = { declare: d => async (...args) => {
		calls.push([ d.method, args ]);
		return { result: d.method === 'dns_settings' ? { config, presets: [ { id: 'cnDoh', config: doh } ] } : {} };
	} };
	const workspace = new Function('baseclass', 'E', file('luci-workspace.js'))(baseclass, E);
	const common = new Function('baseclass', 'rpc', 'ui', 'window', 'E', 'document', 'workspace', file('luci-common.js'))(
		baseclass, rpc, {}, { localStorage: { getItem() {} } }, E, {}, workspace);
	common.dns({ settings: { dnsForce: true }, listen() {}, working: () => false, active: () => null, readSettings: async () => {} });
	await new Promise(resolve => setImmediate(resolve));
	const area = made.find(e => e.tag === 'textarea');
	assert.deepStrictEqual(JSON.parse(area.value), config);
	function click(label) {
		const b = made.find(e => e.tag === 'button' && e.textContent === label);
		return b.click({ currentTarget: b });
	}
	await click('国内防劫持 DoH');
	await click('保存 DNS');
	const yaml = 'enable: true\nnameserver: [system]';
	area.value = yaml;
	area.oninput();
	await click('保存 DNS');
	assert.deepStrictEqual(calls.filter(c => c[0] === 'settings_set').map(c => JSON.parse(c[1][0])),
		[ { dns: doh, dnsForce: true }, { dns: yaml, dnsForce: true } ]);
}

failures();
lateDelay().then(replacedCatalog).then(knownCountry).then(knownCity).then(updatedProfile).then(balanced).then(nestedBalance).then(boundGroup).then(groupChoice).then(runModes).then(planRetry).then(bestDelay).then(onXray).then(checkedExit).then(savedPorts).then(dnsSettings).then(() => console.log('panel ok'));
