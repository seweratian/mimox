package controlplane

import (
	"bytes"
	"encoding/json"
	"errors"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const controlplaneModule = "github.com/seweratian/mimox/controlplane"

func TestControlplaneDependencyIsolation(t *testing.T) {
	// The transitive graph includes SQLite's legitimate platform internals.
	// Reject upstream engines and old repository code throughout the graph,
	// then check direct imports (including inactive build-tagged files).
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json=ImportPath,Deps", "./...")
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("go list -deps: %v\n%s", err, exit.Stderr)
		}
		t.Fatalf("go list -deps: %v", err)
	}
	own := make(map[string]bool)
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var pkg struct {
			ImportPath string
			Deps       []string
		}
		err := dec.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("decode go list: %v", err)
		}
		path := pkg.ImportPath
		if withinPackage(path, controlplaneModule) {
			own[path] = true
		}
		if (withinPackage(path, "github.com/seweratian/mimox") && !withinPackage(path, controlplaneModule)) ||
			withinPackage(path, "github.com/metacubex/mihomo") || withinPackage(path, "github.com/xtls/xray-core") ||
			withinPackage(path, "github.com/dop251/goja_nodejs") {
			t.Errorf("control plane transitively imports %q", path)
		}
		for _, layer := range []string{"catalog", "policy", "compiler", "archive", "session"} {
			if withinPackage(path, controlplaneModule+"/"+layer) &&
				slices.ContainsFunc(pkg.Deps, func(dep string) bool { return withinPackage(dep, "github.com/dop251/goja") }) {
				t.Errorf("business package %q transitively imports goja", path)
			}
		}
		// The privileged gateway helper stays small enough to audit alone:
		// no catalog, compiler, archive, API, engines, scripts or crypto.
		if path == controlplaneModule+"/cmd/mimox-gateway" {
			forbidden := []string{"catalog", "policy", "compiler", "archive", "api",
				"adapter/scriptjs", "adapter/stockengine", "adapter/remote"}
			for _, dep := range pkg.Deps {
				for _, layer := range forbidden {
					if withinPackage(dep, controlplaneModule+"/"+layer) {
						t.Errorf("mimox-gateway transitively imports %q", dep)
					}
				}
				if withinPackage(dep, "modernc.org/sqlite") || withinPackage(dep, "github.com/dop251/goja") ||
					withinPackage(dep, "golang.org/x/crypto") {
					t.Errorf("mimox-gateway transitively imports %q", dep)
				}
			}
		}
		// The CLI is a thin protocol client: it must not link the server's
		// database, script engine or archive cryptography.
		if path == controlplaneModule+"/cmd/mimoxctl" {
			for _, dep := range pkg.Deps {
				if withinPackage(dep, "modernc.org/sqlite") || withinPackage(dep, "github.com/dop251/goja") ||
					withinPackage(dep, "golang.org/x/crypto") {
					t.Errorf("mimoxctl transitively imports %q", dep)
				}
			}
		}
	}
	for _, layer := range []string{"catalog", "policy", "compiler", "archive", "session", "selectpath", "adapter/scheduler", "adapter/scriptjs", "adapter/capture", "adapter/androidhost", "adapter/command", "adapter/openwrt", "adapter/remote", "adapter/statefile", "adapter/stockengine", "adapter/winsvc", "api", "api/wire", "daemon", "cmd/mimoxd", "cmd/mimoxctl", "cmd/mimox-android", "cmd/mimox-gateway"} {
		if !own[controlplaneModule+"/"+layer] {
			t.Errorf("go list did not inspect %s", layer)
		}
	}

	files := token.NewFileSet()
	err = filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != "." && (strings.HasPrefix(entry.Name(), ".") ||
				entry.Name() == "vendor" || entry.Name() == "testdata" ||
				// A patched copy of a dependency, its own module; go list
				// above still checks what the control plane imports from it.
				path == "third_party") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			return err
		}
		for _, item := range file.Imports {
			importPath, err := strconv.Unquote(item.Path.Value)
			if err != nil {
				return err
			}
			if importPath == "C" {
				// cgo is the Android library's JNI glue and nothing else.
				if !strings.HasPrefix(filepath.ToSlash(path), "cmd/mimox-android/") || !requiresAndroidCgo(file) {
					t.Errorf("%s imports \"C\" outside an android && cgo file of cmd/mimox-android", files.Position(item.Pos()))
				}
				continue
			}
			if !allowedDirectImport(filepath.ToSlash(path), importPath) {
				t.Errorf("%s directly imports %q", files.Position(item.Pos()), importPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("inspect module imports: %v", err)
	}
}

// requiresAndroidCgo reports whether the file's //go:build constraint is
// false whenever the target is not android or cgo is disabled.
func requiresAndroidCgo(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() > file.Package {
			break
		}
		for _, line := range group.List {
			if !constraint.IsGoBuild(line.Text) {
				continue
			}
			expr, err := constraint.Parse(line.Text)
			if err != nil {
				return false
			}
			without := func(tag string) bool {
				return !expr.Eval(func(t string) bool { return t != tag })
			}
			return without("android") && without("cgo")
		}
	}
	return false
}

func TestRequiresAndroidCgo(t *testing.T) {
	for source, want := range map[string]bool{
		"//go:build android && cgo\n\npackage main\n":          true,
		"//go:build cgo && android && arm64\n\npackage main\n": true,
		"//go:build android\n\npackage main\n":                 false,
		"//go:build android || cgo\n\npackage main\n":          false,
		"//go:build !(android && cgo)\n\npackage main\n":       false,
		"package main\n\n//go:build android && cgo\n":          false,
		"package main\n": false,
	} {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", source, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		if got := requiresAndroidCgo(file); got != want {
			t.Errorf("%q: requiresAndroidCgo = %v", source, got)
		}
	}
}

func withinPackage(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func allowedDirectImport(source, imported string) bool {
	if withinPackage(imported, "github.com/dop251/goja") {
		return strings.HasPrefix(source, "adapter/scriptjs/")
	}
	if withinPackage(imported, "github.com/dop251/goja_nodejs") {
		return false
	}
	layer, _, _ := strings.Cut(source, "/")
	outer := layer == "adapter" || layer == "api" || layer == "daemon" || layer == "cmd"
	if layer == "archive" && withinPackage(imported, "golang.org/x/crypto") {
		return true
	}
	// UTS #46 for the native DNS query, and nowhere else.
	if imported == "golang.org/x/net/idna" {
		return source == "api/diagnostics.go"
	}
	// mihomo's own regular expressions, for the names a provider gives its
	// nodes, and nowhere else.
	if withinPackage(imported, "github.com/dlclark/regexp2/v2") {
		return source == "catalog/provider_node.go"
	}
	if layer == "adapter" && (withinPackage(imported, "golang.org/x/sys/windows") || withinPackage(imported, "golang.org/x/sys/unix")) {
		return true
	}
	if withinPackage(imported, controlplaneModule) {
		// Shared fixtures: any test may use them, no product code may.
		if withinPackage(imported, controlplaneModule+"/internal/catalogtest") {
			return strings.HasSuffix(source, "_test.go")
		}
		dep, _, _ := strings.Cut(strings.TrimPrefix(imported, controlplaneModule+"/"), "/")
		switch layer {
		case "catalog", "selectpath":
			return dep == layer
		case "session":
			return dep == layer || dep == "selectpath"
		case "archive", "policy", "internal":
			return dep == layer || dep == "catalog"
		case "compiler":
			return dep == "catalog" || dep == "policy" || dep == "compiler" || dep == "selectpath"
		default:
			return outer || layer == "isolation_test.go"
		}
	}
	if imported == "github.com/mattn/go-sqlite3" {
		return source == "catalog/driver_android.go"
	}
	if slices.Contains([]string{"modernc.org/sqlite", "go.yaml.in/yaml/v3"}, imported) {
		return layer != "session"
	}
	domain, _, _ := strings.Cut(imported, "/")
	// Asks the pinned Xray whether it takes the outbounds policy builds.
	if source == "policy/xray_engine_test.go" && imported == "os/exec" {
		return true
	}
	if imported == "os/exec" || imported == "os/signal" || imported == "syscall" {
		return outer || layer == "isolation_test.go"
	}
	if layer == "session" && (domain == "os" || domain == "net" || imported == "path/filepath") {
		return false
	}
	return !strings.Contains(domain, ".") &&
		!slices.Contains([]string{"C", "syscall", "plugin"}, domain) &&
		imported != "runtime/cgo"
}
