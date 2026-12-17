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
var callImport = method('import', [ 'url' ]);
var callRefresh = method('refresh', [ 'profile' ]);
var callSelect = method('select', [ 'profile', 'group', 'member' ]);
var callGroups = method('groups', [ 'profile' ]);
var callDelay = method('delay', [ 'profile', 'member' ]);
var callProxies = method('proxies');
var callDetail = method('detail', [ 'profile' ]);
var callArchive = method('archive', [ 'node' ]);
var callSettings = method('settings');
var callSettingsSet = method('settings_set', [ 'patch' ]);
var callPrepare = method('backup_prepare');
var callExport = method('backup_export', [ 'passphrase' ]);
var callRestore = method('backup_import', [ 'passphrase' ]);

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

// 24px line icons, one SVG path each.
var icons = {
	proxies: 'M4 7h13l-3-3M20 17H7l3 3',
	listeners: 'M12 3v6M8 9h8v4a4 4 0 0 1-8 0zM12 17v4',
	backups: 'M4 5h16v4H4zM5 9v10h14V9M10 13h4',
	remote: 'M8 3h8v18H8zM11 18h2'
};

function card(icon, title, children) {
	var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
	var path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
	svg.setAttribute('viewBox', '0 0 24 24');
	path.setAttribute('d', icons[icon]);
	svg.appendChild(path);
	return E('div', { 'class': 'mx-card' }, [ E('h3', [ E('span', { 'class': 'mx-icon' }, svg), title ]) ].concat(children || []));
}

function tile(label, value) {
	return E('div', { 'class': 'mx-tile' }, [ E('div', { 'class': 'mx-tile-label' }, label), E('div', { 'class': 'mx-tile-value' }, value) ]);
}

// Delay colours of the app (Mimo.delay in lib/ui/theme.dart).
function delayClass(ms) {
	return ms < 0 ? 'bad' : ms < 150 ? 'good' : ms <= 400 ? 'fair' : 'bad';
}

function report(e) {
	ui.addNotification(null, E('p', e.message), 'error');
}

function button(label, action) {
	return E('button', { 'class': 'btn', 'type': 'button', 'click': function(ev) {
		var target = ev.currentTarget;
		target.disabled = true;
		return Promise.resolve().then(function() { return action(target); }).catch(report)
			.finally(function() { target.disabled = false; });
	} }, label);
}

var callInspect = method('inspect');
var callProfiles = method('profiles');
var callStart = method('start', [ 'profile', 'gateway' ]);
var callSwitch = method('switch', [ 'profile' ]);
var callStop = method('stop');
var callGateway = method('gateway', [ 'enabled' ]);
var callRepair = method('gateway_repair', [ 'action' ]);
// Remote control: granted only by the separate luci-app-mimox-remote ACL.
var callRemoteStatus = method('remote_status');
var callRemoteTokens = method('remote_tokens');
var callRemotePair = method('remote_pair', [ 'role', 'name', 'addr' ]);
var callRemoteRevoke = method('remote_revoke', [ 'id' ]);

function resourceText(r) {
	if (!r)
		return '-';
	var text = r.observed + ' / ' + r.owner + (r.target ? ' → ' + r.target : '');
	return r.reason ? text + ' (' + r.reason.code + ': ' + r.reason.message + ')' : text;
}

function result(reply) {
	if (reply && reply.error)
		throw new Error(reply.error);
	return reply ? reply.result : null;
}

var access = rpc.declare({ object: 'session', method: 'access',
	params: [ 'scope', 'object', 'function' ], expect: { access: false } });

function can(method) {
	return access('ubus', 'mimox', method).catch(function() { return false; });
}

return view.extend({
	load: function() {
		// A session without the remote ACL simply has no remote section.
		return Promise.all([ callInspect(), callProfiles(),
			callRemoteStatus().then(result).catch(function() { return null; }),
			callSettings().then(result).catch(function() { return null; }),
			can('backup_export'), can('select'), can('settings_set'), can('remote_pair'), stylesheet() ]);
	},

	run: function(call) {
		return call().then(result).catch(function(e) {
			ui.addNotification(null, E('p', e.message), 'error');
		}).then(L.bind(this.refresh, this));
	},

	refresh: function() {
		return callInspect().then(result).then(L.bind(function(s) {
			if (!s)
				return;
			var proxy = s.resources ? s.resources.systemProxy : null;
			this.status.textContent = s.status;
			this.fault.textContent = s.fault ? s.fault.code + ': ' + s.fault.message : '';
			this.hero.setAttribute('data-state', String(s.status).toLowerCase());
			this.core.textContent = resourceText(s.resources ? s.resources.core : null);
			this.gateway.textContent = s.capabilities && s.capabilities.systemProxySupported
				? resourceText(proxy) : _('Not enabled (set gateway_enabled in /etc/config/mimox)');
			var changed = (this.active && this.active.deploymentId) !== (s.active && s.active.deploymentId);
			this.active = s.active;
			if (changed && this.showGroups) this.showGroups().catch(report);
			this.repair.style.display = this.operate && proxy && (proxy.owner === 'mixed' || proxy.owner === 'unknown') ? '' : 'none';
		}, this)).catch(function() {});
	},

	render: function(data) {
		var profiles = result(data[1]) || [];
		var select = E('select', { 'class': 'cbi-input-select' }, profiles.map(function(p) {
			return E('option', { 'value': p.id }, p.name);
		}));
		var self = this;
		var initial = result(data[0]) || {};
		this.operate = data[5];
		this.active = initial.active;
		if (this.active) select.value = this.active.profileId;
		var gateway = initial.capabilities && initial.capabilities.systemProxySupported;
		this.status = E('span');
		this.fault = E('div', { 'class': 'mx-fault' });
		this.core = E('span');
		this.gateway = E('span');
		this.repair = E('div', { 'class': 'mx-alert', 'style': 'display:none' }, [
			E('p', _('Another program changed the MimoX gateway rules.')),
			E('div', { 'class': 'mx-row' }, [
				E('button', { 'class': 'btn cbi-button-negative', 'click': function() {
					return self.run(function() { return callRepair('restore'); });
				} }, _('Remove MimoX rules')),
				E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callRepair('keep'); });
				} }, _('Keep current rules'))
			])
		]);

		this.hero = E('div', { 'class': 'mx-card mx-hero', 'data-state': String(initial.status || 'idle').toLowerCase() }, [
			E('div', { 'class': 'mx-hero-top' }, [
				E('div', { 'class': 'mx-logo' }, 'M'),
				E('div', [ E('div', { 'class': 'mx-name' }, 'MimoX'),
					E('div', { 'class': 'mx-state' }, [ E('span', { 'class': 'mx-dot' }), this.status ]) ])
			]),
			this.fault,
			E('div', { 'class': 'mx-tiles' }, [ tile(_('Core'), this.core), tile(_('Gateway'), this.gateway) ]),
			this.repair,
			profiles.length ? this.operate ? E('div', { 'class': 'mx-row' }, [
				select,
				E('button', { 'class': 'btn cbi-button-action', 'click': function() {
					return self.run(function() {
						return self.active ? callSwitch(select.value) : callStart(select.value, false);
					});
				} }, _('Connect / switch')),
				E('button', { 'class': 'btn', 'click': function() { return self.run(callStop); } }, _('Disconnect')),
				gateway ? E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(true); });
				} }, _('Gateway on')) : '',
				gateway ? E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(false); });
				} }, _('Gateway off')) : ''
			]) : E('div', { 'class': 'mx-row' }, [ select ])
				: E('p', { 'class': 'mx-hint' }, _('No profiles yet: import one with mimoxctl profile import.'))
		]);

		var page = E('div', { 'class': 'cbi-map mimox' }, [ this.hero ]);
		page.appendChild(this.renderProfiles(select, data[3], data[6]));
		if (data[3] && data[6])
			page.appendChild(this.renderInbounds(data[3]));
		if (data[4])
			page.appendChild(this.renderBackup());
		if (data[2])
			page.appendChild(this.renderRemote(data[2], data[7]));
		this.refresh();
		poll.add(L.bind(this.refresh, this), 5);
		// The theme's colours are known once the page is in the document, and
		// after a theme in automatic mode has followed a system change.
		var follow = function() { requestAnimationFrame(function() { shade(page); }); };
		follow();
		if (window.matchMedia)
			window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', follow);
		return page;
	},

	renderProfiles: function(select, preview, admin) {
		var url = E('input', { type: 'password', 'class': 'mx-grow', placeholder: _('Subscription URL') });
		var groups = E('div'), stale = E('div', { 'class': 'mx-stale' });
		function reload() { window.location.reload(); }
		var self = this, revision = 0;
		function showGroups() {
			var ticket = ++revision, profile = select.value;
			var live = self.active && self.active.profileId === profile;
			groups.replaceChildren();
			if (!profile || (!live && !preview)) return Promise.resolve();
			return (live ? callProxies() : callGroups(profile)).then(result).then(function(r) {
				if (ticket !== revision || !r) return;
				var nodes = new Set((r.nodes || []).map(function(n) { return n.name; }));
				(r.policyGroups || r.groups || []).forEach(function(g) {
					var options = E('select', { 'class': 'cbi-input-select' }, (g.options || []).map(function(name) {
						return E('option', { value: name }, name);
					}));
					options.value = g.fixed || g.current;
					var row = E('div', { 'class': 'mx-group' }, [ E('strong', g.name), options ]);
					if (self.operate && g.type === 'Selector' && (!self.active || live))
						row.appendChild(button(_('Select'), function() {
							return callSelect(profile, g.name, options.value).then(result).then(showGroups);
						}));
					if (admin && (!self.active || live)) {
						var delay = button(_('Test delay'), function(btn) {
							var member = options.value;
							return callDelay(live ? 'live' : profile, member).then(result).then(function(res) {
								if (options.value !== member) return;
								btn.textContent = res.delayMs + ' ms';
								btn.setAttribute('data-delay', delayClass(res.delayMs));
							});
						});
						options.onchange = function() {
							delay.textContent = _('Test delay');
							delay.removeAttribute('data-delay');
							delay.hidden = !live && !nodes.has(options.value);
						};
						options.onchange();
						row.appendChild(delay);
					}
					groups.appendChild(row);
				});
			});
		}
		this.showGroups = showGroups;
		select.onchange = function() { showGroups().catch(report); };
		if (select.value) showGroups().catch(report);
		var tools = E('div', { 'class': 'mx-row' }, [ button(_('Refresh groups'), showGroups) ]);
		var section = card('proxies', _('Subscriptions and proxies'), [
			this.operate ? E('div', { 'class': 'mx-row' }, [ url, button(_('Import'), function() {
				return callImport(url.value.trim()).then(result).then(reload);
			}), button(_('Refresh selected profile'), function() {
				return callRefresh(select.value).then(result).then(reload);
			}) ]) : '', tools, groups ]);
		if (admin) {
			tools.appendChild(button(_('Removed nodes'), function() {
				return callDetail(select.value).then(result).then(function(d) {
					var nodes = (d.nodes || []).filter(function(n) { return n.stale; });
					stale.replaceChildren();
					if (!nodes.length) stale.textContent = _('No removed nodes');
					nodes.forEach(function(n) {
						stale.appendChild(E('p', [ n.remark || n.name, button(_('Keep as local node'), function() {
							return callArchive(n.id).then(result).then(reload);
						}) ]));
					});
				});
			}));
			section.appendChild(stale);
		}
		return section;
	},

	renderInbounds: function(s) {
		var adv = s.advanced || {};
		var fields = E('div', { 'class': 'mx-fields' });
		var section = card('listeners', _('Proxy listeners'), [
			E('p', { 'class': 'mx-hint' }, _('Reconnect after saving. Empty mixed port uses automatic allocation. Empty optional ports are disabled.')),
			fields ]);
		function field(label, value, type) {
			var input = E('input', { type: type || 'text', autocomplete: 'off' });
			input.value = value || '';
			fields.appendChild(E('label', { 'class': type === 'checkbox' ? 'mx-field mx-check' : 'mx-field' }, [ E('span', label), input ]));
			return input;
		}
		var mixed = field(_('Mixed port'), s.mixedPort, 'number');
		var http = field(_('HTTP port'), adv.port, 'number');
		var socks = field(_('SOCKS5 port'), adv['socks-port'], 'number');
		var share = field(_('Authenticated LAN sharing (TCP)'), '', 'checkbox');
		share.checked = !!s.allowLan;
		var addr = field(_('Private IPv4 address'), s.lanAddress || (s.lanAddresses || [])[0]);
		var user = field(_('Username'), s.lanUser);
		var pass = field(_('Password'), '', 'password');
		section.appendChild(button(_('Save listeners'), function() {
			var advanced = Object.assign({}, adv);
			delete advanced.port;
			delete advanced['socks-port'];
			if (http.value) advanced.port = Number(http.value);
			if (socks.value) advanced['socks-port'] = Number(socks.value);
			var patch = { mixedPort: Number(mixed.value), advanced: advanced, allowLan: share.checked,
				lanAddress: addr.value.trim(), lanUser: user.value.trim() };
			if (!share.checked || pass.value) patch.lanPassword = share.checked ? pass.value : null;
			return callSettingsSet(JSON.stringify(patch)).then(result).then(function() { window.location.reload(); });
		}));
		return section;
	},

	renderBackup: function() {
		var path = '/var/run/mimox/backup/backup.mimoxbak';
		var password = E('input', { type: 'password', 'class': 'mx-grow', autocomplete: 'off', placeholder: _('Backup passphrase') });
		function download() {
			if (!password.value) throw new Error(_('Enter a backup passphrase'));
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
		function restore(target) {
			return callPrepare().then(result).then(function() { return ui.uploadFile(path, target); })
				.then(function(file) {
					if (!file || !confirm(_('Disconnect and replace all MimoX data from this backup?'))) return;
					return callRestore(password.value).then(result).then(function() { window.location.reload(); });
				});
		}
		return card('backups', _('Backups'), [ E('div', { 'class': 'mx-row' }, [ password,
			button(_('Export encrypted backup'), download), button(_('Upload and restore'), restore) ]) ]);
	},

	renderRemote: function(status, writable) {
		var self = this;
		var section = card('remote', _('Remote control (MimoX mobile / desktop)'));
		if (!status.enabled) {
			section.appendChild(E('p', { 'class': 'mx-hint' }, _("Off. Set remote_enabled to 1 and remote_listen to this router's LAN address (for example 192.168.1.1:8443) in /etc/config/mimox, then restart mimox.")));
			return section;
		}
		var role = E('select', { 'class': 'cbi-input-select' }, [
			E('option', { 'value': 'admin' }, _('Admin: everything, including profiles, settings and backups')),
			E('option', { 'value': 'operator' }, _('Operator: connect, switch nodes, gateway, refresh')),
			E('option', { 'value': 'readonly' }, _('Read only: status, connections and traffic'))
		]);
		var label = E('input', { 'class': 'cbi-input-text mx-grow', 'type': 'text', 'maxlength': 64, 'placeholder': _('Device label, e.g. My phone') });
		var output = E('div', { 'class': 'mx-pair' });
		var list = E('div');
		var showTokens = function() {
			return callRemoteTokens().then(result).then(function(r) {
				var tokens = (r && r.tokens) || [];
				list.replaceChildren(tokens.length ? E('table', { 'class': 'table' }, [
					E('tr', { 'class': 'tr table-titles' }, [
						E('th', { 'class': 'th' }, _('Device')), E('th', { 'class': 'th' }, _('Role')),
						E('th', { 'class': 'th' }, _('Paired')), E('th', { 'class': 'th' })
					])
				].concat(tokens.map(function(t) {
					return E('tr', { 'class': 'tr' }, [
						E('td', { 'class': 'td' }, t.name), E('td', { 'class': 'td' }, E('span', { 'class': 'mx-chip' }, t.role)),
						E('td', { 'class': 'td' }, t.createdAt),
						E('td', { 'class': 'td' }, writable ? E('button', { 'class': 'btn cbi-button-negative', 'click': function() {
							return callRemoteRevoke(t.id).then(result).then(showTokens).catch(function(e) {
								ui.addNotification(null, E('p', e.message), 'error');
							});
						} }, _('Revoke')) : '')
					]);
				}))) : E('p', { 'class': 'mx-hint' }, _('No paired devices.')));
			}).catch(function(e) {
				ui.addNotification(null, E('p', e.message), 'error');
			});
		};
		var pair = function() {
			var name = label.value.trim() || 'MimoX client';
			return callRemotePair(role.value, name, '').then(result).then(function(r) {
				// Open in MimoX hands the link to the app, which asks before adding the router.
				output.replaceChildren(
					E('p', E('a', { 'class': 'btn cbi-button-action', 'href': r.link }, _('Open in MimoX'))),
					E('p', { 'class': 'mx-hint' }, _("Or copy this link into MimoX → Settings → Remote devices. It contains the device's token: share it only with that device.")),
					E('textarea', { 'class': 'cbi-input-textarea', 'readonly': true, 'rows': 3, 'style': 'width:100%', 'click': function(ev) { ev.target.select(); } }, r.link));
				return showTokens();
			}).catch(function(e) {
				ui.addNotification(null, E('p', e.message), 'error');
			});
		};
		section.appendChild(E('dl', { 'class': 'mx-kv' }, [
			E('dt', _('Listening on')), E('dd', status.listen),
			E('dt', _('Certificate SHA-256')), E('dd', E('code', status.certSha256)) ]));
		if (writable) section.appendChild(E('div', { 'class': 'mx-row' }, [ role, label,
			E('button', { 'class': 'btn cbi-button-action', 'click': pair }, _('Generate pairing link')) ]));
		section.appendChild(output);
		section.appendChild(E('h4', _('Paired devices')));
		section.appendChild(list);
		showTokens();
		return section;
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
