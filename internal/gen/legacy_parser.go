package gen

import (
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
)

// The old grammar is only used to inspect an explicitly supplied baseline.
func (p *syntaxParser) fields(depth int) map[string]wire.Rule {
	fields := map[string]wire.Rule{}
	p.want("{")
	for !p.take("}") {
		key := p.ident()
		if _, ok := fields[key]; ok {
			p.fail("duplicate field %s", key)
		}
		fields[key] = p.rule(depth)
	}
	return fields
}
func (p *syntaxParser) rule(depth int) wire.Rule {
	if depth > 16 {
		p.fail("field nesting too deep")
	}
	var r wire.Rule
	switch name := p.ident(); name {
	case "string":
	case "object":
		r.Fields = p.fields(depth + 1)
	case "list":
		p.want("<")
		item := p.rule(depth + 1)
		r.Items = &item
		p.want(">")
	default:
		r.Format = name
	}
	if !p.take("(") {
		return r
	}
	seen := map[string]bool{}
	for {
		key := p.ident()
		if seen[key] {
			p.fail("duplicate field constraint %s", key)
		}
		seen[key] = true
		switch key {
		case "optional":
			r.Optional = true
		case "sensitive":
			r.Sensitive = true
		default:
			p.want("=")
			switch key {
			case "min":
				r.Min = p.str()
			case "max":
				r.Max = p.str()
			case "distinct_from":
				r.DistinctFrom = p.str()
			case "min_items":
				r.MinItems = p.number()
			case "max_items":
				r.MaxItems = p.number()
			case "min_length":
				r.MinLength = p.number()
			case "max_length":
				r.MaxLength = p.number()
			case "string_map_bytes":
				r.StringMapBytes = p.number()
			case "precision":
				r.Precision = p.number()
			case "scale":
				r.Scale = p.number()
			case "enum":
				p.want("[")
				r.Enum = []string{}
				if !p.take("]") {
					for {
						r.Enum = append(r.Enum, p.str())
						if p.take("]") {
							break
						}
						p.want(",")
					}
				}
			default:
				p.fail("unknown field constraint %s", key)
			}
		}
		if p.take(")") {
			break
		}
		p.want(",")
	}
	return r
}
func (p *syntaxParser) legacyService() {
	h := &p.file.http
	h.Version = 1
	p.want("@")
	p.want("server")
	p.want("(")
	p.want("auth")
	p.want(":")
	h.Auth = p.str()
	p.want(")")
	p.want("service")
	h.Audience = p.ident()
	p.want("{")
	for !p.take("}") {
		r := HTTPRoute{Location: p.s.Position.String(), Bind: map[string]string{}}
		p.want("@")
		if p.take("middleware") {
			p.want("(")
			for {
				r.Middleware = append(r.Middleware, p.ident())
				if p.take(")") {
					break
				}
				p.want(",")
			}
			p.want("@")
		}
		p.want("handler")
		r.Operation = p.ident()
		p.want(".")
		r.Operation += "." + p.ident()
		r.Method = strings.ToUpper(p.ident())
		r.Path = p.str()
		p.want("{")
		for !p.take("}") {
			k := p.ident()
			if _, ok := r.Bind[k]; ok {
				p.fail("duplicate binding %s", k)
			}
			p.want("=")
			source := p.ident()
			p.want(".")
			r.Bind[k] = source + "." + p.ident()
		}
		h.Routes = append(h.Routes, r)
	}
}
