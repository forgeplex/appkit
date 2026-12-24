package gen

import (
	"bytes"
	"fmt"
	"strings"
)

// Keep the ordinary one-level DTO rules for any type shared with an
// ordinary unary or streaming method. Only an invocation can own a deeper graph.
func (d *contractDocV2) prepareInvocations(source string) error {
	shared, responses := map[string]bool{}, map[string]bool{}
	var roots []string
	for _, m := range d.Methods {
		if m.InvokeMiB != 0 {
			roots = append(roots, m.Name+"Request", m.Name+"Response")
			responses[m.Name+"Response"] = true
			continue
		}
		for _, fields := range [][]fieldDef{m.Request, m.Response} {
			for _, f := range fields {
				shared[strings.TrimLeft(f.Type, "[]")] = true
			}
		}
	}
	if len(roots) == 0 {
		return nil
	}
	types := map[string]typeDef{}
	for _, t := range d.Types {
		if !reEventName.MatchString(t.Name) || types[t.Name].Name != "" {
			return fmt.Errorf("%s:%d: invalid or duplicate type %q", source, t.line, t.Name)
		}
		types[t.Name] = t
	}
	depth := map[string]int{}
	var visit func(string, int) (int, error)
	visit = func(name string, level int) (int, error) {
		t, ok := types[name]
		if !ok {
			return 0, fmt.Errorf("%s: missing invocation type %q", source, name)
		}
		if level > 30 || depth[name] < 0 {
			return 0, fmt.Errorf("%s:%d: cyclic or too deep invocation type %s", source, t.line, name)
		}
		if depth[name] > 0 {
			return depth[name], nil
		}
		if shared[name] {
			if level == 1 {
				return 0, fmt.Errorf("%s:%d: ordinary method cannot reuse invocation root %s", source, t.line, name)
			}
			return 1, nil
		}
		depth[name] = -1
		height := 1
		if t.Alias != "" {
			if !responses[name] || types[t.Alias].Alias != "" || t.Fields != nil {
				return 0, fmt.Errorf("%s:%d: only an invocation response may alias one concrete type", source, t.line)
			}
			h, err := visit(t.Alias, level+1)
			if err != nil {
				return 0, err
			}
			height = h
		} else if len(t.Fields) == 0 {
			return 0, fmt.Errorf("%s:%d: empty invocation type %s", source, t.line, name)
		}
		seen := map[string]bool{}
		for _, f := range t.Fields {
			field := camel(f.Name)
			if !reFieldName.MatchString(f.Name) || seen[field] || f.Required || (f.Omit != "" && f.Omit != "empty" && f.Omit != "zero") {
				return 0, fmt.Errorf("%s:%d: invalid invocation field %s.%s", source, f.line, name, f.Name)
			}
			seen[field] = true
			prefix, base := payloadType(f.Type)
			if prefix == "*" && f.Omit == "" {
				return 0, fmt.Errorf("%s:%d: pointer field %s requires omit", source, f.line, f.Name)
			}
			if _, ok := payloadScalars[base]; ok {
				continue
			}
			h, err := visit(base, level+1)
			if err != nil {
				return 0, err
			}
			height = max(height, h+1)
		}
		// Each named edge adds at most one object and one collection. Leave
		// room for the root and shared leaf below the wire depth limit of 64.
		if height > 30 {
			return 0, fmt.Errorf("%s:%d: invocation type %s exceeds 30 levels", source, t.line, name)
		}
		depth[name] = height
		return height, nil
	}
	for _, name := range roots {
		if _, err := visit(name, 1); err != nil {
			return err
		}
	}
	all := d.Types
	d.Types = nil
	for _, t := range all {
		if depth[t.Name] > 0 {
			d.payloads = append(d.payloads, t)
		} else {
			d.Types = append(d.Types, t)
		}
	}
	return nil
}

var payloadScalars = map[string]string{"string": "string", "int": "int", "int64": "int64", "bool": "bool", "timestamp": "time.Time", "number": "json.Number"}

func payloadType(typ string) (string, string) {
	for _, prefix := range []string{"*", "[]", "map[string]"} {
		if base, ok := strings.CutPrefix(typ, prefix); ok {
			return prefix, base
		}
	}
	return "", typ
}

func (d *contractDocV2) payloadUses(scalar string) bool {
	for _, t := range d.payloads {
		for _, f := range t.Fields {
			if _, base := payloadType(f.Type); base == scalar {
				return true
			}
		}
	}
	return false
}

func (d *contractDocV2) renderPayloads(b *bytes.Buffer) {
	for _, t := range d.payloads {
		if t.Alias != "" {
			fmt.Fprintf(b, "type %sV2 = %sV2\n\n", t.Name, t.Alias)
			continue
		}
		fmt.Fprintf(b, "type %sV2 struct {\n", t.Name)
		for _, f := range t.Fields {
			prefix, base := payloadType(f.Type)
			goType, ok := payloadScalars[base]
			if !ok {
				goType = base + "V2"
			}
			tag := f.Name
			if f.Omit != "" {
				tag += ",omit" + f.Omit
			}
			fmt.Fprintf(b, "\t%s %s%s `json:%q`\n", camel(f.Name), prefix, goType, tag)
		}
		b.WriteString("}\n\n")
	}
}

func (d *contractDocV2) renderPayloadSchemas(b *bytes.Buffer) {
	for _, t := range d.payloads {
		fmt.Fprintf(b, "    %sV2:\n", t.Name)
		if t.Alias != "" {
			fmt.Fprintf(b, "      $ref: \"#/components/schemas/%sV2\"\n", t.Alias)
			continue
		}
		b.WriteString("      type: object\n      additionalProperties: false\n      properties:\n")
		for _, f := range t.Fields {
			fmt.Fprintf(b, "        %q:\n", f.Name)
			prefix, base := payloadType(f.Type)
			indent := "          "
			switch prefix {
			case "[]":
				b.WriteString(indent + "type: array\n" + indent + "items:\n")
				indent += "  "
			case "map[string]":
				b.WriteString(indent + "type: object\n" + indent + "additionalProperties:\n")
				indent += "  "
			}
			switch base {
			case "number":
				b.WriteString(indent + "type: number\n")
			case "int":
				b.WriteString(indent + "type: integer\n")
			default:
				if _, ok := payloadScalars[base]; ok {
					writeOpenAPIType(b, indent, base, nil)
				} else {
					fmt.Fprintf(b, "%s$ref: \"#/components/schemas/%sV2\"\n", indent, base)
				}
			}
		}
	}
}

// Reuse the checked V2 graph. A user-facing document may include only
// the reachable request and response DTOs, never unrelated service methods.
func (p PublishedPackage) renderInvocationSchemas(b *bytes.Buffer, names []string) error {
	if p.invocations == nil {
		return fmt.Errorf("missing V2 invocation declarations")
	}
	d := *p.invocations
	all := map[string]typeDef{}
	for _, list := range [][]typeDef{d.Types, d.payloads} {
		for _, t := range list {
			all[t.Name] = t
		}
	}
	named := map[string]bool{}
	var include func(string)
	include = func(name string) {
		t, ok := all[name]
		if !ok || named[name+"V2"] {
			return
		}
		named[name+"V2"] = true
		include(t.Alias)
		for _, f := range t.Fields {
			_, base := payloadType(f.Type)
			include(base)
		}
	}
	for _, name := range names {
		if p.InvocationLimits[name] == 0 {
			return fmt.Errorf("unknown V2 invocation %s", name)
		}
		include(name + "Request")
		include(name + "Response")
	}
	b.WriteString("  schemas:\n")
	for _, t := range d.legacyDoc().Types {
		if named[t.Name] {
			renderOpenAPISchema(b, t.Name, t.Doc, t.Fields, named, false)
		}
	}
	payloads := d.payloads
	d.payloads = nil
	for _, t := range payloads {
		if named[t.Name+"V2"] {
			d.payloads = append(d.payloads, t)
		}
	}
	d.renderPayloadSchemas(b)
	return nil
}
