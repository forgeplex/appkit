package assembly

import (
	"go/ast"
	"go/token"
	"path"
	"strings"
)

// Private concrete types prevent literal construction by consumers, including
// zero-value literals. The compiler checks method sets and return values.
func inspectAggregate(rel, domain string, f *ast.File, report func(ast.Node, string)) {
	prefix := "internal/" + domain + "/aggregate/"
	if !strings.HasPrefix(rel, prefix) {
		return
	}
	dir := strings.TrimPrefix(path.Dir(rel)+"/", prefix)
	if dir != f.Name.Name+"/" {
		report(f.Name, "聚合必须位于 aggregate/<包名> 下")
		return
	}
	core := path.Base(rel) == "aggregate.go"
	required := map[string]bool{}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, sp := range d.Specs {
				switch t := sp.(type) {
				case *ast.ValueSpec:
					for _, n := range t.Names {
						if n.IsExported() {
							report(n, "聚合只导出行为接口与构造函数")
						}
					}
				case *ast.TypeSpec:
					if t.Name.IsExported() {
						i, ok := t.Type.(*ast.InterfaceType)
						if !core || t.Name.Name != "Aggregate" || !ok || t.Assign.IsValid() || i.Methods.NumFields() == 0 {
							report(t, "聚合只导出非空 Aggregate 接口")
							continue
						}
						for _, field := range i.Methods.List {
							if len(field.Names) == 1 && field.Names[0].Name == "sealed" {
								required["sealed"] = true
							}
						}
					}
					if st, ok := t.Type.(*ast.StructType); ok {
						for _, field := range st.Fields.List {
							if len(field.Names) == 0 {
								report(field, "聚合状态不得嵌入")
							}
							for _, n := range field.Names {
								if n.IsExported() {
									report(n, "聚合状态必须私有")
								}
							}
						}
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv != nil || !d.Name.IsExported() {
				continue
			}
			name := d.Name.Name
			r := d.Type.Results
			if !core || (name != "New" && name != "Restore") || r == nil || len(r.List) != 2 || r.NumFields() != 2 || !identNamed(r.List[0].Type, "Aggregate") || !identNamed(r.List[1].Type, "error") {
				report(d, "聚合构造入口只允许 New 和 Restore 返回 (Aggregate, error)")
				continue
			}
			required[name] = true
		}
	}
	if core && (!required["New"] || !required["Restore"] || !required["sealed"]) {
		report(f.Name, "aggregate.go 必须声明带 sealed 方法的 Aggregate 接口、New 和 Restore")
	}
}
func identNamed(e ast.Expr, name string) bool { id, ok := e.(*ast.Ident); return ok && id.Name == name }

// Restrict generated storage names only inside stateful aggregate packages.
// This is a source check, not alias or pointer-flow analysis.
func inspectLifecycle(f *ast.File, report func(ast.Node, string)) {
	managed := func(x ast.Expr) bool {
		for {
			switch v := x.(type) {
			case *ast.ParenExpr:
				x = v.X
			case *ast.SelectorExpr:
				if v.Sel.Name == "state" {
					return true
				}
				x = v.X
			default:
				return false
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Field:
			if identNamed(x.Type, "lifecycle") && (len(x.Names) != 1 || x.Names[0].Name != "state") {
				report(x, "聚合状态字段必须为 state lifecycle")
			}
		case *ast.CompositeLit:
			if identNamed(x.Type, "Transition") || identNamed(x.Type, "lifecycle") {
				report(x, "禁止手写状态或转换字面量")
			}
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				if managed(lhs) {
					report(lhs, "禁止直接修改聚合状态")
				}
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND && managed(x.X) {
				report(x, "禁止导出聚合状态地址")
			}
		case *ast.SelectorExpr:
			if strings.HasPrefix(x.Sel.Name, "state") && len(x.Sel.Name) > 5 && ast.IsExported(x.Sel.Name[5:]) {
				report(x, "禁止直接访问状态维度")
			}
		}
		return true
	})
}
