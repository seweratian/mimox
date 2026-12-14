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
			can('backup_export'), can('select'), can('settings_set'), can('remote_pair') ]);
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
			this.status.textContent = s.status + (s.fault ? ' — ' + s.fault.code + ': ' + s.fault.message : '');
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
		this.core = E('span');
		this.gateway = E('span');
		this.repair = E('div', { 'style': 'display:none' }, [
			E('p', _('Another program changed the MimoX gateway rules.')),
			E('button', { 'class': 'btn cbi-button-negative', 'click': function() {
				return self.run(function() { return callRepair('restore'); });
			} }, _('Remove MimoX rules')), ' ',
			E('button', { 'class': 'btn', 'click': function() {
				return self.run(function() { return callRepair('keep'); });
			} }, _('Keep current rules'))
		]);

		var page = E('div', { 'class': 'cbi-map' }, [
			E('h2', 'MimoX'),
			E('div', { 'class': 'cbi-section' }, [
				E('p', [ E('strong', _('Session') + ': '), this.status ]),
				E('p', [ E('strong', _('Core') + ': '), this.core ]),
				E('p', [ E('strong', _('Gateway') + ': '), this.gateway ]),
				this.repair
			]),
			E('div', { 'class': 'cbi-section' }, profiles.length ? this.operate ? [
				select, ' ',
				E('button', { 'class': 'btn cbi-button-action', 'click': function() {
					return self.run(function() {
						return self.active ? callSwitch(select.value) : callStart(select.value, false);
					});
				} }, _('Connect / switch')), ' ',
				E('button', { 'class': 'btn', 'click': function() { return self.run(callStop); } }, _('Disconnect')), ' ',
				gateway ? E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(true); });
				} }, _('Gateway on')) : '', ' ',
				gateway ? E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(false); });
				} }, _('Gateway off')) : ''
			] : [ select ] : [ E('p', _('No profiles yet: import one with mimoxctl profile import.')) ])
		]);
		page.appendChild(this.renderProfiles(select, data[3], data[6]));
		if (data[3] && data[6])
			page.appendChild(this.renderInbounds(data[3]));
		if (data[4])
			page.appendChild(this.renderBackup());
		if (data[2])
			page.appendChild(this.renderRemote(data[2], data[7]));
		this.refresh();
		poll.add(L.bind(this.refresh, this), 5);
		return page;
	},

	renderProfiles: function(select, preview, admin) {
		var url = E('input', { type: 'password', placeholder: _('Subscription URL') });
		var groups = E('div'), stale = E('div');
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
					var row = E('p', [ E('strong', g.name), ' ', options, ' ' ]);
					if (self.operate && g.type === 'Selector' && (!self.active || live))
						row.appendChild(button(_('Select'), function() {
							return callSelect(profile, g.name, options.value).then(result).then(showGroups);
						}));
					if (admin && (!self.active || live)) {
						var delay = button(_('Test delay'), function(btn) {
							var member = options.value;
							return callDelay(live ? 'live' : profile, member).then(result).then(function(res) {
								if (options.value === member) btn.textContent = res.delayMs + ' ms';
							});
						});
						options.onchange = function() {
							delay.textContent = _('Test delay');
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
		var section = E('div', { 'class': 'cbi-section' }, [ E('h3', _('Subscriptions and proxies')),
			this.operate ? E('span', [ url, ' ', button(_('Import'), function() {
				return callImport(url.value.trim()).then(result).then(reload);
			}), ' ', button(_('Refresh selected profile'), function() {
				return callRefresh(select.value).then(result).then(reload);
			}) ]) : '', ' ', button(_('Refresh groups'), showGroups), groups ]);
		if (admin) {
			section.appendChild(button(_('Removed nodes'), function() {
				return callDetail(select.value).then(result).then(function(d) {
					var nodes = (d.nodes || []).filter(function(n) { return n.stale; });
					stale.replaceChildren();
					if (!nodes.length) stale.textContent = _('No removed nodes');
					nodes.forEach(function(n) {
						stale.appendChild(E('p', [ n.remark || n.name, ' ', button(_('Keep as local node'), function() {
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
		var section = E('div', { 'class': 'cbi-section' }, [ E('h3', _('Proxy listeners')),
			E('p', _('Reconnect after saving. Empty mixed port uses automatic allocation. Empty optional ports are disabled.')) ]);
		function field(label, value, type) {
			var input = E('input', { type: type || 'text', autocomplete: 'off' });
			input.value = value || '';
			section.appendChild(E('p', [ E('label', label + ' '), input ]));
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
		var password = E('input', { type: 'password', autocomplete: 'off', placeholder: _('Backup passphrase') });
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
		return E('div', { 'class': 'cbi-section' }, [ E('h3', _('Backups')), password, ' ',
			button(_('Export encrypted backup'), download), ' ', button(_('Upload and restore'), restore) ]);
	},

	renderRemote: function(status, writable) {
		var self = this;
		var section = E('div', { 'class': 'cbi-section' }, [ E('h3', _('Remote control (MimoX mobile / desktop)')) ]);
		if (!status.enabled) {
			section.appendChild(E('p', _("Off. Set remote_enabled to 1 and remote_listen to this router's LAN address (for example 192.168.1.1:8443) in /etc/config/mimox, then restart mimox.")));
			return section;
		}
		var role = E('select', { 'class': 'cbi-input-select' }, [
			E('option', { 'value': 'admin' }, _('Admin: everything, including profiles, settings and backups')),
			E('option', { 'value': 'operator' }, _('Operator: connect, switch nodes, gateway, refresh')),
			E('option', { 'value': 'readonly' }, _('Read only: status, connections and traffic'))
		]);
		var label = E('input', { 'class': 'cbi-input-text', 'type': 'text', 'maxlength': 64, 'placeholder': _('Device label, e.g. My phone') });
		var output = E('div');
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
						E('td', { 'class': 'td' }, t.name), E('td', { 'class': 'td' }, t.role),
						E('td', { 'class': 'td' }, t.createdAt),
						E('td', { 'class': 'td' }, writable ? E('button', { 'class': 'btn cbi-button-negative', 'click': function() {
							return callRemoteRevoke(t.id).then(result).then(showTokens).catch(function(e) {
								ui.addNotification(null, E('p', e.message), 'error');
							});
						} }, _('Revoke')) : '')
					]);
				}))) : E('p', _('No paired devices.')));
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
					E('p', _("Or copy this link into MimoX → Settings → Remote devices. It contains the device's token: share it only with that device.")),
					E('textarea', { 'class': 'cbi-input-textarea', 'readonly': true, 'rows': 3, 'style': 'width:100%', 'click': function(ev) { ev.target.select(); } }, r.link));
				return showTokens();
			}).catch(function(e) {
				ui.addNotification(null, E('p', e.message), 'error');
			});
		};
		section.appendChild(E('p', [ E('strong', _('Listening on') + ': '), status.listen ]));
		section.appendChild(E('p', [ E('strong', _('Certificate SHA-256') + ': '), E('code', { 'style': 'word-break:break-all' }, status.certSha256) ]));
		if (writable) section.appendChild(E('p', [ role, ' ', label, ' ',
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
