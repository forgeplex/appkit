package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/manifest"
)

// ProtocolChecks renders the same replay helper for domain-owned
// protocols as for system handlers. A protocol without an explicit
// response has no shape to assert and creates no generated changes.
type ProtocolChecks struct {
	Imports []string
	Source  string
}

func RenderProtocolChecks(groups []Protocol) (ProtocolChecks, error) {
	var set HTTPSet
	for _, g := range groups {
		if g.RPC != "" || g.Probe() {
			continue
		}
		for _, route := range g.Routes {
			if len(route.Responses) > 0 {
				set.Routes = append(set.Routes, g.httpRoute(route))
			}
		}
	}
	var out strings.Builder
	imports := map[string]bool{}
	if err := set.writeResponses(&out, imports); err != nil {
		return ProtocolChecks{}, err
	}
	delete(imports, "net/http")
	return ProtocolChecks{Imports: slices.Sorted(maps.Keys(imports)), Source: out.String()}, nil
}

func statusDupMap(responses []HTTPResponse) map[int]bool {
	counts := map[int]int{}
	for _, c := range responses {
		counts[c.Status]++
	}
	dups := map[int]bool{}
	for s, n := range counts {
		if n > 1 {
			dups[s] = true
		}
	}
	return dups
}

func choiceFieldName(c HTTPResponse, dupStatus bool) string {
	base := fmt.Sprintf("Status%d", c.Status)
	if !dupStatus {
		return base
	}
	if c.Kind == "empty" {
		return base + "Empty"
	}
	if c.Array {
		return base + c.Type + "List"
	}
	return base + c.Type
}

func (s HTTPSet) writeResponses(b *strings.Builder, imports map[string]bool) error {
	choices := map[string]HTTPRoute{}
	var cases strings.Builder
	for _, r := range s.Routes {
		if r.Protocol == "mcp" || len(r.Access.Responses) == 0 {
			continue
		}
		imports[manifest.Framework+"/httpserver"] = true
		imports["net/http"] = true
		if r.Typed() {
			imports["context"] = true
			imports[manifest.Framework+"/contract/wire"] = true
		}
		if r.choice() {
			imports[manifest.Framework+"/apperr"] = true
			key := r.resultType()
			prev, seen := choices[key]
			if s.Types[key] != nil || seen && (prev.Service != r.Service || prev.Handler != r.Handler || !reflect.DeepEqual(prev.Access.Responses, r.Access.Responses)) {
				return fmt.Errorf("%s: conflicting generated response %s", r.Location, key)
			}
			if !seen {
				choices[key] = r
				dups := statusDupMap(r.Access.Responses)
				fmt.Fprintf(b, "type %s struct{\nHeader http.Header\n", key)
				for _, c := range r.Access.Responses {
					typ := "*" + c.Type
					if c.Kind == "empty" {
						typ = "bool"
					} else if c.Array {
						typ = "*[]" + c.Type
					}
					fmt.Fprintf(b, "%s %s\n", choiceFieldName(c, dups[c.Status]), typ)
				}
				b.WriteString("}\n")
			}
		}
		fmt.Fprintf(&cases, "case %q:return []httpserver.ResponseContract{\n", r.Service+" "+r.Pattern())
		for _, c := range r.Access.Responses {
			fmt.Fprintf(&cases, "{Status:%d,Kind:%q,Headers:%#v,Open:%t,", c.Status, c.Kind, c.Headers, c.Open)
			if c.Media != "" {
				fmt.Fprintf(&cases, "Media:%q,", c.Media)
			}
			if c.Array {
				cases.WriteString("Array:true,")
			}
			if c.Fields != nil {
				imports[manifest.Framework+"/contract/wire"] = true
				fmt.Fprintf(&cases, "Fields:%s,", fieldRules(httpFields(c.Fields)))
			}
			cases.WriteString("},\n")
		}
		cases.WriteString("}\n")
	}
	if cases.Len() != 0 {
		fmt.Fprintf(b, `// CheckHTTPResponse verifies a captured response without wrapping a live writer.
// Pass the declared service and the exact method/path pattern.
func CheckHTTPResponse(service,pattern string,res *http.Response) error {
 return httpserver.CheckResponse(res,appkitHTTPResponses(service,pattern)...)
}
func appkitHTTPResponses(service,pattern string)[]httpserver.ResponseContract{
 switch service+" "+pattern {
 %s
 }
 return nil
}
`, cases.String())
	}
	return nil
}

func httpFields(fields map[string]wire.Rule) []fieldDef {
	var result []fieldDef
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		result = append(result, Operation{Rules: fields}.contractField(name))
	}
	return result
}

func (r HTTPRoute) writeResponse(b *strings.Builder) {
	fmt.Fprintf(b, "cases:=appkitHTTPResponses(%q,%q)\n", r.Service, r.Pattern())
	if !r.choice() {
		c := r.Access.Responses[0]
		if c.Array {
			writeArrayValues(b, c, "out")
			b.WriteString("cases[0].WriteArray(w,nil,items)\n")
			return
		}
		writeValues(b, c, "out")
		b.WriteString("cases[0].Write(w,nil,values)\n")
		return
	}
	dups := statusDupMap(r.Access.Responses)
	b.WriteString("selected,count:=-1,0\n")
	for i, c := range r.Access.Responses {
		present := "out." + choiceFieldName(c, dups[c.Status])
		if c.Kind != "empty" {
			present += "!=nil"
		}
		fmt.Fprintf(b, "if %s {count++; selected=%d}\n", present, i)
	}
	b.WriteString("if count!=1{httpserver.WriteError(nil,w,apperr.New(\"INVALID_OUTPUT\",500,\"操作输出必须选择一个响应\"));return}\nswitch selected {\n")
	for i, c := range r.Access.Responses {
		fmt.Fprintf(b, "case %d:\n", i)
		ref := "out." + choiceFieldName(c, dups[c.Status])
		if c.Array {
			writeArrayValues(b, c, "*"+ref)
			b.WriteString("cases[selected].WriteArray(w,out.Header,items)\n")
		} else {
			writeValues(b, c, ref)
			b.WriteString("cases[selected].Write(w,out.Header,values)\n")
		}
	}
	b.WriteString("}\n")
}

func writeArrayValues(b *strings.Builder, c HTTPResponse, sliceExpr string) {
	fmt.Fprintf(b, "items:=make([]map[string]any,0,len(%s))\nfor _,elem:=range %s{\n", sliceExpr, sliceExpr)
	writeValues(b, c, "elem")
	b.WriteString("items=append(items,values)\n}\n")
}

// Project individual declared fields before JSON encoding. In particular a
// custom MarshalJSON on the named response must never replace the wire shape.
func writeValues(b *strings.Builder, c HTTPResponse, body string) {
	b.WriteString("values:=map[string]any{}\n")
	for _, key := range slices.Sorted(maps.Keys(c.Fields)) {
		rule := c.Fields[key]
		field := body + "." + goFieldName(key, rule)
		if rule.Optional {
			if rule.IsRaw() {
				fmt.Fprintf(b, "if len(%s)>0{", field)
			} else {
				fmt.Fprintf(b, "if %s!=nil{", field)
			}
		}
		fmt.Fprintf(b, "values[%q]=%s\n", key, field)
		if rule.Optional {
			b.WriteString("}\n")
		}
	}
}
