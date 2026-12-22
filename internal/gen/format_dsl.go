package gen

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
)

// FormatDSL also supplies the printer for one-way syntax migration.
func FormatDSL(path string, data []byte) ([]byte, error) {
	f, err := parseSource(path, data)
	if err != nil {
		return nil, err
	}
	return f.render(), nil
}
func (f sourceFile) render() []byte {
	var b strings.Builder
	for _, c := range f.comments {
		fmt.Fprintln(&b, c)
	}
	b.WriteString("syntax = \"v1\"\n\n")
	if f.http.Version != 0 {
		fmt.Fprintf(&b, "@server(auth: %q)\nservice %s {\n", f.http.Auth, f.http.Audience)
		for i, r := range f.http.Routes {
			if i != 0 {
				b.WriteByte('\n')
			}
			if len(r.Middleware) > 0 {
				fmt.Fprintf(&b, "    @middleware(%s)\n", strings.Join(r.Middleware, ", "))
			}
			fmt.Fprintf(&b, "    @handler %s\n    %s %q {\n", r.Operation, strings.ToLower(r.Method), r.Path)
			for _, k := range slices.Sorted(maps.Keys(r.Bind)) {
				fmt.Fprintf(&b, "        %s = %s\n", k, r.Bind[k])
			}
			b.WriteString("    }\n")
		}
		b.WriteString("}\n")
		return []byte(b.String())
	}
	fmt.Fprintf(&b, "domain %s\n", f.Domain)
	if len(f.Permissions) > 0 {
		b.WriteByte('\n')
	}
	for _, k := range slices.Sorted(maps.Keys(f.Permissions)) {
		fmt.Fprintf(&b, "permission %s %q\n", k, f.Permissions[k])
	}
	for _, k := range slices.Sorted(maps.Keys(f.Types)) {
		fmt.Fprintf(&b, "\ntype %s %s\n", k, renderFields(f.Types[k], ""))
	}
	for _, e := range f.Events {
		fmt.Fprintf(&b, "\nevent %s %q {\n", e.Name, e.Topic)
		for _, field := range e.Fields {
			fmt.Fprintf(&b, "    %s %q", field.Name, field.Type)
			if field.Required {
				b.WriteString(" required")
			}
			if field.Omit != "" {
				fmt.Fprintf(&b, " omit %q", field.Omit)
			}
			b.WriteByte('\n')
		}
		b.WriteString("}\n")
	}
	for _, e := range f.Errors {
		fmt.Fprintf(&b, "\nerror %s %d %q\n", e.Code, e.Status, e.Message)
	}
	for _, k := range slices.Sorted(maps.Keys(f.Operations)) {
		o := f.Operations[k]
		b.WriteByte('\n')
		if o.Permission != "" {
			fmt.Fprintf(&b, "@permission(%s)\n", o.Permission)
		}
		if o.Confirmation != "" {
			fmt.Fprintf(&b, "@confirmation(%s)\n", o.Confirmation)
		}
		if o.Inbox != "" {
			fmt.Fprintf(&b, "@inbox(%q)\n", o.Inbox)
		}
		if o.AwaitJob != "" {
			fmt.Fprintf(&b, "@awaitJob(%q)\n", o.AwaitJob)
		}
		kind, action := "query", o.Query
		if o.Command != "" {
			kind, action = "command", o.Command
		}
		fmt.Fprintf(&b, "%s %s(%s) returns (%s) on %q %s\n", kind, k, o.Input, o.Output, o.Resource, action)
	}
	return []byte(b.String())
}
func renderFields(fields map[string]wire.Rule, indent string) string {
	var b strings.Builder
	b.WriteString("{\n")
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		fmt.Fprintf(&b, "%s    %s %s\n", indent, key, renderDSLRule(fields[key], indent+"    "))
	}
	return b.String() + indent + "}"
}
func renderDSLRule(r wire.Rule, indent string) string {
	name := r.Format
	switch {
	case r.Items != nil:
		name = "list<" + renderDSLRule(*r.Items, indent) + ">"
	case r.Fields != nil:
		name = "object " + renderFields(r.Fields, indent)
	case name == "":
		name = "string"
	}
	var attrs []string
	if r.Optional {
		attrs = append(attrs, "optional")
	}
	if r.Sensitive {
		attrs = append(attrs, "sensitive")
	}
	for _, a := range []struct {
		k string
		v int
	}{
		{"precision", r.Precision}, {"scale", r.Scale}, {"min_length", r.MinLength}, {"max_length", r.MaxLength}, {"min_items", r.MinItems}, {"max_items", r.MaxItems}, {"string_map_bytes", r.StringMapBytes},
	} {
		if a.v != 0 {
			attrs = append(attrs, a.k+"="+strconv.Itoa(a.v))
		}
	}
	for _, a := range []struct{ k, v string }{{"min", r.Min}, {"max", r.Max}, {"distinct_from", r.DistinctFrom}} {
		if a.v != "" {
			attrs = append(attrs, a.k+"="+strconv.Quote(a.v))
		}
	}
	if r.Enum != nil {
		var vals []string
		for _, v := range r.Enum {
			vals = append(vals, strconv.Quote(v))
		}
		attrs = append(attrs, "enum=["+strings.Join(vals, ", ")+"]")
	}
	if len(attrs) > 0 {
		name += "(" + strings.Join(attrs, ", ") + ")"
	}
	return name
}
