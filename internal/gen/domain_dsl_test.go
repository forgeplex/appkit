package gen

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func roleFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/roles/" + path + ".appkit")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func TestDomainAndTargetDSL(t *testing.T) {
	p := &manifest.Project{Domain: "merchant", Kind: "domain", Postgres: true, Tenant: true}
	source := roleFile(t, "contract/merchant")
	parse := func(s string) ([]Operation, error) {
		domain, err := ParseDomain(p, map[string][]byte{"contract/merchant.appkit": []byte(s)})
		if err == nil && len(domain.SDK) == 0 {
			t.Fatal("missing SDK")
		}
		return domain.Operations, err
	}
	ops, err := parse(source)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Operation{}
	for _, o := range ops {
		byName["merchant."+o.Name] = o
	}
	if len(ops) != 3 || len(byName["merchant.GetMerchantProfile"].Output) != 3 || len(byName["merchant.GetMerchantDetail"].Output) != 5 || len(byName["merchant.UpdateMerchantFee"].Output) != 1 {
		t.Fatal("wrong projections")
	}
	// Legacy @server(auth: ...) host-contract bindings are removed.
	for _, target := range []string{"self", "ops"} {
		if _, err := ParseHTTP(target, []byte(roleFile(t, "http/"+target))); err == nil {
			t.Fatalf("expected removed @server(auth: ...) to be rejected for %s", target)
		}
	}
	for _, pair := range [][2]string{{"@query\n    GetMerchantDetail", "@command(read)\n    GetMerchantDetail"}, {"permission detail_read", "permission profile_read"}, {"@permission(profile_read)", "@permission(missing)"}, {"@query\n    GetMerchantProfile", "@path(me) @query\n    GetMerchantProfile"}, {"GetMerchantDetail(", "GetMerchantProfile("}, {"(MerchantProfile, error)", "(Unknown, error)"}, {"type FeeUpdateReceipt", "entity FeeUpdateReceipt"}, {"ID string", "ID invalid"}} {
		if _, err := parse(strings.Replace(source, pair[0], pair[1], 1)); err == nil {
			t.Errorf("accepted %s", pair[1])
		}
	}
}

func TestDSLLegacyEquivalence(t *testing.T) {
	p := &manifest.Project{Kind: "domain", Domain: "catalog"}
	legacy := []byte(`version: 1
operations:
  - name: GetItem
    resource: catalog/v1/items
    action: read
    permission: catalog:read
    input: {id: path.id}
    rules: {id: {format: uuid}}
    output: [title, id]
`)
	old, _, sdk, err := ParseOperations(p, legacy)
	if err != nil {
		t.Fatal(err)
	}
	types := []byte(`syntax = "v2"
domain catalog
permission read "Read"
permission private_read "Private"
type Key struct { ID string ` + "`validate:\"uuid\"`" + ` }
type Item struct { ID string ` + "`validate:\"uuid\"`" + ` Title string }
`)
	ops := []byte(`syntax = "v2"
domain catalog
type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
`)
	files := map[string][]byte{"contract/b.appkit": types, "contract/a.appkit": ops}
	model, err := ParseDomain(p, files)
	if err != nil {
		t.Fatal(err)
	}
	if model.Labels["catalog:private_read"] != "Private" || len(model.Operations) != 1 {
		t.Fatal(model.Labels)
	}
	if !reflect.DeepEqual(sdk, model.SDK) {
		t.Fatal("SDK and OpenAPI changed")
	}
	if model.Operations[0].Path != "/catalog/v1/getitem/{id}" {
		t.Fatal(model.Operations[0].Path)
	}
	model.Operations[0].Declaration = nil
	model.Operations[0].Resource, model.Operations[0].Path = old[0].Resource, old[0].Path
	if !reflect.DeepEqual(old, model.Operations) {
		t.Fatalf("unexpected model delta: %#v vs %#v", old, model.Operations)
	}
	files["contract/c.appkit"] = ops
	if _, err := ParseDomain(p, files); err == nil || !strings.Contains(err.Error(), "contract/a.appkit:4:") || !strings.Contains(err.Error(), "contract/c.appkit:4:") {
		t.Fatalf("missing both locations: %v", err)
	}
}
