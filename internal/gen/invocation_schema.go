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

// schemaViews uses the same V2 graph for the whole contract and for the
// subset reachable from user-facing invocations. A nil selection means all.
func (d *contractDocV2) schemaViews(selected map[string]bool) (in, out schemaView, strict map[string]bool) {
	strict = map[string]bool{}
	types := map[string]typeDef{}
	for _, list := range [][]typeDef{d.Types, d.payloads} {
		for _, t := range list {
			types[t.Name] = t
		}
	}
	in = schemaView{names: map[string]string{}}
	out = schemaView{names: map[string]string{}, response: true, nilCollections: true}
	// Only split a shared schema when the wire representation of this type
	// or one of its descendants differs between input and output.
	differs := map[string]bool{}
	var include func(schemaView, string) bool
	include = func(v schemaView, name string) bool {
		t, ok := types[name]
		if !ok {
			return false
		}
		// A type may have been visited through a stream first. Walk its
		// children again when strict unary decoding becomes applicable.
		newStrict := v.closed && !strict[name]
		if newStrict {
			strict[name] = true
		}
		if v.names[name] != "" && !newStrict {
			return differs[name]
		}
		v.names[name] = name + "V2"
		different := include(v, t.Alias)
		for _, f := range t.Fields {
			prefix, base := payloadType(f.Type)
			if include(v, strings.TrimLeft(base, "[]")) || (prefix == "[]" || prefix == "map[string]") && f.Omit == "" {
				different = true
			}
		}
		differs[name] = different
		return different
	}
	outputs := map[string]bool{}
	for _, m := range d.Methods {
		if selected != nil && !selected[m.Name] {
			continue
		}
		in.closed = m.Kind == "unary"
		if m.InvokeMiB != 0 {
			include(in, m.Name+"Request")
			include(out, m.Name+"Response")
			outputs[m.Name+"Response"] = true
			continue
		}
		for _, f := range m.Request {
			include(in, strings.TrimLeft(f.Type, "[]"))
		}
		for _, f := range m.Response {
			include(out, strings.TrimLeft(f.Type, "[]"))
		}
	}
	for name, different := range differs {
		if different && in.names[name] != "" && out.names[name] != "" {
			// Keep top-level invocation references stable, including when a
			// request happens to embed a response from another capability.
			if outputs[name] {
				in.names[name] += ".Input"
			} else {
				out.names[name] += ".Output"
			}
		}
	}
	for _, t := range d.Types {
		if selected == nil && in.names[t.Name] == "" && out.names[t.Name] == "" {
			in.names[t.Name] = t.Name + "V2"
		}
	}
	in.closed = false
	return in, out, strict
}

func (d *contractDocV2) renderSchemas(b *bytes.Buffer, selected map[string]bool) {
	in, out, strict := d.schemaViews(selected)
	render := func(t typeDef, closed bool) {
		for _, v := range []schemaView{in, out} {
			name := v.names[t.Name]
			if name == "" || v.response && name == in.names[t.Name] {
				continue
			}
			if t.Alias != "" {
				fmt.Fprintf(b, "    %s:\n      $ref: \"#/components/schemas/%s\"\n", name, v.names[t.Alias])
				continue
			}
			v.closed = closed || !v.response && strict[t.Name]
			renderOpenAPISchema(b, name, t.Doc, t.Fields, v)
		}
	}
	for _, t := range d.Types {
		render(t, false)
	}
	for _, t := range d.payloads {
		render(t, true)
	}
	if selected != nil {
		return
	}
	for _, m := range d.Methods {
		if len(m.Request) > 0 {
			in.closed = m.Kind == "unary"
			renderOpenAPISchema(b, m.Name+"RequestV2", m.Name+" V2 request DTO.", m.Request, in)
		}
		if len(m.Response) > 0 {
			renderOpenAPISchema(b, m.Name+"ResponseV2", m.Name+" V2 response DTO.", m.Response, out)
		}
	}
}

func (p PublishedPackage) renderInvocationSchemas(b *bytes.Buffer, names []string) error {
	if p.invocations == nil {
		return fmt.Errorf("missing V2 invocation declarations")
	}
	selected := map[string]bool{}
	for _, name := range names {
		if p.InvocationLimits[name] == 0 {
			return fmt.Errorf("unknown V2 invocation %s", name)
		}
		selected[name] = true
	}
	b.WriteString("  schemas:\n")
	p.invocations.renderSchemas(b, selected)
	return nil
}
