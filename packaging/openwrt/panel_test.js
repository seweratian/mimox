'use strict';
// Checks of luci-panel.js that need no browser: its model and the region
// markers of its home page, on stubs. Run by check.sh.
const assert = require('assert');
const fs = require('fs');
const path = require('path');

let pins = [];
const node = () => ({ appendChild() {}, replaceChildren() {}, setAttribute() {}, addEventListener() {}, querySelectorAll: () => [], getContext: () => null });
// Anything of luci-common.js the code under test does not depend on.
const mx = new Proxy({
	tr: s => s, english: () => false, strings() {}, live: n => n,
	delayClass: ms => ms < 0 ? 'bad' : 'good',
	controls: () => ({ card: node() }), text: node
}, { get: (o, k) => k in o ? o[k] : () => node() });
const globe = {
	create: () => ({ set(v) { pins = v.pins; }, active() {} }),
	regionOf: name => ({ code: name.slice(0, 2), zh: name.slice(0, 2), lat: 0, lon: 0 })
};
const source = fs.readFileSync(path.join(__dirname, 'files', 'luci-panel.js'), 'utf8');
const { model, home } = new Function('mx', 'globe', 'E', 'ResizeObserver', 'view', 'window', 'document',
	source.replace('return view.extend(', 'return { model, home }; view.extend('))(mx, globe, node, class { observe() {} }, {}, {}, {});

const settle = () => new Promise(resolve => setImmediate(resolve));

// session stands in for the one of luci-common.js; its probes stay open
// until the test answers them.
function session(members) {
	const s = {
		chosen: '1', snap: { deploymentId: 'd1' }, settings: { mode: 'rule' }, profiles: [], probes: {},
		active: () => s.snap, running: () => true, listen() {},
		groups: () => Promise.resolve({ profile: s.chosen, running: true, groups: [ { name: 'Main', type: 'Selector', options: members, current: members[0] } ] }),
		primaryOf: () => Promise.resolve('Main'),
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

lateDelay().then(bestDelay).then(() => console.log('panel ok'));
