package gen

import (
	"bytes"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
	"github.com/forgeplex/appkit/internal/manifest"
)

// HTTPDocument consumes only selected, resolved inputs. The target reader
// supplies its adapters, never every transport package in the repository.
// A domain can publish a separate inventory of its own HTTP declarations.
type HTTPDocument struct {
	RuntimeSurfaces bool
	Invocations     PublishedPackage
	Name, Surface   string
	RequestGuard    bool
	Role            string
	Exposure        []PublishedOperation
	Adapters        []HTTPSet
	Local           []Operation
	Protocols       []Protocol
	Domain          bool
}

type PublishedOperation struct {
	Name, Version string
	Selection     manifest.HTTPExposure
	Binding       Binding
	Native        bool
}

type documentedRoute struct {
	mcp       []HTTPRoute
	published *PublishedOperation
	HTTPRoute
	id, unless string
	input      map[string]wire.Rule
	docs       fieldDocs
	operation  *Operation
}

// operationResponse mirrors generated http.tmpl, including pagination
// and reports. It must never use an RPC response as a user HTTP reply.
func operationResponse(o Operation) HTTPResponse {
	c := HTTPResponse{ResponseContract: httpserver.ResponseContract{Status: o.Success, Kind: "data", Fields: map[string]wire.Rule{}}, docs: o.outputDocs}
	if o.Declaration != nil || o.NoStore() {
		c.Headers = map[string]string{"Cache-Control": "no-store"}
	}
	if o.Invocation() {
		c.Kind, c.Type = "invocation", o.Capability()+"ResponseV2"
		return c
	}
	if o.Paginated() {
		c.Kind = "json"
		c.Fields["data"] = o.Rules["items"]
		c.Fields["pagination"] = wire.Rule{Fields: pageMetadata(o)}
		c.docs = fieldDocs{"data": {fields: o.outputDocs}}
		if o.Summary != nil {
			c.Fields["summary"] = wire.Rule{Fields: o.Summary}
			c.docs["summary"] = fieldDoc{fields: o.summaryDocs}
		}
		return c
	}
	for _, field := range o.Output {
		c.Fields[field] = o.Rules[field]
	}
	return c
}

func (d HTTPDocument) routes() ([]documentedRoute, error) {
	var routes []documentedRoute
	addOp := func(r HTTPRoute, o Operation) {
		r.Access = Binding{Public: o.Public, Permission: o.Permission, Responses: []HTTPResponse{operationResponse(o)}}
		if r.Doc == "" {
			r.Doc = o.doc
		}
		routes = append(routes, documentedRoute{HTTPRoute: r, id: o.Name, operation: &o, input: o.Rules, docs: o.inputDocs})
	}
	for _, o := range d.Local {
		if o.Declaration != nil {
			return nil, fmt.Errorf("%s: declare service routes in contract/<domain>.appkit", o.Name)
		}
		addOp(HTTPRoute{Method: o.Method, Path: o.Path, Bind: o.Input}, o)
	}
	for _, a := range d.Adapters {
		endpoints := map[string]int{}
		for _, r := range a.Routes {
			if r.Protocol == "mcp" {
				index, ok := endpoints[r.Service]
				if !ok {
					index = len(routes)
					endpoints[r.Service] = index
					routes = append(routes, documentedRoute{HTTPRoute: r, id: r.Service})
				}
				endpoint := &routes[index]
				if endpoint.Expose != "" && r.Expose == "" {
					endpoint.HTTPRoute = r
				}
				endpoint.mcp = append(endpoint.mcp, r)
				continue
			}
			if r.Path == "" {
				return nil, fmt.Errorf("%s: unresolved HTTP binding", r.Location)
			}
			id := r.Service + "." + r.Handler
			if r.Expose != "" {
				id = r.Expose
			}
			routes = append(routes, documentedRoute{HTTPRoute: r, id: id, input: a.Types[r.Input], docs: a.docs[r.Input]})
		}
	}
	for _, op := range d.Exposure {
		method, path, _ := strings.Cut(op.Binding.Pattern, " ")
		r := HTTPRoute{Method: method, Path: path, Access: op.Binding}
		routes = append(routes, documentedRoute{HTTPRoute: r, id: op.Name, published: &op})
	}
	for _, g := range d.Protocols {
		if g.RPC != "" {
			continue
		}
		for _, b := range g.Routes {
			if g.Probe() {
				b.Responses = []HTTPResponse{{ResponseContract: httpserver.ResponseContract{Status: 204, Kind: "empty"}}}
			}
			r := g.httpRoute(b)
			routes = append(routes, documentedRoute{HTTPRoute: r, id: g.Name, unless: g.Unless})
		}
	}
	if len(routes) == 0 {
		return nil, fmt.Errorf("%s: no explicit HTTP bindings on surface %q", d.Name, d.Surface)
	}
	return routes, nil
}

// ServeMux subtrees, named rest paths and method-independent registrations
// cannot be represented as OpenAPI paths without changing their semantics.
func (r documentedRoute) openAPIPath() string {
	if r.Method == "ANY" || strings.Contains(r.Path, "...}") || strings.HasSuffix(r.Path, "/") {
		return ""
	}
	return strings.TrimSuffix(r.Path, "{$}")
}

func (d HTTPDocument) Render() ([]byte, error) {
	routes, err := d.routes()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(routes, func(a, b documentedRoute) int {
		if c := strings.Compare(a.openAPIPath(), b.openAPIPath()); c != 0 {
			return c
		}
		return strings.Compare(a.Pattern(), b.Pattern())
	})
	mux := http.NewServeMux()
	var out, paths, extensions bytes.Buffer
	fmt.Fprintf(&out, "openapi: 3.1.0\ninfo: {title: %q, version: \"1\"}\n", d.Name)
	if d.Domain {
		out.WriteString("x-appkit-scope: domain-http-declarations-excluding-rpc\n")
	} else {
		fmt.Fprintf(&out, "x-appkit-scope: target-http-declarations\nx-appkit-surface: %q\n", d.Surface)
	}
	if d.RuntimeSurfaces {
		// Exposure selects an operation and a grant, not its listener.
		// SurfaceOperations can route a domain at startup. Include the
		// complete target grant list once, separate from handler filtering.
		out.WriteString("x-appkit-operation-surface: runtime\n")
		if d.Surface == "" {
			out.WriteString("x-appkit-operation-scope: target-wide\n")
		} else {
			out.WriteString("x-appkit-operation-scope: runtime-assigned-operations-not-included\n")
		}
	}
	if d.RequestGuard {
		// Like wrapSurface, a declared protocol binds the root guard to
		// this entry even when its domain is disabled at startup.
		if d.Surface == "" || slices.ContainsFunc(routes, func(r documentedRoute) bool { return r.Expose != "" }) {
			out.WriteString("x-appkit-request-guard: true\n")
		} else {
			out.WriteString("x-appkit-request-guard-if-surface-operations: true\n")
		}
	}
	if d.Role != "" {
		fmt.Fprintf(&out, "x-appkit-role: %q\n", d.Role)
	}
	ids := map[string]bool{}
	templates := map[string]string{}
	last := ""
	for _, r := range routes {
		if err := r.CheckPattern(mux); err != nil {
			return nil, fmt.Errorf("%s %s: %w", r.Location, r.Pattern(), err)
		}
		id := r.id
		for n := 2; ids[r.id]; n++ {
			r.id = fmt.Sprintf("%s.%d", id, n)
		}
		ids[r.id] = true
		path := r.openAPIPath()
		if path == "" {
			fmt.Fprintf(&extensions, "  %q:\n", r.Pattern())
			r.writeOperation(&extensions)
			continue
		}
		if path != last {
			parts := strings.Split(path, "/")
			for i, part := range parts {
				if strings.HasPrefix(part, "{") {
					parts[i] = "{}"
				}
			}
			key := strings.Join(parts, "/")
			if prior := templates[key]; prior != "" {
				return nil, fmt.Errorf("%s: OpenAPI paths %q and %q use different names for the same template", r.Location, prior, path)
			}
			templates[key] = path
			fmt.Fprintf(&paths, "  %q:\n", path)
			last = path
		}
		fmt.Fprintf(&paths, "    %s:\n", strings.ToLower(r.Method))
		r.writeOperation(&paths)
	}
	if paths.Len() == 0 {
		out.WriteString("paths: {}\n")
	} else {
		out.WriteString("paths:\n")
		out.Write(paths.Bytes())
	}
	if extensions.Len() > 0 {
		out.WriteString("x-appkit-serve-mux:\n")
		out.Write(extensions.Bytes())
	}
	var invocations []string
	for _, r := range routes {
		if r.operation != nil && r.operation.Invocation() {
			invocations = append(invocations, r.operation.Capability())
		}
	}
	if len(invocations) > 0 {
		out.WriteString("components:\n")
		if err := d.Invocations.renderInvocationSchemas(&out, invocations); err != nil {
			return nil, err
		}
	}
	return out.Bytes(), nil
}

func (r documentedRoute) writeOperation(b *bytes.Buffer) {
	fmt.Fprintf(b, "      operationId: %q\n", r.id)
	if r.Group != "" {
		fmt.Fprintf(b, "      tags: [%q]\n", r.Group)
	}
	if r.Doc != "" {
		title, rest, _ := strings.Cut(r.Doc, "\n")
		fmt.Fprintf(b, "      summary: %q\n", title)
		if rest != "" {
			fmt.Fprintf(b, "      description: %q\n", rest)
		}
	}
	if r.published != nil || r.Operation != "" {
		b.WriteString("      x-appkit-operation-surface: runtime\n")
	}
	a := r.Access
	access := a.Access()
	if a.Permission != "" {
		access = "permission"
		fmt.Fprintf(b, "      x-appkit-permission: %q\n", a.Permission)
	}
	fmt.Fprintf(b, "      x-appkit-access: %q\n", access)
	if a.Scheme != "" {
		fmt.Fprintf(b, "      x-appkit-scheme: %q\n      x-appkit-policy: %q\n", a.Scheme, a.Policy)
	}
	if a.Public {
		b.WriteString("      security: []\n")
	} else if r.Operation != "" {
		b.WriteString("      security: [{session: []}]\n")
	}
	if r.When != "" {
		fmt.Fprintf(b, "      x-appkit-when: %q\n", r.When)
	}
	if r.unless != "" {
		fmt.Fprintf(b, "      x-appkit-unless: %q\n", r.unless)
	}
	if len(r.Middleware) > 0 {
		fmt.Fprintf(b, "      x-appkit-middleware: %s\n", middlewareList(r.Middleware))
	}
	if len(r.mcp) > 0 {
		b.WriteString("      x-appkit-protocol: mcp\n      x-appkit-mcp:\n")
		for _, item := range r.mcp {
			if item.MCPTool != "" {
				fmt.Fprintf(b, "        - tool: %q\n", item.MCPTool)
			} else {
				fmt.Fprintf(b, "        - resource: %q\n", item.MCPResource)
			}
			if item.MCPDesc != "" {
				fmt.Fprintf(b, "          description: %q\n", item.MCPDesc)
			}
			if item.MCPMime != "" {
				fmt.Fprintf(b, "          mime: %q\n", item.MCPMime)
			}
			if item.Expose != "" {
				fmt.Fprintf(b, "          expose: %q\n", item.Expose)
			}
		}
		b.WriteString("      requestBody:\n        required: true\n        content: {application/json: {schema: {type: object}}}\n      responses:\n        '200': {description: 'JSON-RPC response', content: {application/json: {schema: {type: object}}}}\n        '202': {description: 'Notification accepted'}\n")
		return
	}
	if r.Typed() && a.Responses[0].Kind == "websocket" && r.Input != "" {
		fmt.Fprintf(b, "      x-appkit-websocket-input: %q\n      x-appkit-websocket-input-schema:\n", r.Input)
		renderRule(b, "        ", wire.Rule{Fields: r.input}, fieldDoc{fields: r.docs}, false, false)
	}
	if r.Expose != "" {
		fmt.Fprintf(b, "      x-appkit-expose: %q\n", r.Expose)
	}
	if op := r.published; op != nil {
		fmt.Fprintf(b, "      x-appkit-domain-version: %q\n      x-appkit-audience: %q\n      x-appkit-coverage: registration-only\n", op.Version, op.Selection.Audience)
		if op.Selection.Provider != "" {
			fmt.Fprintf(b, "      x-appkit-provider: %q\n", op.Selection.Provider)
		}
		if op.Selection.Policy != "" && a.Scheme == "" {
			fmt.Fprintf(b, "      x-appkit-policy: %q\n", op.Selection.Policy)
		}
	}
	if r.operation == nil && !r.Typed() && (r.published == nil || r.published.Native) {
		b.WriteString("      x-appkit-native: true\n")
		if r.Input != "" {
			b.WriteString("      x-appkit-request-validation: native\n")
		}
	}
	r.writeRequest(b)
	b.WriteString("      responses:\n")
	writeOpenAPIResponses(b, a.Responses)
	if r.operation != nil || r.Typed() {
		b.WriteString("        default: {description: 'Request rejected', content: {application/problem+json: {schema: {type: object}}}}\n")
	} else if r.published != nil {
		b.WriteString("        default: {description: 'Published registration without an inline response schema', x-appkit-schema: unspecified}\n")
	} else {
		b.WriteString("        default: {description: 'Native HTTP response outside the declared cases', x-appkit-schema: unspecified}\n")
	}
}

func (r documentedRoute) writeRequest(b *bytes.Buffer) {
	var params bytes.Buffer
	body := map[string]wire.Rule{}
	docs := fieldDocs{}
	bound := map[string]bool{}
	for _, field := range slices.Sorted(maps.Keys(r.Bind)) {
		loc, key, _ := strings.Cut(r.Bind[field], ".")
		rule := r.input[field]
		switch loc {
		case "body":
			body[key], docs[key] = rule, r.docs[field]
		case "path", "query":
			required := loc == "path" || !rule.Optional && rule.Default == "" && !rule.Cursor
			fmt.Fprintf(&params, "        - in: %s\n          name: %q\n          required: %t\n          schema:\n", loc, key, required)
			renderRule(&params, "            ", rule, r.docs[field], false, false)
			if loc == "path" {
				bound[key] = true
			}
		}
	}
	for _, part := range strings.Split(r.Path, "/") {
		if strings.HasPrefix(part, "{") && part != "{$}" {
			key := strings.TrimSuffix(strings.TrimSuffix(part[1:], "}"), "...")
			if !bound[key] {
				fmt.Fprintf(&params, "        - {in: path, name: %q, required: true, schema: {type: string}}\n", key)
			}
		}
	}
	if o := r.operation; o != nil {
		if o.ScopePermission() != "" {
			fmt.Fprintf(b, "      x-appkit-scope-permission: %q\n", o.ScopePermission())
		}
		if o.Confirmation != "" {
			fmt.Fprintf(b, "      x-appkit-confirmation: %q\n", o.Confirmation)
		}
		if o.ReplayWrite() {
			params.WriteString("        - {in: header, name: Idempotency-Key, required: true, schema: {type: string}}\n")
		}
		if o.Confirmation != "" {
			params.WriteString("        - {in: header, name: X-Action-Auth-ID, required: true, schema: {type: string}}\n")
		}
		if o.Invocation() {
			fmt.Fprintf(b, "      x-appkit-invocation: %q\n      x-appkit-max-request-bytes: %d\n      requestBody: {required: true, content: {application/json: {schema: {$ref: %q}}}}\n", o.Capability(), o.InvokeMiB<<20, "#/components/schemas/"+o.Capability()+"RequestV2")
		}
	}
	if params.Len() > 0 {
		b.WriteString("      parameters:\n")
		b.Write(params.Bytes())
	}
	if len(body) > 0 {
		b.WriteString("      requestBody:\n        required: true\n        content:\n          application/json:\n            schema:\n")
		renderRule(b, "              ", wire.Rule{Fields: body}, fieldDoc{fields: docs}, false, false)
	}
}

func writeOpenAPIResponses(b *bytes.Buffer, responses []HTTPResponse) {
	var groups [][]HTTPResponse
	for _, c := range responses {
		if len(groups) > 0 && groups[len(groups)-1][0].Status == c.Status {
			groups[len(groups)-1] = append(groups[len(groups)-1], c)
		} else {
			groups = append(groups, []HTTPResponse{c})
		}
	}
	for _, g := range groups {
		if len(g) == 1 {
			g[0].writeOpenAPI(b)
			continue
		}
		writeOpenAPIUnion(b, g)
	}
}

func writeOpenAPIUnion(b *bytes.Buffer, g []HTTPResponse) {
	c0 := g[0]
	desc := http.StatusText(c0.Status)
	if desc == "" {
		desc = fmt.Sprintf("HTTP %d", c0.Status)
	}
	fmt.Fprintf(b, "        \"%d\":\n          description: %q\n", c0.Status, desc)
	problem := !c0.native() && c0.Status >= 400
	var jsonBranches []HTTPResponse
	binaryMedia := map[string]bool{}
	boundaries := map[string]bool{}
	var hasSSE, hasWS, hasRedirect, hasPassthrough, hasEmpty bool
	for _, c := range g {
		switch c.Kind {
		case "binary":
			boundaries["binary"] = true
			media := c.Media
			if media == "" {
				media = "application/octet-stream"
			}
			binaryMedia[media] = true
		case "redirect":
			boundaries["redirect"] = true
			hasRedirect = true
		case "passthrough":
			boundaries["passthrough"] = true
			hasPassthrough = true
		case "sse":
			hasSSE = true
		case "websocket":
			hasWS = true
		case "empty":
			hasEmpty = true
		case "native":
			if c.Fields != nil {
				jsonBranches = append(jsonBranches, c)
			} else {
				hasEmpty = true
			}
		default:
			jsonBranches = append(jsonBranches, c)
		}
	}
	headers := c0.Headers
	if hasRedirect {
		headers = maps.Clone(c0.Headers)
		if headers == nil {
			headers = map[string]string{}
		}
		if _, ok := headers["Location"]; !ok {
			headers["Location"] = ""
		}
	}
	writeOpenAPIHeaders(b, headers, problem)
	if hasWS {
		b.WriteString("          x-appkit-upgrade: websocket\n          x-appkit-coverage: handshake-only\n")
	}
	if hasSSE {
		b.WriteString("          x-appkit-coverage: stream-headers-only\n")
	}
	sortedBoundaries := slices.Sorted(maps.Keys(boundaries))
	if len(sortedBoundaries) == 1 {
		fmt.Fprintf(b, "          x-appkit-boundary: %s\n", sortedBoundaries[0])
	} else if len(sortedBoundaries) > 1 {
		fmt.Fprintf(b, "          x-appkit-boundaries: [%s]\n", strings.Join(sortedBoundaries, ", "))
	}
	if hasPassthrough {
		b.WriteString("          x-appkit-schema: passthrough\n")
	}
	if hasEmpty {
		b.WriteString("          x-appkit-declared-empty: true\n")
	}
	if !problem && len(jsonBranches) == 0 && len(binaryMedia) == 0 && !hasSSE {
		return
	}
	b.WriteString("          content:\n")
	if problem {
		b.WriteString("            application/problem+json: {schema: {type: object}}\n")
	}
	if len(jsonBranches) == 1 {
		b.WriteString("            application/json:\n              schema:\n")
		jsonBranches[0].writeJSONSchema(b, "                ")
	} else if len(jsonBranches) > 1 {
		b.WriteString("            application/json:\n              schema:\n                oneOf:\n")
		for _, c := range jsonBranches {
			b.WriteString("                  -\n")
			c.writeJSONSchema(b, "                    ")
		}
	}
	for _, media := range slices.Sorted(maps.Keys(binaryMedia)) {
		fmt.Fprintf(b, "            %q:\n              schema: {type: string, format: binary}\n", media)
	}
	if hasSSE {
		b.WriteString("            text/event-stream:\n              schema: {type: string}\n")
	}
}

func writeOpenAPIHeaders(b *bytes.Buffer, headers map[string]string, problem bool) {
	if len(headers) == 0 {
		return
	}
	b.WriteString("          headers:\n")
	for _, key := range slices.Sorted(maps.Keys(headers)) {
		fmt.Fprintf(b, "            %q:\n", key)
		indent := "              "
		if problem {
			b.WriteString("              required: false\n              schema: {type: string}\n              x-appkit-declared-response:\n")
			indent += "  "
		}
		fmt.Fprintf(b, "%[1]srequired: true\n%[1]sschema:\n%[1]s  type: string\n", indent)
		if value := headers[key]; value != "" {
			fmt.Fprintf(b, "%s  const: %q\n", indent, value)
		} else {
			b.WriteString(indent + "  minLength: 1\n")
		}
	}
}

func (c HTTPResponse) writeJSONSchema(b *bytes.Buffer, indent string) {
	if c.Kind == "invocation" {
		fmt.Fprintf(b, "%[1]stype: object\n%[1]sadditionalProperties: false\n%[1]srequired: [data]\n%[1]sproperties: {data: {$ref: %q}}\n", indent, "#/components/schemas/"+c.Type)
		return
	}
	rule := wire.Rule{Fields: c.Fields}
	doc := fieldDoc{fields: c.docs}
	if c.Kind == "data" && !c.Array {
		rule = wire.Rule{Fields: map[string]wire.Rule{"data": rule}}
		doc = fieldDoc{fields: fieldDocs{"data": doc}}
	}
	if c.Array {
		if c.Kind == "data" {
			fmt.Fprintf(b, "%[1]stype: object\n%[1]sadditionalProperties: false\n%[1]srequired: [data]\n%[1]sproperties:\n%[1]s  data:\n%[1]s    type: array\n%[1]s    items:\n", indent)
			renderRule(b, indent+"      ", rule, doc, c.Open, true)
			return
		}
		fmt.Fprintf(b, "%[1]stype: array\n%[1]sitems:\n", indent)
		indent += "  "
	}
	renderRule(b, indent, rule, doc, c.Open, true)
}

func (c HTTPResponse) writeOpenAPI(b *bytes.Buffer) {
	desc := http.StatusText(c.Status)
	if desc == "" {
		desc = fmt.Sprintf("HTTP %d", c.Status)
	}
	fmt.Fprintf(b, "        \"%d\":\n          description: %q\n", c.Status, desc)
	// An explicit status overrides OpenAPI's default. Generated handlers can
	// still reject a request before selecting any business response. Headers
	// then need not be present and may differ (for example Retry-After).
	problem := !c.native() && c.Status >= 400
	headers := c.Headers
	if c.Kind == "redirect" {
		headers = maps.Clone(c.Headers)
		if headers == nil {
			headers = map[string]string{}
		}
		if _, ok := headers["Location"]; !ok {
			headers["Location"] = ""
		}
	}
	writeOpenAPIHeaders(b, headers, problem)
	if c.Type != "" && (c.Kind == "sse" || c.Kind == "websocket") {
		fmt.Fprintf(b, "          x-appkit-message-type: %q\n          x-appkit-message-schema:\n", c.Type)
		c.writeJSONSchema(b, "            ")
	}
	switch c.Kind {
	case "websocket":
		b.WriteString("          x-appkit-upgrade: websocket\n          x-appkit-coverage: handshake-only\n")
		return
	case "sse":
		b.WriteString("          x-appkit-coverage: stream-headers-only\n          content:\n            text/event-stream:\n              schema: {type: string}\n")
		return
	case "redirect":
		b.WriteString("          x-appkit-boundary: redirect\n")
		return
	case "passthrough":
		b.WriteString("          x-appkit-boundary: passthrough\n          x-appkit-schema: passthrough\n")
		return
	case "binary":
		media := c.Media
		if media == "" {
			media = "application/octet-stream"
		}
		fmt.Fprintf(b, "          x-appkit-boundary: binary\n          content:\n            %q:\n              schema: {type: string, format: binary}\n", media)
		return
	case "empty":
		if !problem {
			return
		}
		b.WriteString("          x-appkit-declared-empty: true\n")
	case "native":
		if c.Fields == nil {
			return
		}
	}
	b.WriteString("          content:\n")
	if problem {
		b.WriteString("            application/problem+json: {schema: {type: object}}\n")
		if c.Kind == "empty" {
			return
		}
	}
	b.WriteString("            application/json:\n              schema:\n")
	c.writeJSONSchema(b, "                ")
}

func middlewareList(names []string) string {
	values := make([]string, len(names))
	for i, name := range names {
		values[i] = strconv.Quote(name)
	}
	return "[" + strings.Join(values, ", ") + "]"
}
