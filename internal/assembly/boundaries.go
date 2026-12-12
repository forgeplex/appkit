package assembly

import (
	"go/ast"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// Only a literal constructor for a private domain type may be registered by
// hand. A contract is resolved here only to publish this module's own RPC
// endpoint. All consumer lookups, including optional ones, are generated.
func localBindings(f *ast.File, aliases map[string]string, p *manifest.Project) map[*ast.SelectorExpr]bool {
	allowed := map[*ast.SelectorExpr]bool{}
	domain := p.Module + "/internal/" + p.Domain
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		fn := c.Fun
		var typ ast.Expr
		if indexed, ok := fn.(*ast.IndexExpr); ok {
			fn = indexed.X
			typ = indexed.Index
		}
		sel, ok := fn.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Provide", "ProvideContract":
			if typ != nil || len(c.Args) < 2 {
				return true
			}
			ctor, ok := c.Args[1].(*ast.FuncLit)
			if !ok || ctor.Type.Results == nil || len(ctor.Type.Results.List) != 2 {
				return true
			}
			typ = ctor.Type.Results.List[0].Type
		case "Resolve", "MustResolve", "ResolveOptional":
		default:
			return true
		}
		base := typ
		if ptr, ok := base.(*ast.StarExpr); ok {
			base = ptr.X
		}
		pkg, name := importedType(base, aliases)
		if pkg == domain {
			allowed[sel] = true
		} else if base == typ && (sel.Sel.Name == "Resolve" || sel.Sel.Name == "MustResolve") {
			for _, entry := range p.Packages {
				if entry.Path != pkg {
					continue
				}
				for _, provided := range entry.Provides {
					if provided.Type == name && provided.Name == "" {
						allowed[sel] = true
					}
				}
			}
		}
		return true
	})
	return allowed
}

func importedType(x ast.Expr, aliases map[string]string) (string, string) {
	sel, ok := x.(*ast.SelectorExpr)
	if !ok {
		return "", ""
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Obj != nil {
		return "", ""
	}
	return aliases[id.Name], sel.Sel.Name
}

// Match the concrete driver handle or a local read-only interface returning
// that driver's Rows. Field names alone cannot establish database ownership.
func analyticalReads(f *ast.File, aliases map[string]string) map[*ast.SelectorExpr]bool {
	const driver = "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	readers := map[string]bool{}
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range d.Specs {
			t, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			iface, ok := t.Type.(*ast.InterfaceType)
			if !ok || len(iface.Methods.List) != 1 {
				continue
			}
			m := iface.Methods.List[0]
			ft, ok := m.Type.(*ast.FuncType)
			if !ok || len(m.Names) != 1 || m.Names[0].Name != "Query" || ft.Results == nil || len(ft.Results.List) != 2 {
				continue
			}
			pkg, typ := importedType(ft.Results.List[0].Type, aliases)
			readers[t.Name.Name] = pkg == driver && typ == "Rows"
		}
	}
	fields := map[string]map[string]bool{}
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range d.Specs {
			t, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := t.Type.(*ast.StructType)
			if !ok {
				continue
			}
			fields[t.Name.Name] = map[string]bool{}
			for _, field := range st.Fields.List {
				pkg, typ := importedType(field.Type, aliases)
				id, local := field.Type.(*ast.Ident)
				for _, name := range field.Names {
					fields[t.Name.Name][name.Name] = pkg == driver && typ == "Conn" || local && readers[id.Name]
				}
			}
		}
	}
	allowed := map[*ast.SelectorExpr]bool{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 || fn.Body == nil {
			continue
		}
		recv := fn.Recv.List[0]
		if len(recv.Names) != 1 {
			continue
		}
		typ := recv.Type
		if ptr, ok := typ.(*ast.StarExpr); ok {
			typ = ptr.X
		}
		id, ok := typ.(*ast.Ident)
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			fld, ok := s.X.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			obj, ok := fld.X.(*ast.Ident)
			if ok && obj.Obj != nil && obj.Obj == recv.Names[0].Obj && fields[id.Name][fld.Sel.Name] {
				allowed[s] = true
			}
			return true
		})
	}
	return allowed
}

func registryFunction(sel string) bool {
	return strings.HasPrefix(sel, "Resolve") || strings.HasPrefix(sel, "MustResolve") || strings.HasPrefix(sel, "Provide")
}

// URLs, domain queries and the idempotency state machine have methods named
// Query and Begin, but none accept a pgx statement. Only exempt those shapes.
func nonDatabaseCalls(f *ast.File) map[*ast.SelectorExpr]bool {
	allowed := map[*ast.SelectorExpr]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		// A Query filter can be compared, normalized or copied as data.
		field := func(v ast.Expr) {
			if s, ok := v.(*ast.SelectorExpr); ok && s.Sel.Name == "Query" {
				allowed[s] = true
			}
		}
		switch x := n.(type) {
		case *ast.BinaryExpr:
			field(x.X)
			field(x.Y)
		case *ast.KeyValueExpr:
			field(x.Value)
		case *ast.AssignStmt:
			for _, left := range x.Lhs {
				field(left)
			}
		case *ast.CallExpr:
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "TrimSpace" && len(x.Args) == 1 {
				field(x.Args[0])
			}
			if id, ok := x.Fun.(*ast.Ident); ok && len(x.Args) == 1 && id.Obj == nil {
				field(x.Args[0])
			}
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Query":
			if len(call.Args) == 0 {
				allowed[sel] = true
			}
			if len(call.Args) == 2 {
				_, allowed[sel] = call.Args[1].(*ast.CompositeLit)
			}
		case "Begin":
			allowed[sel] = len(call.Args) == 4
		}
		return true
	})
	return allowed
}
