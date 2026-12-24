package assembly

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

const adapterFile = "appkit_http.gen.go"

// The transport grant is an exact directory. The package may differ from
// the directory name (including main). Resolve constructor types from syntax only.
func (in *packageInputs) addAdapter(dir string, p *manifest.Project, file string, set gen.HTTPSet) error {
	key := set.Adapter
	// Adapterless MCP exposure declarations have no local package to mount.
	if key == "" && !set.LocalHandlers() {
		return nil
	}
	if !slices.Contains(p.Adapters.Transport, key) || key == "." || strings.HasPrefix(key, "docs/") || strings.HasPrefix(key, "sdk/") {
		return fmt.Errorf("%s: adapter %q requires an approved transport directory", file, key)
	}
	if _, exists := in.adapters[key]; exists {
		return fmt.Errorf("%s: use one HTTP declaration file for adapter %s", file, key)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), key)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	set.Package = ""
	if _, ok := p.TargetIn(key); ok {
		set.Package = "main"
	}
	selected := set.LocalHandlers() && slices.ContainsFunc(p.Targets, func(t manifest.Target) bool {
		return slices.ContainsFunc(t.Handlers, func(h manifest.Handler) bool { return h.Adapter == key })
	})
	for _, entry := range entries {
		name := entry.Name()
		if set.Package == "main" && name == "main.go" {
			continue
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".gen.go") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		raw, state, err := required(dir, key+"/"+name)
		if err != nil {
			return err
		}
		mode := parser.ParseComments | parser.SkipObjectResolution
		if !selected {
			mode |= parser.PackageClauseOnly
		}
		files := token.NewFileSet()
		f, err := parser.ParseFile(files, state.Path, raw, mode)
		if err != nil {
			return err
		}
		if ast.IsGenerated(f) {
			continue
		}
		in.sources = append(in.sources, state)
		if ignoredAdapterFile(f) {
			continue
		}
		if set.Package != "" && set.Package != f.Name.Name {
			return fmt.Errorf("%s: conflicting Go packages for adapter %q", file, key)
		}
		set.Package = f.Name.Name
		if selected {
			if err := set.ReadConstructor(f, files); err != nil {
				return err
			}
		}
	}
	if set.Package == "" {
		set.Package = path.Base(key)
	}
	if !token.IsIdentifier(set.Package) || set.Package == "_" {
		return fmt.Errorf("%s: add a Go package for the transport adapter", key)
	}
	if err := set.CheckNativeHandlers(); err != nil {
		return err
	}
	in.adapters[key] = set
	return nil
}

// Ignore standalone generator commands, independent of the machine or tag
// used to regenerate this adapter. Other build variants must agree on a name.
func ignoredAdapterFile(f *ast.File) bool {
	for _, g := range f.Comments {
		for _, comment := range g.List {
			if expr, err := constraint.Parse(comment.Text); err == nil && expr.String() == "ignore" {
				return true
			}
		}
	}
	return false
}

// A domain's .appkit files can live in a nested module at a different
// version. The root module's generated Register is the implementation the
// host actually links. Check its path-bound generation marker and identity,
// then select literal protocol bindings. Never execute dependency code.
func publishedRegistry(module, domain string, archive *contractpin.Archive) (string, *ast.File, error) {
	project, err := manifest.ParseV2(archive.Files[declaration])
	if err != nil || project.Kind != "domain" || (domain != "" && project.Domain != domain) || project.Module != module {
		return "", nil, fmt.Errorf("%s: expected the published domain %s", module, domain)
	}
	const source = "internal/module/module.go"
	body := archive.Files[source]
	if !intact(source, body) {
		return "", nil, fmt.Errorf("%s: missing or edited generated module", module)
	}
	f, err := parser.ParseFile(token.NewFileSet(), source, body, parser.SkipObjectResolution)
	return project.Domain, f, err
}
func publishedProtocols(module, domain string, archive *contractpin.Archive) (map[string][]gen.Binding, error) {
	_, f, err := publishedRegistry(module, domain, archive)
	if err != nil {
		return nil, err
	}
	out := map[string][]gen.Binding{}
	excluded := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !isIdent(sel.X, "reg") {
			return true
		}
		if len(call.Args) == 0 {
			return true
		}
		handler, ok := call.Args[len(call.Args)-1].(*ast.CallExpr)
		if !ok || !isIdent(handler.Fun, "protocolHandler") || len(handler.Args) != 1 {
			return false
		}
		addr, ok := handler.Args[0].(*ast.UnaryExpr)
		if !ok || addr.Op != token.AND {
			return false
		}
		field, ok := addr.X.(*ast.SelectorExpr)
		if !ok || !isIdent(field.X, "handlers") {
			return false
		}
		name := field.Sel.Name
		b := gen.Binding{Pattern: literalString(call.Args[0])}
		switch {
		case sel.Sel.Name == "MountPublic" && len(call.Args) == 2:
			b.Public = true
		case sel.Sel.Name == "MountAuthScheme" && len(call.Args) == 4:
			b.Scheme = literalString(call.Args[1])
			b.Policy = literalString(call.Args[2])
		}
		// A protocol is indivisible. Never export a partial projection of
		// a group which also has internal or user-bound registrations.
		if b.Pattern == "" || !b.Public && (b.Scheme == "" || b.Policy == "") {
			excluded[name] = true
		} else {
			out[name] = append(out[name], b)
		}
		return false
	})
	for name := range excluded {
		delete(out, name)
	}
	return out, nil
}
func isIdent(x ast.Expr, name string) bool { id, ok := x.(*ast.Ident); return ok && id.Name == name }

func (in *packageInputs) resolveProtocols(p *manifest.Project, pin func(string) (*contractpin.Archive, error)) error {
	for _, key := range slices.Sorted(maps.Keys(in.adapters)) {
		set := in.adapters[key]
		if len(set.Imports) == 0 {
			continue
		}
		protocols := map[string][]gen.Binding{}
		for _, domain := range slices.Sorted(maps.Keys(set.Imports)) {
			module := set.Imports[domain]
			if !slices.ContainsFunc(p.Modules, func(m manifest.Module) bool { return m.Path == module }) {
				return fmt.Errorf("%s: @expose requires declared module %s", key, module)
			}
			a, err := pin(module)
			if err != nil {
				return err
			}
			table, err := publishedProtocols(module, domain, a)
			if err != nil {
				return err
			}
			for name, bindings := range table {
				protocols[domain+"."+name] = bindings
			}
		}
		var resolved []gen.HTTPRoute
		for _, r := range set.Routes {
			if r.Expose == "" || r.Protocol == "mcp" {
				resolved = append(resolved, r)
				continue
			}
			bindings := protocols[r.Expose]
			if len(bindings) == 0 {
				return fmt.Errorf("%s: %s is not a published public or signed protocol", r.Location, r.Expose)
			}
			for _, b := range bindings {
				r.Access = b
				r.Method, r.Path, _ = strings.Cut(b.Pattern, " ")
				resolved = append(resolved, r)
			}
		}
		set.Routes = resolved
		in.adapters[key] = set
	}
	return nil
}
