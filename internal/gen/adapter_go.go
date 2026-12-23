package gen

import (
	"fmt"
	"go/format"
	"maps"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/manifest"
)

// RenderAdapterGo emits a single package-local binder per service. The caller
// supplies only the original router and implementations, never the access
// decision or path. An interface keeps receiver types and build tags local.
func RenderAdapterGo(s HTTPSet) ([]byte, error) {
	var b strings.Builder
	imports := map[string]bool{}
	for _, r := range s.Routes {
		if r.Expose != "" {
			imports[manifest.Framework] = true
			continue
		}
		imports["net/http"] = true
		if len(r.Middleware) > 0 {
			imports["errors"] = true
		}
		if len(r.Middleware) > 0 || r.Output != "" {
			imports[manifest.Framework+"/httpserver"] = true
		}
		if r.Output != "" {
			imports["context"] = true
			if len(s.Types[r.Output]) > 0 {
				imports[manifest.Framework+"/apperr"] = true
			}
			imports[manifest.Framework+"/contract/wire"] = true
		}
	}
	fmt.Fprintf(&b, "package %s\nimport (\n", s.Package)
	for _, pkg := range slices.Sorted(maps.Keys(imports)) {
		fmt.Fprintf(&b, "%q\n", pkg)
	}
	b.WriteString(")\n")
	for _, name := range slices.Sorted(maps.Keys(s.Types)) {
		fmt.Fprintf(&b, "type %s %s\n", name, goShape(wire.Rule{Fields: s.Types[name]}))
	}
	for i := 0; i < len(s.Routes); {
		j := i + 1
		for j < len(s.Routes) && s.Routes[j].Service == s.Routes[i].Service {
			j++
		}
		group := s.Routes[i:j]
		if group[0].Expose != "" {
			writeSelection(&b, group)
		} else {
			s.writeMounts(&b, group)
		}
		i = j
	}
	return format.Source([]byte(b.String()))
}
func writeSelection(b *strings.Builder, group []HTTPRoute) {
	fmt.Fprintf(b, "func %sHTTP(surface string) appkit.Option {return appkit.ExposeProtocols(surface,\n", group[0].Service)
	for _, r := range group {
		fmt.Fprintf(b, "appkit.ProtocolRoute{Protocol:%q,Pattern:%q,Public:%t,Scheme:%q,Policy:%q},\n", r.Expose, r.Pattern(), r.Access.Public, r.Access.Scheme, r.Access.Policy)
	}
	b.WriteString(")}\n")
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
func (s HTTPSet) writeMounts(b *strings.Builder, group []HTTPRoute) {
	name := group[0].Service
	methods := map[string]string{}
	mounts := map[string]int{}
	var checks []string
	for _, r := range group {
		m, keys := r.mount()
		mounts[m] = len(keys) + 1
		for _, c := range r.Middleware {
			if !slices.Contains(checks, c) {
				checks = append(checks, c)
			}
		}
		args := "(http.ResponseWriter,*http.Request)"
		if r.Output != "" {
			in := ""
			if r.Input != "" {
				in = "," + r.Input
			}
			args = "(context.Context" + in + ") (" + r.Output + ",error)"
		}
		methods[r.Handler] = args
	}
	// Keep injection keyed by name, just like targetMiddleware. The DSL
	// controls execution order, never which callbacks the caller supplies.
	if len(checks) != 0 {
		slices.Sort(checks)
		fmt.Fprintf(b, "type mount%sMiddleware struct {\n", name)
		for _, c := range checks {
			fmt.Fprintf(b, "%s httpserver.Admission\n", c)
		}
		b.WriteString("}\n")
	}
	fmt.Fprintf(b, "func mount%sHTTP(reg interface{\n", name)
	for _, m := range slices.Sorted(maps.Keys(mounts)) {
		fmt.Fprintf(b, "%s(%s http.Handler)\n", m, strings.Repeat("string,", mounts[m]))
	}
	b.WriteString("}, h interface{\n")
	for _, k := range slices.Sorted(maps.Keys(methods)) {
		fmt.Fprintf(b, "%s%s\n", k, methods[k])
	}
	b.WriteString("}")
	if len(checks) != 0 {
		fmt.Fprintf(b, ", checks mount%sMiddleware) error {\n", name)
		// Validate the entire group before constructing or installing a chain.
		for _, c := range checks {
			fmt.Fprintf(b, "if checks.%s==nil{return errors.New(%q)}\n", c, "missing middleware: "+c)
		}
	} else {
		b.WriteString("){\n")
	}
	for _, c := range checks {
		fmt.Fprintf(b, "check%s:=httpserver.Admit(nil,checks.%s)\n", c, c)
	}
	for _, r := range group {
		m, keys := r.mount()
		if r.Doc != "" {
			for _, line := range strings.Split(r.Doc, "\n") {
				fmt.Fprintf(b, "// @route %s\n", line)
			}
		}
		fmt.Fprintf(b, "reg.%s(%q,", m, r.Pattern())
		for _, key := range keys {
			fmt.Fprintf(b, "%q,", key)
		}
		for _, check := range r.Middleware {
			fmt.Fprintf(b, "check%s(", check)
		}
		if r.Output != "" {
			s.writeTyped(b, r)
		} else if r.Handler == "ServeHTTP" {
			b.WriteString("h")
		} else {
			fmt.Fprintf(b, "http.HandlerFunc(h.%s)", r.Handler)
		}
		b.WriteString(strings.Repeat(")", len(r.Middleware)) + ")\n")
	}
	if len(checks) != 0 {
		b.WriteString("return nil\n")
	}
	b.WriteString("}\n")
}

func (s HTTPSet) writeTyped(b *strings.Builder, r HTTPRoute) {
	const fail = "httpserver.WriteError(nil,w,err);return"
	const check = "if err!=nil{" + fail + "}\n"
	input := s.Types[r.Input]
	fields := make([]fieldDef, 0, len(input))
	for _, k := range slices.Sorted(maps.Keys(input)) {
		fields = append(fields, Operation{Rules: input}.contractField(k))
	}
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
			fmt.Fprintf(b, "if err:=rules[%q].Validate(%q,in.%s);err!=nil{%s}\n", f.Name, f.Name, camel(f.Name), fail)
			if f.rule.DistinctFrom != "" {
				fmt.Fprintf(b, "if err:=wire.Distinct(%q,in.%s,in.%s);err!=nil{%s}\n", f.Name, camel(f.Name), camel(f.rule.DistinctFrom), fail)
			}
		}
	}
	out := s.Types[r.Output]
	if len(out) == 0 {
		b.WriteString("_,err=")
	} else {
		b.WriteString("out,err:=")
	}
	fmt.Fprintf(b, "h.%s(req.Context()%s)\n%svalues:=map[string]any{}\n", r.Handler, arg, check)
	for _, key := range slices.Sorted(maps.Keys(out)) {
		v := out[key]
		field := "out." + camel(key)
		fmt.Fprintf(b, "if (%s).Validate(\"\",%s)!=nil{httpserver.WriteError(nil,w,apperr.New(\"INVALID_OUTPUT\",500,\"操作输出不符合契约\"));return}\n", ruleSource(v), field)
		if v.Optional {
			fmt.Fprintf(b, "if %s!=nil{", field)
		}
		fmt.Fprintf(b, "values[%q]=%s\n", key, field)
		if v.Optional {
			b.WriteString("}\n")
		}
	}
	b.WriteString("httpserver.WriteFields(w,http.StatusOK,values)\n})")
}
