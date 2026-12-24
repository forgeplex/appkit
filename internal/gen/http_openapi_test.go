package gen

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
	"github.com/forgeplex/appkit/internal/manifest"
	yaml "go.yaml.in/yaml/v3"
)

type specMap = map[string]any

func section(t *testing.T, root specMap, path ...string) specMap {
	t.Helper()
	for _, name := range path {
		next, ok := root[name].(specMap)
		if !ok {
			t.Fatalf("missing mapping %q at %v", name, path)
		}
		root = next
	}
	return root
}
func specification(t *testing.T, d HTTPDocument) specMap {
	t.Helper()
	b, err := d.Render()
	if err != nil {
		t.Fatal(err)
	}
	again, err := d.Render()
	if err != nil || !bytes.Equal(b, again) {
		t.Fatal("unstable OpenAPI", err)
	}
	var spec specMap
	if err := yaml.Unmarshal(b, &spec); err != nil || spec["openapi"] != "3.1.0" {
		t.Fatal("invalid spec", err)
	}
	return spec
}

func TestHTTPDocumentResponses(t *testing.T) {
	set, err := ParseHTTP("http/site.appkit", []byte(responseExample))
	if err != nil {
		t.Fatal(err)
	}
	doc := specification(t, HTTPDocument{Name: "jobs", Adapters: []HTTPSet{set}})
	section(t, doc, "paths", "/item", "get", "responses", "200", "content", "application/json", "schema", "properties", "data", "properties", "id")
	statuses := section(t, doc, "paths", "/jobs", "post", "responses")
	if section(t, statuses, "200", "headers", "Cache-Control", "schema")["const"] != "no-store" || section(t, statuses, "200", "headers")["Location"] != nil || section(t, statuses, "202", "headers", "Location")["required"] != true || section(t, statuses, "202", "headers", "Location", "schema")["minLength"] != 1 || section(t, statuses, "204")["content"] != nil {
		t.Fatal(statuses)
	}
	for status, field := range map[string]string{"200": "id", "202": "id", "409": "reason"} {
		section(t, statuses, status, "content", "application/json", "schema", "properties", field)
	}
	raw := section(t, doc, "paths", "/sink", "post")
	if raw["x-appkit-native"] != true || raw["x-appkit-access"] != "authenticated" || section(t, raw, "responses", "200", "content", "application/json", "schema")["additionalProperties"] != true {
		t.Fatal(raw)
	}
	history := section(t, doc, "paths", "/history", "get", "responses", "200", "content", "application/json", "schema")
	if history["type"] != "array" || section(t, history, "items")["additionalProperties"] != true || section(t, history, "items", "properties", "id")["type"] != "string" {
		t.Fatal(history)
	}
	checkStreamDocs(t, doc, "/events", "get", "/socket")
	socket := section(t, doc, "paths", "/socket", "get")
	if socket["parameters"] != nil || section(t, socket, "responses", "101")["headers"] != nil {
		t.Fatal("native WebSocket acquired a V2 subprotocol", socket)
	}
}

func checkStreamDocs(t *testing.T, doc specMap, feed, verb, chat string) {
	t.Helper()
	stream := section(t, doc, "paths", feed, verb, "responses", "200")
	section(t, stream, "content", "text/event-stream")
	ws := section(t, doc, "paths", chat, "get", "responses", "101")
	if stream["x-appkit-coverage"] != "stream-headers-only" || ws["x-appkit-coverage"] != "handshake-only" || ws["x-appkit-upgrade"] != "websocket" || ws["content"] != nil || section(t, doc, "paths", chat)["post"] != nil {
		t.Fatal("invalid streaming operation", stream, ws)
	}
}
func TestHTTPDocumentFieldDocs(t *testing.T) {
	const src = `syntax="v2"
type Input struct {
    ID string // Primary identity
    // Filter by category
    Category *string
}
type Result struct {
    // Fine-grained details
    Info struct {
        // Human-readable name
        Name string
    }
    ID string // Job reference
}
@server(adapter:"internal/site" group:jobs when:Online)
@middleware(Trace)
service Jobs {
 @doc "Read a job\nUses the active account."
 @middleware(Check)
 @permission("jobs:read")
 @handler Read get /jobs/{id} (Input) returns (Result)
 @scheme("signed","notify") @handler Raw post "/hooks/{rest...}"
 @public @handler File any "/assets/"
 @authenticated @handler Download get /download
}
`
	first, err := FormatDSL("http/jobs.appkit", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	second, err := FormatDSL("http/jobs.appkit", first)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal(err, string(first), string(second))
	}
	set, err := ParseHTTP("http/jobs.appkit", first)
	if err != nil {
		t.Fatal(err)
	}
	data, err := RenderTarget("web", set, nil, nil, "openapi")
	if err != nil {
		t.Fatal(err)
	}
	var doc specMap
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	op := section(t, doc, "paths", "/jobs/{id}", "get")
	if op["summary"] != "Read a job" || op["description"] != "Uses the active account." || op["x-appkit-permission"] != "jobs:read" || op["x-appkit-when"] != "Online" || len(op["x-appkit-middleware"].([]any)) != 2 {
		t.Fatal(op)
	}
	props := section(t, op, "responses", "200", "content", "application/json", "schema", "properties", "data", "properties")
	if section(t, props, "id")["description"] != "Job reference" || section(t, props, "info")["description"] != "Fine-grained details" || section(t, props, "info", "properties", "name")["description"] != "Human-readable name" {
		t.Fatal(props)
	}
	for _, v := range op["parameters"].([]any) {
		p := v.(specMap)
		key := p["name"].(string)
		if section(t, p, "schema")["description"] != map[string]string{"id": "Primary identity", "category": "Filter by category"}[key] || p["required"] != (key == "id") {
			t.Fatal(p)
		}
	}
	section(t, doc, "x-appkit-serve-mux", "/assets/")
	hook := section(t, doc, "x-appkit-serve-mux", "POST /hooks/{rest...}")
	if hook["x-appkit-scheme"] != "signed" || hook["x-appkit-policy"] != "notify" {
		t.Fatal(hook)
	}
	unspecified := section(t, doc, "paths", "/download", "get", "responses")
	if len(unspecified) != 1 || section(t, unspecified, "default")["x-appkit-schema"] != "unspecified" {
		t.Fatal("invented protocol", unspecified)
	}
	if _, err := RenderTarget("web", set, nil, nil, "go"); err == nil {
		t.Fatal("partial SDK")
	}
}

func TestHTTPDocumentCrossPackage(t *testing.T) {
	p := &manifest.Project{Domain: "shop", Kind: "domain", Module: "example.org/shop", Postgres: true, Tenant: true}
	d, err := ParseDomain(p, map[string][]byte{
		"contract/shop.appkit": []byte(`syntax="v2" domain shop
import common "example.org/shop/contract/common"
permission submit "Submit"
type Order struct {
    // Requested price
    Price common.Price
}
type Receipt struct {
    // Payment receipt
    Ref string
}
type Service interface{
    @command @permission(submit) Submit(Order) (Receipt,error)
}`),
		"contract/common/price.appkit": []byte(`syntax="v2" package common
type Price struct {
    // Amount in minor units
    Amount string
}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	set, err := ParseHTTP("http/orders.appkit", []byte(`syntax="v2"
@server(auth:session)
service checkout { @handler shop.Submit post /submit }`))
	if err != nil {
		t.Fatal(err)
	}
	doc := specification(t, HTTPDocument{Name: "checkout", Bindings: set, Ceiling: []string{"shop:submit"}, Operations: map[string]Operation{"shop.Submit": d.Operations[0]}})
	op := section(t, doc, "paths", "/submit", "post")
	price := section(t, op, "requestBody", "content", "application/json", "schema", "properties", "price")
	if price["description"] != "Requested price" || section(t, price, "properties", "amount")["description"] != "Amount in minor units" {
		t.Fatal(price)
	}
	if op["x-appkit-permission"] != "shop:submit" || op["security"] == nil || !strings.Contains(string(mustEncodeSpec(t, op)), "Payment receipt") {
		t.Fatal(op)
	}
}

func mustEncodeSpec(t *testing.T, s specMap) []byte {
	t.Helper()
	b, err := yaml.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHTTPDocumentRejectsAmbiguousOrUnresolved(t *testing.T) {
	for _, routes := range [][]HTTPRoute{
		{}, {{Expose: "stock.Updates"}},
		{{Method: "GET", Path: "/a"}, {Method: "GET", Path: "/a"}},
		{{Method: "GET", Path: "/a/{id}"}, {Method: "POST", Path: "/a/{key}"}},
	} {
		if _, err := (HTTPDocument{Name: "test", Adapters: []HTTPSet{{Routes: routes}}}).Render(); err == nil {
			t.Fatal("expected error for", routes)
		}
	}
}

func TestHTTPDocumentProtocol(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "chat", Module: "example.org/domain-chat", Postgres: true, Embedded: true}
	const src = `syntax="v2"
domain chat
type Receipt struct {
    // Server reference
    ID string
}
service chat {
    @protocol Messages unless "Headless" {
        @doc "Stream messages"
        @internal post "/v2/watch" returns (sse)
    }
    @protocol Session {
        @internal get "/v2/session" returns (websocket)
    }
    @protocol Receipt {
        @public get "/v2/receipt" returns (native Receipt)
        @internal post "/v2/receipts" returns { 201 (native []Receipt) }
    }
}`
	normalized, err := FormatDSL("contract/chat.appkit", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDomain(p, map[string][]byte{"contract/chat.appkit": normalized})
	if err != nil {
		t.Fatal(err)
	}
	doc := specification(t, HTTPDocument{Name: "chat", Domain: true, Protocols: d.Protocols})
	checkStreamDocs(t, doc, "/v2/watch", "post", "/v2/session")
	watch := section(t, doc, "paths", "/v2/watch", "post")
	if watch["summary"] != "Stream messages" || watch["x-appkit-unless"] != "Headless" || watch["x-appkit-access"] != "internal" {
		t.Fatal(watch)
	}
	batch := section(t, doc, "paths", "/v2/receipts", "post", "responses", "201", "content", "application/json", "schema")
	if batch["type"] != "array" || section(t, batch, "items")["additionalProperties"] != false || section(t, batch, "items", "properties", "id")["description"] != "Server reference" {
		t.Fatal(batch)
	}
	ref := section(t, doc, "paths", "/v2/receipt", "get", "responses", "200", "content", "application/json", "schema", "properties", "id")
	if ref["description"] != "Server reference" {
		t.Fatal(ref)
	}
}

func TestHTTPDocumentInvocation(t *testing.T) {
	pkg, err := RenderPublishedPackage("contract/chatv2/contract.yaml", []byte(`version: 2
package: chatv2
system: chat
types:
  - {name: PreviewRequest, fields: [{name: text, type: string}]}
  - {name: PreviewResponse, fields: [{name: size, type: int}]}
  - {name: HiddenRequest, fields: [{name: secret, type: string}]}
  - {name: HiddenResponse, fields: [{name: size, type: int}]}
methods:
  - {name: Preview, kind: unary, path: /v2/preview, internalRPC: service, invokeMiB: 2, doc: Preview}
  - {name: Hidden, kind: unary, path: /v2/hidden, internalRPC: service, invokeMiB: 2, doc: Internal}
`), "chatv2")
	if err != nil {
		t.Fatal(err)
	}
	d := HTTPDocument{Name: "chat", Domain: true, Local: []Operation{{Name: "InvokePreview", Action: "invoke", InvokeMiB: 2, Permission: "chat:invoke", Method: "POST", Path: "/preview", Success: 200}}}
	if _, err := d.Render(); err == nil {
		t.Fatal("undefined invocation refs")
	}
	d.Invocations = *pkg
	doc := specification(t, d)
	schemas := section(t, doc, "components", "schemas")
	if len(schemas) != 2 || section(t, schemas, "PreviewResponseV2", "properties", "size")["type"] != "integer" || schemas["HiddenRequestV2"] != nil {
		t.Fatal(schemas)
	}
	if section(t, doc, "paths", "/preview", "post", "requestBody", "content", "application/json", "schema")["$ref"] != "#/components/schemas/PreviewRequestV2" {
		t.Fatal(doc)
	}
}

func TestHTTPResponseDocumentation(t *testing.T) {
	src := string(mustRead(t, "../../docs/HTTP_RESPONSES.md"))
	_, rest, _ := strings.Cut(src, "```text\n")
	dsl, rest, _ := strings.Cut(rest, "\n```")
	set, err := ParseHTTP("http/jobs.appkit", []byte(dsl))
	if err != nil {
		t.Fatal(err)
	}
	set.Package, set.Constructor = "web", &HandlerConstructor{}
	generated, err := RenderAdapterGo(set)
	if err != nil || !bytes.Contains(generated, []byte("type JobsStartResponse struct")) {
		t.Fatal("invalid example", err)
	}
	spec := specification(t, HTTPDocument{Name: "web", Adapters: []HTTPSet{set}})
	checkStreamDocs(t, spec, "/v1/events", "get", "/v1/chat")
	_, rest, _ = strings.Cut(rest, "```text\n")
	protocol, _, _ := strings.Cut(rest, "\n```")
	domain := `syntax="v2" domain docs service docs { ` + protocol + " }"
	p := &manifest.Project{Domain: "docs", Kind: "domain", Module: "example.org/domain-docs", Postgres: true, Embedded: true}
	if _, err := ParseDomain(p, map[string][]byte{"contract/docs.appkit": []byte(domain)}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPDocumentExplicitRejectionStatus(t *testing.T) {
	set, err := ParseHTTP("http/site.appkit", []byte(`syntax="v2"
type Request struct { ID string }
type Failure struct { Reason string }
@server(adapter:"internal/web") service Tasks {
 @public @handler Submit post /tasks (Request) returns {
   204 (empty)
   422 (json Failure) headers ("X-Reason": "declared")
   500 (empty)
 }
 @public @handler Raw get /raw returns { 422 (native Failure) headers ("X-Reason": "declared") }
}`))
	if err != nil {
		t.Fatal(err)
	}
	doc := specification(t, HTTPDocument{Name: "site", Adapters: []HTTPSet{set}})
	cases := section(t, doc, "paths", "/tasks", "post", "responses")
	invalid := section(t, cases, "422")
	section(t, invalid, "content", "application/json", "schema", "properties", "reason")
	header := section(t, invalid, "headers", "X-Reason")
	if header["required"] != false || section(t, header, "x-appkit-declared-response", "schema")["const"] != "declared" {
		t.Fatal("declaration leaked into framework rejection", header)
	}
	section(t, cases, "500", "content", "application/problem+json")
	if section(t, cases, "500")["x-appkit-declared-empty"] != true || section(t, cases, "500", "content")["application/json"] != nil {
		t.Fatal("lost empty response", cases)
	}
	route := set.Routes[0]
	req := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	_, err = httpserver.JSONFields(req, route.Bind, set.Types[route.Input])
	if err == nil {
		t.Fatal("missing required input accepted")
	}
	w := httptest.NewRecorder()
	httpserver.WriteError(nil, w, err)
	if w.Code != 422 || section(t, invalid, "content")[w.Header().Get("Content-Type")] == nil {
		t.Fatal("undocumented binding error", w.Code, w.Header())
	}
	if httpserver.CheckResponse(w.Result(), route.Access.Responses[1].ResponseContract) == nil {
		t.Fatal("replay accepted rejection in place of a declared business response")
	}
	native := section(t, doc, "paths", "/raw", "get", "responses", "422")
	if section(t, native, "headers", "X-Reason")["required"] != true || section(t, native, "content")["application/problem+json"] != nil {
		t.Fatal("native response changed", native)
	}
}

func TestHTTPDocumentPagedRowFields(t *testing.T) {
	p := &manifest.Project{Domain: "store", Kind: "domain", Module: "example.org/store", Postgres: true, Tenant: true}
	d, err := ParseDomain(p, map[string][]byte{"contract/store.appkit": []byte(`syntax="v2" domain store
permission view "Read"
type Filter struct { Term string }
type Item struct {
    // Inventory number
    ID string
    // Quantity per customer
    Limit string
}
type Service interface {
 @query(list) @permission(view) Browse(Filter) (Item,error)
 @query(report) @permission(view) Report(Filter) (Item,error)
}`)})
	if err != nil {
		t.Fatal(err)
	}
	set, err := ParseHTTP("http/store.appkit", []byte(`syntax="v2"
@server(auth:session) service Store {
 @handler store.Browse get /items
 @handler store.Report get /report
}`))
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]Operation{}
	for _, o := range d.Operations {
		ops["store."+o.Name] = o
	}
	doc := specification(t, HTTPDocument{Name: "store", Bindings: set, Ceiling: []string{"store:view"}, Operations: ops})
	for _, path := range []string{"/items", "/report"} {
		reply := section(t, doc, "paths", path, "get", "responses", "200")
		props := section(t, reply, "content", "application/json", "schema", "properties")
		row := section(t, props, "data", "items", "properties")
		if section(t, row, "id")["description"] != "Inventory number" || section(t, row, "limit")["description"] != "Quantity per customer" || section(t, props, "pagination", "properties", "limit")["description"] != nil {
			t.Fatal("misplaced row documentation", props)
		}
		if section(t, reply, "headers", "Cache-Control", "schema")["const"] != "no-store" {
			t.Fatal("missing cache policy", reply)
		}
	}
	if len(operationResponse(Operation{Action: "read", Success: 200}).Headers) != 0 {
		t.Fatal("ordinary local read changed caching")
	}
}

func TestV2CollectionSchemaDirections(t *testing.T) {
	const source = `version: 2
package: chatv2
system: chat
types:
  - {name: PreviewRequest, fields: [{name: job, type: Job}]}
  - {name: PreviewResponse, alias: Job}
  - {name: Job, fields: [{name: details, type: Details}]}
  - name: Details
    fields:
      - {name: ids, type: "[]string"}
      - {name: meta, type: "map[string]string"}
      - {name: tags, type: "[]string", omit: empty}
      - {name: extra, type: "map[string]number", omit: zero}
methods:
  - {name: Preview, kind: unary, path: /v2/preview, internalRPC: service, invokeMiB: 2, doc: Preview}
  - {name: Clear, kind: unary, path: /v2/clear, doc: Clear}
`
	files, err := RenderContractSource("contract.yaml", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	var rpc specMap
	if err = yaml.Unmarshal(files["openapi_v2.yaml"], &rpc); err != nil {
		t.Fatal(err)
	}
	clear := section(t, rpc, "paths", "/v2/clear", "post", "responses", "200", "content", "application/json", "schema")
	if clear["type"] != "object" || clear["additionalProperties"] != false || !bytes.Contains(files["server_v2.gen.go"], []byte("writeJSONV2(w, struct{}{})")) {
		t.Fatal("missing empty JSON reply", clear)
	}
	pkg, err := RenderPublishedPackage("contract/chatv2/contract.yaml", []byte(source), "chatv2")
	if err != nil {
		t.Fatal(err)
	}
	domain := specification(t, HTTPDocument{Name: "site", Invocations: *pkg, Domain: true, Local: []Operation{{Name: "InvokePreview", Action: "invoke", InvokeMiB: 2, Permission: "chat:invoke", Method: "POST", Path: "/preview", Success: 200}}})
	for _, doc := range []specMap{rpc, domain} {
		schemas := section(t, doc, "components", "schemas")
		deref := func(s specMap) specMap {
			return section(t, schemas, strings.TrimPrefix(s["$ref"].(string), "#/components/schemas/"))
		}
		input := deref(section(t, schemas, "PreviewRequestV2", "properties", "job"))
		output := deref(section(t, schemas, "PreviewResponseV2"))
		req := section(t, deref(section(t, input, "properties", "details")), "properties")
		res := section(t, deref(section(t, output, "properties", "details")), "properties")
		for field, kind := range map[string]string{"ids": "array", "meta": "object"} {
			if section(t, req, field)["type"] != kind || !reflect.DeepEqual(section(t, res, field)["type"], []any{kind, "null"}) {
				t.Fatal("wrong collection type", req, res)
			}
		}
		if section(t, res, "ids", "items")["type"] != "string" || section(t, res, "meta", "additionalProperties")["type"] != "string" || section(t, res, "tags")["type"] != "array" || section(t, res, "extra")["type"] != "object" || section(t, res, "extra", "additionalProperties")["type"] != "number" {
			t.Fatal("lost collection constraints", res)
		}
	}
	type details struct {
		IDs  []string          `json:"ids"`
		Meta map[string]string `json:"meta"`
	}
	type job struct {
		Details details `json:"details"`
	}
	type input struct {
		Job job `json:"job"`
	}
	request := func(raw string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/preview", strings.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	if wire.ReadInvocation(request(`{"job":{"details":{"ids":null}}}`), new(input), 2) == nil {
		t.Fatal("RPC accepted null")
	}
	w := httptest.NewRecorder()
	h := httpserver.Invocation(nil, 2, func(context.Context) error { return nil }, func(context.Context, input) (job, error) { return job{}, nil })
	h.ServeHTTP(w, request("{}"))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ids":null`) || !strings.Contains(w.Body.String(), `"meta":null`) {
		t.Fatal(w.Code, w.Body)
	}
}

func TestSharedInvocationRequestKeepsClosedLeaf(t *testing.T) {
	src := []byte(`version: 2
package: chatv2
system: chat
types:
  - {name: PreviewRequest, fields: [{name: item, type: Item}]}
  - {name: PreviewResponse, fields: [{name: result, type: string}]}
  - {name: Item, fields: [{name: name, type: string}]}
methods:
  - {name: Copy, kind: unary, path: /v2/copy, doc: Copy, request: [{name: item, type: Item}]}
  - {name: Preview, kind: unary, path: /v2/preview, internalRPC: service, invokeMiB: 2, doc: Preview}
`)
	pkg, err := RenderPublishedPackage("contract/chatv2/contract.yaml", src, "chatv2")
	if err != nil {
		t.Fatal(err)
	}
	domain := specification(t, HTTPDocument{Name: "chat", Domain: true, Invocations: *pkg, Local: []Operation{{Name: "InvokePreview", Action: "invoke", InvokeMiB: 2, Permission: "chat:invoke", Method: "POST", Path: "/preview", Success: 200}}})
	files, err := RenderContractSource("contract/chatv2/contract.yaml", src)
	if err != nil {
		t.Fatal(err)
	}
	var rpc specMap
	if err := yaml.Unmarshal(files["openapi_v2.yaml"], &rpc); err != nil {
		t.Fatal(err)
	}
	if section(t, rpc, "components", "schemas", "CopyRequestV2")["additionalProperties"] != false {
		t.Fatal("ordinary unary accepts unknown fields")
	}
	for _, doc := range []specMap{rpc, domain} {
		schemas := section(t, doc, "components", "schemas")
		request := section(t, schemas, "PreviewRequestV2")
		ref := section(t, request, "properties", "item")["$ref"].(string)
		leaf := section(t, schemas, strings.TrimPrefix(ref, "#/components/schemas/"))
		if request["additionalProperties"] != false || leaf["additionalProperties"] != false {
			t.Fatalf("open request: %v / %v", request, leaf)
		}
	}
}
