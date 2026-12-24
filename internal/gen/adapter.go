package gen

import (
	"fmt"
	"go/token"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/forgeplex/appkit/contract/wire"
)

// Adapter services run at the point where the host already knows its
// dependencies and listener. An adapter never changes a domain contract.
func (p *syntaxParser) adapterRoute(r *HTTPRoute, g routeGroup) {
	if p.take("expose") {
		if g.prefix != "" || len(r.Middleware) != 0 {
			p.fail("@expose inherits the domain's exact binding")
		}
		name := p.ident()
		p.want(".")
		if p.file.imports[name] == "" || p.file.imports[name] == "time" {
			p.fail("@expose requires an imported domain %s", name)
		}
		p.used[name] = true
		r.Expose = name + "." + p.ident()
		return
	}
	p.access(&r.Access, true)
	p.want("@")
	p.want("handler")
	r.Handler = p.ident()
	r.Method = strings.ToUpper(p.ident())
	if p.kind == scanner.String {
		r.Path = g.prefix + p.str()
	} else {
		r.Path = g.prefix + p.routePath()
	}
	if p.take("(") {
		r.Input = p.ident()
		p.want(")")
	}
	if r.Input != "" || p.tok == "returns" {
		r.Access.Responses = p.responses(r.Method)
		if r.Typed() || r.Input != "" {
			p.bindings(r)
		}
	}
}

// Raw handlers use ServeMux patterns unchanged, including exact endings and
// method-independent file handlers. The contract route grammar stays strict.
var plainPath = regexp.MustCompile(`^(/([a-zA-Z_][a-zA-Z0-9_-]*|\{[a-zA-Z_][a-zA-Z0-9_]*\}))+$`)

func (r HTTPRoute) Pattern() string {
	if r.Method == "ANY" {
		return r.Path
	}
	return r.Method + " " + r.Path
}
func (r HTTPRoute) renderAdapter(b *strings.Builder, prefix string) {
	if r.Expose != "" {
		fmt.Fprintf(b, "    @expose %s\n", r.Expose)
		return
	}
	a := r.Access
	switch {
	case a.Public:
		b.WriteString("    @public\n")
	case a.Authenticated:
		b.WriteString("    @authenticated\n")
	case a.Permission != "":
		fmt.Fprintf(b, "    @permission(%q)\n", a.Permission)
	default:
		fmt.Fprintf(b, "    @scheme(%q, %q)\n", a.Scheme, a.Policy)
	}
	path := strings.TrimPrefix(r.Path, prefix)
	if !plainPath.MatchString(path) {
		path = strconv.Quote(path)
	}
	fmt.Fprintf(b, "    @handler %s\n    %s %s", r.Handler, strings.ToLower(r.Method), path)
	if r.Input != "" {
		fmt.Fprintf(b, " (%s)", r.Input)
	}
	renderResponses(b, r.Access.Responses, "    ")
	if r.Typed() || r.Input != "" {
		r.renderBindings(b)
	} else {
		b.WriteByte('\n')
	}
}

func (f sourceFile) adapterSet(path string) (HTTPSet, error) {
	h := f.http
	h.Imports = maps.Clone(f.imports)
	for alias, pkg := range h.Imports {
		if pkg == "time" {
			delete(h.Imports, alias)
		}
	}
	if len(f.Types) > 0 {
		owners := map[string]string{}
		for name := range f.Types {
			owners[name] = path
		}
		files, types, err := resolveScopes(map[string]*structScope{h.Adapter: {map[string]sourceFile{path: f}, f.Types, owners}}, h.Adapter)
		if err != nil {
			return HTTPSet{}, err
		}
		for _, name := range slices.Sorted(maps.Keys(types)) {
			if err := validateNames(wire.Rule{Fields: types[name]}); err != nil {
				return HTTPSet{}, fmt.Errorf("%s: %s: %w", path, name, err)
			}
		}
		h.Types = types
		h.docs = files[path].docs
	}
	services := map[string]bool{}
	methods := map[string][2]string{}
	for _, g := range f.groups {
		if !ValidOperationName(g.service) || services[g.service] {
			return HTTPSet{}, fmt.Errorf("%s: expected unique exported service name, got %q", path, g.service)
		}
		services[g.service] = true
		mux := http.NewServeMux()
		protocols := map[string]bool{}
		local := false
		for i := g.start; i < g.end; i++ {
			r := &h.Routes[i]
			for j, c := range r.Access.Responses {
				r.Access.Responses[j].docs = h.docs[c.Type]
			}
			if strings.ContainsAny(r.Doc, "\r\x00") {
				return HTTPSet{}, fmt.Errorf("%s: invalid @doc", r.Location)
			}
			if r.Expose != "" {
				domain, op, _ := strings.Cut(r.Expose, ".")
				if !rePackage.MatchString(domain) || !ValidOperationName(op) || protocols[r.Expose] || local {
					return HTTPSet{}, fmt.Errorf("%s: expected unique @expose domain.Protocol in a separate service", r.Location)
				}
				protocols[r.Expose] = true
				continue
			}
			sig := [2]string{r.Input, r.resultType()}
			prev, ok := methods[r.Handler]
			if len(protocols) > 0 || !token.IsIdentifier(r.Handler) || r.Handler == "_" || ok && sig != prev {
				return HTTPSet{}, fmt.Errorf("%s: invalid or conflicting local handler %s", r.Location, r.Handler)
			}
			local = true
			methods[r.Handler] = sig
			if err := r.checkAdapter(h.Types, mux); err != nil {
				return HTTPSet{}, fmt.Errorf("%s: %w", r.Location, err)
			}
		}
	}
	return h, nil
}

// URL parameters and wire keys can be Go keywords such as "type" or explicit JSON keys.
func wireKey(name string) bool {
	return token.IsIdentifier(name) || token.Lookup(name).IsKeyword() || jsonFieldKey.MatchString(name)
}

func (r *HTTPRoute) checkAdapter(types map[string]map[string]wire.Rule, mux *http.ServeMux) error {
	a := r.Access
	a.Pattern = r.Pattern()
	if err := a.validateAccess(true); err != nil {
		return err
	}
	if err := r.checkMiddleware(); err != nil {
		return err
	}
	if !strings.HasPrefix(r.Path, "/") || strings.ContainsAny(r.Path, " \r\n\t?#\\") || !slices.Contains([]string{"ANY", "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}, r.Method) {
		return fmt.Errorf("invalid HTTP pattern %q", r.Pattern())
	}
	if err := checkPattern(mux, r.Pattern()); err != nil {
		return err
	}
	if err := a.resolveResponses(types); err != nil {
		return err
	}
	if !r.Typed() && r.Input == "" {
		return nil
	}
	in := types[r.Input]
	if r.Input != "" && in == nil {
		return fmt.Errorf("unknown input type for %s", r.Handler)
	}
	if r.Method == "ANY" || r.Method == "HEAD" || r.Method == "OPTIONS" {
		return fmt.Errorf("%s requires a raw handler", r.Method)
	}
	pathKeys := map[string]bool{}
	for _, part := range strings.Split(r.Path, "/") {
		if strings.HasPrefix(part, "{") {
			key := strings.TrimSuffix(part[1:], "}")
			if !wireKey(key) {
				return fmt.Errorf("invalid typed path parameter %s", part)
			}
			pathKeys[key] = true
		}
	}
	for key := range r.Bind {
		if _, ok := in[key]; !ok {
			return fmt.Errorf("unknown input %s", key)
		}
	}
	used := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(in)) {
		rule := in[key]
		src, ok := r.Bind[key]
		if !ok && r.Infer {
			switch {
			case pathKeys[key]:
				src = "path." + key
			case r.Method == "GET" || r.Method == "DELETE":
				src = "query." + key
			default:
				src = "body." + key
			}
			r.Bind[key] = src
		}
		location, name, _ := strings.Cut(src, ".")
		if used[src] || !wireKey(name) {
			return fmt.Errorf("missing or duplicate source for %s", key)
		}
		used[src] = true
		if rule.Sensitive && location != "body" {
			return fmt.Errorf("sensitive field %s requires a request body", key)
		}
		switch location {
		case "path":
			if !pathKeys[name] || rule.Optional || rule.Composite() || rule.IsRaw() {
				return fmt.Errorf("invalid path source %s", src)
			}
		case "body":
			if r.Method == "GET" || r.Method == "DELETE" {
				return fmt.Errorf("unexpected body source %s", src)
			}
		case "query":
			if rule.Composite() || rule.IsRaw() {
				return fmt.Errorf("composite query source %s", src)
			}
		default:
			return fmt.Errorf("invalid source %s", src)
		}
		if other := rule.DistinctFrom; other != "" {
			b, ok := in[other]
			if !ok || key == other || rule.Optional || rule.Composite() || b.Optional || b.Composite() {
				return fmt.Errorf("invalid comparison for %s", key)
			}
		}
	}
	for key := range pathKeys {
		if !used["path."+key] {
			return fmt.Errorf("unbound parameter %s", key)
		}
	}
	return nil
}
