'use strict';
'require view';
'require poll';
'require view.mimox.common as mx';

// The simple page: the plain entry and the fallback of the full-screen
// panel (luci-panel.js).

function renderGroup(s, view, g) {
	var manual = g.type === 'Selector', current = g.fixed || g.current, use = '', delay = '', tested = null;
	var options = E('select', { 'class': 'cbi-input-select', 'aria-label': g.name }, (g.options || []).map(function(name) {
		return E('option', { value: name }, [ name ]);
	}));
	options.value = current;
	var pin = view.running && [ 'URLTest', 'Fallback' ].includes(g.type);
	if (s.operate && (manual || pin) && s.usable(view))
		use = mx.button(pin ? '固定节点' : '选用', function() { return s.select(view, g.name, options.value); }, 'cbi-button-action');
	if (s.admin && s.usable(view))
		delay = mx.live(mx.button('测速', function() {
			var member = options.value;
			return s.measure(view, member).then(function(ms) {
				if (options.value !== member) return;
				tested = ms;
				delay.mxLive(delay);
				return ms < 0 ? onXray(member) : undefined;
			});
		}), function(n) {
			n.textContent = tested === null ? mx.tr('测速') : tested < 0 ? mx.tr('超时') : tested + ' ms';
			if (tested === null) n.removeAttribute('data-delay');
			else n.setAttribute('data-delay', mx.delayClass(tested));
		});
	// As in the app, a node mihomo cannot reach is tried on Xray.
	function onXray(member) {
		return (view.running ? s.planOf(view.profile) : Promise.resolve(view)).then(function(plan) {
			return plan.ids.has(member) ? s.tryXray(view.profile, plan.ids.get(member)) : 0;
		}).then(function(ms) {
			if (ms) mx.notice('「{0}」用 mihomo 连不上，下次连接时改由 Xray 内核运行', [ member ]);
		});
	}
	options.onchange = function() {
		if (use) mx.show(use, options.value !== current || pin && !g.fixed);
		if (!delay) return;
		tested = null;
		delay.mxLive(delay);
		mx.show(delay, view.running || view.nodes.has(options.value));
	};
	options.onchange();
	return E('div', { 'class': 'mx-item' }, [
		E('strong', {}, [ g.name, manual ? '' : mx.text('span', 'mx-chip', '自动') ]), options, use, delay, mx.features().groupActions(s, view, g) ]);
}

function renderGroups(s) {
	var list = E('div', {}), revision = 0;
	function update() {
		var mine = ++revision;
		function fill(children) {
			if (mine === revision) list.replaceChildren.apply(list, children);
		}
		function note(zh) { fill([ mx.text('p', 'mx-hint', zh) ]); }
		note('正在读取…');
		return s.groups().then(function(view) {
			if (view.note) note(view.note);
			else if (!view.groups.length) note('没有策略组');
			else fill(view.groups.map(function(g) { return renderGroup(s, view, g); }));
		}).catch(function(e) { fill([ mx.errorBody(e) ]); });
	}
	s.listen(function(what) { if (what === 'groups') update(); });
	update();
	return E('div', { 'class': 'mx-card' }, [
		E('div', { 'class': 'mx-head' }, [ mx.text('h3', '', '策略组'), mx.button('刷新', update) ]), list ]);
}

return view.extend({
	load: function() { return mx.load([ 'mimox.css' ]); },

	render: function(s) {
		// One task per tab. Hidden panels stay in the page with what was typed.
		var home = E('div', {}, [ mx.controls(s, function() { open('订阅'); }).card, renderGroups(s) ]);
		var panels = [ [ '首页', home ], [ '订阅', mx.profiles(s) ] ];
		if (s.admin) {
			panels.push([ '规则', mx.policy(s) ]);
			if (s.settings) panels.push([ 'DNS', mx.dns(s) ], [ '网络设置', mx.network(s) ], [ '代理端口', mx.listeners(s) ], [ '高级设置', mx.features().advanced(s) ]);
			panels.push([ '运行诊断', mx.tools(s) ]);
		}
		if (s.backup) panels.push([ '备份', mx.backup() ]);
		if (s.remote) panels.push([ '远程控制', mx.remote(s.remote, s.pair) ]);
		if (s.device) panels.push([ '路由器', mx.deviceSettings() ]);
		panels.push([ '外观', mx.appearance() ]);
		if (s.admin) panels.push([ '关于', mx.aboutPanel(s) ]);
		panels.push([ '语言 / Language', mx.language() ]);
		var tabs = panels.map(function(p) {
			var tab = mx.text('button', '', p[0]);
			tab.type = 'button';
			tab.onclick = function() { open(p[0]); };
			return tab;
		});
		function open(title) {
			panels.forEach(function(p, i) {
				mx.show(p[1], p[0] === title);
				tabs[i].setAttribute('aria-current', p[0] === title ? 'page' : 'false');
			});
		}
		open('首页');

		var full = mx.text('a', 'btn cbi-button-action mx-full', '打开全屏面板');
		full.href = L.url('admin/services/mimox/panel');
		var page = E('div', { 'class': 'cbi-map mimox' }, [ E('nav', { 'class': 'mx-tabs' }, tabs.concat(full)) ]
			.concat(panels.map(function(p) { return p[1]; })));
		mx.dress(page, page);
		poll.add(s.sync, 5);
		return page;
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
