package gen

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
	yaml "go.yaml.in/yaml/v3"
)

func TestInterfaceImports(t *testing.T) {
	p := &manifest.Project{Domain: "shop", Kind: "domain", Module: "example.org/shop", Postgres: true, Tenant: true}
	const src = `syntax = "v2"
domain shop
import ( money "example.org/shop/contract/common" "time" )
permission submit "Submit"
type (
    Request struct { Price money.Price At time.Time }
    Receipt struct { Reference string }
)
type Service interface {
 @command @permission(submit)
 Submit(Request) (Receipt, error)
}`
	const common = `syntax = "v2" package common type Price struct { Amount string ` + "`validate:\"decimal,precision=12,scale=2\"`" + ` }`
	parse := func(root, shared string) (DomainContract, error) {
		return ParseDomain(p, map[string][]byte{"contract/shop.appkit": []byte(root), "contract/common/price.appkit": []byte(shared)})
	}
	formatted, err := FormatDSL("shop.appkit", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	twice, err := FormatDSL("shop.appkit", formatted)
	if err != nil || !bytes.Equal(formatted, twice) {
		t.Fatal(string(twice), err)
	}
	d, err := parse(string(formatted), common)
	if err != nil {
		t.Fatal(err)
	}
	o := d.Operations[0]
	if o.Rules["price"].Fields["amount"].Scale != 2 || o.Rules["at"].Format != "utc" {
		t.Fatal(o.Rules)
	}
	for _, pkg := range []string{"main", "internal", "vendor", "_hidden", "api", "catalog", "testdata"} {
		if _, err := FormatDSL("contract/shop.appkit", []byte(strings.Replace(src, "/common", "/"+pkg, 1))); err == nil || !strings.Contains(err.Error(), "invalid contract import") {
			t.Fatal("accepted", pkg)
		}
	}
	for _, bad := range []string{"money.Unknown", "missing.Price", "Request", "*Request"} {
		if _, err := parse(strings.Replace(src, "money.Price", bad, 1), common); err == nil {
			t.Error("accepted", bad)
		}
	}
	for _, bad := range []string{common + " permission x \"x\"", common + " type Price struct{}", common + " type Loop struct { Next Loop }", strings.Replace(common, "type Price", `import "example.org/shop/contract/common" type Wrap struct { V common.Price } type Price`, 1)} {
		if _, err := parse(src, bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}
func TestServiceGroupsAndExports(t *testing.T) {
	const src = `syntax = "v2"
@server (auth: session group: payments prefix: /api-v1)
@middleware(Traffic)
service portal {
 @doc "Submit a payment"
 @middleware(Verify)
 @handler shop.Submit
 patch /payments { ID = principal.tenant_id ... }
}
@server (auth: session)
service portal {
 @handler shop.Browse
 get /items
}`
	for _, mut := range []string{
		strings.Replace(src, "prefix: /api-v1", "prefix: /api-v1 middleware: Quota", 1),
		strings.Replace(src, "@middleware(Verify)", "@middleware(Traffic)", 1),
		strings.Replace(src, "@middleware(Traffic)", "@middleware(Traffic, Traffic)", 1),
		strings.Replace(src, "@middleware(Traffic)", "@middleware()", 1),
		strings.Replace(src, "@middleware(Traffic)", "@middleware(Traffic) @middleware(Verify)", 1),
	} {
		if _, err := ParseHTTP("http/portal.appkit", []byte(mut)); err == nil {
			t.Fatalf("accepted invalid middleware %s", mut)
		}
	}
	data, err := FormatDSL("http/portal.appkit", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	set, err := ParseHTTP("portal", data)
	if err != nil {
		t.Fatal(err)
	}
	p := &manifest.Project{Domain: "shop", Kind: "domain", Module: "example.org/shop", Postgres: true, Tenant: true}
	d, err := ParseDomain(p, map[string][]byte{"contract/shop.appkit": []byte(`syntax="v2" domain shop
 permission submit "Submit"
 permission view "View"
 type Request struct { ID string Amount string }
 type Filter struct { Term string ID *string }
 type Search struct { Term string }
 type Receipt struct { Reference string }
 type Service interface {
 @command(patch) @permission(submit) Submit(Request) (Receipt,error)
 @query(list) @permission(view) Browse(Filter) (Receipt,error)
 @query @permission(view) Lookup(Search) (Receipt,error)
 }`)})
	if err != nil {
		t.Fatal(err)
	}
	ops := map[string]Operation{}
	for _, o := range d.Operations {
		ops["shop."+o.Name] = o
	}
	ceiling := []string{"shop:submit", "shop:view"}
	r, err := set.Routes[0].Resolve(ops, ceiling)
	if err != nil || r.Path != "/api-v1/payments" || r.Bind["amount"] != "body.amount" || r.Bind["id"] != "principal.tenant_id" || !slices.Equal(r.Middleware, []string{"Traffic", "Verify"}) || len(set.Routes[1].Middleware) != 0 {
		t.Fatal(r, err)
	}
	spec, err := RenderTarget("portal", set, ceiling, ops, "openapi")
	var parsed map[string]any
	if err != nil {
		t.Fatal(err)
	}
	if err = yaml.Unmarshal(spec, &parsed); err != nil {
		t.Fatal(string(spec), err)
	}
	for _, s := range []string{"Submit a payment", "payments", "pagination", "next_cursor"} {
		if !bytes.Contains(spec, []byte(s)) {
			t.Error(s)
		}
	}
	onlyPage := set
	onlyPage.Routes = slices.Clone(set.Routes[1:])
	onlyPage.Routes[0].Path = "/items/{id}"
	if _, err := RenderTarget("page", onlyPage, ceiling, ops, "go"); err != nil {
		t.Fatal(err)
	}
	pageSpec, e := RenderTarget("page", onlyPage, ceiling, ops, "openapi")
	if e != nil || bytes.Contains(pageSpec, []byte("  schemas:\n")) {
		t.Fatal(string(pageSpec), e)
	}
	sdk, err := RenderTarget("portal", set, ceiling, ops, "go")
	if err != nil || !bytes.Contains(sdk, []byte("Pagination")) || bytes.Contains(sdk, []byte("tenant_id")) {
		t.Fatal(string(sdk), err)
	}
	for _, bad := range []string{strings.Replace(src, "Verify", "Traffic", 1), strings.Replace(src, "auth: session", "auth: other", 1), strings.Replace(src, "...", "Amount = header.amount", 1)} {
		if _, err := ParseHTTP("portal", []byte(bad)); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestV1BaselineOnly(t *testing.T) {
	for path, old := range map[string]string{
		"contract/shop.appkit": `syntax="v1" domain shop permission read "Read"
 type Key {id uuid} type Service {title string}
 @permission(read) query Get(Key) returns (Service) on "items" read`,
		"http/ops.appkit": `syntax="v1" @server(auth:"ops-session") service user { @handler shop.Get get "/v1/x-080" { id = principal.user_id } }`,
	} {
		if _, err := FormatDSL(path, []byte(old)); err == nil {
			t.Fatal("accepted old source")
		}
		if strings.HasPrefix(path, "http/") {
			if _, err := ParseHTTP(path, []byte(old)); err == nil {
				t.Fatal("v1 HTTP accepted by generator")
			}
			h, err := HistoricalBaseline.ParseHTTP(path, []byte(old))
			if err != nil || h.Auth != "ops-session" || len(h.Routes) != 1 || h.Routes[0].Path != "/v1/x-080" || h.Routes[0].Infer || h.Routes[0].Bind["id"] != "principal.user_id" {
				t.Fatal(h, err)
			}
		} else {
			p := &manifest.Project{Domain: "shop", Kind: "domain"}
			files := map[string][]byte{path: []byte(old)}
			if _, err := ParseDomain(p, files); err == nil {
				t.Fatal("v1 domain accepted by generator")
			}
			d, err := HistoricalBaseline.ParseDomainImports(p, files, nil)
			if err != nil || len(d.Operations) != 1 || d.Operations[0].Resource != "shop/v1/items" || d.Operations[0].Declaration.Output != "Service" {
				t.Fatal(d, err)
			}
		}
	}
}
func TestFormattingRetainsConstraints(t *testing.T) {
	for _, field := range []string{"Name string `validate:\"max_items=3\"`", "Names []string `validate:\"max_items=2,min_length=3,dive,uuid\"`"} {
		if _, err := FormatDSL("bad.appkit", []byte(`syntax="v2" domain shop type Input struct { `+field+" }")); err == nil {
			t.Error("formatter dropped constraints", field)
		}
	}
}
