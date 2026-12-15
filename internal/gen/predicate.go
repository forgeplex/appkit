package gen

import (
	"bytes"
	"errors"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
)

// predicate accepts a single, statically bound pure function. Render the
// checked expression only. Comments, declarations and source directives
// are never copied from contract text to Go source.
func predicate(o Operation) (string, error) {
	if o.Validate == "" {
		return "", nil
	}
	bad := errors.New("validate 必须是 func(in Input) bool，且仅返回基于输入字段与字符串常量的布尔表达式")
	if len(o.Validate) > 4096 || len(o.Input) == 0 {
		return "", bad
	}
	expr, err := parser.ParseExpr(o.Validate)
	fn, ok := expr.(*ast.FuncLit)
	if err != nil || !ok || len(fn.Type.Params.List) != 1 || fn.Type.Results == nil || len(fn.Type.Results.List) != 1 || len(fn.Body.List) != 1 {
		return "", bad
	}
	param, result := fn.Type.Params.List[0], fn.Type.Results.List[0]
	if len(param.Names) != 1 || param.Names[0].Name != "in" || !ident(param.Type, "Input") || len(result.Names) != 0 || !ident(result.Type, "bool") {
		return "", bad
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return "", bad
	}
	fields := map[string]bool{}
	for key := range o.Input {
		fields[OperationField(key)] = !o.Complex(key) && !o.Rules[key].Optional
	}
	used := false
	var check func(ast.Expr, int) types.BasicKind
	check = func(x ast.Expr, depth int) types.BasicKind {
		if depth > 32 {
			return types.Invalid
		}
		switch v := x.(type) {
		case *ast.ParenExpr:
			return check(v.X, depth+1)
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				return types.String
			}
		case *ast.SelectorExpr:
			if ident(v.X, "in") && fields[v.Sel.Name] {
				used = true
				return types.String
			}
		case *ast.UnaryExpr:
			if v.Op == token.NOT && check(v.X, depth+1) == types.Bool {
				return types.Bool
			}
		case *ast.BinaryExpr:
			left, right := check(v.X, depth+1), check(v.Y, depth+1)
			if left != right {
				return types.Invalid
			}
			switch v.Op {
			case token.EQL, token.NEQ:
				if left == types.String {
					return types.Bool
				}
			case token.LAND, token.LOR:
				if left == types.Bool {
					return types.Bool
				}
			}
		}
		return types.Invalid
	}
	if check(ret.Results[0], 0) != types.Bool || !used {
		return "", bad
	}
	var b bytes.Buffer
	if format.Node(&b, token.NewFileSet(), ret.Results[0]) != nil {
		return "", bad
	}
	return b.String(), nil
}

func ident(e ast.Expr, name string) bool { v, ok := e.(*ast.Ident); return ok && v.Name == name }
