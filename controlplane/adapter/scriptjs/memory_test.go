package scriptjs

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dop251/goja"
	"github.com/seweratian/mimox/controlplane/catalog"
)

// promptly bounds how long a rejection may take under -race on a slow
// runner. It is past scriptTimeout on purpose: each test checks the reason,
// which is never the timeout, so the reason proves what stopped the script.
const promptly = 2 * time.Second

func runRejected(t *testing.T, body string, within time.Duration) string {
	t.Helper()
	start := time.Now()
	got, err := Run(t.Context(), "function main(c) { "+body+"; return c }", catalog.Config{}, "sample")
	took := time.Since(start)
	if err != nil || got.Error == nil || got.Config != nil {
		t.Fatalf("%s: want a rejection, got %+v, %v", body, got, err)
	}
	if took > within {
		t.Fatalf("%s: rejected after %s, want under %s", body, took, within)
	}
	t.Logf("%-70.70s %8s  %s", body, took.Round(time.Microsecond), *got.Error)
	return *got.Error
}

// A built-in that would allocate a large buffer, or walk a long array, in
// one Go call refuses first: the script is rejected in milliseconds.
func TestScriptHugeAllocationsAreRefusedUpFront(t *testing.T) {
	for _, body := range []string{
		`new ArrayBuffer(128 * 1024 * 1024)`,
		`new Uint8Array(128 * 1024 * 1024)`,
		`new Float64Array(16 * 1024 * 1024)`,
		`new Float64Array(new Uint8Array(8 * 1024 * 1024))`,
		`new Int32Array({length: 1 << 30})`,
		`const a = []; a.length = 1e9; a.fill(0)`,
		`const a = []; a.length = 1e9; a.join()`,
		`const a = []; a.length = 1e9; String(a)`,
		`new Uint8Array(8 << 20).join("")`,
		// No instance or helper leads back to an unguarded constructor.
		`new (new Uint8Array(1).buffer.constructor)(128 << 20)`,
		`new (Object.getPrototypeOf(new Uint8Array(1)).constructor)(128 << 20)`,
		`class Big extends Uint8Array {}; new Big(128 << 20)`,
		`Uint8Array.from({length: 1 << 30})`,
	} {
		// The guard's own error: refused before allocating, not caught after.
		if reason := runRejected(t, body, promptly); !strings.HasPrefix(reason, "RangeError: script memory limit exceeded") {
			t.Errorf("%s: reason %q", body, reason)
		}
	}
}

// No built-in builds a Go slice, or walks an array, past maxArrayLength:
// Goja (third_party/goja) throws RangeError at the length a script
// controls, whichever constructor or species the array claims.
func TestScriptArraysCannotOutgrowMaxArrayLength(t *testing.T) {
	species := map[string]string{
		"constructor undefined": `a.constructor = undefined`,
		"species object":        `a.constructor = {[Symbol.species]: function () { return {} }}`,
		"species null":          `a.constructor = {[Symbol.species]: null}`,
		"prototype constructor": `Array.prototype.constructor = undefined`,
	}
	for _, n := range []int{maxArrayLength + 1, 1 << 30} {
		long := "const a = []; a.length = " + strconv.Itoa(n) + "; "
		var bodies []string
		for _, how := range species {
			for _, call := range []string{"map(() => 0)", "slice()", "splice(0)", "filter(() => true)", "concat()",
				"flat()", "flatMap(x => x)", "toReversed()", "toSorted()", "toSpliced(0, 0)", "with(0, 1)", "sort()"} {
				bodies = append(bodies, long+how+"; a."+call)
			}
		}
		bodies = append(bodies,
			"new Array("+strconv.Itoa(n)+")",
			"Array("+strconv.Itoa(n)+")",
			"[].constructor("+strconv.Itoa(n)+")",
			"Array.from({length: "+strconv.Itoa(n)+"})",
			"Array.from.call(function () { return {} }, {length: "+strconv.Itoa(n)+"})",
			"((...x) => x.length).apply(null, {length: "+strconv.Itoa(n)+"})",
			"Reflect.apply(Math.max, null, {length: "+strconv.Itoa(n)+"})",
			"const r = []; r.length = "+strconv.Itoa(n)+"; JSON.stringify({}, r)",
			long+"[].concat(a)",
			long+"a.unshift(1)",
		)
		for _, body := range bodies {
			if reason := runRejected(t, body, promptly); !strings.HasPrefix(reason, "RangeError: Invalid array length") {
				t.Errorf("%s: reason %q", body, reason)
			}
		}
	}
	// Up to the bound, and a long sparse array that is never walked, behave
	// as before.
	got, err := Run(t.Context(), `function main(c) {
		c.full = new Array(`+strconv.Itoa(maxArrayLength)+`).length + Array.from({length: 1000}, (_, i) => i).map(x => x).length;
		const a = []; a.length = 1e9; a[5] = 7;
		c.sparse = [a.length, a[5], a.at(-1) === undefined];
		return c
	}`, catalog.Config{}, "sample")
	if err != nil || got.Error != nil || !reflect.DeepEqual(got.Config, catalog.Config{
		"full": int64(maxArrayLength + 1000), "sparse": []any{int64(1e9), int64(7), true},
	}) {
		t.Fatalf("within the bound: %+v (%s), %v", got.Config, deref(got.Error), err)
	}
}

// Each argument is converted once, so valueOf cannot pass the check with
// one size and allocate with another.
func TestScriptGuardsConvertArgumentsOnce(t *testing.T) {
	got, err := Run(t.Context(), `function main(c) {
		const sneaky = () => ({n: 0, valueOf() { return this.n++ ? 1 << 28 : 1 }});
		c.buffer = new ArrayBuffer(sneaky()).byteLength;
		c.typed = new Uint8Array(new ArrayBuffer(sneaky())).length;
		const like = () => ({get length() { return this.read = (this.read || 0) + 1, this.read > 1 ? 1 << 30 : 2 }});
		c.from = Array.from(like()).length;
		c.view = new Uint8Array(like()).length;
		return c;
	}`, catalog.Config{}, "sample")
	want := catalog.Config{"buffer": int64(1), "typed": int64(1), "from": int64(2), "view": int64(2)}
	if err != nil || got.Error != nil || !reflect.DeepEqual(got.Config, want) {
		t.Fatalf("got %+v (%v), %v; want %v", got.Config, deref(got.Error), err, want)
	}
}

// Growth spread over many statements is stopped by the allocation
// monitor well before the one-second timeout, and the monitor has exited
// when Run returns.
func TestScriptGradualGrowthHitsTheAllocationBudget(t *testing.T) {
	if maxScriptAllocBytes != 64<<20 {
		t.Fatalf("default budget %d, want 64 MiB", maxScriptAllocBytes)
	}
	// A small budget, so even a slow -race build reaches it long before the
	// timeout.
	maxScriptAllocBytes = 8 << 20
	defer func() { maxScriptAllocBytes = 64 << 20 }()
	before := runtime.NumGoroutine()
	for _, body := range []string{
		`let s = ""; for (;;) s = (s + "x".repeat(4096)).slice(0)`,
		`const a = []; while (true) a.push({k: "x".repeat(4096), n: a.length})`,
		`const m = {}; for (let i = 0; ; i++) m["key" + i] = [i, i + 1, i + 2]`,
	} {
		reason := runRejected(t, body, promptly)
		if !strings.Contains(reason, "script exceeded memory limit") {
			t.Errorf("%s: reason %q, want the memory limit", body, reason)
		}
	}
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Fatalf("goroutines: %d before, %d after", before, after)
	}
}

// No string outgrows the output limit: Goja (third_party/goja) throws
// RangeError at the statement that would build it, whether by +, which
// otherwise makes a rope of any length for free and builds it whole on
// first read, or by a built-in that sizes its result in one Go call.
func TestScriptStringsCannotOutgrowTheOutputLimit(t *testing.T) {
	// A Go string past 16 bytes reaches the script unscanned, and two such
	// strings are joined in Go, not as a rope.
	profile := strings.Repeat("p", 17)
	got, err := Run(t.Context(), `function main(c, profileName) {
		let s = profileName; for (let i = 0; i < 30; i++) s += s; return c
	}`, catalog.Config{}, profile)
	if err != nil || got.Error == nil || !strings.HasPrefix(*got.Error, "RangeError: Invalid string length") {
		t.Fatalf("doubling profileName: %+v (%s), %v", got.Config, deref(got.Error), err)
	}
	// The bound, not the budget or the timeout, is what this checks; under
	// -race building a string near it can take most of a second.
	budget, timeout := maxScriptAllocBytes, scriptTimeout
	maxScriptAllocBytes, scriptTimeout = 1<<30, 10*time.Second
	defer func() { maxScriptAllocBytes, scriptTimeout = budget, timeout }()
	for _, body := range []string{
		`let s = "x".repeat(1024); for (let i = 0; i < 30; i++) s += s`,
		`let s = "é".repeat(1024); for (let i = 0; i < 30; i++) s = s + s`,
		`let s = "x".repeat(1 << 20); for (;;) s = ` + "`${s}${s}`",
		`const s = "x".repeat(1 << 20); s.concat(...Array(20).fill(s))`,
		// A flat string before a rope at the bound, ASCII and not.
		`let s = "x".repeat(1 << 23); s += s; "y" + s`,
		`let s = "x".repeat(1 << 23); s += s; "é" + s`,
		`"a".repeat(1 << 28)`,
		`"é".repeat(1 << 28)`,
		`"a".padStart(1 << 28)`,
		`"é".padEnd(1 << 28, "xy")`,
		`new Array(1000).join("x".repeat(1 << 20))`,
		`Array(20).fill("x".repeat(1 << 20)).join()`,
		`"x".repeat(65).replace(/x/g, "y".repeat(1 << 18))`,
		`JSON.stringify(Array(20).fill("x".repeat(1 << 20)))`,
	} {
		if reason := runRejected(t, body, scriptTimeout); !strings.HasPrefix(reason, "RangeError: Invalid string length") {
			t.Errorf("%s: reason %q", body, reason)
		}
	}
	// The script can catch it and carry on. What it kept is within the
	// bound, so reading it whole (==, a property key, an index) is too.
	got, err = Run(t.Context(), `function main(c) {
		let s = "x".repeat(1024);
		try { for (;;) s += s } catch (e) { c.caught = e instanceof RangeError; c.length = s.length }
		c.read = s === "a" || ({[s]: 1})[s] === 1 && s[5] === "x";
		return c
	}`, catalog.Config{}, "sample")
	if err != nil || got.Error != nil || got.Config["caught"] != true || got.Config["length"] != int64(maxConfigBytes) || got.Config["read"] != true {
		t.Fatalf("caught: %+v (%s), %v", got.Config, deref(got.Error), err)
	}
}

// JSON.stringify writes a whole array in one Go call, holes included; its
// output stops at the string bound, or the budget, whichever comes first.
func TestScriptSerializingASparseArrayIsInterruptible(t *testing.T) {
	for _, script := range []string{
		`function main(c) { const a = []; a.length = 1e9; JSON.stringify(a); return c }`,
		`function main(c) { const a = []; a.length = 1e9; JSON.stringify(a, ["k"]); return c }`,
		`function main(c) { const a = []; a.length = 1e9; console.log(a); return c }`,
		`function main(c) { c.a = []; c.a.length = 1e9; return c }`,
	} {
		start := time.Now()
		got, err := Run(t.Context(), script, catalog.Config{}, "sample")
		if err != nil || got.Error == nil {
			t.Fatalf("%s: %+v, %v", script, got, err)
		}
		if took := time.Since(start); took > promptly {
			t.Fatalf("%s: took %s", script, took)
		}
		// Whichever bound comes first: the budget, the string bound, or the
		// timeout, which stops JSON.stringify too.
		if !strings.Contains(*got.Error, "memory limit") && !strings.Contains(*got.Error, "Invalid string length") &&
			!strings.Contains(*got.Error, "ran longer than") {
			t.Fatalf("%s: reason %q", script, *got.Error)
		}
		t.Logf("%-70.70s %8s  %s", script, time.Since(start).Round(time.Millisecond), *got.Error)
	}
}

// JSON.stringify and iterator loops (spread, new Set, Array.from) stop on
// Interrupt: with the bounds and the budget out of the way, only the
// caller's deadline can end a walk over a billion holes, and it does so at
// once rather than after tens of seconds.
func TestScriptNativeLoopsStopOnInterrupt(t *testing.T) {
	bound, budget := goja.MaxStringLength, maxScriptAllocBytes
	goja.MaxStringLength, maxScriptAllocBytes = 1<<27, 1<<30
	defer func() { goja.MaxStringLength, maxScriptAllocBytes = bound, budget }()
	for _, script := range []string{
		`function main(c) { const a = []; a.length = 1e9; JSON.stringify(a); return c }`,
		`function main(c) { c.a = []; c.a.length = 1e9; return c }`,               // the host's own serialization
		`function main(c) { const a = []; a.length = 1e9; new Set(a); return c }`, // an iterator loop
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		_, err := Run(ctx, script, catalog.Config{}, "sample")
		cancel()
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took > promptly {
			t.Fatalf("%s: %v after %s, want the caller's deadline at once", script, err, took)
		}
	}
}

// Array built-ins that walk a sparse array index by index stop on the
// caller's deadline, and the script slot is free again right after.
func TestScriptSparseArrayLoopsStopOnInterrupt(t *testing.T) {
	for _, call := range []string{
		"a.forEach(() => {})", "a.indexOf(1)", "a.lastIndexOf(1)", "a.includes(1)",
		"a.every(() => true)", "a.some(() => false)",
		"a.reduce((x, y) => x + y, 0)", "a.reduce((x, y) => x + y)",
		"a.reduceRight((x, y) => x + y, 0)", "a.reduceRight((x, y) => x + y)",
		"a.find(Boolean)", "a.findIndex(Boolean)", "a.findLast(Boolean)", "a.findLastIndex(Boolean)",
		"a.reverse()", "a.shift()", "a.copyWithin(0, 1)",
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		start := time.Now()
		got, err := Run(ctx, "function main(c) { const a = []; a.length = 1e9; "+call+"; return c }", catalog.Config{}, "sample")
		took := time.Since(start)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) || got.Error != nil || took > promptly {
			t.Fatalf("%s: %v (script error %q) after %s, want the caller's deadline at once", call, err, deref(got.Error), took)
		}
		start = time.Now()
		next, err := Run(t.Context(), `function main(c) { c.ok = true; return c }`, catalog.Config{}, "sample")
		freed := time.Since(start)
		if err != nil || next.Error != nil || next.Config["ok"] != true || freed > promptly {
			t.Fatalf("after %s: next script %+v, %v after %s", call, next, err, freed)
		}
		t.Logf("%-36s interrupted after %8s; next script ran in %8s", call, took.Round(time.Microsecond), freed.Round(time.Microsecond))
	}
}

// The interrupt checks leave the standard behavior of those built-ins as
// it was: holes, order, return values and exceptions.
func TestScriptSparseArrayLoopsKeepStandardBehavior(t *testing.T) {
	got, err := Run(t.Context(), `function main(c) {
		const fails = [];
		let checks = 0;
		const str = v => JSON.stringify(v) ?? "undefined";
		const check = (name, got, want) => { checks++; if (str(got) !== str(want)) fails.push(name + ": " + str(got) + " != " + str(want)); };
		const sparse = () => { const s = []; s[0] = 1; s[5000] = 5; s.length = 10001; return s; };
		const thrown = f => { try { f(); return "none" } catch (e) { return e.name + ":" + e.message } };
		const h = [1, , 3], s = sparse(), o = {length: 4, 0: "a", 2: "c", 3: "a"};
		const empty = []; empty.length = 5;
		const AP = Array.prototype;

		let seen = []; h.forEach((x, i) => seen.push([x, i])); check("forEach holey", seen, [[1, 0], [3, 2]]);
		seen = []; s.forEach((x, i) => seen.push(i)); check("forEach sparse", seen, [0, 5000]);
		seen = []; check("forEach throws", thrown(() => s.forEach(x => { seen.push(x); if (x === 1) throw new Error("stop") })), "Error:stop");
		check("forEach stopped", seen, [1]);

		check("indexOf hole", h.indexOf(undefined), -1);
		check("indexOf sparse", s.indexOf(5), 5000);
		check("indexOf sparse undefined", s.indexOf(undefined), -1);
		check("indexOf generic", AP.indexOf.call(o, "a", 1), 3);
		check("lastIndexOf sparse", s.lastIndexOf(1), 0);
		check("lastIndexOf generic", AP.lastIndexOf.call(o, "a"), 3);
		check("lastIndexOf hole", h.lastIndexOf(undefined), -1);
		check("includes hole", h.includes(undefined), true);
		check("includes sparse undefined", s.includes(undefined), true);
		check("includes sparse", [s.includes(5), s.includes(7)], [true, false]);
		check("includes generic", AP.includes.call(o, "c"), true);

		seen = []; check("every", s.every((x, i) => { seen.push(i); return true }), true); check("every order", seen, [0, 5000]);
		check("every false", s.every(x => x < 5), false);
		check("every holey", h.every(x => x !== undefined), true);
		check("some", s.some(x => x === 5), true);
		check("some holey", h.some(x => x === undefined), false);

		check("reduce", s.reduce((a, b) => a + b), 6);
		check("reduce order", s.reduce((a, b, i) => a + "|" + i, ""), "|0|5000");
		check("reduce holey", h.reduce((a, b) => a + b), 4);
		check("reduce no initial", thrown(() => empty.reduce(a => a)), "TypeError:No initial value");
		check("reduce throws", thrown(() => s.reduce(() => { throw new RangeError("r") })), "RangeError:r");
		check("reduceRight order", s.reduceRight((a, b, i) => a + "|" + i, ""), "|5000|0");
		check("reduceRight", s.reduceRight((a, b) => a + "-" + b), "5-1");
		check("reduceRight no initial", thrown(() => empty.reduceRight(a => a)), "TypeError:No initial value");

		check("findIndex hole", h.findIndex(x => x === undefined), 1);
		check("find", h.find(x => x > 1), 3);
		check("find hole", s.find((x, i) => i === 3), undefined);
		check("find native", s.find(Boolean), 1);
		check("findIndex native", s.findIndex(Boolean), 0);
		check("findLast native", s.findLast(Boolean), 5);
		check("findLastIndex", s.findLastIndex(x => x === 1), 0);
		check("findLastIndex none", empty.findLastIndex(Boolean), -1);
		check("findIndex native sees undefined", empty.findIndex(String), 0);
		check("findLastIndex native sees undefined", empty.findLastIndex(String), 4);

		check("reverse generic", AP.reverse.call({length: 3, 0: "a", 2: "c"}), {0: "c", 2: "a", length: 3});
		check("reverse one-sided", AP.reverse.call({length: 3, 0: "a"}), {2: "a", length: 3});
		const r = sparse(); r.reverse();
		check("reverse sparse", [r[10000], r[5000], 0 in r, r.length], [1, 5, false, 10001]);

		const so = {length: 3, 0: "a", 2: "c"};
		check("shift generic", AP.shift.call(so), "a"); check("shift generic rest", so, {1: "c", length: 2});
		const sh = sparse();
		check("shift sparse", sh.shift(), 1);
		check("shift sparse rest", [sh[4999], 5000 in sh, sh.length], [5, false, 10000]);

		check("copyWithin generic", AP.copyWithin.call({length: 5, 0: "a", 3: "d"}, 0, 3), {0: "d", 3: "d", length: 5});
		const cw = sparse(); cw.copyWithin(0, 5000);
		check("copyWithin sparse", [cw[0], 5000 in cw, cw.length], [5, false, 10001]);

		c.checks = checks;
		c.fails = fails;
		return c;
	}`, catalog.Config{}, "sample")
	if err != nil || got.Error != nil {
		t.Fatalf("script: %v, %v", deref(got.Error), err)
	}
	if fails := got.Config["fails"].([]any); len(fails) != 0 || got.Config["checks"] != int64(48) {
		t.Fatalf("%v checks, failures: %v", got.Config["checks"], fails)
	}
}

// A large, ordinary override is untouched by the guards and the budget.
func TestScriptLargeOrdinaryOverrideSucceeds(t *testing.T) {
	proxies := make([]any, 2000)
	for i := range proxies {
		proxies[i] = catalog.Config{"name": fmt.Sprintf("node-%04d", i), "type": "ss", "server": fmt.Sprintf("relay-%d.invalid", i),
			"port": int64(10000 + i), "cipher": "aes-128-gcm", "password": "synthetic"}
	}
	rules := make([]any, 5000)
	for i := range rules {
		rules[i] = fmt.Sprintf("DOMAIN-SUFFIX,site-%d.invalid,Group", i)
	}
	config := catalog.Config{"proxies": proxies, "rules": rules}
	got, err := Run(t.Context(), `function main(config, profile) {
		const keep = config.proxies.filter(p => p.port % 2 === 0)
			.map(p => ({...p, name: "[" + profile + "] " + p.name.padStart(12, "-")}))
			.sort((a, b) => b.port - a.port);
		const names = keep.map(p => p.name);
		config.proxies = keep;
		config["proxy-groups"] = [{name: "Group", type: "select", proxies: names}];
		config.rules = config.rules.map(r => r.replace(",Group", ",DIRECT")).concat(["MATCH,Group"]);
		config.summary = names.join("\n").length + ":" + "=".repeat(40) + JSON.stringify(keep.slice(0, 3)).length;
		config.buffer = Array.from(new Uint8Array(new ArrayBuffer(1024)).fill(7)).reduce((a, b) => a + b, 0);
		config.filled = new Array(5000).fill(0).length;
		return config;
	}`, config, "big")
	if err != nil || got.Error != nil {
		t.Fatalf("ordinary override rejected: %v, %v", got.Error, err)
	}
	if n := len(got.Config["proxies"].([]any)); n != 1000 {
		t.Fatalf("kept %d proxies", n)
	}
	if n := len(got.Config["rules"].([]any)); n != 5001 || got.Config["buffer"] != int64(7168) || got.Config["filled"] != int64(5000) {
		t.Fatalf("rules %d, buffer %v, filled %v", n, got.Config["buffer"], got.Config["filled"])
	}
}

// The guards keep the standard behavior of everything they wrap.
func TestScriptGuardsKeepStandardBehavior(t *testing.T) {
	got, err := Run(t.Context(), `function main(c) {
		class List extends Array {}
		const list = List.from([3, 1, 2]);
		c.results = [
			"ab".repeat(3), "7".padStart(3, "0"), "7".padEnd(3), [1, [2, 3]].join("-"), [1, 2].toString(),
			Array.prototype.join.call({length: 2, 0: "a", 1: "b"}, "+"), [0, 0, 0, 0].fill(9, 1, -1).join(""),
			Array(3).length, Array(1, 2).length, Array.from("abc").join(""), Array.from([1, 2], x => x * 2).join(),
			list instanceof List, list.map(x => x) instanceof List, [] instanceof Array, Array.isArray(new Array(2)),
			new Uint16Array([1, 2, 3]).join(), new Uint8Array(new ArrayBuffer(8), 2, 4).length,
			Float32Array.from([1.5]).join(), new Int8Array(new Int8Array([5, 6])).join(":"),
			JSON.stringify({b: 1, a: [1, undefined]}), JSON.stringify({a: 1, b: 2}, ["b"]), JSON.stringify([1], null, 1),
			"x".repeat.name, String.prototype.repeat.length, Object.keys(String.prototype).length,
		];
		try { "x".repeat(-1) } catch (e) { c.results.push(e instanceof RangeError) }
		try { new ArrayBuffer(-1) } catch (e) { c.results.push(e instanceof RangeError) }
		try { ArrayBuffer(8) } catch (e) { c.results.push(e instanceof TypeError) }
		try { String.prototype.repeat.call(null, 1) } catch (e) { c.results.push(e instanceof TypeError) }
		return c;
	}`, catalog.Config{}, "sample")
	want := []any{"ababab", "007", "7  ", "1-2,3", "1,2", "a+b", "0990", int64(3), int64(2), "abc", "2,4",
		true, true, true, true, "1,2,3", int64(4), "1.5", "5:6", `{"b":1,"a":[1,null]}`, `{"b":2}`, "[\n 1\n]",
		"repeat", int64(1), int64(0), true, true, true, true}
	if err != nil || got.Error != nil || !reflect.DeepEqual(got.Config["results"], want) {
		t.Fatalf("got %#v (%v), %v\nwant %#v", got.Config["results"], deref(got.Error), err, want)
	}
}

// One script runs at a time; a waiting call follows its own context.
func TestScriptRunsOneAtATimeAndWaitsWithinItsContext(t *testing.T) {
	scriptSlot <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, "function main(c) { return c }", catalog.Config{}, "sample")
	<-scriptSlot
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for a slot = %v, want the caller's deadline", err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	running, peak := 0, 0
	for range 4 {
		wg.Go(func() {
			got, err := Run(t.Context(), `function main(c) { const end = Date.now() + 20; while (Date.now() < end) {} return c }`, catalog.Config{}, "sample")
			if err != nil || got.Error != nil {
				t.Errorf("concurrent run: %v, %v", got.Error, err)
			}
		})
	}
	// Watch the slot itself: never more than one holder.
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	for {
		select {
		case <-done:
			if peak > 1 {
				t.Fatalf("%d scripts ran at once", peak)
			}
			return
		default:
			mu.Lock()
			running = len(scriptSlot)
			peak = max(peak, running)
			mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// The monitor has exited, not just been told to, when stop returns. With
// one P the stopped goroutine cannot run until this one blocks, so only a
// stop that waits for it sees the count drop.
func TestAllocationMonitorHasExitedWhenStopReturns(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	every := allocSampleEvery
	allocSampleEvery = time.Hour
	defer func() { allocSampleEvery = every }()
	var over atomic.Bool
	before := runtime.NumGoroutine()
	stop := watchAllocations(goja.New(), &over)
	if n := runtime.NumGoroutine(); n != before+1 {
		t.Fatalf("goroutines %d, want %d while watching", n, before+1)
	}
	stop()
	if n := runtime.NumGoroutine(); n != before {
		t.Fatalf("goroutines %d after stop, want %d", n, before)
	}
	stop() // and stopping twice is harmless
}
