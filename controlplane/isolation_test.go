package controlplane

import (
	"bytes"
	"encoding/json"
	"errors"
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
	for _, layer := range []string{"catalog", "policy", "compiler", "archive", "session", "adapter/scheduler", "adapter/scriptjs", "adapter/capture", "adapter/command", "adapter/openwrt", "adapter/statefile", "adapter/stockengine", "api", "api/wire", "cmd/mimoxd", "cmd/mimoxctl"} {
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
				entry.Name() == "vendor" || entry.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, item := range file.Imports {
			importPath, err := strconv.Unquote(item.Path.Value)
			if err != nil {
				return err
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
	outer := layer == "adapter" || layer == "api" || layer == "cmd"
	if layer == "archive" && withinPackage(imported, "golang.org/x/crypto") {
		return true
	}
	if layer == "adapter" && (withinPackage(imported, "golang.org/x/sys/windows") || withinPackage(imported, "golang.org/x/sys/unix")) {
		return true
	}
	if withinPackage(imported, controlplaneModule) {
		dep, _, _ := strings.Cut(strings.TrimPrefix(imported, controlplaneModule+"/"), "/")
		switch layer {
		case "catalog", "session":
			return dep == layer
		case "archive", "policy":
			return dep == layer || dep == "catalog"
		case "compiler":
			return dep == "catalog" || dep == "policy" || dep == "compiler"
		default:
			return outer || layer == "isolation_test.go"
		}
	}
	if slices.Contains([]string{"modernc.org/sqlite", "go.yaml.in/yaml/v3"}, imported) {
		return layer != "session"
	}
	domain, _, _ := strings.Cut(imported, "/")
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
