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
	cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-json=ImportPath", "./...")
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
		var pkg struct{ ImportPath string }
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
			withinPackage(path, "github.com/metacubex/mihomo") || withinPackage(path, "github.com/xtls/xray-core") {
			t.Errorf("control plane transitively imports %q", path)
		}
	}
	for _, layer := range []string{"catalog", "policy", "compiler", "archive"} {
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
	layer, _, _ := strings.Cut(source, "/")
	if layer == "archive" && withinPackage(imported, "golang.org/x/crypto") {
		return true
	}
	if withinPackage(imported, controlplaneModule) {
		dependency, _, _ := strings.Cut(strings.TrimPrefix(imported, controlplaneModule+"/"), "/")
		return layer != "catalog" && layer != "policy" && layer != "archive" ||
			dependency == "catalog" || (layer == "policy" && dependency == "policy")
	}
	if slices.Contains([]string{"modernc.org/sqlite", "go.yaml.in/yaml/v3"}, imported) {
		return true
	}
	domain, _, _ := strings.Cut(imported, "/")
	return !strings.Contains(domain, ".") &&
		!slices.Contains([]string{"C", "syscall", "plugin"}, domain) &&
		imported != "runtime/cgo"
}
