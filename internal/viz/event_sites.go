package viz

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/gosource"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// Limit symbolic references to declarations in this checkout. A second
// domain can have a different event with the same Go identifier.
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
			// A nested Go module is a separate checkout, even when the
			// caller supplied its parent as the host.
			if _, err := os.Lstat(filepath.Join(name, "go.mod")); err == nil {
				return filepath.SkipDir
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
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
		ignored, conditional := gosource.Classify(d.Name(), src)
		if ignored {
			return nil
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
			if target.Mode == "postgres" && f.Name.Name == "main" && fn.Name.Name == "options" && fn.Recv == nil {
				mount := targetMounts{source: fmt.Sprintf("%s:%d", rel, fset.PositionFor(fn.Pos(), false).Line)}
				if _, duplicate := p.mounts[target.Name]; !duplicate && !conditional {
					mount.modules = literalMounts(fn.Body, imports)
				}
				p.mounts[target.Name] = mount
			}
			var op *gen.Operation
			if !conditional && fn.Recv == nil && p.Postgres && path.Dir(rel) == "internal/"+p.Domain {
				for _, o := range p.ops {
					if o.Write() && fn.Name.Name == o.Command() {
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
			return unchangedWriter(fn.Body, id.Obj)
		}
	}
	return false
}

// A parameter still has the same AST object after reassignment. Require the
// original scope and embedded writer throughout the command, including closures.
// Taking either address lets another function replace the writer.
func unchangedWriter(body *ast.BlockStmt, param *ast.Object) bool {
	targetsWriter := func(x ast.Expr) bool {
		if sel, ok := ast.Unparen(x).(*ast.SelectorExpr); ok {
			if sel.Sel.Name != "Writes" && sel.Sel.Name != "BatchWrites" {
				return false
			}
			x = sel.X
		}
		id, ok := ast.Unparen(x).(*ast.Ident)
		return ok && id.Obj == param
	}
	for n := range ast.Preorder(body) {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			if slices.ContainsFunc(stmt.Lhs, targetsWriter) {
				return false
			}
		case *ast.RangeStmt:
			if targetsWriter(stmt.Key) || targetsWriter(stmt.Value) {
				return false
			}
		case *ast.UnaryExpr:
			if stmt.Op == token.AND && targetsWriter(stmt.X) {
				return false
			}
		}
	}
	return true
}

func imported(pkg map[string]string, x ast.Expr) string {
	id, ok := x.(*ast.Ident)
	if !ok || id.Obj != nil {
		return ""
	}
	return pkg[id.Name]
}

// target.tmpl takes the regular module list from options().Modules.
// Only direct literal returns give a closed set. A helper, a branch, or
// any other custom installation path must not look like an empty list.
func literalMounts(body *ast.BlockStmt, imports map[string]string) map[string]string {
	opts := returnedLiteral(body)
	if opts == nil {
		return nil
	}
	typ, ok := opts.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "Options" || imported(imports, typ.X) != manifest.Framework+"/bootstrap" {
		return nil
	}
	var list *ast.CompositeLit
	for _, item := range opts.Elts {
		field, ok := item.(*ast.KeyValueExpr)
		if !ok {
			return nil
		}
		if isIdent(field.Key, "Modules") {
			fn, ok := field.Value.(*ast.FuncLit)
			if !ok || list != nil {
				return nil
			}
			list = returnedLiteral(fn.Body)
		}
	}
	if list == nil {
		return nil
	}
	arr, ok := list.Type.(*ast.ArrayType)
	if !ok || arr.Len != nil {
		return nil
	}
	el, ok := arr.Elt.(*ast.SelectorExpr)
	if !ok || el.Sel.Name != "Module" || imported(imports, el.X) != manifest.Framework {
		return nil
	}
	modules := map[string]string{}
	for _, item := range list.Elts {
		c, ok := item.(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			return nil
		}
		sel, ok := c.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Module" {
			return nil
		}
		mod := imported(imports, sel.X)
		if mod == "" || modules[mod] != "" {
			return nil
		}
		modules[mod] = workerOption(c.Args[0], mod, imports)
	}
	return modules
}

func returnedLiteral(body *ast.BlockStmt) *ast.CompositeLit {
	if len(body.List) != 1 {
		return nil
	}
	ret, ok := body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 2 || !isIdent(ret.Results[1], "nil") {
		return nil
	}
	lit, _ := ast.Unparen(ret.Results[0]).(*ast.CompositeLit)
	return lit
}

func workerOption(x ast.Expr, mod string, imports map[string]string) string {
	opts, ok := ast.Unparen(x).(*ast.CompositeLit)
	if !ok {
		return "unknown"
	}
	typ, ok := opts.Type.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "Options" || imported(imports, typ.X) != mod {
		return "unknown"
	}
	for _, v := range opts.Elts {
		field, ok := v.(*ast.KeyValueExpr)
		if !ok {
			return "unknown"
		}
		if !isIdent(field.Key, "DisableWorkers") {
			continue
		}
		if value, ok := field.Value.(*ast.Ident); !ok || value.Obj != nil {
			return "unknown"
		}
		if isIdent(field.Value, "true") {
			return "disabled"
		}
		if !isIdent(field.Value, "false") {
			return "unknown"
		}
	}
	return "enabled"
}

func isIdent(x ast.Expr, name string) bool {
	id, ok := x.(*ast.Ident)
	return ok && id.Name == name
}

var eventTopic = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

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
