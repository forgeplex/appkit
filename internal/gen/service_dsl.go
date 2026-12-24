package gen

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// A service binds the domain interface to its own generated transport.
// Access is still selected by the owning project's exposure declaration.
type domainService struct {
	Handlers  []HTTPRoute
	Protocols []Protocol
}

type methodPolicy struct {
	Public, Platform, Challenge, InvalidateLocal, Guarded bool
	TenantFrom                                            *TenantSelector
	TenantBatch                                           *BatchSelector
	SharedWhen                                            *SharedSelector
	Snapshot                                              map[string]string
	Summary, Validate                                     string
}

func (p *syntaxParser) policyAnnotation(attr string, def *Definition) bool {
	var m methodPolicy
	if def.policy != nil {
		m = *def.policy
	}
	check := func(duplicate bool) {
		if duplicate {
			p.fail("duplicate @%s", attr)
		}
	}
	switch attr {
	case "public":
		check(m.Public)
		m.Public = true
	case "platform":
		check(m.Platform)
		m.Platform = true
	case "challenge":
		check(m.Challenge)
		m.Challenge = true
	case "invalidateLocal":
		check(m.InvalidateLocal)
		m.InvalidateLocal = true
	case "guarded":
		check(m.Guarded)
		m.Guarded = true
	case "tenantFrom", "tenantLookup":
		check(m.TenantFrom != nil)
		p.want("(")
		s := &TenantSelector{Lookup: attr == "tenantLookup"}
		if !s.Lookup {
			s.Field = p.ident()
			p.want(",")
		}
		s.Permission = p.str()
		p.want(")")
		m.TenantFrom = s
	case "tenantBatch":
		check(m.TenantBatch != nil)
		p.want("(")
		m.TenantBatch = &BatchSelector{Permission: p.str()}
		p.want(")")
	case "sharedWhen":
		check(m.SharedWhen != nil)
		p.want("(")
		field := p.ident()
		p.want(",")
		value := p.str()
		p.want(",")
		m.SharedWhen = &SharedSelector{Field: field, Value: value, Permission: p.str()}
		p.want(")")
	case "snapshot":
		check(m.Snapshot != nil)
		p.want("(")
		m.Snapshot = map[string]string{}
		for {
			k := p.ident()
			check(m.Snapshot[k] != "")
			m.Snapshot[k] = p.ident()
			if !p.take(",") {
				break
			}
		}
		p.want(")")
	case "summary":
		check(m.Summary != "")
		p.want("(")
		m.Summary = p.ident()
		p.want(")")
	case "validate":
		check(m.Validate != "")
		p.want("(")
		m.Validate = p.str()
		if m.Validate == "" {
			p.fail("empty @validate")
		}
		p.want(")")
	default:
		return false
	}
	def.policy = &m
	return true
}

func (m methodPolicy) render(b *strings.Builder) {
	for _, flag := range []struct {
		name string
		on   bool
	}{{"public", m.Public}, {"platform", m.Platform}, {"challenge", m.Challenge}, {"invalidateLocal", m.InvalidateLocal}, {"guarded", m.Guarded}} {
		if flag.on {
			fmt.Fprintf(b, "    @%s\n", flag.name)
		}
	}
	if s := m.TenantFrom; s != nil {
		if s.Lookup {
			fmt.Fprintf(b, "    @tenantLookup(%q)\n", s.Permission)
		} else {
			fmt.Fprintf(b, "    @tenantFrom(%s, %q)\n", s.Field, s.Permission)
		}
	}
	if s := m.TenantBatch; s != nil {
		fmt.Fprintf(b, "    @tenantBatch(%q)\n", s.Permission)
	}
	if s := m.SharedWhen; s != nil {
		fmt.Fprintf(b, "    @sharedWhen(%s, %q, %q)\n", s.Field, s.Value, s.Permission)
	}
	if m.Snapshot != nil {
		var fields []string
		for _, k := range slices.Sorted(maps.Keys(m.Snapshot)) {
			fields = append(fields, k+" "+m.Snapshot[k])
		}
		fmt.Fprintf(b, "    @snapshot(%s)\n", strings.Join(fields, ", "))
	}
	if m.Summary != "" {
		fmt.Fprintf(b, "    @summary(%s)\n", m.Summary)
	}
	if m.Validate != "" {
		fmt.Fprintf(b, "    @validate(%q)\n", m.Validate)
	}
}

func (p *syntaxParser) domainService() *domainService {
	s := new(domainService)
	p.want("{")
	for !p.take("}") {
		p.want("@")
		doc := ""
		if p.take("doc") {
			doc = p.str()
			p.want("@")
		}
		if p.take("handler") {
			h := HTTPRoute{Doc: doc, Operation: p.name("handlers"), Method: strings.ToUpper(p.ident()), Path: p.routePath()}
			p.bindings(&h)
			s.Handlers = append(s.Handlers, h)
			continue
		}
		if doc != "" {
			p.fail("use @doc before an individual protocol route")
		}
		p.want("protocol")
		proto := Protocol{Name: p.name("protocols")}
		if p.take("when") {
			proto.When = p.str()
			if proto.When == "" {
				p.fail("empty when")
			}
		}
		if p.take("unless") {
			proto.Unless = p.str()
			if proto.Unless == "" {
				p.fail("empty unless")
			}
		}
		p.want("{")
		for !p.take("}") {
			var r Binding
			p.want("@")
			if p.take("doc") {
				r.Doc = p.str()
				p.want("@")
			}
			p.access(&r, false)
			method := strings.ToUpper(p.ident())
			r.Pattern = method + " " + p.str()
			if p.tok == "returns" {
				r.Responses = p.responses(method)
				if !r.Responses[0].native() || proto.Probe() {
					p.fail("protocols require a native response on a user handler")
				}
			}
			if err := r.validate(); err != nil {
				p.fail("%v", err)
			}
			proto.Routes = append(proto.Routes, r)
		}
		s.Protocols = append(s.Protocols, proto)
	}
	return s
}

func (s domainService) render(b *strings.Builder, domain string) {
	fmt.Fprintf(b, "\nservice %s {\n", domain)
	for _, h := range s.Handlers {
		if h.Doc != "" {
			fmt.Fprintf(b, "    @doc %q\n", h.Doc)
		}
		fmt.Fprintf(b, "    @handler %s\n    %s %s", h.Operation, strings.ToLower(h.Method), h.Path)
		h.renderBindings(b)
	}
	for _, proto := range s.Protocols {
		fmt.Fprintf(b, "    @protocol %s", proto.Name)
		if proto.When != "" {
			fmt.Fprintf(b, " when %q", proto.When)
		}
		if proto.Unless != "" {
			fmt.Fprintf(b, " unless %q", proto.Unless)
		}
		b.WriteString(" {\n")
		for _, r := range proto.Routes {
			if r.Doc != "" {
				fmt.Fprintf(b, "        @doc %q\n", r.Doc)
			}
			b.WriteString("        @")
			switch {
			case r.Public:
				b.WriteString("public")
			case r.Internal:
				b.WriteString("internal")
			case r.Permission != "":
				fmt.Fprintf(b, "permission(%q)", r.Permission)
			default:
				fmt.Fprintf(b, "scheme(%q, %q)", r.Scheme, r.Policy)
			}
			method, path, _ := strings.Cut(r.Pattern, " ")
			fmt.Fprintf(b, " %s %q", strings.ToLower(method), path)
			renderResponses(b, r.Responses, "        ")
			b.WriteByte('\n')
		}
		b.WriteString("    }\n")
	}
	b.WriteString("}\n")
}

func (p *syntaxParser) access(r *Binding, local bool) {
	switch p.ident() {
	case "authenticated":
		if !local {
			p.fail("expected protocol access")
		}
		r.Authenticated = true
	case "public":
		r.Public = true
	case "internal":
		if local {
			p.fail("internal protocols cannot be published")
		}
		r.Internal = true
	case "permission":
		p.want("(")
		r.Permission = p.str()
		p.want(")")
	case "scheme":
		p.want("(")
		r.Scheme = p.str()
		p.want(",")
		r.Policy = p.str()
		p.want(")")
	default:
		p.fail("expected protocol access")
	}
}
