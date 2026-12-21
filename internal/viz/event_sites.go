package viz

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// Scope constant resolution to this checkout. The broad topology view in
// ScanWorkspace may find other definitions of the same Go identifier.
func (p *eventProject) calls(ctx context.Context, dir string) error {
	return filepath.WalkDir(dir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == dir {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || slices.Contains([]string{"vendor", "node_modules", "testdata", "contract"}, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, _, err := workspace.ReadFile(dir, rel, maxEventInput)
		if err != nil {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
		if err != nil {
			return err
		}
		if ast.IsGenerated(f) {
			return nil
		}
		imports := map[string]string{}
		for _, imp := range f.Imports {
			pkg, _ := strconv.Unquote(imp.Path.Value)
			local := path.Base(pkg)
			if imp.Name != nil {
				local = imp.Name.Name
			}
			imports[local] = pkg
		}
		target, _ := p.TargetIn(path.Dir(rel))
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			var op *gen.Operation
			if fn.Recv == nil && p.Postgres && path.Dir(rel) == "internal/"+p.Domain {
				for _, o := range p.ops {
					if fn.Name.Name == o.Command() {
						op = &o
					}
				}
			}
			for n := range ast.Preorder(fn.Body) {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					continue
				}
				fun, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
				if !ok {
					continue
				}
				site := EventEntry{Kind: "dynamic", Source: fmt.Sprintf("%s:%d", rel, fset.PositionFor(call.Pos(), false).Line), Target: target.Name}
				switch fun.Sel.Name {
				case "Module":
					if target.Name != "" {
						p.moduleSite(target.Name, imports, fun, call)
					}
					continue
				case "Publish":
					if len(call.Args) < 2 {
						continue
					}
					if op != nil && len(call.Args) == 2 && scopeReceiver(fn, fun.X, op.CommandScope()) {
						site.Operation = op.Name
						p.publishSite(&site, fn, imports, call.Args[len(call.Args)-1])
					}
				case "Consumer", "Subscribe", "SubscribeNamed", "NamedConsumer":
					// Dynamic registrations may run under arbitrary conditions.
					// A subscription name alone proves neither group nor delivery.
					i := 0
					if fun.Sel.Name == "SubscribeNamed" || fun.Sel.Name == "NamedConsumer" {
						i = 1
					}
					if i < len(call.Args) {
						site.Topic = literalTopic(call.Args[i])
					}
				default:
					continue
				}
				p.sites = append(p.sites, site)
			}
		}
		return nil
	})
}

// A matching method name is insufficient. Only the command's own managed
// writer parameter identifies the outbox boundary, including shadowed names.
func scopeReceiver(fn *ast.FuncDecl, x ast.Expr, scope string) bool {
	id, ok := ast.Unparen(x).(*ast.Ident)
	if !ok || id.Obj == nil {
		return false
	}
	for _, field := range fn.Type.Params.List {
		if len(field.Names) == 1 && isIdent(field.Type, scope) && field.Names[0].Obj == id.Obj {
			return true
		}
	}
	return false
}

func imported(pkg map[string]string, x ast.Expr) string {
	id, ok := x.(*ast.Ident)
	if !ok || id.Obj != nil {
		return ""
	}
	return pkg[id.Name]
}

// A custom target owns its options. Only directly visible literal options
// give static evidence. Conflicting or computed options remain unknown.
func (p *eventProject) moduleSite(target string, imports map[string]string, sel *ast.SelectorExpr, c *ast.CallExpr) {
	mod := imported(imports, sel.X)
	if mod == "" || len(c.Args) != 1 {
		return
	}
	state := "unknown"
	if opts, ok := ast.Unparen(c.Args[0]).(*ast.CompositeLit); ok {
		if typ, ok := opts.Type.(*ast.SelectorExpr); ok && typ.Sel.Name == "Options" && imported(imports, typ.X) == mod {
			state = "enabled"
			for _, v := range opts.Elts {
				field, ok := v.(*ast.KeyValueExpr)
				if !ok {
					state = "unknown"
					break
				}
				if !isIdent(field.Key, "DisableWorkers") {
					continue
				}
				switch {
				case isIdent(field.Value, "true"):
					state = "disabled"
				case !isIdent(field.Value, "false"):
					state = "unknown"
				}
			}
		}
	}
	if p.mounts[target] == nil {
		p.mounts[target] = map[string]string{}
	}
	if prev := p.mounts[target][mod]; prev != "" && prev != state {
		state = "unknown"
	}
	p.mounts[target][mod] = state
}

func isIdent(x ast.Expr, name string) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == name
}

var eventTopic = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)

func literalTopic(x ast.Expr) string {
	text, ok := resolveStringExpr(x, "", nil)
	if !ok || len(text) > 200 || !eventTopic.MatchString(text) {
		return ""
	}
	return text
}

// Follow one local assignment only when the event has no intervening use,
// mutation or escape. Calls through helpers are evidence gaps.
func (p *eventProject) publishSite(row *EventEntry, fn *ast.FuncDecl, imports map[string]string, x ast.Expr) {
	if id, ok := x.(*ast.Ident); ok && id.Obj != nil {
		a, ok := id.Obj.Decl.(*ast.AssignStmt)
		if !ok || len(a.Rhs) != 1 {
			return
		}
		def, ok := a.Lhs[0].(*ast.Ident)
		if !ok || def.Obj != id.Obj {
			return
		}
		for n := range ast.Preorder(fn.Body) {
			if other, ok := n.(*ast.Ident); ok && other.Obj == id.Obj && other != def && other != id {
				return
			}
		}
		x = a.Rhs[0]
	}
	var pkg, symbol string
	typed := false
	switch v := ast.Unparen(x).(type) {
	case *ast.CompositeLit:
		typ, ok := v.Type.(*ast.SelectorExpr)
		if !ok || typ.Sel.Name != "Event" || imported(imports, typ.X) != manifest.Framework {
			return
		}
		for _, f := range v.Elts {
			kv, ok := f.(*ast.KeyValueExpr)
			if !ok || !isIdent(kv.Key, "Topic") {
				continue
			}
			row.Topic = literalTopic(kv.Value)
			if ref, ok := kv.Value.(*ast.SelectorExpr); ok {
				pkg = imported(imports, ref.X)
				if s, ok := strings.CutPrefix(ref.Sel.Name, "Topic"); ok {
					symbol = s
				}
			}
		}
	case *ast.CallExpr:
		sel, ok := v.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Event" || len(v.Args) != 0 {
			return
		}
		composite, ok := ast.Unparen(sel.X).(*ast.CompositeLit)
		if !ok {
			return
		}
		typ, ok := composite.Type.(*ast.SelectorExpr)
		if !ok {
			return
		}
		pkg, symbol = imported(imports, typ.X), typ.Sel.Name
		typed = true
	default:
		return
	}
	var matches []gen.EventDeclaration
	for _, d := range p.schemas {
		name := d.Name
		if d.Format == 2 {
			name += "V2"
		}
		if row.Topic == d.Topic || pkg == p.Module+"/contract/"+d.Package && symbol == name {
			matches = append(matches, d)
		}
	}
	if len(matches) == 1 {
		row.Topic = matches[0].Topic
		// A manually assembled appkit.Event can carry an arbitrary payload.
		// Retain topic and declaration evidence but no proven field set.
		row.bind(matches[0])
		if !typed || slices.ContainsFunc(p.schemas, func(d gen.EventDeclaration) bool {
			return row.Topic == d.Topic && (d.Package != row.Contract || d.Name != matches[0].Name)
		}) {
			row.Fields = nil
		}
	}
	if row.Topic != "" {
		row.Kind = "publish"
	}
}
