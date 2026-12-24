package assembly

import (
	"bytes"
	"strings"
	"testing"
)

func TestHistoricalHTTPInspectionOnly(t *testing.T) {
	dir := t.TempDir()
	const config = `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
applications:
  shop:
    mode: postgres
    http: {default: {contract: self}}
    session: {provider: sessions, policy: selfSession, permissions: ["merchant:profile_read"]}
`
	const old = `version: 1
audience: user
auth: selfSession
routes:
  - operation: merchant.GetMerchantProfile
    method: GET
    path: /v1/me
    bind: {id: principal.tenant_id}
`
	const path = "http/self.appkit"
	write(t, dir, declaration, []byte(config))
	write(t, dir, path, []byte(old))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "docs/DSL.md") {
		t.Fatal(err)
	}
	next := t.TempDir()
	data := []byte(`syntax="v2"
 @server(auth: selfSession)
 service user {
  @handler merchant.GetMerchantProfile
  get /v1/me { id = principal.tenant_id }
 }
`)
	write(t, next, declaration, []byte(config))
	write(t, next, path, data)
	if _, err := InspectMigration(t.Context(), dir, "", "", ""); err == nil {
		t.Fatal("expected explicit comparison")
	}
	if _, err := InspectMigration(t.Context(), next, "", dir, ""); err == nil {
		t.Fatal("accepted historical candidate")
	}
	for _, check := range []bool{true, false} {
		if err := FormatSources(t.Context(), dir, check); err == nil {
			t.Fatal("old DSL passed formatter")
		}
	}
	report, err := InspectMigration(t.Context(), dir, "", next, "")
	if err != nil || len(report.Baseline.Entries) != 1 {
		t.Fatal(report, err)
	}
	oldRoute := report.Baseline.Entries[0]
	if oldRoute.Path != "/v1/me" || oldRoute.Bind["id"] != "principal.tenant_id" || oldRoute.BindingSource != "http/self.appkit:5:5" || oldRoute.Status != "unverified" || oldRoute.Next != "verify" {
		t.Fatalf("lost declaration: %+v", oldRoute)
	}
	if got, _, err := required(dir, path); err != nil || string(got) != old {
		t.Fatal("changed baseline", err)
	}
	if got, _, err := required(next, path); err != nil || !bytes.Equal(got, data) {
		t.Fatal("changed candidate", err)
	}
	write(t, dir, path, bytes.Replace(data, []byte("@handler"), []byte("@middleware(Quota) @handler"), 1))
	write(t, dir, declaration, []byte(strings.Replace(config, "http: {default: {contract: self}}", "http: {default: {contract: self}}\n    middleware: [Quota]", 1)))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "middleware") {
		t.Fatal(err)
	}
}

func TestHistoricalDomainSources(t *testing.T) {
	const path = "contract/items.appkit"
	const current = `syntax="v2"
domain catalog
permission read "Read"
type Key struct { ID string }
type Result struct { Title string }
type Service interface { @permission(read) @query GetItem(Key) (Result,error) }
`
	for _, baseline := range []string{
		`version: 1
domain: catalog
permissions: {read: Read}
types:
  Key: {id: {}}
  Result: {title: {}}
operations:
  GetItem: {query: read, input: Key, output: Result, permission: read, resource: items}
`,
		`syntax="v1"
domain catalog
permission read "Read"
type Key {id string}
type Result {title string}
@permission(read) query GetItem(Key) returns (Result) on "items" read
`,
	} {
		old, next := t.TempDir(), t.TempDir()
		write(t, old, declaration, []byte(project))
		write(t, next, declaration, []byte(project))
		write(t, old, path, []byte(baseline))
		write(t, next, path, []byte(current))
		if err := FormatSources(t.Context(), old, false); err == nil {
			t.Fatal("historical source formatted")
		}
		if _, err := Plan(t.Context(), old); err == nil {
			t.Fatal("historical source generated")
		}
		if _, err := InspectMigration(t.Context(), next, "", old, ""); err == nil {
			t.Fatal("historical candidate accepted")
		}
		report, err := InspectMigration(t.Context(), old, "", next, "")
		if err != nil {
			t.Fatal(err)
		}
		row := inventoryEntry(t, report.Baseline, "catalogd", "GetItem", "unmounted")
		if row.Resource != "catalog/v1/items" || !strings.HasPrefix(row.Source, path+":") || row.InputType != "Key" || row.OutputType != "Result" || row.Permission != "catalog:read" || row.Path != "" || row.Next != "check_dsl" {
			t.Fatal(row)
		}
		if got, _, err := required(old, path); err != nil || string(got) != baseline {
			t.Fatal("baseline written", err)
		}
		if got, _, err := required(next, path); err != nil || string(got) != current {
			t.Fatal("candidate written", err)
		}
	}
}

func TestFormatCurrentSourcesOnly(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, declaration, []byte(project))
	const one = "contract/items.appkit"
	const two = "contract/types.appkit"
	const src = `syntax="v2" domain catalog permission read "Read" type Service interface { @permission(read) @query GetItem(Key) (Result,error) }`
	const types = `syntax="v2" domain catalog type Key struct { ID string } type Result struct { Title string }`
	const code = "package catalog\nfunc untouched(){}\n"
	const impl = "internal/catalog/logic.go"
	write(t, dir, one, []byte(src))
	write(t, dir, two, []byte("syntax=\"v1\" domain catalog"))
	write(t, dir, impl, []byte(code))
	if err := FormatSources(t.Context(), dir, false); err == nil {
		t.Fatal("accepted mixed syntax")
	}
	if data, _, err := required(dir, one); err != nil || string(data) != src {
		t.Fatal("partial update", err)
	}
	write(t, dir, two, []byte(types))
	if err := FormatSources(t.Context(), dir, true); err == nil || !strings.Contains(err.Error(), one) || !strings.Contains(err.Error(), two) {
		t.Fatal("missing changed paths", err)
	}
	if data, _, err := required(dir, two); err != nil || string(data) != types {
		t.Fatal("check wrote DSL", err)
	}
	for _, check := range []bool{false, true, false} {
		if err := FormatSources(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	if data, _, err := required(dir, impl); err != nil || string(data) != code {
		t.Fatal("formatter changed Go", err)
	}
}
