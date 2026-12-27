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

	"github.com/forgeplex/appkit/internal/gen"
)

// ErrorCodeDiagnostic is a static comparison, never a claim that a branch ran.
// Only undeclared and status_mismatch are confirmed differences. In particular,
// no_catalog is not evidence that the code is missing from an external catalog.
type ErrorCodeDiagnostic struct {
	Kind            string `json:"kind"`
	Column          int    `json:"column"`
	Code            string `json:"code,omitempty"`
	Status          int    `json:"status,omitempty"`
	Declaration     string `json:"declaration,omitempty"`
	DeclarationLine int    `json:"declarationLine,omitempty"`
	DeclaredStatus  int    `json:"declaredStatus,omitempty"`
	Baselined       bool   `json:"baselined,omitempty"`
}

// Reuse the domain scanner's ASTs and exclusion policy. Files without an
// apperr import can still define constants used elsewhere in the package.
type businessSources struct {
	unreadable []string
	fset       *token.FileSet
	files      map[string][]*ast.File
	hostFiles  map[string][]*ast.File // opt-in, also covers handwritten composition and adapters
	paths      map[*ast.File]string
}

func newBusinessSources() *businessSources {
	return &businessSources{
		fset:  token.NewFileSet(),
		files: make(map[string][]*ast.File),
		paths: make(map[*ast.File]string),
	}
}

func (b *businessSources) add(rel string, f *ast.File, inDomain bool) {
	key := path.Dir(rel) + "/" + f.Name.Name
	if inDomain {
		b.files[key] = append(b.files[key], f)
	}
	if b.hostFiles != nil && !ast.IsGenerated(f) {
		b.hostFiles[key] = append(b.hostFiles[key], f)
	}
	b.paths[f] = rel
}

func (b *businessSources) checkErrorCodes(module string, declarations []gen.ErrorDeclaration) []Violation {
	catalog := map[string][]gen.ErrorDeclaration{}
	for _, d := range declarations {
		catalog[d.Code] = append(catalog[d.Code], d)
	}
	imports := newCodeImports(module, declarations)
	var hints []Violation
	for _, files := range b.files {
		if !slices.ContainsFunc(files, func(f *ast.File) bool { return importAlias(f, apperrPath, "apperr") != "" }) {
			continue
		}
		// The deliberately partial importer never reads a workspace or runs
		// the Go tool. Unrelated type errors belong to the compiler.
		info := &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{},
			Uses:  map[*ast.Ident]types.Object{},
			Defs:  map[*ast.Ident]types.Object{},
		}
		cfg := types.Config{Importer: imports, Error: func(error) {}}
		pkg, _ := cfg.Check(module+"/"+path.Dir(b.paths[files[0]]), b.fset, files, info)
		variants := variantValues(files, pkg, info)
		for _, f := range files {
			for call := range ast.Preorder(f) {
				c, ok := call.(*ast.CallExpr)
				if !ok || len(c.Args) != 3 || !isErrorConstructor(c.Fun, info) {
					continue
				}
				pos := b.fset.PositionFor(c.Pos(), false)
				d := ErrorCodeDiagnostic{Column: pos.Column}
				if message := d.compare(c.Args, info, catalog, variants); message != "" {
					hints = append(hints, Violation{File: b.paths[f], Line: pos.Line, Msg: message, ErrorCode: &d})
				}
			}
		}
	}
	slices.SortFunc(hints, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.ErrorCode.Column, b.ErrorCode.Column))
	})
	return hints
}

// The source scan includes all build tags and GOOS/GOARCH suffixes. When
// alternative files declare the same name, go/types may silently pick the first
// value after reporting a redeclaration. Track only that binding and constants
// derived from it. A local shadow, import or sibling initializer stays distinct.
func variantValues(files []*ast.File, pkg *types.Package, info *types.Info) map[types.Object]bool {
	uncertain := map[types.Object]bool{}
	var pending []types.Object
	for _, f := range files {
		for _, decl := range f.Decls {
			g, ok := decl.(*ast.GenDecl)
			if !ok || (g.Tok != token.CONST && g.Tok != token.VAR) {
				continue
			}
			for _, spec := range g.Specs {
				for _, id := range spec.(*ast.ValueSpec).Names {
					if obj := pkg.Scope().Lookup(id.Name); obj != nil && obj.Pos() != id.Pos() && !uncertain[obj] {
						uncertain[obj] = true
						pending = append(pending, obj)
					}
				}
			}
		}
	}
	if len(pending) == 0 {
		return nil
	}

	// Follow dependencies in either declaration order, including local aliases.
	dependents := map[types.Object][]types.Object{}
	for _, f := range files {
		for node := range ast.Preorder(f) {
			g, ok := node.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			recordConstantUses(g, info, dependents)
		}
	}
	for len(pending) > 0 {
		src := pending[0]
		pending = pending[1:]
		for _, dest := range dependents[src] {
			if !uncertain[dest] {
				uncertain[dest] = true
				pending = append(pending, dest)
			}
		}
	}
	return uncertain
}

// An omitted initializer repeats the preceding nonempty list. Each name
// corresponds to its own expression, not every expression in the spec.
func recordConstantUses(group *ast.GenDecl, info *types.Info, dependents map[types.Object][]types.Object) {
	var values []ast.Expr
	for _, spec := range group.Specs {
		v := spec.(*ast.ValueSpec)
		if len(v.Values) > 0 {
			values = v.Values
		}
		for i, id := range v.Names {
			dest := info.Defs[id]
			if i >= len(values) || dest == nil {
				continue
			}
			for node := range ast.Preorder(values[i]) {
				ref, ok := node.(*ast.Ident)
				if ok && info.Uses[ref] != nil {
					src := info.Uses[ref]
					dependents[src] = append(dependents[src], dest)
				}
			}
		}
	}
}

func usesVariant(expr ast.Expr, info *types.Info, variants map[types.Object]bool) bool {
	if len(variants) != 0 {
		for node := range ast.Preorder(expr) {
			if id, ok := node.(*ast.Ident); ok && variants[info.Uses[id]] {
				return true
			}
		}
	}
	return false
}

func isErrorConstructor(fun ast.Expr, info *types.Info) bool {
	var name *ast.Ident
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		name = f // dot import
	case *ast.SelectorExpr:
		name = f.Sel
	}
	fn, ok := info.Uses[name].(*types.Func)
	return ok && fn.Pkg() != nil && fn.Pkg().Path() == apperrPath && fn.Name() == "New"
}

func (d *ErrorCodeDiagnostic) compare(args []ast.Expr, info *types.Info, catalog map[string][]gen.ErrorDeclaration, variants map[types.Object]bool) string {
	const variantHint = "未核验：错误码或 HTTP 状态依赖同名的包级声明，请按构建条件核对"
	if usesVariant(args[0], info, variants) {
		d.Kind = "unresolved"
		return variantHint
	}
	// Never print the expression, message argument or arbitrary string data.
	value := info.Types[args[0]].Value
	if value != nil && value.Kind() == constant.String {
		code := constant.StringVal(value)
		for _, builtin := range reservedCodes {
			if code == builtin {
				return ""
			}
		}
		if len(code) > 128 || !gen.ValidErrorCode(code) {
			d.Kind = "unresolved"
			return "未核验：错误码格式异常或过长，已隐藏原值"
		}
		d.Code = code
	}
	if usesVariant(args[1], info, variants) {
		d.Kind = "unresolved"
		return variantHint
	}
	status := info.Types[args[1]].Value
	if d.Code == "" || status == nil || status.Kind() != constant.Int {
		for _, arg := range args[:2] {
			if t := info.TypeOf(arg); t == nil || t == types.Typ[types.Invalid] {
				d.Kind = "unresolved"
				return "未核验：无法解析错误码或 HTTP 状态引用，请核对常量来源"
			}
		}
		d.Kind = "dynamic"
		return "未核验：错误码或 HTTP 状态依赖运行时值，请用业务测试核对"
	}
	n, ok := constant.Int64Val(status)
	if !ok || int64(int(n)) != n {
		d.Kind = "unresolved"
		return "未核验：HTTP 状态超出整数范围"
	}
	d.Status = int(n)
	entries := catalog[d.Code]
	if len(catalog) == 0 {
		d.Kind = "no_catalog"
		return fmt.Sprintf("未核验：本域没有可用的 errors 目录，请核对 %s 的契约归属", d.Code)
	}
	if len(entries) == 0 {
		d.Kind = "undeclared"
		return fmt.Sprintf("本域 errors 未登记 %s（HTTP %d），请核对声明或改用已登记的错误码", d.Code, d.Status)
	}
	first := entries[0]
	for _, other := range entries[1:] {
		if other.Status != first.Status {
			d.Kind = "unresolved"
			return fmt.Sprintf("未核验：本域多份契约对 %s 声明的 HTTP 状态不一致，请明确归属", d.Code)
		}
	}
	if d.Status == first.Status {
		return ""
	}
	d.Kind = "status_mismatch"
	d.Declaration, d.DeclarationLine, d.DeclaredStatus = first.File, first.Line, first.Status
	return fmt.Sprintf("%s 实际 HTTP %d，%s:%d 声明 HTTP %d，请核对构造参数", d.Code, d.Status, first.File, first.Line, first.Status)
}
