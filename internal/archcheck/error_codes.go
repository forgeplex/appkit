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
}

// Reuse the domain scanner's ASTs and exclusion policy. Files without an
// apperr import can still define constants used elsewhere in the package.
type businessSources struct {
	fset  *token.FileSet
	files map[string][]*ast.File
	paths map[*ast.File]string
}

func newBusinessSources() *businessSources {
	return &businessSources{
		fset:  token.NewFileSet(),
		files: make(map[string][]*ast.File),
		paths: make(map[*ast.File]string),
	}
}

func (b *businessSources) add(rel string, f *ast.File) {
	key := path.Dir(rel) + "/" + f.Name.Name
	b.files[key] = append(b.files[key], f)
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
		info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
		cfg := types.Config{Importer: imports, Error: func(error) {}}
		_, _ = cfg.Check(module+"/"+path.Dir(b.paths[files[0]]), b.fset, files, info)
		for _, f := range files {
			for call := range ast.Preorder(f) {
				c, ok := call.(*ast.CallExpr)
				if !ok || len(c.Args) != 3 || !isErrorConstructor(c.Fun, info) {
					continue
				}
				pos := b.fset.PositionFor(c.Pos(), false)
				d := ErrorCodeDiagnostic{Column: pos.Column}
				if message := d.compare(c.Args, info, catalog); message != "" {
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

func (d *ErrorCodeDiagnostic) compare(args []ast.Expr, info *types.Info, catalog map[string][]gen.ErrorDeclaration) string {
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
