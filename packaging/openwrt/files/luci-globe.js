'use strict';
'require baseclass';
'require view.mimox.earth as earth';

// The dot-matrix globe of the app's Earth mode (lib/ui/earth/globe.dart)
// on a canvas, without textures. It draws only while something moves.

var RAD = Math.PI / 180;

// --- Regions: the rules of lib/ui/earth/geo_region.dart ---
var regions = earth.regions.map(function(r) {
	var code = r[0].toLowerCase();
	return { code: r[0], zh: r[1], en: r[2], lat: r[3], lon: r[4], zhWords: r[5], enWords: r[6],
		// Codes that are also everyday words ("NO.1", "AT&T") do not count alone.
		codes: ('NO AT BE'.split(' ').indexOf(r[0]) < 0 ? [ r[0] ] : []).concat(r[7]),
		// Lower case only when glued to a number or v4/v6 ("usv6", "hk01").
		glued: lowerWords(code) ? null : new RegExp('(^|[^a-z])' + code + '(?=[-_ ]?[0-9]|v[46](?![a-z]))') };
});
var byCode = {}, cache = new Map();
regions.forEach(function(r) { byCode[r.code] = r; });

function lowerWords(code) {
	return 'no at be in it id is me my to do so or ca de es il'.split(' ').indexOf(code) >= 0;
}

function lookup(code) {
	return byCode[code === 'UK' ? 'GB' : code];
}

// standing: word is in s with no letter right before or after it.
function standing(s, word) {
	for (var i = s.indexOf(word); i >= 0; i = s.indexOf(word, i + 1))
		if (!/[A-Za-z]/.test(s.charAt(i - 1)) && !/[A-Za-z]/.test(s.charAt(i + word.length))) return true;
	return false;
}

function find(field, test) {
	for (var i = 0; i < regions.length; i++)
		if (regions[i][field].some(test)) return regions[i];
}

function guess(name) {
	// A flag: two regional indicator symbols.
	var points = Array.from(name).map(function(c) { return c.codePointAt(0) - 0x1F1E6; }), region;
	for (var i = 0; i + 1 < points.length; i++) {
		if (points[i] < 0 || points[i] > 25 || points[i + 1] < 0 || points[i + 1] > 25) continue;
		region = lookup(String.fromCharCode(points[i] + 65, points[i + 1] + 65));
		if (region) return region;
		i++;
	}
	// Chinese words, the single-character ones (港) last.
	region = find('zhWords', function(w) { return w.length > 1 && name.indexOf(w) >= 0; })
		|| find('zhWords', function(w) { return w.length === 1 && name.indexOf(w) >= 0; });
	if (region) return region;
	var lower = name.toLowerCase(), trimmed = lower.trim();
	region = find('enWords', function(w) { return standing(lower, w); })
		|| find('codes', function(c) { return standing(name, c); })
		|| regions.filter(function(r) { return r.glued && r.glued.test(lower); })[0];
	if (region) return region;
	var suffix = (/[-_ ]([a-z]{2})$/.exec(trimmed) || [])[1];
	if (suffix && !lowerWords(suffix) && byCode[suffix.toUpperCase()]) return byCode[suffix.toUpperCase()];
	return /^[a-z]{2}$/.test(trimmed) && trimmed !== 'no' && lookup(trimmed.toUpperCase()) || null;
}

// regionOf guesses where a node is from its name; null when it does not say.
function regionOf(name) {
	if (!cache.has(name)) cache.set(name, guess(name));
	return cache.get(name);
}

// homeGuess: the browser's country, else a point on its time zone's meridian.
function homeGuess() {
	var country = navigator.language === 'zh' ? 'CN' : (/-([A-Za-z]{2})$/.exec(navigator.language || '') || [])[1];
	return country && byCode[country.toUpperCase()]
		|| { lat: 30, lon: Math.max(-180, Math.min(180, -new Date().getTimezoneOffset() / 4)) };
}

// --- Geometry ---
function unit(lat, lon) {
	var c = Math.cos(lat * RAD);
	return [ c * Math.sin(lon * RAD), Math.sin(lat * RAD), c * Math.cos(lon * RAD) ];
}

function inside(poly, x, y) {
	var hit = false;
	for (var i = 0, j = poly.length - 2; i < poly.length; j = i, i += 2)
		if ((poly[i + 1] > y) !== (poly[j + 1] > y)
			&& x < (poly[j] - poly[i]) * (y - poly[i + 1]) / (poly[j + 1] - poly[i + 1]) + poly[i]) hit = !hit;
	return hit;
}

// landPoints samples the land about 2.2 degrees apart in a hexagonal pattern.
function landPoints() {
	var out = [], step = 2.2;
	for (var lat = -88; lat <= 88; lat += step) {
		var wide = step / Math.max(Math.cos(lat * RAD), 0.08);
		for (var lon = -180 + (Math.round(lat / step) % 2 ? wide / 2 : 0); lon < 180; lon += wide)
			if (earth.land.some(function(p) { return inside(p, lon, lat); })) out.push(unit(lat, lon));
	}
	return out;
}

// create draws into canvas. onPick gets the code of a landmark clicked.
// set({ pins: [{ code, lat, lon, label, color, selected }], on }) replaces
// what is shown, pulse() runs a light along the arc once, and active(bool)
// starts and stops all drawing.
function create(canvas, onPick) {
	var ctx = canvas.getContext('2d'), still = document.createElement('canvas'), land = landPoints(), home = homeGuess();
	var calm = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : { matches: false };
	var width = 0, height = 0, radius = 0, ratio = 1;
	var lon = home.lon, lat = 20, pins = [], on = false, active = false;
	var frame = 0, last = 0, stale = true, spin = 0, turn = null, light = -1, drag = null;

	function project(v) {
		var cl = Math.cos(lon * RAD), sl = Math.sin(lon * RAD), cp = Math.cos(lat * RAD), sp = Math.sin(lat * RAD);
		var z = v[2] * cl + v[0] * sl;
		return { x: width / 2 + radius * (v[0] * cl - v[2] * sl), y: height / 2 - radius * (v[1] * cp - z * sp),
			z: v[1] * sp + z * cp };
	}
	function circle(c, x, y, r) {
		c.beginPath();
		c.arc(x, y, r, 0, 2 * Math.PI);
	}
	function line(c, points) {
		var pen = false;
		c.beginPath();
		points.forEach(function(p) {
			if (!p) { pen = false; return; }
			if (pen) c.lineTo(p.x, p.y); else c.moveTo(p.x, p.y);
			pen = true;
		});
		c.stroke();
	}

	// paint draws everything that only changes when the globe turns. It is
	// kept, so a light on a resting globe costs one image per frame.
	function paint() {
		var c = still.getContext('2d'), x = width / 2, y = height / 2, g;
		still.width = canvas.width;
		still.height = canvas.height;
		c.scale(ratio, ratio);
		g = c.createRadialGradient(x, y, radius * 0.95, x, y, radius * 1.22);
		g.addColorStop(0, 'rgba(79,107,255,.35)');
		g.addColorStop(0.4, 'rgba(124,92,255,.10)');
		g.addColorStop(1, 'rgba(124,92,255,0)');
		c.fillStyle = g;
		circle(c, x, y, radius * 1.22);
		c.fill();
		g = c.createRadialGradient(x - radius * 0.35, y - radius * 0.4, 0, x - radius * 0.35, y - radius * 0.4, radius * 1.5);
		g.addColorStop(0, '#1E2A5E');
		g.addColorStop(1, '#0A0F2C');
		c.fillStyle = g;
		circle(c, x, y, radius);
		c.fill();

		c.strokeStyle = 'rgba(255,255,255,.05)';
		c.lineWidth = 0.8;
		function grid(point) {
			var points = [];
			for (var a = -180; a <= 180; a += 6) {
				var p = project(point(a));
				points.push(p.z < 0 ? null : p);
			}
			line(c, points);
		}
		for (var m = 0; m < 180; m += 30) grid(function(a) { return unit(a, m); });
		for (m = -60; m <= 60; m += 30) grid(function(a) { return unit(m, a); });

		// Land in four brightness bands, so the limb fades.
		var bands = [ [], [], [], [] ], colors = [ '79,107,255', '64,141,249', '49,176,244', '34,211,238' ];
		land.forEach(function(v) {
			var p = project(v);
			if (p.z > 0.02) bands[Math.min(3, Math.floor(p.z * 4))].push(p);
		});
		bands.forEach(function(points, b) {
			var size = radius / 95 * (0.75 + 0.12 * b) * 1.1;
			c.fillStyle = 'rgba(' + colors[b] + ',' + (0.25 + 0.22 * b) + ')';
			points.forEach(function(p) { c.fillRect(p.x - size / 2, p.y - size / 2, size, size); });
		});
		c.strokeStyle = 'rgba(34,211,238,.35)';
		c.lineWidth = 1.2;
		circle(c, x, y, radius);
		c.stroke();

		drawArc(c);
		drawPins(c);
	}

	// arc: the points from home to the exit, lifted off the surface.
	function arc() {
		var to = pins.filter(function(p) { return p.selected; })[0];
		if (!on || !to) return [];
		var a = unit(home.lat, home.lon), b = unit(to.lat, to.lon), points = [];
		var dot = Math.max(-1, Math.min(1, a[0] * b[0] + a[1] * b[1] + a[2] * b[2])), angle = Math.acos(dot);
		// Nothing to draw to oneself; opposite points have no one great circle.
		if (angle < 0.01 || angle > 3.13) return [];
		for (var i = 0; i <= 64; i++) {
			var t = i / 64, rise = 1 + (0.08 + 0.22 * angle / Math.PI) * Math.sin(Math.PI * t);
			var s1 = Math.sin((1 - t) * angle) / Math.sin(angle) * rise, s2 = Math.sin(t * angle) / Math.sin(angle) * rise;
			var p = project([ a[0] * s1 + b[0] * s2, a[1] * s1 + b[1] * s2, a[2] * s1 + b[2] * s2 ]);
			points.push(p.z < 0 && Math.hypot(p.x - width / 2, p.y - height / 2) < radius ? null : p);
		}
		return points;
	}
	function drawArc(c) {
		c.strokeStyle = 'rgba(34,211,238,.6)';
		c.lineWidth = 1.6;
		line(c, arc());
		var p = project(unit(home.lat, home.lon));
		if (p.z <= 0) return;
		c.fillStyle = '#fff';
		circle(c, p.x, p.y, 4);
		c.fill();
	}

	// drawPins puts the selected label first, then the ones closest to the
	// viewer; a label with no free side is left out.
	function drawPins(c) {
		var seen = pins.map(function(pin) { return { pin: pin, at: project(unit(pin.lat, pin.lon)) }; })
			.filter(function(e) { return e.at.z >= 0.05; })
			.sort(function(a, b) { return (b.pin.selected || 0) - (a.pin.selected || 0) || b.at.z - a.at.z; });
		var taken = seen.map(function(e) { return [ e.at.x - 5, e.at.y - 5, 10, 10, e ]; });
		seen.slice().reverse().forEach(function(e) {
			c.globalAlpha = 0.25 * Math.min(1, 0.45 + e.at.z);
			c.fillStyle = e.pin.color;
			circle(c, e.at.x, e.at.y, e.pin.selected ? 10 : 7);
			c.fill();
			c.globalAlpha *= 4;
			if (e.pin.selected) c.fillStyle = '#fff';
			circle(c, e.at.x, e.at.y, e.pin.selected ? 5 : 3.6);
			c.fill();
		});
		c.textBaseline = 'middle';
		seen.forEach(function(e) {
			c.font = (e.pin.selected ? '700 12.5px' : '600 11px') + ' "Segoe UI","Microsoft YaHei UI","PingFang SC",sans-serif';
			var w = c.measureText(e.pin.label).width + 12, h = 20, x = e.at.x, y = e.at.y;
			var sides = [ [ x + 10, y - h / 2 ], [ x - 10 - w, y - h / 2 ], [ x - w / 2, y - 10 - h ], [ x - w / 2, y + 10 ] ];
			var box = sides.filter(function(s) {
				return s[0] >= 0 && s[0] + w <= width && !taken.some(function(t) {
					return t[4] !== e && s[0] < t[0] + t[2] + 2 && t[0] < s[0] + w + 2 && s[1] < t[1] + t[3] + 2 && t[1] < s[1] + h + 2;
				});
			})[0] || e.pin.selected && sides[0];
			if (!box) return;
			taken.push([ box[0], box[1], w, h ]);
			c.globalAlpha = Math.min(1, 0.45 + e.at.z);
			c.fillStyle = e.pin.selected ? 'rgba(124,92,255,.92)' : 'rgba(11,16,48,.78)';
			c.fillRect(box[0], box[1], w, h);
			c.fillStyle = '#fff';
			c.fillText(e.pin.label, box[0] + 6, box[1] + h / 2 + 0.5);
		});
		c.globalAlpha = 1;
	}

	function draw() {
		if (stale) paint();
		stale = false;
		ctx.setTransform(1, 0, 0, 1, 0, 0);
		ctx.clearRect(0, 0, canvas.width, canvas.height);
		ctx.drawImage(still, 0, 0);
		if (light < 0) return;
		ctx.scale(ratio, ratio);
		var points = arc(), head = Math.floor(light * points.length);
		for (var j = 0; j < 7; j++) {
			var p = points[head - j];
			if (!p) continue;
			ctx.fillStyle = 'rgba(255,255,255,' + (0.95 - j * 0.13) + ')';
			circle(ctx, p.x, p.y, 2.8 - j * 0.3);
			ctx.fill();
		}
	}

	function step(now) {
		frame = 0;
		var dt = last ? Math.min(0.1, (now - last) / 1000) : 0;
		last = now;
		if (turn) {
			turn.t = Math.min(1, turn.t + dt / 1.1);
			var k = 1 - Math.pow(1 - turn.t, 3);
			lon = turn.lon + turn.dLon * k;
			lat = turn.lat + turn.dLat * k;
			stale = true;
			if (turn.t === 1) turn = null;
		} else if (!drag && Math.abs(spin) > 0.5) {
			lon -= spin * dt;
			spin *= Math.pow(0.08, dt);
			stale = true;
		} else if (!drag) spin = 0;
		if (light >= 0) {
			light += dt / 1.6;
			if (light > 1.1) light = -1;
		}
		draw();
		if (turn || spin && !drag || light >= 0) request();
		else last = 0;
	}
	function request() {
		if (active && width && !frame) frame = requestAnimationFrame(step);
	}

	// look turns to a place the short way round; at once with reduced motion.
	function look(place) {
		var way = ((place.lon - lon) % 360 + 540) % 360 - 180, up = Math.max(-35, Math.min(45, place.lat * 0.7));
		spin = 0;
		stale = true;
		if (calm.matches) {
			turn = null;
			lon += way;
			lat = up;
		} else turn = { t: 0, lon: lon, lat: lat, dLon: way, dLat: up - lat };
		request();
	}

	function resize() {
		var box = canvas.getBoundingClientRect();
		if (!box.width || !box.height) return;
		ratio = Math.min(2, window.devicePixelRatio || 1);
		width = box.width;
		height = box.height;
		radius = Math.min(width, height) / 2 * 0.8;
		canvas.width = Math.round(width * ratio);
		canvas.height = Math.round(height * ratio);
		stale = true;
		request();
	}
	new ResizeObserver(resize).observe(canvas);

	canvas.onpointerdown = function(ev) {
		drag = { x: ev.clientX, y: ev.clientY, moved: 0, at: ev.timeStamp };
		turn = null;
		spin = 0;
		canvas.setPointerCapture(ev.pointerId);
	};
	canvas.onpointermove = function(ev) {
		if (!drag) return;
		var dx = ev.clientX - drag.x, dy = ev.clientY - drag.y, k = 1 / (RAD * radius);
		lon -= dx * k;
		// A finger moving up or down scrolls the page (touch-action: pan-y).
		if (ev.pointerType !== 'touch') lat = Math.max(-70, Math.min(70, lat + dy * k));
		spin = dx * k * 1000 / Math.max(8, ev.timeStamp - drag.at);
		drag = { x: ev.clientX, y: ev.clientY, moved: drag.moved + Math.abs(dx) + Math.abs(dy), at: ev.timeStamp };
		stale = true;
		request();
	};
	canvas.onpointerup = function(ev) {
		if (!drag) return;
		var held = calm.matches || ev.timeStamp - drag.at > 60, tapped = drag.moved < 6, box = canvas.getBoundingClientRect();
		drag = null;
		if (held || tapped) spin = 0;
		if (tapped) pick(ev.clientX - box.left, ev.clientY - box.top);
		request();
	};
	canvas.onpointercancel = function() { drag = null; spin = 0; };
	function pick(x, y) {
		var best = null, near = 30;
		pins.forEach(function(pin) {
			var p = project(unit(pin.lat, pin.lon)), d = Math.hypot(p.x - x, p.y - y);
			if (p.z >= 0.05 && d < near) { near = d; best = pin; }
		});
		if (best) onPick(best.code);
	}

	var shown = '';
	return {
		set: function(next) {
			pins = next.pins;
			on = next.on;
			stale = true;
			var exit = pins.filter(function(p) { return p.selected; })[0], key = exit ? exit.code : '';
			if (exit && key !== shown) look(exit);
			shown = key;
			request();
		},
		pulse: function() {
			if (calm.matches || light >= 0 || !arc().length) return;
			light = 0;
			request();
		},
		active: function(value) {
			active = value;
			last = 0;
			if (value) return request();
			cancelAnimationFrame(frame);
			frame = 0;
		}
	};
}

// cityName is a stored city of a country in the language shown: the database
// names it in English, the user in either. An unknown one stays as it is.
function cityName(country, city, english) {
	var low = city.trim().toLowerCase();
	var c = earth.cities.filter(function(c) {
		return c[0] === country && (city.indexOf(c[3]) >= 0 || standing(low, c[4].toLowerCase()));
	}).sort(function(a, b) { return b[4].length - a[4].length; })[0];
	return c ? c[english ? 4 : 3] : !english && earth.cityNames[low] || city;
}

return baseclass.extend({ regions: byCode, cities: earth.cities, cityName: cityName, regionOf: regionOf, create: create });
