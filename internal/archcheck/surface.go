package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// The generation plan owns the root entrypoint and generated DTO packages.
// Assembly checks their exact bytes. A generated-looking header grants nothing.
func checkSurface(file, rel string, p *manifest.Project, owned map[string][]byte, lines *token.FileSet, imports *ast.File) []Violation {
	if strings.HasSuffix(rel, "_test.go") || owned[rel] != nil {
		return nil
	}
	problem := func(line int, msg string) Violation {
		return Violation{File: rel, Line: line, Msg: msg, RuleID: ContractSurface}
	}
	if p.Kind == KindDomain {
		switch {
		case underDir(rel, "internal"), underDir(rel, "contract"),
			underDir(rel, "cmd") && imports.Name.Name == "main":
			return nil
		case p.BuiltinPackages && underDir(rel, "builtin"):
			binders := map[string]bool{}
			for _, spec := range imports.Imports {
				imp, _ := strconv.Unquote(spec.Path.Value)
				if p.BuiltinWiring(rel, imp) {
					if spec.Name == nil || spec.Name.Name == "." || spec.Name.Name == "_" {
						return []Violation{problem(lines.Position(spec.Pos()).Line, "builtin 装配包必须使用显式别名")}
					}
					binders[spec.Name.Name] = true
					continue
				}
				if underPkg(imp, p.Module) && !underPkg(imp, p.Module+"/contract") && !underDir(imp, p.Module+"/builtin") {
					return []Violation{problem(lines.Position(spec.Pos()).Line, fmt.Sprintf("builtin 不可依赖领域实现 %s，请使用独立契约或独立定义扩展接口", imp))}
				}
			}
			if len(binders) > 0 {
				return checkBuiltinFactory(file, rel, p.Module, binders)
			}
			return nil
		default:
			return []Violation{problem(1, "领域只允许受管的根包入口和生成物，手写实现放入 internal/，对外业务能力通过 contract 声明")}
		}
	}
	if p.Kind != KindSystem {
		return nil
	}
	// Only reparse files that reference a declared implementation. ImportsOnly
	// doesn't resolve identifiers and therefore cannot distinguish local shadows.
	var vs []Violation
	aliases := map[string]string{}
	dir := path.Dir(rel)
	wiring := dir == "internal/assembly" || slices.Contains(p.Adapters.Composition, dir) ||
		(imports.Name.Name == "main" && slices.ContainsFunc(p.Targets, func(t manifest.Target) bool { return rel == "cmd/"+t.Name+"/program.go" }))
	for _, spec := range imports.Imports {
		imp, _ := strconv.Unquote(spec.Path.Value)
		// Nested modules (including /v2) own their own import trees.
		var owner string
		for _, m := range p.Modules {
			if len(m.Path) > len(owner) && underPkg(imp, m.Path) {
				owner = m.Path
			}
		}
		if owner == "" || underPkg(imp, owner+"/contract") ||
			(underDir(imp, owner+"/builtin") && p.AllowsImport(imp)) {
			continue
		}
		if imp != owner || !wiring {
			vs = append(vs, problem(lines.Position(spec.Pos()).Line, fmt.Sprintf("禁止从此处引用领域实现 %s；仅在装配目录绑定模块，业务调用请使用 contract", imp)))
		} else if spec.Name == nil || spec.Name.Name == "." || spec.Name.Name == "_" {
			vs = append(vs, problem(lines.Position(spec.Pos()).Line, fmt.Sprintf("手写装配必须为领域根包 %s 指定显式别名，以核对装配符号", imp)))
		} else {
			aliases[spec.Name.Name] = imp
		}
	}
	if len(aliases) == 0 {
		return vs
	}
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, file, nil, 0)
	if err != nil {
		return append(vs, parseErrViolation(rel, err))
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := ast.Unparen(sel.X).(*ast.Ident)
		if !ok || id.Obj != nil || aliases[id.Name] == "" {
			return true
		}
		switch sel.Sel.Name {
		case "Module", "Options", "PermissionCatalog":
		default:
			vs = append(vs, problem(fs.Position(sel.Pos()).Line, fmt.Sprintf("装配不可使用 %s.%s；请通过 contract 调用业务能力", aliases[id.Name], sel.Sel.Name)))
		}
		return true
	})
	return vs
}

// Wiring is a construction dependency, not a second public domain API.
// Only a factory returning a value from the independent contract may
// select symbols from the matching internal/module package.
func checkBuiltinFactory(file, rel, owner string, binders map[string]bool) []Violation {
	fs := token.NewFileSet()
	f, err := parser.ParseFile(fs, file, nil, 0)
	if err != nil {
		return []Violation{parseErrViolation(rel, err)}
	}
	contracts := map[string]bool{}
	for _, spec := range f.Imports {
		imp, _ := strconv.Unquote(spec.Path.Value)
		if !underPkg(imp, owner+"/contract") {
			continue
		}
		name := path.Base(imp)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		contracts[name] = true
	}
	var vs []Violation
	for _, decl := range f.Decls {
		var body *ast.BlockStmt
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Type.Results != nil {
			results := fn.Type.Results.List
			if len(results) == 1 || len(results) == 2 && isErrorResult(results[1]) {
				if sel, ok := results[0].Type.(*ast.SelectorExpr); ok && len(results[0].Names) <= 1 {
					if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Obj == nil && contracts[pkg.Name] {
						body = fn.Body
					}
				}
			}
		}
		ast.Inspect(decl, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			id, ok := ast.Unparen(sel.X).(*ast.Ident)
			if !ok || id.Obj != nil || !binders[id.Name] {
				return true
			}
			if body == nil || sel.Pos() < body.Pos() || sel.End() > body.End() {
				vs = append(vs, Violation{File: rel, Line: fs.Position(sel.Pos()).Line, RuleID: ContractSurface, Msg: "builtin 只能在返回独立契约的装配函数体内使用内部装配包"})
			}
			return true
		})
	}
	return vs
}

func isErrorResult(f *ast.Field) bool {
	id, ok := f.Type.(*ast.Ident)
	return ok && id.Name == "error" && id.Obj == nil && len(f.Names) <= 1
}
