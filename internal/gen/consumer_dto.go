package gen

import (
	"go/ast"
	"strconv"
)

// An exported identifier can itself be a Service, an alias or a callback.
// Follow the selected DTOs only, including nested values. An unrelated
// method's field types do not affect the selected interface.
type consumerTypes map[string]*consumerType

type consumerType struct {
	file           *ast.File
	spec           *ast.TypeSpec
	checked, valid bool
}

func (types consumerTypes) isDTO(name string) bool {
	decl := types[name]
	if decl == nil || decl.spec.Assign.IsValid() || decl.spec.TypeParams != nil {
		return false
	}
	if !decl.checked {
		// Mark before descending to bound repeated and recursive types.
		decl.checked = true
		if shape, ok := decl.spec.Type.(*ast.StructType); ok {
			decl.valid = types.isData(decl.file, shape)
		}
	}
	return decl.valid
}

func (types consumerTypes) isData(file *ast.File, x ast.Expr) bool {
	switch v := ast.Unparen(x).(type) {
	case *ast.StructType:
		for _, field := range v.Fields.List {
			if len(field.Names) == 0 || !types.isData(file, field.Type) {
				return false
			}
		}
		return true
	case *ast.ArrayType:
		return types.isData(file, v.Elt)
	case *ast.StarExpr:
		return types.isData(file, v.X)
	case *ast.MapType:
		return types.isData(file, v.Key) && types.isData(file, v.Value)
	case *ast.Ident:
		if _, declared := types[v.Name]; declared {
			return types.isDTO(v.Name)
		}
		switch v.Name {
		case "string", "bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "byte", "rune", "float32", "float64":
			return true
		}
	case *ast.SelectorExpr:
		id, ok := v.X.(*ast.Ident)
		if !ok {
			return false
		}
		imp := findImport(file, id.Name)
		if imp == nil {
			return false
		}
		path, _ := strconv.Unquote(imp.Path.Value)
		return path == "time" && v.Sel.Name == "Time" || path == "github.com/forgeplex/appkit/refs" && v.Sel.Name == "Values"
	}
	return false
}
