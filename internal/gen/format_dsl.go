package gen

import (
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
)

// FormatDSL accepts only the current syntax and verifies its round trip.
func FormatDSL(path string, data []byte) ([]byte, error) {
	if isPublishedContractHeader(data) {
		if _, _, _, err := parseContractDSL(path, data); err != nil {
			return nil, err
		}
		return append([]byte(nil), data...), nil
	}
	f, err := parseSource(path, data)
	if err != nil {
		return nil, err
	}
	out := f.render()
	after, err := parseSource(path, out)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(f.groups, after.groups) || !reflect.DeepEqual(f.normalized(), after.normalized()) {
		return nil, fmt.Errorf("%s: formatting would change declarations", path)
	}
	return out, nil
}
func (f sourceFile) normalized() sourceFile {
	f.locations = nil
	f.groups = nil
	if len(f.Permissions) == 0 {
		f.Permissions = nil
	}
	if len(f.Types) == 0 {
		f.Types = nil
	}
	if len(f.Operations) == 0 {
		f.Operations = nil
	}
	if len(f.Events) == 0 {
		f.Events = nil
	}
	if len(f.Errors) == 0 {
		f.Errors = nil
	}
	for i, e := range f.Events {
		f.Events[i].line = 0
		if len(e.Fields) == 0 {
			f.Events[i].Fields = nil
		}
		for j := range e.Fields {
			e.Fields[j].line = 0
		}
	}
	for i := range f.Errors {
		f.Errors[i].line = 0
	}
	for i := range f.http.Routes {
		r := &f.http.Routes[i]
		r.Location, r.Source, r.Line = "", "", 0
		if len(r.Bind) == 0 {
			r.Bind = nil
		}
	}
	return f
}

func (f sourceFile) render() []byte {
	var b strings.Builder
	for _, c := range f.comments {
		fmt.Fprintln(&b, c)
	}
	b.WriteString("syntax = \"v2\"\n\n")
	if f.library {
		fmt.Fprintf(&b, "package %s\n", f.Domain)
	} else if f.http.Version == 0 {
		fmt.Fprintf(&b, "domain %s\n", f.Domain)
	}
	if len(f.imports) > 0 {
		if f.http.Version == 0 {
			b.WriteByte('\n')
		}
		b.WriteString("import (\n")
		for _, name := range slices.Sorted(maps.Keys(f.imports)) {
			pkg := f.imports[name]
			b.WriteString("    ")
			if name != path.Base(pkg) {
				b.WriteString(name + " ")
			}
			fmt.Fprintf(&b, "%q\n", pkg)
		}
		b.WriteString(")\n")
		if f.http.Version != 0 {
			b.WriteByte('\n')
		}
	}
	if f.http.Version != 0 {
		for _, k := range slices.Sorted(maps.Keys(f.Types)) {
			fmt.Fprintf(&b, "type %s struct %s\n\n", k, renderFields(f.Types[k], "", f.docs[k]))
		}
		f.renderHTTP(&b)
		return []byte(b.String())
	}
	if len(f.Permissions) > 0 {
		b.WriteByte('\n')
	}
	for _, k := range slices.Sorted(maps.Keys(f.Permissions)) {
		fmt.Fprintf(&b, "permission %s %q\n", k, f.Permissions[k])
	}
	for _, k := range slices.Sorted(maps.Keys(f.Types)) {
		fmt.Fprintf(&b, "\ntype %s struct %s\n", k, renderFields(f.Types[k], "", f.docs[k]))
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
	if len(f.Operations) > 0 {
		b.WriteString("\ntype Service interface {\n")
		for i, k := range slices.Sorted(maps.Keys(f.Operations)) {
			o := f.Operations[k]
			if i != 0 {
				b.WriteByte('\n')
			}
			if o.policy != nil {
				o.policy.render(&b)
			}
			if o.Permission != "" {
				fmt.Fprintf(&b, "    @permission(%s)\n", o.Permission)
			}
			if o.Confirmation != "" {
				fmt.Fprintf(&b, "    @confirmation(%s)\n", o.Confirmation)
			}
			if o.Inbox != "" {
				fmt.Fprintf(&b, "    @inbox(%q)\n", o.Inbox)
			}
			if o.AwaitJob != "" {
				fmt.Fprintf(&b, "    @awaitJob(%q)\n", o.AwaitJob)
			}
			kind, action, defaultAction := "query", o.Query, "read"
			if o.Command != "" {
				kind, action, defaultAction = "command", o.Command, "create"
			}
			fmt.Fprintf(&b, "    @%s", kind)
			if action != defaultAction {
				fmt.Fprintf(&b, "(%s)", action)
			}
			fmt.Fprintf(&b, "\n    %s(%s) (%s, error)\n", k, o.Input, o.Output)
		}
		b.WriteString("}\n")
	}
	if f.service != nil {
		f.service.render(&b, f.Domain)
	}
	return []byte(b.String())
}
func renderFields(fields map[string]wire.Rule, indent string, docs fieldDocs) string {
	var b strings.Builder
	b.WriteString("{\n")
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		b.WriteString(writeMember(key, fields[key], indent+"    ", docs[key]))
	}
	return b.String() + indent + "}"
}
