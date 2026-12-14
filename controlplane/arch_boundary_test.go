package controlplane_test

import (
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
// upstream engine packages.
func TestArchitectureImportBoundaries(t *testing.T) {
	allowed := map[string]map[string]bool{
		"catalog":  {},
		"policy":   {"catalog": true},
		"compiler": {"catalog": true, "policy": true},
		"session":  {},
		"archive":  {"catalog": true},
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
