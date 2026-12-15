package lifecycle

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
)

// CheckGuards requires each transition predicate to be a function in the
// same aggregate.go as the constructors. Only direct facts and literal
// comparisons are accepted. No calls, package globals or assignment.
func (m Model) CheckGuards(src []byte) error {
	f, err := parser.ParseFile(token.NewFileSet(), "aggregate.go", src, 0)
	if err != nil {
		return err
	}
	need := map[string]bool{}
	for _, s := range m.Steps {
		need["guard"+s.Guard] = true
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !need[fn.Name.Name] {
			continue
		}
		if !pure(fn) {
			return fmt.Errorf("%s must return a pure expression over guardFacts", fn.Name.Name)
		}
		delete(need, fn.Name.Name)
	}
	for _, s := range m.Steps {
		if need["guard"+s.Guard] {
			return fmt.Errorf("aggregate.go: missing guard%s", s.Guard)
		}
	}
	return nil
}
func named(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}
func pure(fn *ast.FuncDecl) bool {
	typ := fn.Type
	if typ.TypeParams != nil || typ.Params.NumFields() != 1 || typ.Results.NumFields() != 1 || fn.Body == nil || len(fn.Body.List) != 1 {
		return false
	}
	p, r := typ.Params.List[0], typ.Results.List[0]
	if len(p.Names) != 1 || !named(p.Type, "guardFacts") || len(r.Names) != 0 || !named(r.Type, "bool") {
		return false
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	used := false
	var valid func(ast.Expr, int) bool
	valid = func(e ast.Expr, depth int) bool {
		if depth > 32 {
			return false
		}
		next := func(x ast.Expr) bool { return valid(x, depth+1) }
		switch x := e.(type) {
		case *ast.ParenExpr:
			return next(x.X)
		case *ast.SelectorExpr:
			if named(x.X, p.Names[0].Name) {
				used = true
				return true
			}
		case *ast.BasicLit:
			return x.Kind == token.STRING || x.Kind == token.INT
		case *ast.UnaryExpr:
			return x.Op == token.NOT && next(x.X)
		case *ast.BinaryExpr:
			switch x.Op {
			case token.LAND, token.LOR, token.EQL, token.NEQ, token.GTR, token.GEQ, token.LSS, token.LEQ:
				return next(x.X) && next(x.Y)
			}
		}
		return false
	}
	return valid(ret.Results[0], 0) && used
}
