package gen

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
	"github.com/forgeplex/appkit/internal/httpbinding"
)

// HTTPResponse is one branch of a returns declaration. A header's empty
// value denotes a required, dynamic string. Fields are resolved once from
// the same DSL types as the request, never inferred from a Go example.
type HTTPResponse struct {
	docs fieldDocs
	httpserver.ResponseContract
	Type string `json:"type,omitempty"`
}

func (c HTTPResponse) native() bool {
	switch c.Kind {
	case "native", "sse", "websocket":
		return true
	}
	return false
}

func (r HTTPRoute) Typed() bool {
	return len(r.Access.Responses) > 0 && !r.Access.Responses[0].native()
}

// A single JSON shape with constant metadata keeps the original Go method.
// Otherwise a generated sum of typed choices makes undeclared statuses
// unrepresentable. The writer requires exactly one choice.
func (r HTTPRoute) choice() bool {
	a := r.Access.Responses
	return r.Typed() && (len(a) > 1 || a[0].Kind == "empty" || slices.Contains(slices.Collect(maps.Values(a[0].Headers)), ""))
}

func (r HTTPRoute) resultType() string {
	if !r.Typed() {
		return ""
	}
	if r.choice() {
		return r.Service + r.Handler + "Response"
	}
	return r.Access.Responses[0].Type
}

func (p *syntaxParser) responses(method string) []HTTPResponse {
	p.want("returns")
	block := p.take("{")
	var out []HTTPResponse
	seen := map[int]bool{}
	for {
		var c HTTPResponse
		if block {
			if len(p.tok) != 3 {
				p.fail("expected three-digit HTTP status")
			}
			c.Status = p.number()
			if c.Status == 0 {
				p.fail("invalid HTTP status")
			}
		}
		p.want("(")
		switch {
		case p.take("json"):
			c.Kind, c.Type = "json", p.ident()
		case p.take("native"):
			c.Kind = "native"
			if p.tok != ")" {
				c.Array = p.take("[")
				if c.Array {
					p.want("]")
				}
				c.Type = p.ident()
				if p.take(",") {
					p.want(".")
					p.want(".")
					p.want(".")
					c.Open = true
				}
			}
		case p.tok == "sse" || p.tok == "websocket" || p.tok == "empty":
			c.Kind = p.next()
		default:
			c.Kind, c.Type = "data", p.ident()
		}
		p.want(")")
		if c.Status == 0 {
			c.Status = c.defaultStatus()
		}
		if err := c.validateStatus(method); err != nil {
			p.fail("%v", err)
		}
		if seen[c.Status] {
			p.fail("duplicate response status %d", c.Status)
		}
		seen[c.Status] = true
		if len(out) > 0 && c.native() != out[0].native() {
			p.fail("cannot mix native and generated responses")
		}
		if p.take("headers") {
			p.want("(")
			c.Headers = map[string]string{}
			for {
				name := p.str()
				p.want(":")
				dynamic := p.take("string")
				value := ""
				if !dynamic {
					value = p.str()
				}
				key, err := httpbinding.ResponseHeader(name, value, dynamic)
				if err != nil {
					p.fail("%v", err)
				}
				if _, exists := c.Headers[key]; exists {
					p.fail("repeated response header %s", key)
				}
				c.Headers[key] = value
				if p.take(")") {
					break
				}
			}
		}
		out = append(out, c)
		if !block || p.take("}") {
			break
		}
	}
	slices.SortFunc(out, func(a, b HTTPResponse) int { return cmp.Compare(a.Status, b.Status) })
	return out
}

func streamResponse(kind string) HTTPResponse {
	var c HTTPResponse
	c.Kind = kind
	c.Status = c.defaultStatus()
	return c
}

func (c HTTPResponse) defaultStatus() int {
	switch {
	case c.Kind == "websocket":
		return http.StatusSwitchingProtocols
	case c.Kind == "empty" || c.Kind == "native" && c.Type == "":
		return http.StatusNoContent
	}
	return http.StatusOK
}

func (c HTTPResponse) validateStatus(method string) error {
	switch c.Kind {
	case "websocket":
		if c.Status != http.StatusSwitchingProtocols || method != "GET" {
			return fmt.Errorf("websocket requires GET and 101")
		}
		return nil
	case "sse":
		if c.Status != http.StatusOK || method != "GET" && method != "POST" {
			return fmt.Errorf("sse requires GET or POST and 200")
		}
		return nil
	}
	if c.Status < 200 || c.Status > 599 {
		return fmt.Errorf("invalid response status %d", c.Status)
	}
	if c.Type != "" && (c.Status == 204 || c.Status == 205 || c.Status == 304 || method == "HEAD") {
		return fmt.Errorf("%s %d cannot include a response body", method, c.Status)
	}
	return nil
}

func renderResponses(b *strings.Builder, a []HTTPResponse, indent string) {
	if len(a) == 0 {
		return
	}
	b.WriteString(" returns ")
	block := len(a) > 1 || a[0].Status != a[0].defaultStatus()
	if block {
		b.WriteString("{\n")
	}
	for _, c := range a {
		if block {
			fmt.Fprintf(b, "%s    %d ", indent, c.Status)
		}
		b.WriteByte('(')
		if c.Kind != "data" {
			b.WriteString(c.Kind)
			if c.Type != "" {
				b.WriteByte(' ')
			}
		}
		b.WriteString(c.outputType())
		if c.Open {
			b.WriteString(", ...")
		}
		b.WriteByte(')')
		if len(c.Headers) > 0 {
			b.WriteString(" headers (")
			for i, key := range slices.Sorted(maps.Keys(c.Headers)) {
				if i > 0 {
					b.WriteByte(' ')
				}
				value := "string"
				if v := c.Headers[key]; v != "" {
					value = strconv.Quote(v)
				}
				fmt.Fprintf(b, "%q: %s", key, value)
			}
			b.WriteByte(')')
		}
		if block {
			b.WriteByte('\n')
		}
	}
	if block {
		b.WriteString(indent + "}")
	}
}

func (b Binding) resolveResponses(types map[string]map[string]wire.Rule) error {
	for i, c := range b.Responses {
		if c.Type == "" {
			continue
		}
		fields, ok := types[c.Type]
		if !ok {
			return fmt.Errorf("unknown output type %s", c.Type)
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			rule := fields[name]
			if rule.Sensitive || rule.DistinctFrom != "" || rule.Cursor || rule.Default != "" {
				return fmt.Errorf("unsupported output field %s.%s", c.Type, name)
			}
		}
		b.Responses[i].Fields = fields
	}
	return nil
}

func (c HTTPResponse) outputType() string {
	if c.Array {
		return "[]" + c.Type
	}
	return c.Type
}

// OutputType keeps a single DTO discoverable for existing inventory clients.
// Multiple branches are represented by Responses, never by an arbitrary first type.
func (b Binding) OutputType() string {
	if len(b.Responses) == 1 {
		return b.Responses[0].outputType()
	}
	return ""
}
