package gen

import (
	"bytes"
	"strings"
	"testing"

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
	checkStreamDocs(t, doc, "/events", "get", "/socket")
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
@server(adapter:"internal/site" group:jobs middleware:Trace when:Online)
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
