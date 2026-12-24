package gen

import (
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// RenderAdapterGo shares one provider across selected entries of a package.
// Domain-owned routes are selected directly in the target, never proxied.
func RenderAdapterGo(s HTTPSet) ([]byte, error) {
	if !s.LocalHandlers() {
		return nil, nil
	}
	if s.Constructor == nil {
		return nil, fmt.Errorf("%s: provide func NewHandler(deps...) *Handler or (*Handler, error)", s.Adapter)
	}
	var b strings.Builder
	imports := map[string]bool{manifest.Framework: true, "context": true, "net/http": true, "slices": true}
	for _, r := range s.Routes {
		if r.Expose != "" {
			continue
		}
		if s.nativeFields[r.Handler] != "" {
			imports["errors"] = true
		}
		if len(r.Middleware) > 0 {
			imports[manifest.Framework+"/httpserver"] = true
		}
	}
	var responses strings.Builder
	if err := s.writeResponses(&responses, imports); err != nil {
		return nil, err
	}
	for _, fields := range s.Types {
		for _, r := range fields {
			if ruleUsesRawJSON(r) {
				imports["encoding/json"] = true
			}
		}
	}
	aliases, args := s.Constructor.dependencies(imports)
	fmt.Fprintf(&b, "package %s\nimport (\n", s.Package)
	for _, pkg := range slices.Sorted(maps.Keys(imports)) {
		fmt.Fprintf(&b, "%s %q\n", aliases[pkg], pkg)
	}
	b.WriteString(")\n")
	b.WriteString(responses.String())
	for _, name := range slices.Sorted(maps.Keys(s.Types)) {
		fmt.Fprintf(&b, "type %s %s\n", name, goShapeNamedStruct(s.Types[name]))
	}
	s.Constructor.writeProvider(&b, args, s.Adapter)
	s.writeMounts(&b)
	b.WriteString("return nil\n}\n}\nreturn attach(entry)\n})\n}\n}\n")
	return format.Source([]byte(b.String()))
}
func (r HTTPRoute) mount() (string, []string) {
	a := r.Access
	switch {
	case a.Public:
		return "MountPublic", nil
	case a.Authenticated:
		return "MountAuthenticated", nil
	case a.Permission != "":
		return "MountPermission", []string{a.Permission}
	default:
		return "MountAuthScheme", []string{a.Scheme, a.Policy}
	}
}
func (s HTTPSet) writeMounts(b *strings.Builder) {
	mounts := map[string]int{}
	checks := map[string]bool{}
	conditions := map[string]bool{}
	for _, r := range s.Routes {
		if r.Expose != "" {
			continue
		}
		m, keys := r.mount()
		mounts[m] = len(keys) + 1
		for _, c := range r.Middleware {
			checks[c] = true
		}
	}
	// The handler and its service switches belong to the application.
	// Wrappers and routing belong to one entry, never a shared mux.
	for _, r := range s.Routes {
		if r.Expose == "" && r.When != "" && !conditions[r.When] {
			fmt.Fprintf(b, "enabled%s:=h.%s()\n", r.When, r.When)
			conditions[r.When] = true
		}
	}
	b.WriteString("attach=func(surface string)error{\n")
	b.WriteString("var routes interface{\n")
	for _, m := range slices.Sorted(maps.Keys(mounts)) {
		fmt.Fprintf(b, "%s(%s http.Handler)\n", m, strings.Repeat("string,", mounts[m]))
	}
	b.WriteString("}=reg\nif surface!=\"\"{routes=reg.Surface(surface)}\n")
	for _, c := range slices.Sorted(maps.Keys(checks)) {
		fmt.Fprintf(b, "check%s:=httpserver.Admit(nil,h.%s)\n", c, c)
	}
	current := ""
	for _, r := range s.Routes {
		if r.Expose != "" {
			continue
		}
		if current != r.When {
			if current != "" {
				b.WriteString("}\n")
			}
			current = r.When
			if current != "" {
				fmt.Fprintf(b, "if enabled%s {\n", current)
			}
		}
		if s.nativeFields[r.Handler] != "" {
			fmt.Fprintf(b, "if appkit.IsNilHTTPHandler(h.%s){return errors.New(%q)}\n", r.Handler, s.Adapter+": nil Handler."+r.Handler)
		}
		m, keys := r.mount()
		if r.Doc != "" {
			for _, line := range strings.Split(r.Doc, "\n") {
				fmt.Fprintf(b, "// @route %s\n", line)
			}
		}
		fmt.Fprintf(b, "routes.%s(%q,", m, r.Pattern())
		for _, key := range keys {
			fmt.Fprintf(b, "%q,", key)
		}
		for _, check := range r.Middleware {
			fmt.Fprintf(b, "check%s(", check)
		}
		if r.Typed() {
			s.writeTyped(b, r)
		} else if s.nativeFields[r.Handler] != "" {
			fmt.Fprintf(b, "h.%s", r.Handler)
		} else if r.Handler == "ServeHTTP" {
			b.WriteString("h")
		} else {
			fmt.Fprintf(b, "http.HandlerFunc(h.%s)", r.Handler)
		}
		b.WriteString(strings.Repeat(")", len(r.Middleware)) + ")\n")
	}
	if current != "" {
		b.WriteString("}\n")
	}
}

func (s HTTPSet) writeTyped(b *strings.Builder, r HTTPRoute) {
	const fail = "httpserver.WriteError(nil,w,err);return"
	const check = "if err!=nil{" + fail + "}\n"
	input := s.Types[r.Input]
	fields := httpFields(input)
	fmt.Fprintf(b, "http.HandlerFunc(func(w http.ResponseWriter,req *http.Request){\nrules:=%s\n", fieldRules(fields))
	if len(input) > 0 {
		b.WriteString("fields,")
	} else {
		b.WriteString("_,")
	}
	fmt.Fprintf(b, "err:=httpserver.JSONFields(req,%#v,rules)\n%s", r.Bind, check)
	arg := ""
	if r.Input != "" {
		arg = ",in"
		fmt.Fprintf(b, "var in %s\n", r.Input)
		bindFields(b, fields, "in", fail)
		for _, f := range fields {
			member := goFieldName(f.Name, *f.rule)
			fmt.Fprintf(b, "if err:=rules[%q].Validate(%q,in.%s);err!=nil{%s}\n", f.Name, f.Name, member, fail)
			if f.rule.DistinctFrom != "" {
				otherMember := goFieldName(f.rule.DistinctFrom, input[f.rule.DistinctFrom])
				fmt.Fprintf(b, "if err:=wire.Distinct(%q,in.%s,in.%s);err!=nil{%s}\n", f.Name, member, otherMember, fail)
			}
		}
	}
	fmt.Fprintf(b, "var out %s\nout,err=h.%s(req.Context()%s)\n%s", r.resultType(), r.Handler, arg, check)
	if !r.choice() && len(r.Access.Responses[0].Fields) == 0 {
		b.WriteString("_=out\n")
	}
	r.writeResponse(b)
	b.WriteString("})")
}
