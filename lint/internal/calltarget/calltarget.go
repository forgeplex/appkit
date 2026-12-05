// Package calltarget resolves syntactically direct function and method calls.
package calltarget

import (
	"go/ast"
	"go/types"
)

func Func(info *types.Info, expr ast.Expr) *types.Func {
	switch x := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		fn, _ := info.Uses[x.Sel].(*types.Func)
		return fn
	case *ast.Ident:
		fn, _ := info.Uses[x].(*types.Func)
		return fn
	}
	return nil
}

func IsFunc(info *types.Info, expr ast.Expr, pkg, name string) bool {
	fn := Func(info, expr)
	return fn != nil && fn.Pkg() != nil && fn.Pkg().Path() == pkg && fn.Name() == name && fn.Signature().Recv() == nil
}

func Receiver(fn *types.Func) *types.TypeName {
	if fn == nil || fn.Signature().Recv() == nil {
		return nil
	}
	recv := types.Unalias(fn.Signature().Recv().Type())
	if ptr, ok := recv.(*types.Pointer); ok {
		recv = types.Unalias(ptr.Elem())
	}
	if named, ok := recv.(*types.Named); ok {
		return named.Obj()
	}
	return nil
}

// ArgBase is 1 for method expressions (the explicit receiver occupies arg 0).
func ArgBase(info *types.Info, expr ast.Expr) int {
	if sel, ok := ast.Unparen(expr).(*ast.SelectorExpr); ok {
		if s := info.Selections[sel]; s != nil && s.Kind() == types.MethodExpr {
			return 1
		}
	}
	return 0
}
