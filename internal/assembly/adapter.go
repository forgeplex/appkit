package assembly

import (
	"fmt"
	"go/ast"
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
// the directory name (including main). Only read the package clause.
func (in *packageInputs) addAdapter(dir string, p *manifest.Project, file string, set gen.HTTPSet) error {
	key := set.Adapter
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
	set.Package = path.Base(key)
	if _, ok := p.TargetIn(key); ok {
		set.Package = "main"
		entries = nil
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, ".gen.go") || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
			continue
		}
		raw, state, err := required(dir, key+"/"+name)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), state.Path, raw, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		set.Package = f.Name.Name
		in.sources = append(in.sources, state)
		break
	}
	if !token.IsIdentifier(set.Package) || set.Package == "_" {
		return fmt.Errorf("%s: add a Go package for the transport adapter", key)
	}
	in.adapters[key] = set
	return nil
}

// A domain's .appkit files can live in a nested module at a different
// version. The root module's generated Register is the implementation the
// host actually links. Check its path-bound generation marker and identity,
// then select literal protocol bindings. Never execute dependency code.
func publishedProtocols(module, domain string, archive *contractpin.Archive) (map[string][]gen.Binding, error) {
	project, err := manifest.ParseV2(archive.Files[declaration])
	if err != nil || project.Kind != "domain" || project.Domain != domain || project.Module != module {
		return nil, fmt.Errorf("%s: expected the published domain %s", module, domain)
	}
	const source = "internal/module/module.go"
	body := archive.Files[source]
	if !intact(source, body) {
		return nil, fmt.Errorf("%s: missing or edited generated module", module)
	}
	f, err := parser.ParseFile(token.NewFileSet(), source, body, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	out := map[string][]gen.Binding{}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !isIdent(sel.X, "reg") {
			return true
		}
		var b gen.Binding
		switch {
		case sel.Sel.Name == "MountPublic" && len(call.Args) == 2:
			b.Public = true
		case sel.Sel.Name == "MountAuthScheme" && len(call.Args) == 4:
			b.Scheme = literalString(call.Args[1])
			b.Policy = literalString(call.Args[2])
			if b.Scheme == "" || b.Policy == "" {
				return false
			}
		default:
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
		b.Pattern = literalString(call.Args[0])
		if b.Pattern != "" {
			out[field.Sel.Name] = append(out[field.Sel.Name], b)
		}
		return false
	})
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
			if r.Expose == "" {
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
