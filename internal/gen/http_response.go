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
	case "sse", "websocket":
		return c.Type == ""
	case "native", "binary", "redirect", "passthrough":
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
	if r.Access.Responses[0].Array {
		return "[]" + r.Access.Responses[0].Type
	}
	return r.Access.Responses[0].Type
}

func (p *syntaxParser) parseOneResponseBranch(status int) HTTPResponse {
	var c HTTPResponse
	c.Status = status
	switch {
	case p.take("json"):
		c.Kind = "json"
		c.Array = p.take("[")
		if c.Array {
			p.want("]")
		}
		c.Type = p.ident()
	case p.take("native"):
		c.Kind = "native"
		if p.tok != ")" && p.tok != "|" {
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
	case p.take("binary"):
		c.Kind = "binary"
		if p.tok != ")" && p.tok != "|" {
			c.Media = p.str()
			if c.Media == "" {
				p.fail("empty binary media type")
			}
		}
	case p.take("media"):
		c.Kind = "binary"
		c.Media = p.str()
		if c.Media == "" {
			p.fail("empty media type")
		}
	case p.tok == "sse" || p.tok == "websocket":
		c.Kind = p.next()
		if p.tok != ")" && p.tok != "|" && p.tok != "," {
			c.Type = p.ident()
		}
	case p.tok == "empty" || p.tok == "redirect" || p.tok == "passthrough":
		c.Kind = p.next()
	default:
		c.Kind = "data"
		c.Array = p.take("[")
		if c.Array {
			p.want("]")
		}
		c.Type = p.ident()
	}
	return c
}

func (p *syntaxParser) responses(method string) []HTTPResponse {
	p.want("returns")
	block := p.take("{")
	var out []HTTPResponse
	type branchKey struct {
		status int
		kind   string
		array  bool
		typ    string
		media  string
	}
	seenStatus := map[int]bool{}
	seenBranch := map[branchKey]bool{}
	for {
		status := 0
		if block {
			if len(p.tok) != 3 {
				p.fail("expected three-digit HTTP status")
			}
			status = p.number()
			if status == 0 {
				p.fail("invalid HTTP status")
			}
			if seenStatus[status] {
				p.fail("duplicate response status %d (use | inside the same status line for union branches)", status)
			}
			seenStatus[status] = true
		}
		p.want("(")
		var group []HTTPResponse
		for {
			c := p.parseOneResponseBranch(status)
			if c.Status == 0 {
				c.Status = c.defaultStatus()
			}
			if err := c.validateStatus(method); err != nil {
				p.fail("%v", err)
			}
			bk := branchKey{c.Status, c.Kind, c.Array, c.Type, c.Media}
			if seenBranch[bk] {
				p.fail("duplicate response branch for status %d", c.Status)
			}
			seenBranch[bk] = true
			if len(out)+len(group) > 0 && c.native() != firstResponse(out, group).native() {
				p.fail("cannot mix native and generated responses")
			}
			group = append(group, c)
			if !p.take("|") {
				break
			}
		}
		p.want(")")
		if len(group) > 1 {
			for i := range group {
				if group[i].Status != group[0].Status {
					p.fail("union branches must share the same HTTP status")
				}
			}
		}
		var headers map[string]string
		if p.take("headers") {
			p.want("(")
			headers = map[string]string{}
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
				if _, exists := headers[key]; exists {
					p.fail("repeated response header %s", key)
				}
				headers[key] = value
				if p.take(")") {
					break
				}
			}
		}
		for i := range group {
			group[i].Headers = maps.Clone(headers)
		}
		out = append(out, group...)
		if !block || p.take("}") {
			break
		}
	}
	slices.SortStableFunc(out, func(a, b HTTPResponse) int { return cmp.Compare(a.Status, b.Status) })
	return out
}

func firstResponse(a, b []HTTPResponse) HTTPResponse {
	if len(a) > 0 {
		return a[0]
	}
	return b[0]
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
	case c.Kind == "redirect":
		return http.StatusFound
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
	case "redirect":
		if c.Status < 300 || c.Status > 399 {
			return fmt.Errorf("redirect requires a 3xx HTTP status, got %d", c.Status)
		}
		return nil
	case "binary", "passthrough":
		if c.Status < 200 || c.Status > 599 {
			return fmt.Errorf("invalid response status %d", c.Status)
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

func renderOneBranch(b *strings.Builder, c HTTPResponse) {
	if c.Kind != "data" {
		b.WriteString(c.Kind)
		if c.Type != "" || c.Media != "" {
			b.WriteByte(' ')
		}
	}
	if c.Media != "" {
		b.WriteString(strconv.Quote(c.Media))
	} else {
		b.WriteString(c.outputType())
	}
	if c.Open {
		b.WriteString(", ...")
	}
}

func renderResponses(b *strings.Builder, a []HTTPResponse, indent string) {
	if len(a) == 0 {
		return
	}
	// Group consecutive responses with identical status (sorted by status).
	var groups [][]HTTPResponse
	for _, c := range a {
		if len(groups) > 0 && groups[len(groups)-1][0].Status == c.Status {
			groups[len(groups)-1] = append(groups[len(groups)-1], c)
		} else {
			groups = append(groups, []HTTPResponse{c})
		}
	}
	b.WriteString(" returns ")
	block := len(groups) > 1 || groups[0][0].Status != groups[0][0].defaultStatus()
	if block {
		b.WriteString("{\n")
	}
	for _, g := range groups {
		if block {
			fmt.Fprintf(b, "%s    %d ", indent, g[0].Status)
		}
		b.WriteByte('(')
		for i, c := range g {
			if i > 0 {
				b.WriteString(" | ")
			}
			renderOneBranch(b, c)
		}
		b.WriteByte(')')
		if len(g[0].Headers) > 0 {
			b.WriteString(" headers (")
			for i, key := range slices.Sorted(maps.Keys(g[0].Headers)) {
				if i > 0 {
					b.WriteByte(' ')
				}
				value := "string"
				if v := g[0].Headers[key]; v != "" {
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
		if (c.Kind == "sse" || c.Kind == "websocket") && (len(b.Responses) != 1 || len(c.Headers) != 0) {
			return fmt.Errorf("typed %s requires a single response without custom headers", c.Kind)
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
