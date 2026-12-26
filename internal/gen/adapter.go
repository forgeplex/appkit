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
	if p.tok != "expose" && p.tok != "mcp" {
		p.access(&r.Access, true)
		p.want("@")
	}
	if p.take("mcp") {
		if g.protocol != "mcp" {
			p.fail("@mcp requires protocol mcp")
		}
		p.want("(")
		seen := map[string]bool{}
		for {
			key := p.ident()
			if seen[key] {
				p.fail("duplicate @mcp key %s", key)
			}
			seen[key] = true
			p.want(":")
			v := p.str()
			switch key {
			case "tool":
				r.MCPTool = v
			case "resource":
				r.MCPResource = v
			case "mime":
				r.MCPMime = v
			case "desc":
				r.MCPDesc = v
			default:
				p.fail("unknown @mcp key %s", key)
			}
			if p.take(")") {
				break
			}
			p.want(",")
		}
		if seen["tool"] == seen["resource"] || strings.TrimSpace(r.MCPTool+r.MCPResource) == "" || seen["mime"] && !seen["resource"] {
			p.fail("@mcp requires one non-empty tool or resource; mime is for resources only")
		}
		p.want("@")
	} else if g.protocol == "mcp" {
		p.fail("expected @mcp")
	}
	if p.take("expose") {
		if r.Access.Access() != "" {
			p.fail("@expose inherits access")
		}
		if g.prefix != "" && g.protocol != "mcp" || len(r.Middleware) != 0 {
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
	if g.adapter == "" {
		p.fail("missing @server adapter")
	}
	p.want("handler")
	r.Handler = p.ident()
	if g.protocol != "mcp" || p.kind == scanner.Ident && p.tok != "returns" {
		r.Method = strings.ToUpper(p.ident())
		if p.kind == scanner.String {
			r.Path = g.prefix + p.str()
		} else {
			r.Path = g.prefix + p.routePath()
		}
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
	if r.Expose == "" {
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
	}
	if r.Protocol == "mcp" {
		if r.MCPTool != "" {
			fmt.Fprintf(b, "    @mcp(tool: %q", r.MCPTool)
		} else {
			fmt.Fprintf(b, "    @mcp(resource: %q", r.MCPResource)
		}
		if r.MCPDesc != "" {
			fmt.Fprintf(b, ", desc: %q", r.MCPDesc)
		}
		if r.MCPMime != "" {
			fmt.Fprintf(b, ", mime: %q", r.MCPMime)
		}
		b.WriteString(")\n")
	}
	if r.Expose != "" {
		fmt.Fprintf(b, "    @expose %s\n", r.Expose)
		return
	}
	fmt.Fprintf(b, "    @handler %s", r.Handler)
	if r.Method != "" {
		path := strings.TrimPrefix(r.Path, prefix)
		if !plainPath.MatchString(path) {
			path = strconv.Quote(path)
		}
		fmt.Fprintf(b, "\n    %s %s", strings.ToLower(r.Method), path)
	} else if r.Input != "" || len(r.Access.Responses) > 0 {
		b.WriteString("\n   ")
	}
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
		var endpoint *HTTPRoute
		items := map[[2]string]bool{}
		for i := g.start; i < g.end; i++ {
			r := &h.Routes[i]
			for j, c := range r.Access.Responses {
				r.Access.Responses[j].docs = h.docs[c.Type]
			}
			if strings.ContainsAny(r.Doc, "\r\x00") {
				return HTTPSet{}, fmt.Errorf("%s: invalid @doc", r.Location)
			}
			if r.Protocol == "mcp" {
				item := [2]string{r.MCPTool, r.MCPResource}
				if items[item] {
					return HTTPSet{}, fmt.Errorf("%s: duplicate MCP tool or resource %q", r.Location, r.MCPTool+r.MCPResource)
				}
				items[item] = true
				r.Method, r.Path = "POST", g.prefix
				if r.Path == "" {
					r.Path = "/mcp"
				}
				if r.Expose == "" {
					if endpoint != nil {
						if !slices.Equal(endpoint.Middleware, r.Middleware) {
							return HTTPSet{}, fmt.Errorf("%s: MCP items must share middleware", r.Location)
						}
						// Allow different @permission / @authenticated items on one /mcp endpoint
						// (enforced per tool/resource); forbid mixing @public or @scheme with user auth.
						em, ek := endpoint.mount()
						rm, rk := r.mount()
						userAuth := func(m string) bool { return m == "MountAuthenticated" || m == "MountPermission" }
						if !(em == rm && slices.Equal(ek, rk)) && !(userAuth(em) && userAuth(rm)) {
							return HTTPSet{}, fmt.Errorf("%s: MCP items cannot mix public/scheme with authenticated/permission access", r.Location)
						}
					}
					endpoint = r
				}
			}
			if r.Expose != "" {
				domain, op, _ := strings.Cut(r.Expose, ".")
				if !rePackage.MatchString(domain) || !ValidOperationName(op) || r.Protocol != "mcp" && (protocols[r.Expose] || local) {
					return HTTPSet{}, fmt.Errorf("%s: expected unique @expose domain.Protocol in a separate service", r.Location)
				}
				protocols[r.Expose] = true
				continue
			}
			sig := [2]string{r.Input, r.resultType()}
			if r.Typed() {
				switch kind := r.Access.Responses[0].Kind; kind {
				case "sse", "websocket":
					sig[1] = kind + " " + sig[1]
				}
			}
			prev, ok := methods[r.Handler]
			if len(protocols) > 0 && r.Protocol != "mcp" || !token.IsIdentifier(r.Handler) || r.Handler == "_" || ok && sig != prev {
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
	if r.Protocol != "mcp" {
		if err := checkPattern(mux, r.Pattern()); err != nil {
			return err
		}
	}
	if err := a.resolveResponses(types); err != nil {
		return err
	}
	if r.Protocol == "mcp" && (len(a.Responses) != 1 || a.Responses[0].Kind != "data" && a.Responses[0].Kind != "json" || a.Responses[0].Array || len(a.Responses[0].Headers) > 0) {
		return fmt.Errorf("MCP handler requires one typed result")
	}
	if !r.Typed() && r.Input == "" {
		return nil
	}
	in := types[r.Input]
	if r.Input != "" && in == nil {
		return fmt.Errorf("unknown input type for %s", r.Handler)
	}
	if r.Protocol == "mcp" || r.Typed() && a.Responses[0].Kind == "websocket" {
		if r.MCPResource != "" {
			for name, rule := range in {
				if !strings.Contains(r.MCPResource, "{"+name+"}") || !jsonFieldKey.MatchString(name) || rule.Composite() || rule.IsRaw() || rule.Sensitive {
					return fmt.Errorf("invalid MCP resource parameter %s", name)
				}
			}
		}
		if len(r.Bind) != 0 {
			return fmt.Errorf("unexpected HTTP bindings for message input")
		}
		return nil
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
