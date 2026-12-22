package gen

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"text/scanner"
	"unicode/utf8"

	"github.com/forgeplex/appkit/contract/wire"
)

// One source language, two kinds of files. Keep the semantic checks in
// domainDocument and ParseHTTP, shared by generation, inspection and export.
type sourceFile struct {
	domainSource
	http      HTTPSet
	locations map[string]string
	comments  []string
}
type syntaxParser struct {
	s    scanner.Scanner
	kind rune
	tok  string
	file sourceFile
}
type syntaxError struct{ error }

func parseSource(path string, data []byte) (file sourceFile, err error) {
	defer func() {
		if e := recover(); e != nil {
			if failure, ok := e.(syntaxError); ok {
				err = failure.error
				return
			}
			panic(e)
		}
	}()
	p := syntaxParser{}
	p.s.Init(bytes.NewReader(data))
	p.s.Filename = path
	p.s.Mode = scanner.ScanIdents | scanner.ScanInts | scanner.ScanStrings | scanner.ScanComments
	p.s.Error = func(s *scanner.Scanner, msg string) { p.fail("%s", msg) }
	p.next()
	if p.tok != "syntax" {
		p.fail("expected syntax = \"v1\"; migrate legacy YAML using appkit gen app -migrate-syntax")
	}
	p.next()
	p.want("=")
	if p.str() != "v1" {
		p.fail("unsupported syntax version")
	}
	if p.take("domain") {
		p.file.domainSource = domainSource{Version: 1, Domain: p.ident(), Permissions: map[string]string{}, Types: map[string]map[string]wire.Rule{}, Operations: map[string]Definition{}}
		p.file.locations = map[string]string{}
		for p.kind != scanner.EOF {
			p.declaration()
		}
	} else {
		p.service()
	}
	if p.kind != scanner.EOF {
		p.fail("unexpected trailing declaration")
	}
	return p.file, nil
}
func (p *syntaxParser) fail(format string, args ...any) {
	panic(syntaxError{fmt.Errorf("%s: %s", p.s.Position.String(), fmt.Sprintf(format, args...))})
}
func (p *syntaxParser) next() string {
	prev := p.tok
	for {
		p.kind = p.s.Scan()
		p.tok = p.s.TokenText()
		if p.kind != scanner.Comment {
			return prev
		}
		p.file.comments = append(p.file.comments, p.tok)
	}
}
func (p *syntaxParser) take(t string) bool {
	if p.tok != t {
		return false
	}
	p.next()
	return true
}
func (p *syntaxParser) want(t string) {
	if !p.take(t) {
		p.fail("expected %q", t)
	}
}
func (p *syntaxParser) ident() string {
	if p.kind != scanner.Ident {
		p.fail("expected identifier")
	}
	return p.next()
}
func (p *syntaxParser) str() string {
	v, err := strconv.Unquote(p.tok)
	if p.kind != scanner.String || err != nil || !utf8.ValidString(v) {
		p.fail("expected quoted UTF-8 string")
	}
	p.next()
	return v
}
func (p *syntaxParser) number() int {
	v, err := strconv.Atoi(p.tok)
	if p.kind != scanner.Int || err != nil {
		p.fail("expected decimal integer")
	}
	p.next()
	return v
}
func (p *syntaxParser) name(section string) string {
	loc := p.s.Position.String()
	name := p.ident()
	key := section + "." + name
	if prev := p.file.locations[key]; prev != "" {
		p.fail("duplicate %s (first at %s)", key, prev)
	}
	p.file.locations[key] = loc
	return name
}
func (p *syntaxParser) declaration() {
	f := &p.file
	line := p.s.Line
	switch {
	case p.take("permission"):
		name := p.name("permissions")
		f.Permissions[name] = p.str()
	case p.take("type"):
		name := p.name("types")
		f.Types[name] = p.fields(0)
	case p.take("error"):
		f.Errors = append(f.Errors, codeDef{Code: p.ident(), Status: p.number(), Message: p.str(), line: line})
	case p.take("event"):
		e := eventDef{Name: p.ident(), Topic: p.str(), line: line}
		p.want("{")
		for !p.take("}") {
			field := fieldDef{line: p.s.Line, Name: p.ident(), Type: p.str()}
			field.Required = p.take("required")
			if p.take("omit") {
				field.Omit = p.str()
			}
			e.Fields = append(e.Fields, field)
		}
		f.Events = append(f.Events, e)
	default:
		var def Definition
		for p.take("@") {
			attr := p.ident()
			p.want("(")
			var dst *string
			switch attr {
			case "permission":
				dst = &def.Permission
			case "confirmation":
				dst = &def.Confirmation
			case "inbox":
				dst = &def.Inbox
			case "awaitJob":
				dst = &def.AwaitJob
			default:
				p.fail("unknown operation annotation @%s", attr)
			}
			if *dst != "" {
				p.fail("duplicate @%s", attr)
			}
			if attr == "permission" || attr == "confirmation" {
				*dst = p.ident()
			} else {
				*dst = p.str()
			}
			if *dst == "" {
				p.fail("empty @%s", attr)
			}
			p.want(")")
		}
		query := p.take("query")
		if !query {
			p.want("command")
		}
		name := p.name("operations")
		p.want("(")
		def.Input = p.ident()
		p.want(")")
		p.want("returns")
		p.want("(")
		def.Output = p.ident()
		p.want(")")
		p.want("on")
		def.Resource = p.str()
		action := p.ident()
		if p.take(".") {
			action += "." + p.ident()
		}
		if query {
			def.Query = action
		} else {
			def.Command = action
		}
		f.Operations[name] = def
	}
}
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
func (p *syntaxParser) service() {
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
