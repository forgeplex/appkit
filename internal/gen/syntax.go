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
	docs    map[string]fieldDocs
	service *domainService
	domainSource
	http      HTTPSet
	locations map[string]string
	comments  []string
	imports   map[string]string
	library   bool
	groups    []routeGroup
}
type syntaxParser struct {
	commentLines  []int
	previousLine  int
	s             scanner.Scanner
	kind          rune
	tok           string
	file          sourceFile
	legacy        bool
	used          map[string]bool
	seenInterface bool
}
type syntaxError struct{ error }

func parseSource(path string, data []byte) (sourceFile, error) { return parseDSL(path, data, false) }
func parseDSL(path string, data []byte, legacy bool) (file sourceFile, err error) {
	defer func() {
		if e := recover(); e != nil {
			if failure, ok := e.(syntaxError); ok {
				err = failure.error
				return
			}
			panic(e)
		}
	}()
	p := syntaxParser{legacy: legacy, used: map[string]bool{}}
	p.s.Init(bytes.NewReader(data))
	p.s.Filename = path
	p.s.Mode = scanner.ScanIdents | scanner.ScanInts | scanner.ScanStrings | scanner.ScanComments | scanner.ScanRawStrings
	p.s.Error = func(s *scanner.Scanner, msg string) { p.fail("%s", msg) }
	p.next()
	if p.tok != "syntax" {
		p.fail("expected syntax = \"v2\"; see docs/DSL.md")
	}
	p.next()
	p.want("=")
	version := p.str()
	if legacy && version != "v1" || !legacy && version != "v2" {
		p.fail("expected syntax = %q; see docs/DSL.md", map[bool]string{true: "v1", false: "v2"}[legacy])
	}
	p.file.library = !legacy && p.take("package")
	if p.file.library || p.take("domain") {
		p.file.domainSource = domainSource{Version: 1, Domain: p.ident(), Permissions: map[string]string{}, Types: map[string]map[string]wire.Rule{}, Operations: map[string]Definition{}}
		p.file.locations = map[string]string{}
		if !legacy {
			p.readImports()
		}
		for p.kind != scanner.EOF {
			p.declaration()
		}
	} else if legacy {
		p.legacyService()
	} else {
		p.services()
	}
	for name := range p.file.imports {
		if !p.used[name] {
			p.fail("unused import %q", name)
		}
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
	p.previousLine = p.s.Position.Line + strings.Count(prev, "\n")
	p.commentLines = p.commentLines[:0]
	for {
		p.kind = p.s.Scan()
		p.tok = p.s.TokenText()
		if p.kind != scanner.Comment {
			return prev
		}
		p.file.comments = append(p.file.comments, p.tok)
		p.commentLines = append(p.commentLines, p.s.Position.Line)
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
	if f.library && p.tok != "type" {
		p.fail("shared packages only declare structs")
	}
	switch {
	case !p.legacy && p.take("service"):
		if f.service != nil || p.ident() != f.Domain {
			p.fail("expected a single service matching domain %s", f.Domain)
		}
		f.service = p.domainService()
	case p.take("permission"):
		name := p.name("permissions")
		f.Permissions[name] = p.str()
	case p.take("type"):
		if p.legacy {
			name := p.name("types")
			f.Types[name] = p.fields(0)
		} else if p.take("(") {
			for !p.take(")") {
				p.structDecl()
			}
		} else if p.take("Service") {
			if f.library || p.seenInterface {
				p.fail("one Service interface per domain file")
			}
			p.seenInterface = true
			p.want("interface")
			p.want("{")
			for !p.take("}") {
				p.method()
			}
		} else {
			p.structDecl()
		}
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
		if !p.legacy {
			p.fail("expected type, permission, event or error")
		}
		p.method()
	}
}
func (p *syntaxParser) method() {
	f := &p.file
	var def Definition
	kind, action := "", ""

	for p.take("@") {
		attr := p.ident()
		if !p.legacy && (attr == "command" || attr == "query") {
			if kind != "" {
				p.fail("choose one of @query or @command")
			}
			kind = attr
			if p.take("(") {
				action = p.ident()
				if p.take(".") {
					action += "." + p.ident()
				}
				p.want(")")
			}
			continue
		}
		if !p.legacy && p.policyAnnotation(attr, &def) {
			continue
		}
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
	if p.legacy {
		if p.take("query") {
			kind = "query"
		} else {
			p.want("command")
			kind = "command"
		}
	}
	if kind == "" {
		p.fail("method needs @query or @command")
	}
	name := p.name("operations")
	p.want("(")
	def.Input = p.typeName()
	p.want(")")
	if p.legacy {
		p.want("returns")
	}
	p.want("(")
	def.Output = p.typeName()
	if !p.legacy {
		p.want(",")
		p.want("error")
	}
	p.want(")")
	if p.legacy {
		p.want("on")
		def.Resource = p.str()
		action = p.ident()
		if p.take(".") {
			action += "." + p.ident()
		}
	} else {
		def.Resource = strings.ToLower(name)
	}
	if kind == "query" {
		if action == "" {
			action = "read"
		}
		def.Query = action
	} else {
		if action == "" {
			action = "create"
		}
		def.Command = action
	}
	f.Operations[name] = def
}
