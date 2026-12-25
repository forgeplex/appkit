package assembly

import (
	"go/ast"
	"path"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// The typed wire surface has fixed source locations. It does not grant
// database access to the service, HTTP, Inbox or public export packages.
type roles struct {
	receivers                                                       map[*ast.Object]string
	analytics                                                       bool
	local, reads                                                    map[*ast.SelectorExpr]bool
	settings                                                        bool
	callbacks                                                       map[*ast.SelectorExpr]bool
	typed, ports, codec, inbox, exports, builtin, pg, domain, infra bool
	executors, views, batches                                       map[*ast.Object]bool
	fields                                                          map[*ast.Object]bool
}

func sourceRoles(m model, rel string) roles {
	if m.Settings && rel == "internal/module/settings/options.go" {
		return roles{typed: true, settings: true}
	}
	if len(m.Protocols) == 0 {
		return roles{}
	}
	return roles{
		typed:     true,
		analytics: path.Dir(rel) == "internal/postgres/analytics",
		infra:     strings.HasPrefix(rel, "internal/postgres/"),
		ports:     strings.HasPrefix(rel, "internal/module/"),
		codec:     strings.HasPrefix(rel, "gen/http/") || strings.HasPrefix(rel, "internal/http/"),
		inbox:     strings.HasPrefix(rel, "gen/inbox/") || strings.HasPrefix(rel, "internal/inbox/"),
		exports:   !strings.Contains(rel, "/"),
		builtin:   m.BuiltinPackages && strings.HasPrefix(rel, "builtin/"),
		pg:        path.Dir(rel) == "internal/postgres",
		domain:    strings.HasPrefix(rel, "internal/"+m.Domain+"/"),
	}
}
func (r roles) adapter() bool {
	return r.settings || r.ports || r.codec || r.inbox || r.exports || r.builtin
}
func (r roles) supportsImport(imp string) bool {
	if r.settings {
		return imp == manifest.Framework+"/bootstrap"
	}
	switch imp {
	case "net":
		return r.ports || r.codec || r.domain || r.pg || r.builtin
	case "net/http":
		return r.ports || r.codec || r.infra || r.builtin || r.exports
	case manifest.Framework + "/httpserver":
		return r.ports || r.codec || r.builtin
	case manifest.Framework + "/cache/redis", "github.com/redis/go-redis/v9":
		return r.ports
	case manifest.Framework + "/idem":
		return r.ports || r.codec
	case manifest.Framework + "/outbox":
		return r.ports || r.inbox
	case manifest.Framework + "/pgtx":
		return r.ports || r.exports
	case manifest.Framework + "/job", manifest.Framework + "/job/batch":
		return r.ports
	case "github.com/jackc/pgx/v5/pgxpool":
		return r.ports || r.pg
	}
	return false
}

// Keep the source policy and the direct-call inventory on the same names.
// The policy also checks method values, which are not direct registrations.
func routeSelector(sel string) bool {
	switch sel {
	case "Handle", "HandleFunc", "MountInternalService", "MountAuthenticated", "MountAuthScheme", "MountPublic", "MountPermission", "MountUserProtocol", "MountHandshake", "MountOperation", "Mount":
		return true
	}
	return false
}

func unsafeSelector(sel string) bool {
	switch sel {
	case "NewServeMux", "Listen", "ListenAndServe", "ListenAndServeTLS", "ServeTLS", "BuildHandlers", "MiddlewareChain", "BindWrites":
		return true
	}
	return false
}

func (r roles) supportsSelector(p *manifest.Project, imp string, x *ast.SelectorExpr) bool {
	if !r.typed {
		return false
	}
	name := x.Sel.Name
	switch imp {
	case manifest.Framework:
		if r.ports {
			switch name {
			case "Registry":
				return true
			default:
				return r.local[x]
			}
		}
	case manifest.Framework + "/tx":
		return (r.domain || r.ports || r.infra) && name == "Transactor"
	case manifest.Framework + "/contract":
		return r.ports && (name == "Call" || name == "NewSecureHTTPClient")
	case manifest.Framework + "/pgtx":
		if (r.exports || r.ports) && name == "IsolationOption" {
			return true
		}
		if r.ports {
			return name == "New" || name == "NewTenant" || name == "Transactor"
		}
		if r.pg {
			return name == "ErrWriterScope" || name == "Notify" || name == "ReceiveNotifications"
		}
	}
	if name == "ServeHTTP" {
		return r.ports || r.codec
	}
	if r.analytics && (name == "Query" || name == "QueryRow") {
		return r.reads[x]
	}
	if r.pg && (name == "Exec" || name == "Query" || name == "QueryRow" || name == "SendBatch") {
		if r.callbacks[x] {
			return true
		}
		switch base := x.X.(type) {
		case *ast.Ident:
			return r.executors[base.Obj] || r.views[base.Obj] && (name == "Query" || name == "QueryRow") || r.batches[base.Obj] && name != "SendBatch" || r.fields[base.Obj] && name == "Query"
		case *ast.CallExpr:
			return r.boundCall(base)
		}
	}
	return false
}

// Only the generated, package-local executor can issue direct statements.
// A reassignment or a local shadow can never create authority. The database
// still verifies the actual scope at execution time.
func (r roles) boundCall(c *ast.CallExpr) bool {
	id, ok := c.Fun.(*ast.Ident)
	return r.pg && ok && id.Name == "executor" && id.Obj == nil && len(c.Args) == 2
}

func (r *roles) trackExecutors(f *ast.File, aliases map[string]string, domain string) {
	r.receivers = map[*ast.Object]string{}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		recv := fn.Recv.List[0]
		ptr, ok := recv.Type.(*ast.StarExpr)
		if !ok || len(recv.Names) != 1 || recv.Names[0].Obj == nil {
			continue
		}
		if name, ok := ptr.X.(*ast.Ident); ok {
			r.receivers[recv.Names[0].Obj] = name.Name
		}
	}
	r.callbacks = map[*ast.SelectorExpr]bool{}
	r.executors = map[*ast.Object]bool{}
	r.views = map[*ast.Object]bool{}
	r.batches = map[*ast.Object]bool{}
	r.fields = map[*ast.Object]bool{}
	changed := map[*ast.Object]bool{}
	var assigned []*ast.AssignStmt
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.Field:
			// Business filters may have a string field named Query.
			if sel, ok := node.Type.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && aliases[id.Name] == domain {
					for _, name := range node.Names {
						if name.Obj != nil {
							r.fields[name.Obj] = true
						}
					}
				}
			}
		case *ast.CallExpr:
			// sqlc batch results accept a typed callback, never SQL or a context.
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok && len(node.Args) == 1 && (sel.Sel.Name == "Exec" || sel.Sel.Name == "Query" || sel.Sel.Name == "QueryRow") {
				if fn, ok := node.Args[0].(*ast.FuncLit); ok && fn.Type.Results == nil {
					args := fn.Type.Params.List
					if len(args) >= 2 && len(args) <= 3 {
						first, _ := args[0].Type.(*ast.Ident)
						last, _ := args[len(args)-1].Type.(*ast.Ident)
						r.callbacks[sel] = first != nil && first.Name == "int" && last != nil && last.Name == "error"
					}
				}
			}
			var view ast.Expr
			switch fun := node.Fun.(type) {
			case *ast.Ident:
				if fun.Obj == nil && fun.Name == "readView" && r.pg && len(node.Args) == 3 {
					view = node.Args[2]
				}
			case *ast.SelectorExpr:
				if !r.typed && r.receiver(fun, "Store", "read") && len(node.Args) == 2 {
					view = node.Args[1]
				}
			}
			if fn, ok := view.(*ast.FuncLit); ok {
				args := fn.Type.Params.List
				if len(args) == 2 && len(args[1].Names) == 1 && args[1].Names[0].Obj != nil {
					pkg, name := importedType(args[1].Type, aliases)
					if pkg == manifest.Framework+"/pgtx" && name == "DB" {
						r.views[args[1].Names[0].Obj] = true
					}
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && id.Obj != nil && id.Obj.Decl != node {
					changed[id.Obj] = true
				}
			}
			if len(node.Lhs) == 1 && len(node.Rhs) == 1 {
				assigned = append(assigned, node)
			}
		}
		return true
	})
	for obj := range changed {
		delete(r.views, obj)
		delete(r.fields, obj)
	}
	for _, a := range assigned {
		id, ok := a.Lhs[0].(*ast.Ident)
		if !ok || id.Obj == nil || changed[id.Obj] {
			continue
		}
		call, ok := a.Rhs[0].(*ast.CallExpr)
		if !ok {
			continue
		}
		if r.boundCall(call) {
			r.executors[id.Obj] = true
			continue
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "SendBatch" {
			switch x := sel.X.(type) {
			case *ast.CallExpr:
				r.batches[id.Obj] = r.boundCall(x)
			case *ast.Ident:
				r.batches[id.Obj] = r.executors[x.Obj]
			}
		}
	}
}

// Only the generated store and writer types own these fields.
// Match the declared receiver object so a local shadow cannot substitute a pool.
func (r roles) receiver(sel *ast.SelectorExpr, typ, field string) bool {
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Obj != nil && r.receivers[id.Obj] == typ && sel.Sel.Name == field
}
