package scriptjs

import (
	"context"
	"errors"
	"fmt"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
)

// A script's memory is bounded four ways. One script runs at a time, so
// the process-wide allocation count below is, in practice, the script's.
// No string may grow past the output limit: the patched Goja in
// third_party/goja throws RangeError instead of building it. Built-ins
// that allocate a large array or buffer in one Go call, where Interrupt
// cannot reach, refuse sizes past fixed caps before allocating. Everything
// else is caught by the monitor, which interrupts the script once it has
// allocated maxScriptAllocBytes.
var (
	// maxScriptAllocBytes is what one script, its output serialization
	// included, may allocate. A variable only so tests can lower it.
	maxScriptAllocBytes uint64 = 64 << 20
	allocSampleEvery           = 2 * time.Millisecond
)

const (
	maxBufferBytes = 8 << 20 // bytes one ArrayBuffer or typed array may hold
	maxArrayLength = 1 << 20 // elements one Array(n), Array.from, fill or join may cover
)

// A string longer than the output may hold is of no use to a script, and
// at two bytes a code unit stays well inside the allocation budget.
func init() { goja.MaxStringLength = maxConfigBytes }

var errScriptMemoryLimit = errors.New("script exceeded memory limit")

// scriptSlot admits one script at a time.
var scriptSlot = make(chan struct{}, 1)

func acquireScriptSlot(ctx context.Context) error {
	select {
	case scriptSlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseScriptSlot() { <-scriptSlot }

const heapAllocsMetric = "/gc/heap/allocs:bytes"

func heapAllocs() uint64 {
	sample := []metrics.Sample{{Name: heapAllocsMetric}}
	metrics.Read(sample)
	return sample[0].Value.Uint64()
}

// watchAllocations interrupts vm and sets over once the process has
// allocated maxScriptAllocBytes since the call. The returned stop is safe
// to call more than once and returns only after the monitor has exited.
func watchAllocations(vm *goja.Runtime, over *atomic.Bool) (stop func()) {
	base := heapAllocs()
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(allocSampleEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				if heapAllocs()-base > maxScriptAllocBytes {
					over.Store(true)
					vm.Interrupt(errScriptMemoryLimit)
					return
				}
			}
		}
	})
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		wg.Wait()
	}
}

// memoryGuards replaces, before any script runs, the built-ins that can
// allocate a large array or buffer in a single Go call. Each converts its
// arguments once, checks the size and hands the converted values on, so a
// valueOf cannot pass the check with one size and allocate with another.
// The originals stay reachable only inside this closure.
const memoryGuards = `(function (maxBytes, maxLength) {
"use strict";
const {construct, apply} = Reflect, define = Object.defineProperty, create = Object.create;
const ProxyCtor = Proxy, Err = RangeError, TypeErr = TypeError, ObjectCtor = Object, isArray = Array.isArray;
const trunc = Math.trunc, min = Math.min, max = Math.max;
const iterator = Symbol.iterator, hasInstance = Symbol.hasInstance, global = globalThis;
const isPrototypeOf = Object.prototype.isPrototypeOf;
const limit = () => new Err("script memory limit exceeded");
const integer = v => { const n = trunc(+v); return n === n ? n : 0 };
const length = v => { const n = integer(v); return n > 0 ? min(n, 2 ** 53 - 1) : 0 };
const method = (owner, name, fn) => define(owner, name, {value: fn, writable: true, configurable: true, enumerable: false});
// An array-like whose length was read once: its elements are still read
// through it, but its length can no longer change between check and use.
const fixed = (o, n) => create(o, {length: {value: n}});

// join and toLocaleString visit every index up to length, holes included,
// in one Go loop; the string they build is bounded by Goja itself.
const guardJoin = (proto, lengthOf, hold) => {
	const join = proto.join, toLocale = proto.toLocaleString;
	method(proto, "join", {join(separator) {
		const n = lengthOf(this);
		if (n > maxLength) throw limit();
		return apply(join, hold(this, n), [separator]);
	}}.join);
	method(proto, "toLocaleString", {toLocaleString(...args) {
		if (lengthOf(this) > maxLength) throw limit();
		return apply(toLocale, this, args);
	}}.toLocaleString);
};
const arrays = Array.prototype, from = Array.from;
guardJoin(arrays, o => o == null ? 0 : length(ObjectCtor(o).length),
	(o, n) => isArray(o) || o == null ? o : fixed(ObjectCtor(o), n));
method(arrays, "fill", {fill(value, start, end) {
	if (this == null) throw new TypeErr("Array.prototype.fill called on null or undefined");
	const o = ObjectCtor(this), n = length(o.length);
	const at = (v, d) => { const i = v === undefined ? d : integer(v); return i < 0 ? max(n + i, 0) : min(i, n) };
	let k = at(start, 0);
	const last = at(end, n);
	if (last - k > maxLength) throw limit();
	for (; k < last; k++) o[k] = value;
	return o;
}}.fill);
method(Array, "from", {from(items, ...rest) {
	if (items != null && typeof ObjectCtor(items)[iterator] !== "function") {
		const n = length(ObjectCtor(items).length);
		if (n > maxLength) throw limit();
		items = fixed(ObjectCtor(items), n);
	}
	return apply(from, this, [items, ...rest]);
}}.from);

// Constructors become proxies that check their arguments; each prototype's
// constructor points at the proxy, so no instance leads back to the original.
const guard = (Target, check) => {
	const guarded = new ProxyCtor(Target, {
		construct: (t, args, newTarget) => construct(t, check(args), newTarget === guarded ? t : newTarget),
		apply: (t, self, args) => apply(t, self, check(args)),
	});
	method(Target.prototype, "constructor", guarded);
	method(global, Target.name, guarded);
	// A proxy has no instanceof of its own here: give it the ordinary one,
	// read from this, so subclasses answer for their own prototype.
	define(Target, hasInstance, {value: {[hasInstance](v) {
		return (typeof v === "object" && v !== null || typeof v === "function") && apply(isPrototypeOf, this.prototype, [v]);
	}}[hasInstance], configurable: true});
};
guard(Array, args => {
	if (args.length === 1 && typeof args[0] === "number" && args[0] > maxLength) throw limit();
	return args;
});
const index = v => v === undefined ? 0 : integer(v);
guard(ArrayBuffer, args => {
	const n = index(args[0]);
	if (n > maxBytes) throw limit();
	return [n, ...args.slice(1)];
});
const viewLength = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(Uint8Array.prototype), "length").get;
const bufferLength = Object.getOwnPropertyDescriptor(ArrayBuffer.prototype, "byteLength").get;
const is = (getter, o) => { try { apply(getter, o, []); return true } catch { return false } };
guardJoin(Object.getPrototypeOf(Uint8Array.prototype), o => apply(viewLength, o, []), o => o);
for (const name of ["Int8Array", "Uint8Array", "Uint8ClampedArray", "Int16Array", "Uint16Array", "Int32Array",
	"Uint32Array", "Float16Array", "Float32Array", "Float64Array", "BigInt64Array", "BigUint64Array"]) {
	const Typed = global[name];
	if (typeof Typed !== "function") continue;
	const size = Typed.BYTES_PER_ELEMENT;
	guard(Typed, args => {
		const a = args[0];
		if (a === null || (typeof a !== "object" && typeof a !== "function")) {
			const n = index(a);
			if (n * size > maxBytes) throw limit();
			return [n];
		}
		if (is(viewLength, a)) {
			if (apply(viewLength, a, []) * size > maxBytes) throw limit();
			return args;
		}
		if (is(bufferLength, a) || typeof a[iterator] === "function") return args; // a view, or iterated in script time
		const n = length(a.length);
		if (n * size > maxBytes) throw limit();
		return [fixed(a, n)];
	});
}
})`

func installMemoryGuards(vm *goja.Runtime) error {
	install, err := vm.RunScript("mimox-memory-guards.js", memoryGuards)
	if err != nil {
		return fmt.Errorf("compile script memory guards: %w", err)
	}
	fn, ok := goja.AssertFunction(install)
	if !ok {
		return errors.New("script memory guards did not compile to a function")
	}
	if _, err := fn(goja.Undefined(), vm.ToValue(maxBufferBytes), vm.ToValue(maxArrayLength)); err != nil {
		return fmt.Errorf("install script memory guards: %w", err)
	}
	return nil
}
