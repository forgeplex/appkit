package gen

import (
	"bytes"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"text/scanner"
	"unicode/utf8"
)

// isContractDSL reports whether a contract package source uses the .appkit DSL
// instead of legacy contract.yaml.
func isContractDSL(sourceName string, data []byte) bool {
	if strings.HasSuffix(sourceName, ".appkit") {
		return true
	}
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "//") {
			continue
		}
		return strings.HasPrefix(s, "syntax")
	}
	return false
}

// isPublishedContractHeader reports whether an .appkit source begins with
// syntax = "v2" followed by a published `contract <pkg>` header.
func isPublishedContractHeader(data []byte) bool {
	seenSyntax := false
	for _, line := range strings.Split(string(data), "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "//") {
			continue
		}
		if !seenSyntax {
			if !strings.HasPrefix(s, "syntax") {
				return false
			}
			seenSyntax = true
			continue
		}
		return strings.HasPrefix(s, "contract ") || s == "contract"
	}
	return false
}

type contractDSLParser struct {
	s           scanner.Scanner
	kind        rune
	tok         string
	leadingDocs []string
	prevLine    int
	lastLine    int
}

type contractMethodDSL struct {
	name          string
	doc           string
	path          string
	kind          string
	internalRPC   string
	permission    string
	idempotent    bool
	invokeMiB     int
	cursorField   string
	terminalEvent string
	reqType       string
	respType      string
	line          int
}

func (p *contractDSLParser) fail(format string, args ...any) {
	panic(syntaxError{fmt.Errorf("%s: %s", p.s.Position.String(), fmt.Sprintf(format, args...))})
}

func (p *contractDSLParser) next() string {
	prev := p.tok
	p.prevLine = p.lastLine
	p.leadingDocs = nil
	for {
		p.kind = p.s.Scan()
		p.tok = p.s.TokenText()
		if p.kind != scanner.Comment {
			p.lastLine = p.s.Position.Line
			return prev
		}
		text := strings.TrimSpace(strings.TrimPrefix(p.tok, "//"))
		if strings.HasPrefix(p.tok, "/*") {
			text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(p.tok, "/*"), "*/"))
		}
		if text != "" {
			p.leadingDocs = append(p.leadingDocs, text)
		}
	}
}

func (p *contractDSLParser) docText() string {
	return strings.Join(p.leadingDocs, "\n")
}

func (p *contractDSLParser) take(t string) bool {
	if p.tok != t {
		return false
	}
	p.next()
	return true
}

func (p *contractDSLParser) want(t string) {
	if !p.take(t) {
		p.fail("expected %q", t)
	}
}

func (p *contractDSLParser) ident() string {
	if p.kind != scanner.Ident {
		p.fail("expected identifier")
	}
	return p.next()
}

func (p *contractDSLParser) str() string {
	v, err := strconv.Unquote(p.tok)
	if p.kind != scanner.String || err != nil || !utf8.ValidString(v) {
		p.fail("expected quoted UTF-8 string")
	}
	p.next()
	return v
}

func (p *contractDSLParser) number() int {
	v, err := strconv.Atoi(p.tok)
	if p.kind != scanner.Int || err != nil {
		p.fail("expected integer")
	}
	p.next()
	return v
}

func (p *contractDSLParser) parseFieldType() string {
	if p.take("[") {
		p.want("]")
		return "[]" + p.parseFieldType()
	}
	name := p.ident()
	if p.take(".") {
		sub := p.ident()
		switch name + "." + sub {
		case "time.Time":
			return "timestamp"
		case "money.Decimal":
			return "decimal"
		case "refs.Map":
			return "refs"
		default:
			p.fail("unsupported qualified contract field type %s.%s", name, sub)
		}
	}
	return name
}

func (p *contractDSLParser) parseTypeDecl(doc string) typeDef {
	line := p.s.Position.Line
	name := p.ident()
	if p.take("=") {
		alias := p.ident()
		return typeDef{Name: name, Alias: alias, Doc: doc, line: line}
	}
	p.want("struct")
	p.want("{")
	var fields []fieldDef
	for !p.take("}") {
		fline := p.s.Position.Line
		goName := p.ident()
		optionalPtr := p.take("*")
		ft := p.parseFieldType()
		tags := map[string]string{}
		if p.kind == scanner.RawString {
			raw := strings.Trim(p.next(), "`")
			s := raw
			for s != "" {
				s = strings.TrimLeft(s, " ")
				k, tail, ok := strings.Cut(s, ":")
				if !ok {
					p.fail("invalid struct tag %q", raw)
				}
				q, err := strconv.QuotedPrefix(tail)
				if err != nil || q[0] != '"' {
					p.fail("expected quoted struct tag for %s", k)
				}
				tags[k], _ = reflect.StructTag(s).Lookup(k)
				s = tail[len(q):]
			}
		}
		key, _, _ := strings.Cut(tags["json"], ",")
		if key == "" {
			key = snakeField(goName)
		}
		required := false
		if v := tags["validate"]; v != "" {
			for _, part := range strings.Split(v, ",") {
				switch strings.TrimSpace(part) {
				case "required":
					if optionalPtr {
						p.fail("pointer field %s cannot be required", goName)
					}
					required = true
				case "":
				default:
					p.fail("unsupported contract field validation %q", part)
				}
			}
		}
		fields = append(fields, fieldDef{
			Name:     key,
			Type:     ft,
			Required: required,
			Omit:     tags["omit"],
			line:     fline,
		})
	}
	return typeDef{Name: name, Doc: doc, Fields: fields, line: line}
}

func (p *contractDSLParser) parseMethod() contractMethodDSL {
	m := contractMethodDSL{line: p.s.Position.Line}
	commentDoc := p.docText()
	for p.take("@") {
		attr := p.ident()
		switch attr {
		case "doc":
			m.doc = p.str()
		case "idempotent":
			m.idempotent = true
		case "rpc":
			p.want("(")
			if p.kind == scanner.Ident {
				m.kind = p.ident()
				p.want(",")
			}
			m.path = p.str()
			p.want(")")
		case "internalRPC":
			p.want("(")
			if p.kind == scanner.String {
				m.internalRPC = p.str()
			} else {
				m.internalRPC = p.ident()
			}
			p.want(")")
		case "permission":
			p.want("(")
			m.permission = p.str()
			p.want(")")
		case "invokeMiB":
			p.want("(")
			n := p.number()
			if n < 1 || n > 64 {
				p.fail("invokeMiB must be an integer from 1 to 64")
			}
			m.invokeMiB = n
			p.want(")")
		case "cursor":
			p.want("(")
			m.cursorField = p.str()
			p.want(")")
		case "terminalEvent":
			p.want("(")
			m.terminalEvent = p.str()
			p.want(")")
		default:
			p.fail("unknown contract method annotation @%s", attr)
		}
	}
	if m.doc == "" {
		m.doc = commentDoc
	}
	m.line = p.s.Position.Line
	m.name = p.ident()
	p.want("(")
	if !p.take(")") {
		m.reqType = p.ident()
		p.want(")")
	}
	if p.take("(") {
		m.respType = p.ident()
		p.want(",")
		p.want("error")
		p.want(")")
	} else {
		p.want("error")
	}
	return m
}

func parseContractDSL(sourceName string, data []byte) (version int, v1 *contractDoc, v2 *contractDocV2, err error) {
	defer func() {
		if e := recover(); e != nil {
			if failure, ok := e.(syntaxError); ok {
				err = failure.error
				return
			}
			panic(e)
		}
	}()
	var p contractDSLParser
	p.s.Init(bytes.NewReader(data))
	p.s.Filename = sourceName
	p.s.Mode = scanner.ScanIdents | scanner.ScanInts | scanner.ScanStrings | scanner.ScanComments | scanner.ScanRawStrings
	p.s.Error = func(_ *scanner.Scanner, msg string) { p.fail("%s", msg) }
	p.next()

	if p.tok != "syntax" {
		p.fail("expected syntax = \"v2\"")
	}
	p.next()
	p.want("=")
	if p.str() != "v2" {
		p.fail("expected syntax = \"v2\"")
	}
	p.want("contract")
	pkg := p.ident()

	version = 1
	system := ""
	mode := ""
	var types []typeDef
	var events []eventDef
	var errors []codeDef
	var methods []contractMethodDSL
	seenInterface := false

	for p.kind != scanner.EOF {
		doc := p.docText()
		line := p.s.Position.Line
		switch {
		case p.take("system"):
			if system != "" {
				p.fail("duplicate system declaration")
			}
			system = p.ident()
		case p.take("version"):
			version = p.number()
		case p.take("mode"):
			mode = p.str()
		case p.take("type"):
			if p.take("(") {
				for !p.take(")") {
					tdoc := p.docText()
					types = append(types, p.parseTypeDecl(tdoc))
				}
			} else if p.tok == "Service" {
				p.next()
				if seenInterface {
					p.fail("duplicate Service interface")
				}
				seenInterface = true
				p.want("interface")
				p.want("{")
				for !p.take("}") {
					methods = append(methods, p.parseMethod())
				}
			} else {
				types = append(types, p.parseTypeDecl(doc))
			}
		case p.take("error"):
			errors = append(errors, codeDef{Code: p.ident(), Status: p.number(), Message: p.str(), line: line, file: sourceName})
		case p.take("event"):
			e := eventDef{Name: p.ident(), Topic: p.str(), line: line, file: sourceName}
			p.want("{")
			for !p.take("}") {
				fline := p.s.Position.Line
				field := fieldDef{line: fline, Name: p.ident(), Type: p.str()}
				field.Required = p.take("required")
				if p.take("omit") {
					field.Omit = p.str()
				}
				e.Fields = append(e.Fields, field)
			}
			events = append(events, e)
		default:
			p.fail("unexpected token %q in contract declaration", p.tok)
		}
	}

	typeByName := make(map[string]typeDef, len(types))
	for _, t := range types {
		typeByName[t.Name] = t
	}
	// Track which types are referenced by struct fields or aliases so only
	// dedicated method wrapper structs (<Method>Request / <Method>Response) are inlined.
	referencedInTypes := map[string]bool{}
	for _, t := range types {
		if t.Alias != "" {
			referencedInTypes[t.Alias] = true
		}
		for _, f := range t.Fields {
			referencedInTypes[strings.TrimPrefix(f.Type, "[]")] = true
		}
	}

	inlined := map[string]bool{}
	resolveIO := func(methodName, suffix, typeName string, keepNamed bool) []fieldDef {
		if typeName == "" {
			return nil
		}
		td, ok := typeByName[typeName]
		if !ok {
			p.fail("method %s references undeclared type %q", methodName, typeName)
		}
		if keepNamed {
			return nil
		}
		if (typeName == methodName+suffix || typeName == methodName+suffix+"V2") && !referencedInTypes[typeName] && td.Alias == "" {
			inlined[typeName] = true
			return td.Fields
		}
		if td.Alias != "" {
			target, ok := typeByName[td.Alias]
			if !ok {
				p.fail("alias %s references undeclared type %q", typeName, td.Alias)
			}
			return target.Fields
		}
		return td.Fields
	}

	if version == 2 {
		if mode != "" {
			return 0, nil, nil, fmt.Errorf("%s: version 2 contract does not accept mode", sourceName)
		}
		if len(errors) > 0 {
			return 0, nil, nil, fmt.Errorf("%s: version 2 contract does not accept error declarations", sourceName)
		}
		doc := contractDocV2{
			Version: 2,
			Package: pkg,
			System:  system,
			Events:  events,
		}
		for _, m := range methods {
			kind := m.kind
			if kind == "" {
				kind = "unary"
			}
			keepNamed := m.invokeMiB > 0
			var reqFields, respFields []fieldDef
			if !keepNamed {
				reqFields = resolveIO(m.name, "Request", m.reqType, false)
				respFields = resolveIO(m.name, "Response", m.respType, false)
			}
			doc.Methods = append(doc.Methods, methodDefV2{
				InvokeMiB:     m.invokeMiB,
				Permission:    m.permission,
				InternalRPC:   m.internalRPC,
				Name:          m.name,
				Path:          m.path,
				Doc:           m.doc,
				Kind:          kind,
				Idempotent:    m.idempotent,
				Request:       reqFields,
				Response:      respFields,
				CursorField:   m.cursorField,
				TerminalEvent: m.terminalEvent,
				line:          m.line,
			})
		}
		for _, t := range types {
			if !inlined[t.Name] {
				doc.Types = append(doc.Types, t)
			}
		}
		validated, err := validateContractV2Doc(sourceName, doc)
		if err != nil {
			return 0, nil, nil, err
		}
		return 2, nil, validated, nil
	}

	if version != 1 {
		return 0, nil, nil, fmt.Errorf("%s: 不支持的 version %d（当前支持 1、2）", sourceName, version)
	}
	doc := contractDoc{
		Version: 1,
		Mode:    mode,
		Package: pkg,
		System:  system,
		Errors:  errors,
		Events:  events,
	}
	for _, m := range methods {
		if m.kind != "" && m.kind != "unary" {
			return 0, nil, nil, fmt.Errorf("%s:%d: version 1 contract only supports unary RPC", sourceName, m.line)
		}
		if m.invokeMiB != 0 || m.cursorField != "" || m.terminalEvent != "" {
			return 0, nil, nil, fmt.Errorf("%s:%d: invokeMiB/cursor/terminalEvent require version 2", sourceName, m.line)
		}
		doc.Methods = append(doc.Methods, methodDef{
			Permission:  m.permission,
			InternalRPC: m.internalRPC,
			Name:        m.name,
			Path:        m.path,
			Doc:         m.doc,
			Idempotent:  m.idempotent,
			Request:     resolveIO(m.name, "Request", m.reqType, false),
			Response:    resolveIO(m.name, "Response", m.respType, false),
			line:        m.line,
		})
	}
	for _, t := range types {
		if !inlined[t.Name] {
			doc.Types = append(doc.Types, t)
		}
	}
	resolved, err := resolveDocument(sourceName, doc)
	if err != nil {
		return 0, nil, nil, err
	}
	return 1, resolved, nil, nil
}
