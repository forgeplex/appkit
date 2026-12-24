package gen

import (
	"bytes"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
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

func TestV1AndAuthServerRejected(t *testing.T) {
	for path, old := range map[string]string{
		"contract/shop.appkit": `syntax="v1" domain shop permission read "Read"
 type Key {id uuid} type Service {title string}
 @permission(read) query Get(Key) returns (Service) on "items" read`,
		"http/ops.appkit":    `syntax="v1" @server(auth:"ops-session") service user { @handler shop.Get get "/v1/x-080" { id = principal.user_id } }`,
		"http/v2auth.appkit": `syntax="v2" @server(auth:session) service portal { @handler shop.Get get /items }`,
	} {
		if _, err := FormatDSL(path, []byte(old)); err == nil {
			t.Fatalf("accepted removed syntax for %s", path)
		}
		if strings.HasPrefix(path, "http/") {
			if _, err := ParseHTTP(path, []byte(old)); err == nil {
				t.Fatalf("accepted removed HTTP syntax for %s", path)
			}
		} else {
			p := &manifest.Project{Domain: "shop", Kind: "domain"}
			if _, err := ParseDomain(p, map[string][]byte{path: []byte(old)}); err == nil {
				t.Fatalf("accepted v1 domain syntax for %s", path)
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
