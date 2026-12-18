'use strict';
'require view';
'require view.mimox.common as mx';
'require view.mimox.globe as globe';

// The full-screen panel: home with the globe and live speed, proxies,
// subscriptions and settings. It is a LuCI view, so it keeps LuCI's login,
// rpc and ACLs, and hides the theme's page around it (luci-panel.css).
//
// Every rpc call starts a shell and mimoxctl on the router. The panel polls
// status every 5 s on the home page and every 15 s elsewhere; while
// connected the home page also reads the speed every 3 s and the groups once
// a minute. Nothing runs while hidden.

var tr = mx.tr, text = mx.text;

mx.strings({
	'代理': 'Proxies',
	'设置': 'Settings',
	'返回 LuCI': 'Back to LuCI',
	'知道了': 'OK',
	'当前节点': 'Current node',
	'连接后显示': 'Shown after connecting',
	'未绑定首页主组': 'No home primary group is bound',
	'在「代理」页查看各个策略组': 'See every group on the Proxies page',
	'未识别地区': 'Unknown region',
	'实时速率': 'Live rate',
	'最近两分钟': 'Last two minutes',
	'上传': 'Upload',
	'下载': 'Download',
	'暂时读不到速率': 'The rate cannot be read right now',
	'重新登录 LuCI 后显示速率': 'Log in to LuCI again to see the rate',
	'搜索节点': 'Search nodes',
	'排序': 'Sort',
	'默认顺序': 'Default order',
	'按延迟': 'By delay',
	'按名称': 'By name',
	'手选': 'Select',
	'故障转移': 'Fallback',
	'负载均衡': 'Load balance',
	'链式': 'Relay',
	'内置': 'Built-in',
	'节点': 'Node',
	'连接后由内核自动选择': 'Chosen by the core once connected',
	'负载均衡 · 多个出口': 'Load balance · several exits',
	'直连 · 不经过节点': 'Direct · no node in use',
	'暂时读不到主组，稍后重试': 'The primary group cannot be read right now; trying again later',
	'主组「{0}」已失效': 'The primary group “{0}” is no longer valid',
	'当前：{0}': 'Current: {0}',
	'停止测速': 'Stop testing',
	'每次最多测 {0} 个，先测没测过的': 'Tests up to {0} at a time, untested ones first',
	'再显示 {0} 个': 'Show {0} more',
	'没有匹配的节点': 'No matching nodes',
	'{0} 个节点': '{0} node(s)',
	'更新于 {0}': 'Updated {0}',
	'已用 {0} / {1}': 'Used {0} / {1}',
	'{0} 到期': 'Expires {0}',
	'上次更新失败：{0}': 'Last update failed: {0}'
});
// End of the language table.

var builtin = [ 'DIRECT', 'REJECT', 'REJECT-DROP', 'PASS', 'COMPATIBLE' ];
var groupTypes = { Selector: '手选', URLTest: '自动', Fallback: '故障转移', LoadBalance: '负载均衡', Relay: '链式' };
var delayColors = { good: '#22C55E', fair: '#F59E0B', bad: '#F43F5E' };
// Tiles drawn at once, and delay tests per press: each test is a call.
var PAGE = 120, TESTS = 50;

function icon(path) {
	return E('span', { 'class': 'mxp-icon', 'aria-hidden': 'true' },
		'<svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="' + path + '"/></svg>');
}
var icons = {
	home: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18',
	proxies: 'M12 8a3 3 0 1 0 0-6 3 3 0 0 0 0 6M5 22a3 3 0 1 0 0-6 3 3 0 0 0 0 6M19 22a3 3 0 1 0 0-6 3 3 0 0 0 0 6M12 8v4M12 12l-5.5 4.5M12 12l5.5 4.5',
	profiles: 'M12 3 3 8l9 5 9-5-9-5M3 12.5l9 5 9-5M3 17l9 5 9-5',
	settings: 'M4 7h9M17 7h3M15 5v4M4 12h3M11 12h9M9 10v4M4 17h7M15 17h5M13 15v4',
	back: 'M15 5l-7 7 7 7'
};

function bytes(n) {
	var units = [ 'B', 'KB', 'MB', 'GB', 'TB' ], i = 0;
	n = Number(n) || 0;
	while (n >= 1024 && i < 4) { n /= 1024; i++; }
	return n.toFixed(n >= 100 || !i ? 0 : 1) + ' ' + units[i];
}

function day(ms) {
	return new Date(Number(ms)).toLocaleDateString(mx.english() ? 'en' : 'zh-CN');
}

// ticker runs job again and again while on, one at a time: period() ms from
// start to start, doubled for each failure in a row up to a minute. job
// resolves to false when it failed.
function ticker(period, job) {
	var timer = null, on = false, running = false, began = -Infinity, failures = 0;
	function plan() {
		clearTimeout(timer);
		if (!on || running) return;
		var wait = failures ? Math.min(60000, period() * Math.pow(2, failures)) : period();
		timer = setTimeout(run, Math.max(0, began + wait - Date.now()));
	}
	function run() {
		running = true;
		began = Date.now();
		job().catch(function() { return false; }).then(function(ok) {
			failures = ok === false ? failures + 1 : 0;
			running = false;
			plan();
		});
	}
	return function(value) { on = value; plan(); };
}

// model is what home and proxies show of the chosen profile: its groups,
// the delays measured here, and the exit its primary group leads to.
function model(s) {
	var m = { view: null, error: null, delays: new Map(), primary: '' }, revision = 0, loaded = 0, deployment, plan, measured = 0, auto = {}, places = new Map(), listeners = [];
	function tell(what) { listeners.forEach(function(fn) { fn(what); }); }
	m.listen = function(fn) { listeners.push(fn); };
	m.group = function(name) {
		return m.view && m.view.groups ? m.view.groups.filter(function(g) { return g.name === name; })[0] : undefined;
	};
	function forget() {
		measured++;
		m.delays.clear();
	}
	m.load = function() {
		var mine = ++revision, now = s.active(), key = s.chosen + '/' + (s.running() ? now.deploymentId : '');
		loaded = Date.now();
		if (key !== deployment) {
			// Another profile or deployment: its nodes were not measured.
			deployment = key;
			plan = undefined;
			forget();
			m.view = m.error = null;
			tell('view');
		}
		return Promise.all([ s.groups(), s.readSettings() ]).then(function(read) {
			var view = read[0];
			if (mine !== revision) return;
			// An updated profile that does not run: a name can be another server.
			if (plan && view.plan !== plan) forget();
			plan = view.plan;
			m.view = view;
			m.error = null;
			return Promise.all([ findPrimary(view), view.running ? compiled(view) : view ]).then(function(read) {
				if (mine !== revision) return;
				var name = read[0];
				places = (read[1] || {}).places || new Map();
				m.primary = name || '';
				m.unread = name === null;
				tell('view');
			});
		}).catch(function(e) {
			if (mine !== revision) return;
			m.view = null;
			m.error = e;
			tell('view');
		});
	};
	// freshen reads live groups again once they are old: the core moves the
	// automatic ones by itself. A compiled preview only changes with its profile.
	m.freshen = function() {
		return s.running() && Date.now() - loaded > 30000 ? m.load() : Promise.resolve();
	};

	// The primary group as in the app: GLOBAL in global mode, the bound one,
	// else the target of the first MATCH rule; null when that cannot be read.
	function findPrimary(view) {
		var bound = (s.profiles.filter(function(p) { return p.id === view.profile; })[0] || {}).primaryGroup;
		m.lost = '';
		if (!view.groups) return Promise.resolve('');
		if (s.settings && s.settings.mode === 'global') return Promise.resolve('GLOBAL');
		if (bound) {
			// An update can remove or retype the bound group; only a Selector counts.
			if (view.groups.some(function(g) { return g.name === bound && g.type === 'Selector'; })) return Promise.resolve(bound);
			m.lost = bound;
			return Promise.resolve('');
		}
		if (!view.running) return Promise.resolve(view.primary || '');
		return s.settings ? compiled(view).then(function(p) { return p && p.primary; }) : Promise.resolve('');
	}
	// compiled reads the compiled preview of the running profile once per
	// deployment; null is a failed read, which the next load tries again.
	function compiled(view) {
		var of = deployment;
		if (!s.settings) return Promise.resolve(null);
		if (!(of in auto))
			auto[of] = s.planOf(view.profile).catch(function() {
				delete auto[of];
				return null;
			});
		return auto[of];
	}
	// regionOf: where the user put the node or its exit was seen, else what
	// its name says.
	m.regionOf = function(name) { return globe.regions[(places.get(name) || {}).country] || globe.regionOf(name); };
	// cityOf: { city, lat, lon } set by the user or seen for the exit IP.
	m.cityOf = function(name) {
		var p = places.get(name);
		return p && p.city && globe.regions[p.country] ? p : undefined;
	};

	// chain follows the current choices from the primary group to the exit.
	m.chain = function() {
		var out = [], g = m.group(m.primary);
		while (g && g.type !== 'LoadBalance') {
			var next = g.fixed || g.current;
			if (!next || out.indexOf(next) >= 0) break;
			out.push(next);
			g = m.group(next);
		}
		return out;
	};
	// In direct mode the groups keep their choices but carry no traffic.
	m.direct = function() { return !!s.settings && s.settings.mode === 'direct'; };
	// exit is the node in use. There is none in direct mode, nor while the
	// chain ends at a group: load balancing uses several, an automatic group
	// chooses once connected.
	m.exit = function() {
		var last = m.chain().pop();
		return last && !m.direct() && !m.group(last) ? last : undefined;
	};
	// leaves are the nodes the primary group can reach.
	m.leaves = function() {
		var out = [], seen = new Set(), known = new Map();
		((m.view && m.view.groups) || []).forEach(function(g) { known.set(g.name, g); });
		(function walk(name) {
			if (seen.has(name)) return;
			seen.add(name);
			var g = known.get(name);
			if (g) (g.options || []).forEach(walk);
			else if (builtin.indexOf(name) < 0) out.push(name);
		})(m.primary);
		return m.primary && known.has(m.primary) ? out : [];
	};
	// A delay that arrives after the delays were forgotten is dropped.
	m.measure = function(name) {
		var of = measured;
		return s.measure(m.view, name).then(function(ms) {
			if (of !== measured) return ms;
			m.delays.set(name, ms);
			tell('delay');
			return ms;
		});
	};
	s.listen(function(what) { if (what === 'groups') m.load(); });
	m.load();
	return m;
}

// --- Home ---
function home(s, m, pick, openProfiles) {
	var controls = mx.controls(s, openProfiles);
	var canvas = E('canvas', { 'aria-hidden': 'true' }), chips = E('div', { 'class': 'mxp-chips' });
	var node = E('strong', {}), path = E('small', {});
	var planet = globe.create(canvas, pick);

	function update() {
		var chain = m.chain(), exit = m.exit(), on = s.running(), regions = new Map(), spots = new Map(), unknown = 0;
		// Nodes of one city share a mark; those without one stand for the
		// country, at its centre.
		function spotOf(name, r) { return r.code + '/' + (m.cityOf(name) || { city: '' }).city; }
		m.leaves().forEach(function(name) {
			var r = m.regionOf(name), ms = m.delays.get(name);
			if (!r) { unknown++; return; }
			regions.set(r.code, { region: r, count: (regions.get(r.code) || { count: 0 }).count + 1 });
			var key = spotOf(name, r), p = spots.get(key) || { region: r, at: m.cityOf(name) || r, count: 0, best: undefined };
			p.count++;
			// -1, a timeout, counts only while no node there answered.
			if (p.best === undefined || ms >= 0 && (p.best < 0 || ms < p.best)) p.best = ms;
			spots.set(key, p);
		});
		var here = exit && m.regionOf(exit);
		function most(map) { return Array.from(map.values()).sort(function(a, b) { return b.count - a.count; }); }
		function title(r) { return mx.english() ? r.en : r.zh; }
		var list = most(regions), used = here && spots.get(spotOf(exit, here));
		planet.set({ on: on, pins: most(spots).map(function(p) {
			return { code: p.region.code, lat: p.at.lat, lon: p.at.lon, selected: p === used,
				label: title(p.region) + (p.at.city ? ' ' + p.at.city : '') + ' ' + p.count,
				color: p.best === undefined ? '#B8C0E0' : delayColors[mx.delayClass(p.best)] };
		}) });
		chips.replaceChildren.apply(chips, list.map(function(p) {
			return E('button', { 'type': 'button', 'aria-pressed': p.region === here, 'click': function() { pick(p.region.code); } },
				[ title(p.region) + ' ' + p.count ]);
		}).concat(unknown ? [ E('button', { 'type': 'button', 'click': function() { pick('?'); } }, [ tr('未识别地区') + ' ' + unknown ]) ] : []));

		var unbound = m.view && m.view.groups && m.view.groups.length && !m.group(m.primary);
		var end = m.group(chain[chain.length - 1] || m.primary);
		node.textContent = m.direct() ? tr('直连 · 不经过节点') : exit || (end ? tr(end.type === 'LoadBalance' ? '负载均衡 · 多个出口' : '连接后由内核自动选择')
			: unbound && m.unread ? tr('暂时读不到主组，稍后重试') : unbound && m.lost ? tr('主组「{0}」已失效', [ m.lost ]) : tr(unbound ? '未绑定首页主组' : '连接后显示'));
		path.textContent = m.direct() ? '' : end || exit ? [ m.primary ].concat(exit ? chain.slice(0, -1) : chain).join(' → ') : unbound ? tr('在「代理」页查看各个策略组') : '';
	}
	m.listen(update);

	var speed = rate();
	var page = mx.live(E('div', { 'class': 'mxp-home' }, [
		E('div', { 'class': 'mxp-earth' }, [ canvas, E('div', { 'class': 'mxp-exit' }, [ text('span', '', '当前节点'), node, path ]), chips ]),
		E('div', {}, [ controls.card, speed.card ])
	]), update);

	return { node: page, active: planet.active, sample: function() {
		return s.traffic().then(function(t) {
			speed.add(t);
			if (t.up + t.down > 0) planet.pulse();
		}, function(e) {
			speed.fail(e);
			return false;
		});
	}, denied: speed.denied, reset: speed.reset };
}

// rate shows the speed now and a curve of the last 40 samples.
function rate() {
	var SIZE = 40, samples = [], refused = false;
	var up = E('strong', {}), down = E('strong', {}), note = E('small', {}), canvas = E('canvas', { 'aria-hidden': 'true' });
	function draw() {
		var now = samples[samples.length - 1];
		up.textContent = now ? bytes(now.up) + '/s' : '—';
		down.textContent = now ? bytes(now.down) + '/s' : '—';
		var box = canvas.getBoundingClientRect(), ratio = Math.min(2, window.devicePixelRatio || 1), c = canvas.getContext('2d');
		if (!box.width) return;
		canvas.width = Math.round(box.width * ratio);
		canvas.height = Math.round(box.height * ratio);
		c.scale(ratio, ratio);
		if (samples.length < 2) return;
		var peak = 1.15 * Math.max.apply(null, [ 1024 ].concat(samples.map(function(t) { return Math.max(t.up, t.down); })));
		[ [ 'up', '124,92,255' ], [ 'down', '34,211,238' ] ].forEach(function(line) {
			var points = samples.map(function(t, i) {
				return [ box.width * (i + SIZE - samples.length) / (SIZE - 1), (box.height - 2) * (1 - t[line[0]] / peak) + 1 ];
			});
			c.beginPath();
			points.forEach(function(p, i) {
				if (!i) return c.moveTo(p[0], p[1]);
				var q = points[i - 1], mid = (p[0] + q[0]) / 2;
				c.bezierCurveTo(mid, q[1], mid, p[1], p[0], p[1]);
			});
			c.strokeStyle = 'rgb(' + line[1] + ')';
			c.lineWidth = 2;
			c.stroke();
			c.lineTo(box.width, box.height);
			c.lineTo(points[0][0], box.height);
			c.fillStyle = 'rgba(' + line[1] + ',.12)';
			c.fill();
		});
	}
	function say(zh) { mx.live(note, function(n) { n.textContent = tr(zh); }); }
	say('最近两分钟');
	new ResizeObserver(draw).observe(canvas);
	return {
		card: E('div', { 'class': 'mx-card mxp-rate' }, [
			E('div', { 'class': 'mx-head' }, [ text('h3', '', '实时速率'), note ]),
			E('div', { 'class': 'mxp-rates' }, [ E('span', { 'class': 'mxp-up' }, [ text('small', '', '上传'), up ]),
				E('span', { 'class': 'mxp-down' }, [ text('small', '', '下载'), down ]) ]), canvas ]),
		add: function(t) {
			samples.push({ up: Number(t.up) || 0, down: Number(t.down) || 0 });
			if (samples.length > SIZE) samples.shift();
			say('最近两分钟');
			draw();
		},
		// A LuCI login keeps the permissions of its time, so one from before
		// an upgrade may not know this method: stop asking.
		fail: function(e) {
			refused = /access denied|permission denied/i.test(e.message);
			say(refused ? '重新登录 LuCI 后显示速率' : '暂时读不到速率');
		},
		denied: function() { return refused; },
		reset: function() { samples = []; draw(); }
	};
}

// --- Proxies ---
function proxies(s, m) {
	var open = new Set(), shown = {}, seeded, region = null, query = '', pills = new Map(), testing = null, visible = false, dirty = true;
	var list = E('div', {}), filter = E('button', { 'type': 'button', 'class': 'btn mxp-filter', 'click': function() { page.filter(null); } });
	var search = mx.input('text', '搜索节点'), timer;
	search.oninput = function() {
		clearTimeout(timer);
		timer = setTimeout(function() {
			query = search.value.trim().toLowerCase();
			shown = {};
			update();
		}, 150);
	};
	var sort = E('select', { 'class': 'cbi-input-select', 'change': update }, [ 'default', 'delay', 'name' ].map(function(id, i) {
		var option = text('option', '', [ '默认顺序', '按延迟', '按名称' ][i]);
		option.value = id;
		return option;
	}));
	mx.live(sort, function(n) { n.setAttribute('aria-label', tr('排序')); });

	function isNode(name) { return !m.group(name) && builtin.indexOf(name) < 0; }
	function testable(name) {
		return s.admin && s.usable(m.view) && isNode(name) && (m.view.running || m.view.nodes.has(name));
	}
	// members of g that match the search and the region, in the chosen order.
	function members(g) {
		var names = (g.options || []).filter(function(name) {
			if (query && name.toLowerCase().indexOf(query) < 0) return false;
			return !region || isNode(name) && (m.regionOf(name) || { code: '?' }).code === region;
		});
		// Untested after measured, timed out last.
		function cost(name) {
			var ms = m.delays.get(name);
			return ms === undefined ? 1e6 : ms < 0 ? 1e7 : ms;
		}
		if (sort.value === 'delay')
			return names.map(function(n, i) { return [ cost(n), i, n ]; })
				.sort(function(a, b) { return a[0] - b[0] || a[1] - b[1]; }).map(function(e) { return e[2]; });
		return sort.value === 'name' ? names.sort(function(a, b) { return a.localeCompare(b); }) : names;
	}

	function paintPill(pill, name) {
		var ms = m.delays.get(name);
		pill.textContent = ms === undefined ? tr('测速') : ms < 0 ? tr('超时') : ms + ' ms';
		if (ms === undefined) pill.removeAttribute('data-delay');
		else pill.setAttribute('data-delay', mx.delayClass(ms));
	}
	function tile(g, name, current, pickable) {
		var chosen = name === current && g.type !== 'LoadBalance', pill = '';
		if (testable(name)) {
			pill = mx.live(mx.button('测速', function() { return m.measure(name); }, 'mxp-pill'), function(n) { paintPill(n, name); });
			pills.set(name, (pills.get(name) || []).concat(pill));
		}
		var label = [ E('span', { 'class': 'mxp-name' }, [ name ]),
			text('small', '', m.group(name) ? '策略组' : isNode(name) ? '节点' : '内置') ];
		var body = pickable ? E('button', { 'type': 'button', 'title': name, 'data-key': g.name + '/' + name, 'aria-pressed': chosen, 'click': function(ev) {
			if (chosen) return;
			var target = ev.currentTarget;
			target.disabled = true;
			s.select(m.view, g.name, name).catch(mx.report).finally(function() { target.disabled = false; });
		} }, label) : E('div', { 'title': name }, label);
		return E('div', { 'class': 'mxp-tile' + (chosen ? ' on' : '') }, [ body, pill ]);
	}

	// test measures up to TESTS of the names, two at a time. Pressing again,
	// leaving the page or hiding the tab stops it.
	function test(names) {
		var queue = names.filter(testable), run = testing = {};
		queue = queue.filter(function(n) { return !m.delays.has(n); }).concat(queue.filter(function(n) { return m.delays.has(n); })).slice(0, TESTS);
		update();
		function next() {
			if (testing !== run || !queue.length) return Promise.resolve();
			return m.measure(queue.shift()).then(next);
		}
		Promise.all([ next(), next() ]).catch(mx.report).then(function() {
			if (testing === run) stop();
		});
	}
	function stop() {
		if (!testing) return;
		testing = null;
		update();
	}

	function group(g) {
		var current = g.fixed || g.current, names = members(g), searching = query || region;
		if (searching && !names.length) return '';
		var wide = searching || open.has(g.name), kind = groupTypes[g.type];
		var head = E('button', { 'type': 'button', 'class': 'mxp-fold', 'data-key': g.name, 'aria-expanded': wide, 'click': function() {
			if (!open.delete(g.name)) open.add(g.name);
			update();
		} }, [ E('span', {}, [ E('strong', {}, [ g.name, kind ? text('span', 'mx-chip', kind) : E('span', { 'class': 'mx-chip' }, [ g.type ]) ]),
			E('small', {}, [ tr('当前：{0}', [ current || tr('连接后由内核自动选择') ]) ]) ]), E('small', {}, [ String((g.options || []).length) ]) ]);
		var body = '';
		if (wide) {
			var limit = shown[g.name] || PAGE, rest = names.length - limit, visibleNames = names.slice(0, limit);
			var pickable = s.operate && g.type === 'Selector' && s.usable(m.view);
			var tests = visibleNames.some(testable) ? mx.button(testing ? '停止测速' : '测速', function() {
				if (testing) stop(); else test(visibleNames);
			}) : '';
			if (tests) {
				tests.setAttribute('data-key', g.name + '/');
				tests.title = tr('每次最多测 {0} 个，先测没测过的', [ TESTS ]);
			}
			body = E('div', { 'class': 'mxp-body' }, [ tests, E('div', { 'class': 'mxp-grid' }, visibleNames.map(function(n) { return tile(g, n, current, pickable); })),
				rest > 0 ? E('button', { 'type': 'button', 'class': 'btn', 'click': function() {
					shown[g.name] = limit + PAGE;
					update();
				} }, [ tr('再显示 {0} 个', [ Math.min(rest, PAGE) ]) ]) : '' ]);
		}
		return E('div', { 'class': 'mx-card mxp-group' }, [ head, body ]);
	}

	function update() {
		dirty = !visible;
		if (dirty) return;
		pills = new Map();
		var view = m.view, content;
		// Another profile or deployment is loading: its nodes are not these.
		if (!m.view) testing = null;
		filter.textContent = region ? regionName(region) + ' ✕' : '';
		mx.show(filter, region);
		if (m.error) content = [ mx.errorBody(m.error) ];
		else if (!view) content = [ text('p', 'mx-hint', '正在读取…') ];
		else if (view.note || !view.groups.length) content = [ text('p', 'mx-hint', view.note || '没有策略组') ];
		else {
			// The primary group opens once per deployment; then the user's choice stands.
			var key = view.profile + view.running;
			if (seeded !== key) {
				seeded = key;
				open = new Set([ m.group(m.primary) ? m.primary : view.groups[0].name ]);
			}
			content = view.groups.map(group).filter(Boolean);
			if (!content.length) content = [ text('p', 'mx-hint', '没有匹配的节点') ];
		}
		// Keyboard focus stays on the control it was on.
		var key = list.contains(document.activeElement) && document.activeElement.getAttribute('data-key');
		list.replaceChildren.apply(list, content);
		if (key) list.querySelectorAll('[data-key]').forEach(function(n) {
			if (n.getAttribute('data-key') === key) n.focus({ preventScroll: true });
		});
	}
	function regionName(code) {
		if (code === '?') return tr('未识别地区');
		var r = globe.regions[code];
		return mx.english() ? r.en : r.zh;
	}
	m.listen(function(what) {
		if (what === 'view') return update();
		pills.forEach(function(nodes, name) { nodes.forEach(function(n) { paintPill(n, name); }); });
	});

	var page = {
		node: mx.live(E('div', {}, [ E('div', { 'class': 'mxp-bar' }, [ search, sort, filter, mx.button('刷新', m.load) ]), list ]), update),
		filter: function(code) {
			region = code;
			shown = {};
			update();
		},
		active: function(value) {
			visible = value;
			if (!value) stop();
			else if (dirty) update();
		}
	};
	return page;
}

// describe adds the app's subscription facts to a profile's row.
function describe(p) {
	var used = (Number(p.infoUpload) || 0) + (Number(p.infoDownload) || 0), total = Number(p.infoTotal) || 0;
	var facts = mx.live(E('small', { 'class': 'mxp-facts' }), function(n) {
		n.textContent = [ p.nodeCount ? tr('{0} 个节点', [ p.nodeCount ]) : '',
			Number(p.lastUpdatedAt) ? tr('更新于 {0}', [ day(p.lastUpdatedAt) ]) : '',
			total ? tr('已用 {0} / {1}', [ bytes(used), bytes(total) ]) : '',
			Number(p.infoExpire) ? tr('{0} 到期', [ day(p.infoExpire * 1000) ]) : '',
			p.lastError ? tr('上次更新失败：{0}', [ p.lastError ]) : '' ].filter(Boolean).join(' · ');
	});
	var bar = E('span', { 'class': 'mxp-quota' }, [ E('i', { 'style': 'width:' + Math.min(100, total ? used / total * 100 : 0) + '%' }) ]);
	return [ facts, total ? bar : '' ];
}

return view.extend({
	load: function() { return mx.load([ 'mimox.css', 'panel.css' ]); },

	render: function(s) {
		var place = E('div', {}), m = model(s);
		var toasts = E('div', { 'class': 'mxp-toasts', 'role': 'alert' });
		mx.onError(function(body) {
			var toast = E('div', {}, [ body, mx.button('知道了', function() { toast.remove(); }) ]);
			toasts.prepend(toast);
			while (toasts.children.length > 3) toasts.lastChild.remove();
		});

		var nodes = proxies(s, m);
		var main = home(s, m, function(region) {
			nodes.filter(region);
			window.location.hash = 'proxies';
		}, function() { window.location.hash = 'profiles'; });
		var settings = E('div', { 'class': 'mxp-settings' }, [ mx.language(),
			s.settings && s.admin ? mx.listeners(s) : '', s.backup ? mx.backup() : '', s.remote ? mx.remote(s.remote, s.pair) : '' ]);
		var pages = [ [ 'home', '首页', main ], [ 'proxies', '代理', nodes ],
			[ 'profiles', '订阅', { node: mx.profiles(s, describe) } ], [ 'settings', '设置', { node: settings } ] ];
		var links = pages.map(function(p) {
			return E('a', { 'href': '#' + p[0] }, [ icon(icons[p[0]]), text('span', '', p[1]) ]);
		});

		var page = E('div', { 'class': 'mimox mxp' }, [
			E('nav', {}, [ E('div', { 'class': 'mxp-brand' }, [ E('div', { 'class': 'mx-logo' }, [ 'M' ]), E('strong', {}, [ 'MimoX' ]) ]) ]
				.concat(links, [ E('a', { 'class': 'mxp-back', 'href': L.url('admin/services/mimox') }, [ icon(icons.back), text('span', '', '返回 LuCI') ]) ])),
			E('main', {}, pages.map(function(p) { return E('section', {}, [ text('h2', '', p[1]), p[2].node ]); })), toasts ]);

		var current = '';
		var status = ticker(function() { return current === 'home' ? 5000 : 15000; }, s.refresh);
		var speed = ticker(function() { return 3000; }, main.sample), groups = ticker(function() { return 60000; }, m.freshen);
		// sync starts and stops everything that depends on what is on screen.
		function sync() {
			var visible = !document.hidden;
			status(visible);
			var watching = visible && current === 'home' && !!s.active() && !s.offline;
			speed(watching && !main.denied());
			groups(watching);
			pages.forEach(function(p) { if (p[2].active) p[2].active(visible && p[0] === current); });
		}
		function route() {
			var name = window.location.hash.slice(1);
			current = pages.some(function(p) { return p[0] === name; }) ? name : 'home';
			pages.forEach(function(p, i) {
				page.querySelectorAll('section')[i].hidden = p[0] !== current;
				links[i].setAttribute('aria-current', p[0] === current ? 'page' : 'false');
			});
			if (current === 'proxies') m.freshen();
			sync();
		}
		var deployment = s.active() && s.active().deploymentId;
		s.listen(function(what) {
			if (what !== 'state') return;
			var now = s.active() && s.active().deploymentId;
			if (now !== deployment) main.reset();
			deployment = now;
			sync();
		});
		window.addEventListener('hashchange', route);
		document.addEventListener('visibilitychange', sync);

		mx.dress(page, place);
		document.body.classList.add('mxp-open');
		document.body.appendChild(page);
		document.title = 'MimoX';
		route();
		return place;
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
