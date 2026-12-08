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
		return Promise.all([ callInspect(), callProfiles() ]);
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
		this.refresh();
		poll.add(L.bind(this.refresh, this), 5);
		return page;
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
