package gen

import (
	"encoding/json"
	"fmt"
	"go/token"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/forgeplex/appkit/contract/wire"
	"golang.org/x/mod/module"
)

// jsonFieldKey allows camelCase, PascalCase, and snake_case in explicit json tags.
var jsonFieldKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Shared declarations must be publishable as an ordinary importable Go package.
func ValidTypePackage(name string) bool {
	return token.IsIdentifier(name) && !strings.HasPrefix(name, "_") && !slices.Contains([]string{"api", "catalog", "internal", "vendor", "main", "testdata"}, name)
}

func (p *syntaxParser) readImports() {
	for p.take("import") {
		group := p.take("(")
		for {
			if group && p.take(")") {
				break
			}
			name := ""
			if p.kind == scanner.Ident {
				name = p.ident()
			}
			pkg := p.str()
			if name == "" {
				name = path.Base(pkg)
			}
			if !token.IsIdentifier(name) || name == "_" || module.CheckImportPath(pkg) != nil || p.file.http.Version == 0 && !ValidTypePackage(path.Base(pkg)) || strings.Contains("/"+pkg+"/", "/internal/") || strings.Contains("/"+pkg+"/", "/vendor/") {
				p.fail("invalid contract import %q", pkg)
			}
			if p.file.imports == nil {
				p.file.imports = map[string]string{}
			}
			if _, ok := p.file.imports[name]; ok {
				p.fail("duplicate import %s", name)
			}
			for _, prev := range p.file.imports {
				if prev == pkg {
					p.fail("duplicate import %s", pkg)
				}
			}
			p.file.imports[name] = pkg
			if !group {
				break
			}
		}
	}
}

func (p *syntaxParser) typeName() string {
	name := p.ident()
	if p.take(".") {
		if p.file.imports[name] == "" {
			p.fail("undeclared package %s", name)
		}
		p.used[name] = true
		name += "." + p.ident()
	}
	return name
}

func (p *syntaxParser) structDecl() {
	name := p.name("types")
	if !opName.MatchString(name) || name == "Service" {
		p.fail("expected an exported struct name")
	}
	p.want("struct")
	fields, docs := p.members(0)
	p.file.Types[name] = fields
	if docs != nil {
		if p.file.docs == nil {
			p.file.docs = map[string]fieldDocs{}
		}
		p.file.docs[name] = docs
	}
}

func (p *syntaxParser) members(depth int) (map[string]wire.Rule, fieldDocs) {
	var docs fieldDocs
	p.want("{")
	fields := map[string]wire.Rule{}
	names := map[string]bool{}
	for !p.take("}") {
		doc := fieldDoc{text: p.fieldComment(false)}
		name := p.ident()
		r := p.goShape(depth, &doc)
		tags := map[string]string{}
		if p.kind == scanner.RawString {
			s := strings.Trim(p.next(), "`")
			for s != "" {
				s = strings.TrimLeft(s, " ")
				k, tail, ok := strings.Cut(s, ":")
				if !ok || !slices.Contains([]string{"json", "validate", "sensitive"}, k) {
					p.fail("invalid field tag %q", s)
				}
				if _, seen := tags[k]; seen {
					p.fail("duplicate tag %s", k)
				}
				q, err := strconv.QuotedPrefix(tail)
				if err != nil || q[0] != '"' {
					p.fail("expected a quoted tag")
				}
				tags[k], _ = reflect.StructTag(s).Lookup(k)
				s = tail[len(q):]
				if tags[k] == "" || s != "" && s[0] != ' ' {
					p.fail("invalid tag %s", k)
				}
			}
		}
		key, opt, _ := strings.Cut(tags["json"], ",")
		if key == "" {
			key = snakeField(name)
		}
		if !token.IsExported(name) || !jsonFieldKey.MatchString(key) || names[name] {
			p.fail("expected unique exported Go name %s and valid json key %q", name, key)
		}
		if _, dupKey := fields[key]; dupKey {
			p.fail("duplicate json key %q", key)
		}
		if name != camel(key) {
			r.GoName = name
		}
		if opt != "" {
			if opt != "omitempty" {
				p.fail("unsupported json option %q (only omitempty is supported)", opt)
			}
			if !r.Optional {
				if r.Items != nil || r.StringMapBytes != 0 || r.IsRaw() {
					r.Optional = true
				} else {
					p.fail("omitempty requires a pointer, slice, map, or json.RawMessage")
				}
			}
		}
		names[name] = true
		if v := tags["sensitive"]; v != "" {
			if v != "true" {
				p.fail("expected sensitive:\"true\"")
			}
			r.Sensitive = true
		}
		if v := tags["validate"]; v != "" {
			p.constraints(&r, v)
		}
		for n := &r; n != nil; n = n.Items {
			if n.StringMapBytes < 0 {
				p.fail("map needs max_bytes")
			}
			if n.RawBytes < 0 {
				p.fail("json.RawMessage needs max_bytes")
			}
			if n.Items != nil && n.MaxItems < 1 {
				p.fail("slice needs max_items")
			}
		}
		if after := p.fieldComment(true); after != "" {
			if doc.text != "" {
				doc.text += "\n"
			}
			doc.text += after
		}
		if doc.text != "" || len(doc.fields) > 0 {
			if docs == nil {
				docs = fieldDocs{}
			}
			docs[key] = doc
		}
		fields[key] = r
	}
	return fields, docs
}

func snakeField(name string) string {
	var out strings.Builder
	for i, c := range name {
		if i > 0 && c >= 'A' && c <= 'Z' && (name[i-1] < 'A' || name[i-1] > 'Z' || i+1 < len(name) && name[i+1] >= 'a' && name[i+1] <= 'z') {
			out.WriteByte('_')
		}
		out.WriteRune(c)
	}
	return strings.ToLower(out.String())
}

func (p *syntaxParser) goShape(depth int, doc *fieldDoc) wire.Rule {
	if depth > 8 {
		p.fail("type nesting too deep")
	}
	r := wire.Rule{Optional: p.take("*")}
	switch {
	case p.take("["):
		p.want("]")
		item := p.goShape(depth+1, doc)
		r.Items = &item
	case p.take("map"):
		p.want("[")
		p.want("string")
		p.want("]")
		p.want("string")
		r.StringMapBytes = -1
	case p.take("struct"):
		r.Fields, doc.fields = p.members(depth + 1)
	case p.take("string"):
	case p.take("int"):
		r.Type = "int"
	case p.take("int64"):
		r.Type = "int64"
	case p.take("float64"):
		r.Type = "float64"
	case p.take("bool"):
		r.Type = "bool"
	case p.tok == "json":
		p.next()
		p.want(".")
		p.want("RawMessage")
		r.Type = "raw"
		r.RawBytes = -1
	default:
		name := p.typeName()
		if !token.IsExported(name[strings.LastIndexByte(name, '.')+1:]) {
			p.fail("expected built-in scalar, json.RawMessage, or exported type %s", name)
		}
		r.Format = "@" + name
	}
	return r
}

func (p *syntaxParser) constraints(r *wire.Rule, v string) {
	seen := map[string]bool{}
	for _, part := range strings.Split(v, ",") {
		k, val, has := strings.Cut(part, "=")
		if k == "dive" && !has && r.Items != nil {
			r = r.Items
			seen = map[string]bool{}
			continue
		}
		if seen[k] || k == "" {
			p.fail("repeated or empty constraint %s", k)
		}
		seen[k] = true
		if !has {
			switch k {
			case "allow_empty":
				r.AllowEmpty = true
				continue
			case "nullable":
				r.Nullable = true
				continue
			}
			if r.Format != "" || r.Composite() || r.Type != "" || !slices.Contains([]string{"uuid", "integer", "decimal", "utc", "tenant_key"}, k) {
				p.fail("invalid constraint %s", k)
			}
			r.Format = k
			continue
		}
		if val == "" {
			p.fail("empty constraint %s", k)
		}
		switch k {
		case "min":
			r.Min = val
		case "max":
			r.Max = val
		case "distinct_from":
			r.DistinctFrom = val
		case "oneof":
			r.Enum = strings.Fields(val)
		case "enum":
			s, err := url.QueryUnescape(val)
			if err != nil || json.Unmarshal([]byte(s), &r.Enum) != nil || len(r.Enum) == 0 {
				p.fail("invalid enum")
			}
		default:
			n, err := strconv.Atoi(val)
			if err != nil || n < 0 {
				p.fail("invalid constraint %s", part)
			}
			switch k {
			case "min_length":
				r.MinLength = n
			case "max_length":
				r.MaxLength = n
			case "precision":
				r.Precision = n
			case "scale":
				r.Scale = n
			case "min_items":
				r.MinItems = n
			case "max_items":
				r.MaxItems = n
			case "max_bytes":
				if n == 0 {
					p.fail("max_bytes must be positive")
				}
				switch {
				case r.StringMapBytes == -1:
					r.StringMapBytes = n
				case r.RawBytes == -1:
					r.RawBytes = n
				default:
					p.fail("max_bytes requires map[string]string or json.RawMessage")
				}
			default:
				p.fail("unknown constraint %s", k)
			}
		}
		if r.Enum != nil && seen["enum"] && seen["oneof"] {
			p.fail("duplicate enum")
		}
	}
}

func writeMember(key string, r wire.Rule, indent string, doc fieldDoc) string {
	name, attrs := goRule(r, indent, doc)
	jsonName := key
	if r.Optional {
		jsonName += ",omitempty"
	}
	tags := fmt.Sprintf("json:%q", jsonName)
	if len(attrs) > 0 {
		tags += fmt.Sprintf(" validate:%q", strings.Join(attrs, ","))
	}
	if r.Sensitive {
		tags += " sensitive:\"true\""
	}
	return doc.format(indent) + fmt.Sprintf("%s%s %s `%s`\n", indent, goFieldName(key, r), name, tags)
}
func goRule(r wire.Rule, indent string, doc fieldDoc) (string, []string) {
	name := r.ScalarType()
	var attrs []string
	switch {
	case r.Items != nil:
		t, inner := goRule(*r.Items, indent, doc)
		name = "[]" + t
		if r.Nullable {
			attrs = append(attrs, "nullable")
		}
		if r.MinItems != 0 {
			attrs = append(attrs, fmt.Sprintf("min_items=%d", r.MinItems))
		}
		attrs = append(attrs, fmt.Sprintf("max_items=%d", r.MaxItems))
		if len(inner) > 0 {
			attrs = append(attrs, "dive")
			attrs = append(attrs, inner...)
		}
	case r.Fields != nil:
		name = "struct " + renderFields(r.Fields, indent, doc.fields)
	case r.StringMapBytes != 0:
		name = "map[string]string"
		attrs = append(attrs, fmt.Sprintf("max_bytes=%d", r.StringMapBytes))
	case r.IsRaw():
		name = "json.RawMessage"
		attrs = append(attrs, fmt.Sprintf("max_bytes=%d", r.RawBytes))
	case strings.HasPrefix(r.Format, "@"):
		name = r.Format[1:]
	case r.Format != "":
		attrs = append(attrs, r.Format)
	}
	if r.Optional && r.Items == nil && r.StringMapBytes == 0 && !r.IsRaw() {
		name = "*" + name
	}
	// A missing pagination cursor is the empty string. Nonempty cursors
	// still require ValidInput, including its whitespace checks.
	if r.Cursor {
		attrs = append(attrs, "omitempty")
	}
	if r.Nullable && r.Items == nil {
		attrs = append(attrs, "nullable")
	}
	if r.AllowEmpty {
		attrs = append(attrs, "allow_empty")
	}
	for _, a := range []struct {
		k string
		n int
	}{{"precision", r.Precision}, {"scale", r.Scale}, {"min_length", r.MinLength}, {"max_length", r.MaxLength}} {
		if a.n != 0 {
			attrs = append(attrs, fmt.Sprintf("%s=%d", a.k, a.n))
		}
	}
	for _, a := range []struct{ k, v string }{{"min", r.Min}, {"max", r.Max}, {"distinct_from", r.DistinctFrom}} {
		if a.v != "" {
			attrs = append(attrs, a.k+"="+a.v)
		}
	}
	if r.Enum != nil {
		s := strings.Join(r.Enum, " ")
		if !strings.ContainsAny(s, ",`") && slices.Equal(strings.Fields(s), r.Enum) && s != "" {
			attrs = append(attrs, "oneof="+s)
		} else {
			b, _ := json.Marshal(r.Enum)
			attrs = append(attrs, "enum="+url.QueryEscape(string(b)))
		}
	}
	return name, attrs
}
