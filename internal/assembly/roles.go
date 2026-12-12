package assembly

import (
	"go/ast"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// The typed wire surface has fixed source locations. It does not grant
// database access to the service, HTTP, Inbox or public export packages.
type roles struct {
	aliases                                                  map[string]string
	fields                                                   map[*ast.SelectorExpr]bool
	typed, ports, codec, inbox, exports, builtin, pg, domain bool
	executors                                                map[*ast.Object]bool
}

func sourceRoles(m model, rel string) roles {
	if len(m.Protocols) == 0 {
		return roles{}
	}
	return roles{
		typed:   true,
		ports:   strings.HasPrefix(rel, "internal/module/"),
		codec:   strings.HasPrefix(rel, "internal/http/"),
		inbox:   strings.HasPrefix(rel, "internal/inbox/"),
		exports: !strings.Contains(rel, "/"),
		builtin: m.BuiltinPackages && strings.HasPrefix(rel, "builtin/"),
		pg:      strings.HasPrefix(rel, "internal/postgres/") && !strings.HasPrefix(rel, "internal/postgres/schematool/"),
		domain:  strings.HasPrefix(rel, "internal/"+m.Domain+"/"),
	}
}
func (r roles) adapter() bool { return r.ports || r.codec || r.inbox || r.exports || r.builtin }
func (r roles) supportsImport(imp string) bool {
	switch imp {
	case "net":
		return r.ports || r.codec || r.domain || r.pg || r.builtin
	case "net/http":
		return r.ports || r.codec || r.pg || r.builtin
	case manifest.Framework + "/httpserver":
		return r.ports || r.codec
	case manifest.Framework + "/idem":
		return r.ports
	case manifest.Framework + "/outbox":
		return r.ports || r.inbox
	case manifest.Framework + "/pgtx":
		return r.ports || r.exports
	case manifest.Framework + "/job":
		return r.ports
	case "github.com/jackc/pgx/v5/pgxpool":
		return r.ports || r.pg
	}
	return false
}
func unsafeSelector(sel string) bool {
	switch sel {
	case "Handle", "HandleFunc", "NewServeMux", "Listen", "ListenAndServe", "ListenAndServeTLS", "ServeTLS", "MountInternalService", "MountAuthenticated", "MountAuthScheme", "MountPublic", "MountPermission", "Mount", "BuildHandlers", "MiddlewareChain", "BindWrites":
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
			case "Registry", "Provide", "ProvideContract", "ProvideValue", "Resolve", "ResolveNamed", "ResolveOptional", "MustResolve":
				return true
			}
		}
	case manifest.Framework + "/tx":
		return (r.domain || r.ports || r.pg) && name == "Transactor" || r.inbox && name == "Strip"
	case manifest.Framework + "/contract":
		return r.ports && name == "Call"
	case manifest.Framework + "/pgtx":
		if (r.exports || r.ports) && name == "IsolationOption" {
			return true
		}
		if r.ports {
			return name == "New" || name == "NewTenant" || name == "Transactor"
		}
		if r.pg {
			return name == "Bound"
		}
	}
	if r.ports && p.ContractModule(imp) != "" && strings.HasPrefix(name, "WrapService") {
		return true
	}
	if name == "ServeHTTP" {
		return r.ports || r.codec
	}
	if r.pg && (name == "Exec" || name == "Query" || name == "QueryRow" || name == "SendBatch") {
		switch base := x.X.(type) {
		case *ast.Ident:
			return r.executors[base.Obj] || name == "Query" && r.fields[x]
		case *ast.CallExpr:
			return r.boundCall(base)
		}
	}
	return false
}

// Only locally named results of pgtx.Bound can issue direct statements.
// appkit-lint additionally type-checks pool calls and dynamic SQL.
func (r roles) boundCall(c *ast.CallExpr) bool {
	if id, ok := c.Fun.(*ast.Ident); ok {
		return id.Name == "executor" && id.Obj == nil
	}
	sel, ok := c.Fun.(*ast.SelectorExpr)
	return ok && bound(sel, r.aliases)
}
func bound(x *ast.SelectorExpr, aliases map[string]string) bool {
	q, ok := x.X.(*ast.Ident)
	return ok && q.Obj == nil && aliases[q.Name] == manifest.Framework+"/pgtx" && x.Sel.Name == "Bound"
}

func (r *roles) trackExecutors(f *ast.File, aliases map[string]string) {
	r.aliases = aliases
	r.executors = map[*ast.Object]bool{}
	r.fields = map[*ast.SelectorExpr]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			for _, arg := range node.Args {
				if s, ok := arg.(*ast.SelectorExpr); ok && s.Sel.Name == "Query" {
					r.fields[s] = true
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok || id.Obj == nil {
					continue
				}
				c := false
				if len(node.Lhs) == 1 && len(node.Rhs) == 1 {
					if call, ok := node.Rhs[0].(*ast.CallExpr); ok {
						c = r.boundCall(call)
					}
				}
				prior, found := r.executors[id.Obj]
				r.executors[id.Obj] = c && (!found || prior)
			}
		}
		return true
	})
}
