package archcheck

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path"
	"slices"

	"github.com/forgeplex/appkit/internal/manifest"
)

const callctxPath = manifest.Framework + "/callctx"

// hostSubjects enables collection only for a shared domain with explicit
// identity bindings. A host need not be a dependency of the domain.
func (b *businessSources) hostSubjects(cfg *Config) map[string]string {
	if r := cfg.Roles[cfg.Module]; r.Kind != KindDomain || r.Scope != "shared" {
		return nil
	}
	owners := map[string]string{}
	for module, role := range cfg.Roles {
		if role.Kind == KindSystem {
			for _, name := range role.Subjects {
				owners[name] = module
			}
		}
	}
	if len(owners) > 0 {
		b.hostFiles = make(map[string][]*ast.File)
	}
	return owners
}

// Model just the framework getters and their result fields. Resolving the
// actual field object (not its spelling) handles local aliases, shadowing
// and unrelated business structs without importing candidate code.
func identityImports() (codeImports, map[types.Object]string) {
	imports := codeImports{}
	fields := map[types.Object]string{}
	add := func(pkgPath, name, getter, field string, hasOK bool) {
		pkg := types.NewPackage(pkgPath, path.Base(pkgPath))
		member := types.NewField(0, pkg, field, types.Typ[types.String], false)
		fields[member] = pkg.Name() + "." + name + "." + field
		obj := types.NewTypeName(0, pkg, name, nil)
		named := types.NewNamed(obj, types.NewStruct([]*types.Var{member}, nil), nil)
		pkg.Scope().Insert(obj)
		params := types.NewTuple(types.NewParam(0, pkg, "ctx", types.Universe.Lookup("any").Type()))
		results := []*types.Var{types.NewParam(0, pkg, "", named)}
		if hasOK {
			results = append(results, types.NewParam(0, pkg, "", types.Typ[types.Bool]))
		}
		sig := types.NewSignatureType(nil, nil, nil, params, types.NewTuple(results...), false)
		pkg.Scope().Insert(types.NewFunc(0, pkg, getter, sig))
		pkg.MarkComplete()
		imports[pkgPath] = pkg
	}
	add(callctxPath, "Meta", "From", "Caller", false)
	add(manifest.Framework, "ServicePrincipal", "ServicePrincipalFrom", "Subject", true)
	return imports, fields
}

func (b *businessSources) checkHostIdentity(module string, owners map[string]string) []Violation {
	imports, fields := identityImports()
	var vs []Violation
	for _, files := range b.hostFiles {
		if !slices.ContainsFunc(files, func(f *ast.File) bool {
			return importAlias(f, callctxPath, "callctx") != "" || importAlias(f, manifest.Framework, "appkit") != ""
		}) {
			continue
		}
		info := &types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
			Defs:       map[*ast.Ident]types.Object{},
			Uses:       map[*ast.Ident]types.Object{},
		}
		conf := types.Config{Importer: imports, Error: func(error) {}}
		pkg, _ := conf.Check(module+"/"+path.Dir(b.paths[files[0]]), b.fset, files, info)
		variants := variantValues(files, pkg, info)
		for _, f := range files {
			identityComparisons(f, func(field, value ast.Expr) {
				sel, ok := ast.Unparen(field).(*ast.SelectorExpr)
				if !ok || info.Selections[sel] == nil {
					return
				}
				label := fields[info.Selections[sel].Obj()]
				v := info.Types[value].Value
				if label == "" || v == nil || v.Kind() != constant.String || usesVariant(value, info, variants) {
					return
				}
				subject := constant.StringVal(v)
				if host := owners[subject]; host != "" {
					pos := b.fset.PositionFor(value.Pos(), false)
					vs = append(vs, Violation{File: b.paths[f], Line: pos.Line, Msg: fmt.Sprintf(
						"%s (scope=shared) 以 %s 比较具体宿主主体 %q（角色清单 %s kind=system subjects），请按业务能力判断并保留授权边界", module, label, subject, host)})
				}
			})
		}
	}
	slices.SortStableFunc(vs, func(x, y Violation) int {
		return cmp.Or(cmp.Compare(x.File, y.File), cmp.Compare(x.Line, y.Line))
	})
	return vs
}

// Inspect boolean decisions, not arbitrary strings or arguments to calls
// such as log and audit writes. A tagged switch compares each case to its tag.
func identityComparisons(f *ast.File, visit func(field, value ast.Expr)) {
	var condition func(ast.Expr)
	condition = func(e ast.Expr) {
		switch x := ast.Unparen(e).(type) {
		case *ast.UnaryExpr:
			if x.Op == token.NOT {
				condition(x.X)
			}
		case *ast.BinaryExpr:
			switch x.Op {
			case token.LAND, token.LOR:
				condition(x.X)
				condition(x.Y)
			case token.EQL, token.NEQ:
				visit(x.X, x.Y)
				visit(x.Y, x.X)
			}
		}
	}
	for node := range ast.Preorder(f) {
		switch x := node.(type) {
		case *ast.IfStmt:
			condition(x.Cond)
		case *ast.ForStmt:
			condition(x.Cond)
		case *ast.SwitchStmt:
			for _, entry := range x.Body.List {
				for _, value := range entry.(*ast.CaseClause).List {
					if x.Tag == nil {
						condition(value)
					} else {
						visit(x.Tag, value)
						visit(value, x.Tag)
					}
				}
			}
		case *ast.ReturnStmt:
			for _, result := range x.Results {
				condition(result)
			}
		case *ast.AssignStmt:
			if len(x.Lhs) != len(x.Rhs) {
				continue
			}
			for i, expr := range x.Rhs {
				if id, ok := x.Lhs[i].(*ast.Ident); ok && id.Name != "_" {
					condition(expr)
				}
			}
		case *ast.ValueSpec:
			for _, expr := range x.Values {
				condition(expr)
			}
		}
	}
}
