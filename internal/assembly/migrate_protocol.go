package assembly

import (
	"go/ast"
	"go/constant"
	"go/types"
	"slices"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"golang.org/x/tools/go/packages"
)

// ProtocolReference is an advisory match, never a grant. The owner of the
// composition root must review the listener, target, and dependency lifetime.
type ProtocolReference struct {
	Module string `json:"module"`
	Expose string `json:"expose"`
}

type protocolIndex map[ProtocolReference][]gen.Binding

// Index only explicitly selected root modules imported by this adapter.
// Discovery cannot change the migration plan or cause dependency downloads.
func indexProtocols(p *manifest.Project, pkg *packages.Package, mod, sum []byte) protocolIndex {
	table := protocolIndex{}
	for _, m := range p.Modules {
		if pkg.Imports[m.Path] == nil {
			continue
		}
		a, err := contractpin.Load(mod, sum, m.Path)
		if err != nil {
			continue
		}
		project, err := manifest.ParseV2(a.Files[declaration])
		if err != nil {
			continue
		}
		groups, err := publishedProtocols(m.Path, project.Domain, a)
		if err != nil {
			continue
		}
		for name, bindings := range groups {
			table[ProtocolReference{m.Path, project.Domain + "." + name}] = bindings
		}
	}
	return table
}

// A reference selects all bindings for a handler. Partial or ambiguous
// matches would silently widen a closed list, so omit the entire suggestion.
func (t protocolIndex) match(patterns []string, public bool) []ProtocolReference {
	var refs []ProtocolReference
	found := map[string]bool{}
	for ref, bindings := range t {
		if !slices.ContainsFunc(bindings, func(b gen.Binding) bool { return slices.Contains(patterns, b.Pattern) }) {
			continue
		}
		for _, b := range bindings {
			if b.Public != public || found[b.Pattern] || !slices.Contains(patterns, b.Pattern) {
				return nil
			}
			found[b.Pattern] = true
		}
		refs = append(refs, ref)
	}
	if len(found) != len(patterns) {
		return nil
	}
	slices.SortFunc(refs, func(a, b ProtocolReference) int {
		return slices.Index(patterns, t[a][0].Pattern) - slices.Index(patterns, t[b][0].Pattern)
	})
	return refs
}

// Recognize only switch cases on the same typed RouteMeta value whose
// original access metadata is passed to the registration.
func forwardedPatterns(info *types.Info, stack []ast.Node, c *ast.CallExpr, method string) []string {
	if method != "MountAuthScheme" && method != "MountPublic" {
		return nil
	}
	field := func(e ast.Expr, name string) types.Object {
		x, ok := ast.Unparen(e).(*ast.SelectorExpr)
		if !ok || x.Sel.Name != name {
			return nil
		}
		id, ok := x.X.(*ast.Ident)
		if !ok {
			return nil
		}
		t, ok := types.Unalias(info.TypeOf(id)).(*types.Named)
		if !ok || t.Obj().Pkg() == nil || t.Obj().Pkg().Path() != manifest.Framework || t.Obj().Name() != "RouteMeta" {
			return nil
		}
		return info.Uses[id]
	}
	obj := field(c.Args[0], "Pattern")
	if obj == nil || method == "MountAuthScheme" && (field(c.Args[1], "AuthScheme") != obj || field(c.Args[2], "AuthPolicy") != obj) {
		return nil
	}
	for i := len(stack) - 1; i >= 2; i-- {
		clause, ok := stack[i].(*ast.CaseClause)
		if !ok {
			continue
		}
		sw, ok := stack[i-2].(*ast.SwitchStmt)
		if !ok || sw.Tag == nil || field(sw.Tag, "Pattern") != obj {
			return nil
		}
		var patterns []string
		for _, e := range clause.List {
			v := info.Types[e].Value
			if v == nil || v.Kind() != constant.String {
				return nil
			}
			patterns = append(patterns, constant.StringVal(v))
		}
		return patterns
	}
	return nil
}
