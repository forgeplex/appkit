package assembly

import (
	"bytes"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/tools/go/packages"
)

// The value of a constant in one go list run is insufficient evidence for
// moving it to a shared DSL. Follow simple string definitions through their
// source files. Never freeze a platform- or tag-specific policy in a caller
// compiled for other configurations.
type httpConstants struct {
	cfg    *packages.Config
	inputs map[string]workspace.File
	pkgs   map[string]*packages.Package
	files  sync.Map // *ast.File -> bytes seen by the type checker
}

func (c *httpConstants) parse(fset *token.FileSet, name string, data []byte) (*ast.File, error) {
	f, err := parser.ParseFile(fset, name, data, parser.ParseComments|parser.SkipObjectResolution)
	if err == nil {
		c.files.Store(f, data)
	}
	return f, err
}

// Only read dependency syntax for packages actually providing constants.
// A pinned external dependency is covered by the module lock files.
func (c *httpConstants) owner(obj *types.Const) *packages.Package {
	path := obj.Pkg().Path()
	if p, ok := c.pkgs[path]; ok {
		return p
	}
	pkgs, err := packages.Load(c.cfg, path)
	var p *packages.Package
	if err == nil && len(pkgs) == 1 && len(pkgs[0].Errors) == 0 && pkgs[0].PkgPath == path {
		p = pkgs[0]
	}
	c.pkgs[path] = p
	return p
}

func (c *httpConstants) stable(pkg *packages.Package, caller *ast.File, expr ast.Expr, depth int) bool {
	if depth > 32 {
		return false
	}
	var id *ast.Ident
	switch x := ast.Unparen(expr).(type) {
	case *ast.BasicLit:
		return x.Kind == token.STRING
	case *ast.BinaryExpr:
		return x.Op == token.ADD && c.stable(pkg, caller, x.X, depth+1) && c.stable(pkg, caller, x.Y, depth+1)
	case *ast.Ident:
		id = x
	case *ast.SelectorExpr:
		id = x.Sel
	default:
		return false
	}
	obj, ok := pkg.TypesInfo.Uses[id].(*types.Const)
	if !ok || obj.Pkg() == nil || obj.Val().Kind() != constant.String {
		return false
	}
	if obj.Pkg().Path() == "net/http" && strings.HasPrefix(obj.Name(), "Method") {
		return true
	}
	if obj.Pkg() != pkg.Types {
		pkg = c.owner(obj)
		if pkg == nil {
			return false
		}
		actual, ok := pkg.Types.Scope().Lookup(obj.Name()).(*types.Const)
		if !ok || actual.Val().Kind() != constant.String || constant.StringVal(obj.Val()) != constant.StringVal(actual.Val()) {
			return false
		}
		obj = actual
	}
	for _, file := range pkg.Syntax {
		if obj.Pos() < file.Pos() || obj.Pos() >= file.End() {
			continue
		}
		if file != caller && !c.unconditional(pkg, file) {
			return false
		}
		for n := range ast.Preorder(file) {
			spec, ok := n.(*ast.ValueSpec)
			if !ok || obj.Pos() < spec.Pos() || obj.Pos() > spec.End() {
				continue
			}
			for i, name := range spec.Names {
				if pkg.TypesInfo.Defs[name] == obj && i < len(spec.Values) {
					return c.stable(pkg, caller, spec.Values[i], depth+1)
				}
			}
		}
	}
	return false
}

func (c *httpConstants) unconditional(pkg *packages.Package, f *ast.File) bool {
	for _, group := range f.Comments {
		if group.Pos() > f.Package {
			break
		}
		for _, comment := range group.List {
			if constraint.IsGoBuild(comment.Text) || constraint.IsPlusBuild(comment.Text) {
				return false
			}
		}
	}
	for _, imp := range f.Imports {
		if imp.Path.Value == "\"C\"" {
			return false
		}
	}
	raw, _ := c.files.Load(f)
	data, ok := raw.([]byte)
	if !ok {
		return false
	}
	path := pkg.Fset.PositionFor(f.Pos(), false).Filename
	// Let go/build identify GOOS and GOARCH file suffixes even if the
	// current machine happens to match them.
	ctx := build.Context{OpenFile: func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }}
	if matches, err := ctx.MatchFile("", filepath.Base(path)); err != nil || !matches {
		return false
	}
	rel, err := filepath.Rel(c.cfg.Dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return pkg.Module != nil && !pkg.Module.Main && pkg.Module.Replace == nil && pkg.Module.Version != ""
	}
	rel = filepath.ToSlash(rel)
	b, state, err := required(c.cfg.Dir, rel)
	if err != nil || !bytes.Equal(b, data) {
		return false
	}
	if prev, ok := c.inputs[rel]; ok && prev != state {
		return false
	}
	c.inputs[rel] = state
	return true
}
