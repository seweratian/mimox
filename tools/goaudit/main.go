// Command goaudit lists Go code that no shipped program uses.
//
// It loads every program of a module for every platform that ships it and
// reports functions unreachable in all of them (rapid type analysis from
// main, init and cgo exports), and package-level constants, variables, types
// and untagged struct fields nothing refers to. Tests do not count as use:
// code only a test needs belongs in the test.
//
//	go run . -module ../../controlplane [-keep ../audit_keep.txt]
//
// The android builds use cgo and need CC to name an NDK compiler.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/callgraph/rta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

type build struct {
	goos string
	tags string
	// programs are the main packages shipped for goos.
	programs []string
}

const serviceTags = "with_gvisor,no_tailscale,no_easytier,no_zerotier,no_fake_tcp"

// builds follow the build scripts under tools/, core/ and controlplane/.
var builds = map[string][]build{
	"controlplane": {
		{goos: "windows", programs: []string{"cmd/mimoxd", "cmd/mimoxctl"}},
		{goos: "darwin", programs: []string{"cmd/mimoxd", "cmd/mimoxctl"}},
		{goos: "linux", programs: []string{"cmd/mimoxd", "cmd/mimoxctl"}},
		{goos: "linux", tags: "mimox_openwrt", programs: []string{"cmd/mimoxd", "cmd/mimoxctl", "cmd/mimox-gateway", "cmd/mimox-netexec"}},
		{goos: "android", tags: "sqlite_omit_load_extension", programs: []string{"cmd/mimox-android"}},
	},
	"core": {
		{goos: "windows", tags: serviceTags, programs: []string{"cmd/mimox-svc", "cmd/mimox-setup", "cmd/res2syso"}},
		{goos: "darwin", tags: serviceTags, programs: []string{"cmd/mimox-svc"}},
		{goos: "linux", tags: serviceTags, programs: []string{"cmd/mimox-svc"}},
		{goos: "android", tags: "cmfa," + serviceTags, programs: []string{"android"}},
	},
}

// item is one declaration, the same on every platform that compiles it.
type item struct {
	kind, name string
	used       bool
}

type audit struct {
	root  string // module directory
	items map[string]*item
}

func main() {
	log.SetFlags(0)
	module := flag.String("module", "", "directory of the module to audit")
	keep := flag.String("keep", "", "file of declarations to keep, with the reason")
	flag.Parse()
	root, err := filepath.Abs(*module)
	if err != nil {
		log.Fatal(err)
	}
	name := filepath.Base(root)
	if builds[name] == nil {
		log.Fatalf("no builds are known for module %q", name)
	}
	a := &audit{root: root, items: map[string]*item{}}
	for _, b := range builds[name] {
		if err := a.load(b); err != nil {
			log.Fatalf("%s: %v", b.goos, err)
		}
	}
	if !a.report(name, *keep) {
		os.Exit(1)
	}
}

func (a *audit) load(b build) error {
	arch, cgo := "amd64", "0"
	if b.goos == "android" {
		arch, cgo = "arm64", "1"
	}
	cfg := &packages.Config{
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Dir:  a.root,
		Env:  append(os.Environ(), "GOOS="+b.goos, "GOARCH="+arch, "CGO_ENABLED="+cgo),
	}
	if b.tags != "" {
		cfg.BuildFlags = []string{"-tags=" + b.tags}
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		return err
	}
	shipped := map[string]bool{}
	for _, p := range b.programs {
		shipped[p] = true
	}
	var programs, own []*packages.Package
	broken := false
	for _, p := range pkgs {
		dir := a.relative(p.Dir)
		if strings.HasPrefix(dir, "third_party/") || strings.HasSuffix(p.Name, "test") || p.Types == nil || len(p.Syntax) == 0 {
			continue
		}
		if p.Name == "main" && !shipped[dir] {
			continue // another platform's program, or a stub of one
		}
		for _, e := range p.Errors {
			log.Printf("%s: %v", b.goos, e)
			broken = true
		}
		own = append(own, p)
		if shipped[dir] {
			programs = append(programs, p)
		}
	}
	if broken {
		return fmt.Errorf("the module does not type-check")
	}
	if len(programs) != len(b.programs) {
		return fmt.Errorf("found %d of the programs %v", len(programs), b.programs)
	}
	for _, p := range own {
		a.declare(p)
	}
	a.refer(programs)
	a.reach(programs)
	return nil
}

func (a *audit) relative(path string) string {
	rel, err := filepath.Rel(a.root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// key names a position; cgo's rewritten files map back to their source.
func (a *audit) key(fset *token.FileSet, pos token.Pos) string {
	p := fset.Position(pos)
	return fmt.Sprintf("%s:%d:", a.relative(p.Filename), p.Line)
}

func (a *audit) add(fset *token.FileSet, id *ast.Ident, kind, name string) {
	if id.Name == "_" || strings.HasPrefix(id.Name, "_C") || strings.HasPrefix(id.Name, "_cgo") {
		return
	}
	key := a.key(fset, id.Pos()) + id.Name
	if strings.HasPrefix(key, "..") || filepath.IsAbs(key) {
		return // generated outside the module
	}
	if a.items[key] == nil {
		a.items[key] = &item{kind: kind, name: name}
	}
}

func (a *audit) declare(p *packages.Package) {
	pkg := a.relative(p.Dir)
	for _, f := range p.Syntax {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil && (d.Name.Name == "init" || d.Name.Name == "main") {
					continue
				}
				name := d.Name.Name
				if d.Recv != nil {
					name = receiver(d.Recv.List[0].Type) + "." + name
				}
				a.add(p.Fset, d.Name, "func", pkg+"."+name)
			case *ast.GenDecl:
				for _, s := range d.Specs {
					switch s := s.(type) {
					case *ast.ValueSpec:
						for _, id := range s.Names {
							a.add(p.Fset, id, d.Tok.String(), pkg+"."+id.Name)
						}
					case *ast.TypeSpec:
						a.add(p.Fset, s.Name, "type", pkg+"."+s.Name.Name)
						a.fields(p, pkg, s)
					}
				}
			}
		}
	}
}

// fields adds the untagged named fields: a tagged one is read by encoding.
// Windows files are left out: their structs mirror system layouts.
func (a *audit) fields(p *packages.Package, pkg string, s *ast.TypeSpec) {
	st, ok := s.Type.(*ast.StructType)
	if !ok || strings.HasSuffix(p.Fset.Position(s.Pos()).Filename, "_windows.go") {
		return
	}
	for _, f := range st.Fields.List {
		if f.Tag != nil {
			continue
		}
		for _, id := range f.Names {
			a.add(p.Fset, id, "field", pkg+"."+s.Name.Name+"."+id.Name)
		}
	}
}

func receiver(t ast.Expr) string {
	switch t := t.(type) {
	case *ast.StarExpr:
		return receiver(t.X)
	case *ast.IndexExpr:
		return receiver(t.X)
	case *ast.IndexListExpr:
		return receiver(t.X)
	case *ast.Ident:
		return t.Name
	}
	return "?"
}

// refer marks what the programs' packages mention.
func (a *audit) refer(programs []*packages.Package) {
	packages.Visit(programs, nil, func(p *packages.Package) {
		if !a.owns(p) {
			return
		}
		for id, obj := range p.TypesInfo.Uses {
			if _, ok := obj.(*types.Func); ok || !obj.Pos().IsValid() || strings.HasPrefix(id.Name, "_C") {
				continue // reach decides functions
			}
			a.mark(p.Fset, origin(obj))
		}
		// T{a, b} sets every field without naming one.
		for _, f := range p.Syntax {
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.CompositeLit)
				if !ok || len(lit.Elts) == 0 {
					return true
				}
				if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); keyed {
					return true
				}
				t := p.TypesInfo.TypeOf(lit)
				if ptr, ok := t.Underlying().(*types.Pointer); ok {
					t = ptr.Elem()
				}
				if st, ok := t.Underlying().(*types.Struct); ok {
					for f := range st.Fields() {
						a.mark(p.Fset, f)
					}
				}
				return true
			})
		}
	})
}

func origin(obj types.Object) types.Object {
	if v, ok := obj.(*types.Var); ok {
		return v.Origin()
	}
	return obj
}

func (a *audit) mark(fset *token.FileSet, obj types.Object) {
	if it := a.items[a.key(fset, obj.Pos())+obj.Name()]; it != nil {
		it.used = true
	}
}

func (a *audit) owns(p *packages.Package) bool {
	return !strings.HasPrefix(a.relative(p.Dir), "..") && !filepath.IsAbs(a.relative(p.Dir)) && p.Dir != ""
}

// reach marks the functions a program can call.
func (a *audit) reach(programs []*packages.Package) {
	prog, _ := ssautil.AllPackages(programs, ssa.InstantiateGenerics)
	prog.Build()
	var roots []*ssa.Function
	for _, p := range programs {
		sp := prog.Package(p.Types)
		roots = append(roots, sp.Func("init"), sp.Func("main"))
		for _, f := range p.Syntax {
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && exported(fn) {
					roots = append(roots, sp.Func(fn.Name.Name))
				}
			}
		}
	}
	for fn := range rta.Analyze(roots, false).Reachable {
		if o := fn.Origin(); o != nil {
			fn = o
		}
		if fn.Pos().IsValid() && fn.Syntax() != nil {
			if it := a.items[a.key(prog.Fset, fn.Pos())+fn.Name()]; it != nil {
				it.used = true
			}
		}
	}
}

// exported reports a cgo export: C or Java calls it.
func exported(d *ast.FuncDecl) bool {
	return d.Doc != nil && slices.ContainsFunc(d.Doc.List, func(c *ast.Comment) bool {
		return c.Text == "//export "+d.Name.Name
	})
}

// report prints what nothing uses and the keep entries that no longer apply.
func (a *audit) report(module, keepFile string) bool {
	kept := map[string]bool{} // name -> seen unused
	if keepFile != "" {
		f, err := os.Open(keepFile)
		if err != nil {
			log.Fatal(err)
		}
		defer f.Close()
		for in := bufio.NewScanner(f); in.Scan(); {
			if name, _, _ := strings.Cut(in.Text(), " "); strings.HasPrefix(name, module+"/") {
				kept[strings.TrimPrefix(name, module+"/")] = false
			}
		}
	}
	var lines []string
	for key, it := range a.items {
		if it.used {
			continue
		}
		if _, ok := kept[it.name]; ok {
			kept[it.name] = true
			continue
		}
		at := key[:strings.LastIndex(key, ":")]
		lines = append(lines, fmt.Sprintf("%s/%s: unused %s %s", module, at, it.kind, it.name))
	}
	for name, unused := range kept {
		if !unused {
			lines = append(lines, fmt.Sprintf("%s/%s is kept but used or gone: drop it from %s", module, name, filepath.Base(keepFile)))
		}
	}
	slices.Sort(lines)
	for _, l := range lines {
		fmt.Println(l)
	}
	fmt.Printf("%s: %d declarations, %d findings\n", module, len(a.items), len(lines))
	return len(lines) == 0
}
