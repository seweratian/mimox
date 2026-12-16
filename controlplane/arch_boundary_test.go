package controlplane_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestArchitectureImportBoundaries enforces ARCHITECTURE.md §2: core business
// packages (catalog, policy, compiler, session, archive) must stay pure and
// never depend on adapters, API handlers, entrypoints, legacy core/, or
// upstream engine packages. selectpath is a pure leaf the session (the
// globe's path select) and the compiler (the preferred node) share; it
// depends on nothing.
func TestArchitectureImportBoundaries(t *testing.T) {
	allowed := map[string]map[string]bool{
		"catalog":    {},
		"policy":     {"catalog": true},
		"compiler":   {"catalog": true, "policy": true, "selectpath": true},
		"session":    {"selectpath": true},
		"selectpath": {},
		"archive":    {"catalog": true},
	}
	const cpPrefix = "github.com/seweratian/mimox/controlplane/"
	forbiddenPrefixes := []string{
		"github.com/seweratian/mimox/core",
		"github.com/metacubex/mihomo",
		"github.com/xtls/xray-core",
	}

	fset := token.NewFileSet()
	for pkg, permitted := range allowed {
		err := filepath.WalkDir(pkg, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Errorf("parse %s: %v", path, err)
				return nil
			}
			for _, spec := range file.Imports {
				imp := strings.Trim(spec.Path.Value, `"`)
				for _, bad := range forbiddenPrefixes {
					if imp == bad || strings.HasPrefix(imp, bad+"/") {
						t.Errorf("%s imports forbidden package %q", path, imp)
					}
				}
				if sub, ok := strings.CutPrefix(imp, cpPrefix); ok {
					top := strings.Split(sub, "/")[0]
					if !permitted[top] {
						t.Errorf("architecture boundary violation: %s (layer %q) imports %q", path, pkg, imp)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", pkg, err)
		}
	}
}

// TestAdapterImportBoundaries keeps the platform engine adapters apart: the
// desktop stock engine and the Android host share code only through the
// neutral adapter/shared layer, which in turn imports no platform adapter.
func TestAdapterImportBoundaries(t *testing.T) {
	const adapterPrefix = "github.com/seweratian/mimox/controlplane/adapter/"
	forbidden := map[string][]string{
		"adapter/androidhost": {"stockengine"},
		"adapter/stockengine": {"androidhost"},
		"adapter/shared":      {"androidhost", "stockengine", "openwrt", "winsvc", "capture"},
	}
	fset := token.NewFileSet()
	for dir, banned := range forbidden {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Errorf("parse %s: %v", path, err)
				return nil
			}
			for _, spec := range file.Imports {
				sub, ok := strings.CutPrefix(strings.Trim(spec.Path.Value, `"`), adapterPrefix)
				if !ok {
					continue
				}
				for _, b := range banned {
					if sub == b || strings.HasPrefix(sub, b+"/") {
						t.Errorf("adapter boundary violation: %s imports adapter/%s", path, sub)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
}

// TestValidationLayers keeps the four validation layers of §5.3 apart. The
// catalog checks storage integrity and never compiles (enforced above); the
// compiler checks what MimoX generates and never decides an engine question
// (TestCompilerLeavesTopologyToTheEngine in compiler); the coordinator
// imports no business package (above). Here: an adapter runs the engine's
// own check on what it renders, so it reads compiled output but never
// compiles or validates a source itself.
func TestValidationLayers(t *testing.T) {
	const compilerPath = "github.com/seweratian/mimox/controlplane/compiler"
	reads := map[string]bool{"Result": true, "SemanticPlan": true, "ScriptOutcome": true, "DecodeJSON": true}
	fset := token.NewFileSet()
	err := filepath.WalkDir("adapter", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			return nil
		}
		name := ""
		for _, spec := range file.Imports {
			if strings.Trim(spec.Path.Value, `"`) == compilerPath {
				name = "compiler"
				if spec.Name != nil {
					name = spec.Name.Name
				}
			}
		}
		if name == "" {
			return nil
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == name && !reads[sel.Sel.Name] {
					t.Errorf("%s uses compiler.%s: an adapter only reads compiled output", fset.Position(sel.Pos()), sel.Sel.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
