package gen

import (
	"fmt"
	"go/token"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/forgeplex/appkit/contract/wire"
)

type routeGroup struct {
	service, prefix, group, when string
	middleware                   []string
	start, end                   int
}

func (p *syntaxParser) routePath() string {
	// Keep valid numeric suffixes (including leading zeroes) as path text.
	old := p.s.Mode
	p.s.Mode &^= scanner.ScanInts
	defer func() { p.s.Mode = old }()
	start := p.s.Position.Offset
	var b strings.Builder
	for p.tok == "/" && p.s.Position.Offset == start+b.Len() {
		b.WriteString(p.next())
		if p.take("{") {
			id := p.ident()
			p.want("}")
			b.WriteString("{" + id + "}")
			continue
		}
		b.WriteString(p.ident())
		for p.tok == "-" && p.s.Position.Offset == start+b.Len() {
			b.WriteString(p.next())
			for p.s.Position.Offset == start+b.Len() && (p.kind == scanner.Ident || p.kind >= '0' && p.kind <= '9') {
				b.WriteString(p.next())
			}
		}
	}
	if b.Len() == 0 {
		p.fail("expected /path")
	}
	return b.String()
}
func (p *syntaxParser) middlewareNames() []string {
	p.want("(")
	names := []string{p.ident()}
	for p.take(",") {
		names = append(names, p.ident())
	}
	p.want(")")
	return names
}

func (p *syntaxParser) services() {
	h := &p.file.http
	h.Version = 1
	h.Audience = "user"
	p.readImports()
	if p.tok == "type" {
		p.file.Types = map[string]map[string]wire.Rule{}
		p.file.locations = map[string]string{}
		for p.tok == "type" {
			p.declaration()
			if p.seenInterface {
				p.fail("HTTP files only declare structs")
			}
		}
	}
	for p.kind != scanner.EOF {
		g := routeGroup{start: len(h.Routes)}
		p.want("@")
		p.want("server")
		p.want("(")
		seen := map[string]bool{}
		for !p.take(")") {
			k := p.ident()
			if seen[k] {
				p.fail("duplicate @server key %s", k)
			}
			seen[k] = true
			p.want(":")
			switch k {
			case "adapter":
				adapter := p.str()
				if adapter == "" || (h.Adapter != "" && h.Adapter != adapter) || g.start > 0 && h.Adapter == "" {
					p.fail("one transport adapter per HTTP file")
				}
				h.Adapter = adapter
			case "auth":
				var auth string
				if p.kind == scanner.String {
					auth = p.str()
				} else {
					auth = p.ident()
				}
				if strings.TrimSpace(auth) == "" {
					p.fail("empty auth")
				}
				if h.Auth != "" && h.Auth != auth {
					p.fail("one approved session policy per target")
				}
				h.Auth = auth
			case "prefix":
				g.prefix = p.routePath()
			case "when":
				g.when = p.ident()
				if !token.IsIdentifier(g.when) || g.when == "_" {
					p.fail("when requires a handler method")
				}
			case "group":
				g.group = p.ident()
			case "middleware":
				p.fail("write @middleware(...) between @server(...) and service")
			default:
				p.fail("unsupported @server key %s", k)
			}
		}
		if h.Adapter != "" {
			if seen["auth"] || !seen["adapter"] {
				p.fail("adapter services declare access on each handler")
			}
			h.Audience = ""
		} else if g.when != "" {
			p.fail("when requires a local handler")
		} else if p.file.Types != nil || len(p.file.imports) > 0 {
			p.fail("local HTTP types require a transport adapter")
		} else if !seen["auth"] {
			p.fail("missing @server auth")
		}
		if p.take("@") {
			p.want("middleware")
			g.middleware = p.middlewareNames()
		}
		p.want("service")
		g.service = p.ident()
		p.want("{")
		for !p.take("}") {
			r := HTTPRoute{Group: g.group, Middleware: slices.Clone(g.middleware), Source: p.s.Position.Filename, Line: p.s.Position.Line, Location: p.s.Position.String()}
			p.want("@")
			if p.take("doc") {
				r.Doc = p.str()
				p.want("@")
			}
			if p.take("middleware") {
				r.Middleware = append(r.Middleware, p.middlewareNames()...)
				p.want("@")
			}
			if h.Adapter != "" {
				r.Service, r.When = g.service, g.when
				p.adapterRoute(&r, g)
				if r.Expose != "" && r.When != "" {
					p.fail("@expose cannot depend on a local handler")
				}
				h.Routes = append(h.Routes, r)
				continue
			}
			p.want("handler")
			alias := p.ident()
			p.want(".")
			r.Operation = alias + "." + p.ident()
			r.Method = strings.ToUpper(p.ident())
			r.Path = g.prefix + p.routePath()
			p.bindings(&r)
			h.Routes = append(h.Routes, r)
		}
		g.end = len(h.Routes)
		if g.start == g.end {
			p.fail("empty service")
		}
		p.file.groups = append(p.file.groups, g)
	}
	if len(h.Routes) == 0 {
		p.fail("expected a service")
	}
}
func (f sourceFile) renderHTTP(b *strings.Builder) {
	h := f.http
	groups := f.groups
	if len(groups) == 0 {
		groups = []routeGroup{{service: h.Audience, end: len(h.Routes)}}
	}
	for i, g := range groups {
		if i > 0 {
			b.WriteByte('\n')
		}
		auth := h.Auth
		if !token.IsIdentifier(auth) {
			auth = strconv.Quote(auth)
		}
		if h.Adapter != "" {
			fmt.Fprintf(b, "@server (\n    adapter: %q\n", h.Adapter)
		} else {
			fmt.Fprintf(b, "@server (\n    auth: %s\n", auth)
		}
		if g.when != "" {
			fmt.Fprintf(b, "    when: %s\n", g.when)
		}
		if g.group != "" {
			fmt.Fprintf(b, "    group: %s\n", g.group)
		}
		if g.prefix != "" {
			fmt.Fprintf(b, "    prefix: %s\n", g.prefix)
		}
		b.WriteString(")\n")
		if len(g.middleware) > 0 {
			fmt.Fprintf(b, "@middleware(%s)\n", strings.Join(g.middleware, ", "))
		}
		fmt.Fprintf(b, "service %s {\n", g.service)
		for j, r := range h.Routes[g.start:g.end] {
			if j != 0 {
				b.WriteByte('\n')
			}
			if r.Doc != "" {
				fmt.Fprintf(b, "    @doc %q\n", r.Doc)
			}
			if checks := r.Middleware[len(g.middleware):]; len(checks) > 0 {
				fmt.Fprintf(b, "    @middleware(%s)\n", strings.Join(checks, ", "))
			}
			if h.Adapter != "" {
				r.renderAdapter(b, g.prefix)
				continue
			}
			fmt.Fprintf(b, "    @handler %s\n    %s %s", r.Operation, strings.ToLower(r.Method), strings.TrimPrefix(r.Path, g.prefix))
			r.renderBindings(b)
		}
		b.WriteString("}\n")
	}
}

func (p *syntaxParser) bindings(r *HTTPRoute) {
	r.Bind = map[string]string{}
	if p.take("{") {
		for !p.take("}") {
			if p.take(".") {
				p.want(".")
				p.want(".")
				r.Infer = true
				p.want("}")
				break
			}
			k := p.ident()
			if k[0] >= 'A' && k[0] <= 'Z' {
				k = snakeField(k)
			}
			if _, ok := r.Bind[k]; ok {
				p.fail("duplicate binding %s", k)
			}
			p.want("=")
			src := p.ident()
			p.want(".")
			r.Bind[k] = src + "." + p.ident()
		}
	} else {
		r.Infer = true
	}
}
func (r HTTPRoute) renderBindings(b *strings.Builder) {
	if r.Infer && len(r.Bind) == 0 {
		b.WriteByte('\n')
		return
	}
	b.WriteString(" {\n")
	for _, k := range slices.Sorted(maps.Keys(r.Bind)) {
		fmt.Fprintf(b, "        %s = %s\n", k, r.Bind[k])
	}
	if r.Infer {
		b.WriteString("        ...\n")
	}
	b.WriteString("    }\n")
}
