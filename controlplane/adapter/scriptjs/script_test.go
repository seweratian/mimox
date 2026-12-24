package scriptjs

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestRunCopiesInputAndAcceptsAsyncMain(t *testing.T) {
	config := catalog.Config{"nested": []any{catalog.Config{"port": 443}}}
	got, err := Run(t.Context(), `
		const safeJSON = JSON;
		JSON = null;
		Array = null;
		async function main(config, profileName) {
			config.nested[0].port = await Promise.resolve(8443);
			config.profile = profileName;
			console.warn("changed", {port: config.nested[0].port});
			console.info(Symbol("sample-symbol"));
			return config;
		}
	`, config, "sample")
	if err != nil || got.Error != nil {
		t.Fatalf("run: %v (%+v)", err, got.Error)
	}
	want := catalog.Config{"nested": []any{catalog.Config{"port": int64(8443)}}, "profile": "sample"}
	if !reflect.DeepEqual(got.Config, want) {
		t.Fatalf("unexpected result %+v", got)
	}
	if want := []string{`changed {"port":8443}`, "sample-symbol"}; !slices.Equal(got.Output, want) {
		t.Fatalf("console = %q, want %q", got.Output, want)
	}
	if want := (catalog.Config{"nested": []any{catalog.Config{"port": 443}}}); !reflect.DeepEqual(config, want) {
		t.Fatalf("input changed: %+v", config)
	}
}

func TestConsoleOutput(t *testing.T) {
	got, err := Run(t.Context(), `
		const loop = {}; loop.self = loop;
		console.log("a", 1, null, undefined, [1, {b: 2}]);
		console.error(new TypeError("bad"));
		console.log(function f() {});
		console.log();
		console.log(loop);
		function main() { console.log("before"); throw "stop"; }
	`, catalog.Config{}, "sample")
	if err != nil || got.Error == nil {
		t.Fatalf("run: %v %+v", err, got)
	}
	want := []string{`a 1 null undefined [1,{"b":2}]`, "TypeError: bad", "function f() {}", "", "", "before"}
	if len(got.Output) != len(want) || !strings.Contains(got.Output[4], "circular") {
		t.Fatalf("console = %q", got.Output)
	}
	got.Output[4] = ""
	if !slices.Equal(got.Output, want) {
		t.Fatalf("console = %q, want %q", got.Output, want)
	}

	got, err = Run(t.Context(), `function main(c) { for (let i = 0; i < 1000; i++) console.log("x".repeat(9000)); return c }`, catalog.Config{}, "sample")
	size := 0
	for _, line := range got.Output {
		size += len(line)
	}
	if err != nil || got.Error != nil || size > maxOutputBytes || got.Output[len(got.Output)-1] != "…" {
		t.Fatalf("%d lines of %d bytes, %v %v", len(got.Output), size, err, got.Error)
	}
}

func TestRunInterruptsScriptAndRespectsCallerDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, script string
	}{
		{"top level", `while (true) {} function main(c) { return c }`},
		{"main", `function main(c) { while (true) {} }`},
		{"console", `function main() { try { console.log({toJSON() { while (true) {} }}) } catch (e) {} while (true) {} }`},
		{"output serialization", `function main(c) { return {toJSON() { while (true) {} }} }`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
			defer cancel()
			got, err := Run(ctx, tc.script, catalog.Config{}, "sample")
			if !errors.Is(err, context.DeadlineExceeded) || got.Config != nil {
				t.Fatalf("expected caller deadline, got %+v, %v", got, err)
			}
		})
	}
	got, err := Run(t.Context(), `function main() { while (true) {} }`, catalog.Config{}, "sample")
	if err != nil || got.Error == nil || !strings.Contains(*got.Error, "longer than") || got.Config != nil {
		t.Fatalf("expected script timeout, got %+v, %v", got, err)
	}
}

func TestRunReportsInvalidScripts(t *testing.T) {
	for _, tc := range []struct {
		name, script, contains string
	}{
		{"syntax", "function main( {", "SyntaxError"},
		{"runtime", `function main() { throw new Error("broken override") }`, "broken override"},
		{"missing main", `let value = 42`, "define function main"},
		{"scalar return", `function main(){ return 1 }`, "return the config object"},
		{"array return", `function main(){ return [] }`, "return the config object"},
		{"rejected", `async function main(){ throw "not accepted" }`, "main rejected: not accepted"},
		{"unsettled", `function main(){ return new Promise(() => {}) }`, "never settled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Run(t.Context(), tc.script, catalog.Config{}, "sample")
			if err != nil || got.Error == nil || !strings.Contains(*got.Error, tc.contains) || got.Config != nil {
				t.Fatalf("expected error containing %q, got %+v, %v", tc.contains, got, err)
			}
		})
	}
}

func TestRunHasNoHostCapabilities(t *testing.T) {
	got, err := Run(t.Context(), `
		function main(c) {
			const realm = Function("return this")();
			for (const name of ["require", "process", "module", "fetch", "XMLHttpRequest", "WebSocket", "setTimeout", "Deno", "Bun"]) {
				if (realm[name] !== undefined) throw new Error("exposed: " + name);
			}
			return c;
		}
	`, catalog.Config{}, "sample")
	if err != nil || got.Error != nil || got.Config == nil {
		t.Fatalf("sandbox: %+v, %v", got, err)
	}
}

func TestRunDisablesSourceMapFileAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private.map")
	data := `{"version":3,"sources":["private-source.js"],"names":[],"mappings":"AAAA"}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	// A filesystem loader would substitute private-source.js in the stack.
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	mapURL := (&url.URL{Scheme: "file", Path: path}).String()
	got, err := Run(t.Context(), `function main() { throw new Error("sandbox test") }
//# sourceMappingURL=`+mapURL, catalog.Config{}, "sample")
	if err != nil || got.Error == nil || !strings.Contains(*got.Error, "override.js") || strings.Contains(*got.Error, "private-source.js") {
		t.Fatalf("expected unmapped error, got %+v, %v", got, err)
	}
}

func TestRunIsolatesRuntimes(t *testing.T) {
	for range 2 {
		got, err := Run(t.Context(), `
			if (typeof leaked !== "undefined") throw new Error("shared runtime");
			globalThis.leaked = true;
			function main(c) { return c; }
		`, catalog.Config{}, "sample")
		if err != nil || got.Error != nil {
			t.Fatalf("run: %v (%+v)", err, got.Error)
		}
	}
}
