'use strict';
'require view';
'require rpc';
'require ui';
'require poll';

// Minimal status and control page. Every action is a ubus call that rpcd
// checks against luci-app-mimox.json before mimoxctl runs it.

var callInspect = rpc.declare({ object: 'mimox', method: 'inspect' });
var callProfiles = rpc.declare({ object: 'mimox', method: 'profiles' });
var callStart = rpc.declare({ object: 'mimox', method: 'start', params: [ 'profile', 'gateway' ] });
var callSwitch = rpc.declare({ object: 'mimox', method: 'switch', params: [ 'profile' ] });
var callStop = rpc.declare({ object: 'mimox', method: 'stop' });
var callGateway = rpc.declare({ object: 'mimox', method: 'gateway', params: [ 'enabled' ] });
var callRepair = rpc.declare({ object: 'mimox', method: 'gateway_repair', params: [ 'action' ] });
// Remote control: granted only by the separate luci-app-mimox-remote ACL.
var callRemoteStatus = rpc.declare({ object: 'mimox', method: 'remote_status' });
var callRemoteTokens = rpc.declare({ object: 'mimox', method: 'remote_tokens' });
var callRemotePair = rpc.declare({ object: 'mimox', method: 'remote_pair', params: [ 'role', 'name', 'addr' ] });
var callRemoteRevoke = rpc.declare({ object: 'mimox', method: 'remote_revoke', params: [ 'id' ] });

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

return view.extend({
	load: function() {
		// A session without the remote ACL simply has no remote section.
		return Promise.all([ callInspect(), callProfiles(),
			callRemoteStatus().then(result).catch(function() { return null; }) ]);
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
			this.active = s.active;
			this.repair.style.display = proxy && (proxy.owner === 'mixed' || proxy.owner === 'unknown') ? '' : 'none';
		}, this)).catch(function() {});
	},

	render: function(data) {
		var profiles = result(data[1]) || [];
		var select = E('select', { 'class': 'cbi-input-select' }, profiles.map(function(p) {
			return E('option', { 'value': p.id }, p.name);
		}));
		var self = this;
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
			E('div', { 'class': 'cbi-section' }, profiles.length ? [
				select, ' ',
				E('button', { 'class': 'btn cbi-button-action', 'click': function() {
					return self.run(function() {
						return self.active ? callSwitch(select.value) : callStart(select.value, false);
					});
				} }, _('Connect / switch')), ' ',
				E('button', { 'class': 'btn', 'click': function() { return self.run(callStop); } }, _('Disconnect')), ' ',
				E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(true); });
				} }, _('Gateway on')), ' ',
				E('button', { 'class': 'btn', 'click': function() {
					return self.run(function() { return callGateway(false); });
				} }, _('Gateway off'))
			] : [ E('p', _('No profiles yet: import one with mimoxctl profile import.')) ])
		]);
		if (data[2])
			page.appendChild(this.renderRemote(data[2]));
		this.refresh();
		poll.add(L.bind(this.refresh, this), 5);
		return page;
	},

	renderRemote: function(status) {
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
						E('td', { 'class': 'td' }, E('button', { 'class': 'btn cbi-button-negative', 'click': function() {
							return callRemoteRevoke(t.id).then(result).then(showTokens).catch(function(e) {
								ui.addNotification(null, E('p', e.message), 'error');
							});
						} }, _('Revoke')))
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
		section.appendChild(E('p', [ role, ' ', label, ' ',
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
