package assembly

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const inspectionExposure = `exposure:
  catalog.GetItem: {audience: user, provider: sessions, policy: managed}
`

func inventoryEntry(t *testing.T, inv MigrationInventory, target, name, status string) MigrationEntry {
	t.Helper()
	for _, r := range inv.Entries {
		if r.Target == target && r.Operation == "catalog."+name {
			if r.Status != status {
				t.Fatalf("%s: %s, wanted %s (%s)", r.Operation, r.Status, status, r.Reason)
			}
			return r
		}
	}
	t.Fatalf("missing %s in %s", name, target)
	return MigrationEntry{}
}

func TestMigrationInspectionDomain(t *testing.T) {
	old, next := packageProject(t), packageProject(t)
	write(t, old, declaration, []byte(project+"tenant: true\n"+inspectionExposure))
	write(t, next, declaration, []byte(project+"tenant: true\n"))
	api := ops + readOp + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "confirmation: approve_item", 1)
	write(t, old, APIFile, []byte(api))
	write(t, next, APIFile, []byte(api))
	report, err := InspectMigration(t.Context(), old, "", next, "")
	if err != nil {
		t.Fatal(err)
	}
	get := inventoryEntry(t, report.Baseline, "catalogd", "GetItem", "mounted")
	if get.Method != "GET" || get.Path != "/catalog/v1/items/{id}" || get.Provider != "sessions" || get.Policy != "managed" || get.Permission != "catalog:read" || get.Bind["id"] != "path.id" || get.Success != 200 || get.Envelope != "data" || !slices.Equal(get.Output, []string{"id", "title"}) {
		t.Fatalf("lost declaration: %+v", get)
	}
	create := inventoryEntry(t, report.Baseline, "catalogd", "CreateItem", "unmounted")
	if create.Confirmation != "approve_item" || !create.Tenant || !slices.Contains(create.Review, "confirmation_verifier") {
		t.Fatalf("lost confirmation: %+v", create)
	}
	inventoryEntry(t, *report.Candidate, "catalogd", "GetItem", "unmounted")
	inventoryEntry(t, *report.Candidate, "catalogd", "CreateItem", "unmounted")
	if !slices.Contains(report.Changes, MigrationDifference{Target: "catalogd", Operation: "catalog.GetItem", Change: "unmounted"}) {
		t.Fatal(report.Changes)
	}
	reopened, err := InspectMigration(t.Context(), next, "", old, "")
	if err != nil || !slices.Contains(reopened.Changes, MigrationDifference{Target: "catalogd", Operation: "catalog.GetItem", Change: "mounted"}) {
		t.Fatalf("newly exposed operation missing: %+v %v", reopened.Changes, err)
	}
	if _, err := PlanDomainMigration(t.Context(), old, nil); err == nil || !strings.Contains(err.Error(), "without exposure") {
		t.Fatalf("migration gate changed: %v", err)
	}
	for _, dir := range []string{old, next} {
		if _, err := os.Stat(filepath.Join(dir, "internal")); !os.IsNotExist(err) {
			t.Fatal("inspection generated files")
		}
	}
}

func TestMigrationInspectionProtocols(t *testing.T) {
	const protocols = `protocols:
  - name: Download
    routes: [{pattern: "GET /catalog/export", permission: catalog:read}]
  - name: Receive
    when: Enabled
    routes:
      - {pattern: "POST /catalog/hook", scheme: signature, policy: payment}
      - {pattern: "POST /catalog/notify", scheme: signature, policy: notification}
`
	for _, spec := range []string{empty, ops + readOp} {
		dir := packageProject(t)
		write(t, dir, declaration, []byte(project+"exposure:\n  catalog.Download: {audience: user}\n"))
		write(t, dir, APIFile, []byte(spec+protocols))
		result, err := InspectMigration(t.Context(), dir, "", dir, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Changes) != 0 || !slices.Contains(result.Baseline.Review, "protocol_payloads") {
			t.Fatal(result)
		}
		inventoryEntry(t, result.Baseline, "catalogd", "Download", "mounted")
		r := inventoryEntry(t, result.Baseline, "catalogd", "Receive", "unverified")
		if r.When != "Enabled" || r.Scheme != "signature" || r.Policy != "payment" || !slices.Contains(r.Review, "signature") {
			t.Fatal(r)
		}
		if spec != empty {
			inventoryEntry(t, result.Baseline, "catalogd", "GetItem", "unmounted")
		}
		other := packageProject(t)
		write(t, other, declaration, []byte(project+"exposure:\n  catalog.Download: {audience: user}\n"))
		write(t, other, APIFile, []byte(spec+strings.Replace(protocols, "/notify", "/notify_new", 1)))
		diff, err := InspectMigration(t.Context(), dir, "", other, "")
		if err != nil || !slices.Equal(diff.Changes, []MigrationDifference{{Target: "catalogd", Operation: "catalog.Receive", Change: "changed"}}) {
			t.Fatal(diff.Changes, err)
		}
	}
}

func TestMigrationInspectionScope(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, declaration, []byte(sharedProject))
	write(t, dir, APIFile, []byte(sharedAPI()))
	report, err := InspectMigration(t.Context(), dir, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	row := inventoryEntry(t, report.Baseline, "catalogd", "CreateItem", "unmounted")
	if row.ScopePermission != "catalog:manage-global" || row.SharedWhen.Value != "global" || !slices.Contains(row.Review, "dynamic_scope") {
		t.Fatal(row)
	}
}

func TestMigrationInspectionHost(t *testing.T) {
	old, next, domain, candidate := t.TempDir(), t.TempDir(), packageProject(t), t.TempDir()
	const config = `version: 2
kind: system
system: shop
module: example.org/shop
modules: [{path: example.org/catalog, postgres: true}]
targets:
  - name: worker
    mode: command
  - name: shop
    mode: postgres
`
	write(t, domain, declaration, []byte(project+inspectionExposure))
	write(t, domain, APIFile, []byte(ops+readOp))
	write(t, candidate, declaration, []byte(project))
	write(t, candidate, "contract/items.appkit", []byte(`version: 1
domain: catalog
permissions: {read: 读取}
types:
  Key: {id: {}}
  Item: {id: {}, title: {}}
operations:
  GetItem: {query: read, resource: items, input: Key, output: Item, permission: read}
`))
	write(t, old, declaration, []byte(config+`    exposure:
      catalog.GetItem: {audience: user, provider: sessions, policy: managed}
      other.GetItem: {audience: service}
`))
	const mod = "module example.org/shop\nrequire example.org/catalog v0.1.0\n"
	write(t, old, "go.mod", []byte(mod))
	write(t, next, "go.mod", []byte(mod+"replace example.org/catalog => ../secret\n"))
	const session = `    http: ops
    session: {provider: sessions, policy: managed, permissions: ["catalog:read"]}
`
	write(t, next, declaration, []byte(config+session))
	write(t, next, "http/ops.appkit", []byte(`version: 1
audience: user
auth: managed
routes:
  - operation: catalog.GetItem
    method: GET
    path: /catalog/v1/items/{id}
    bind: {id: path.id}
`))
	report, err := InspectMigration(t.Context(), old, domain, next, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if report.Baseline.Requires["example.org/catalog"] != "v0.1.0" || !slices.Contains(report.Candidate.Review, "missing_pin") {
		t.Fatal("require vs replacement")
	}
	for _, inv := range []MigrationInventory{report.Baseline, *report.Candidate} {
		inventoryEntry(t, inv, "worker", "GetItem", "unmounted")
		row := inventoryEntry(t, inv, "shop", "GetItem", "mounted")
		if row.Provider != "sessions" || row.Policy != "managed" || row.Path != "/catalog/v1/items/{id}" {
			t.Fatal(row)
		}
	}
	if e := report.Baseline.Entries[1]; e.Operation != "other.GetItem" || e.Status != "unverified" || e.Reason != "missing_declaration" {
		t.Fatal(e)
	}
	row := inventoryEntry(t, *report.Candidate, "shop", "GetItem", "mounted")
	if !strings.HasPrefix(row.Source, "contract/items.appkit:") || !strings.HasPrefix(row.BindingSource, "http/ops.appkit:") || row.Selection != "http" {
		t.Fatal(row)
	}
	encoded, err := json.Marshal(report)
	if err != nil || strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), old) {
		t.Fatal("unredacted report", err)
	}
	write(t, next, declaration, []byte(config+strings.Replace(session, "catalog:read", "catalog:admin", 1)))
	blocked, err := InspectMigration(t.Context(), old, domain, next, candidate)
	if err != nil {
		t.Fatal(err)
	}
	inventoryEntry(t, *blocked.Candidate, "shop", "GetItem", "unverified")
}

func TestMigrationInspectionLegacy(t *testing.T) {
	old, next := t.TempDir(), packageProject(t)
	write(t, old, declaration, []byte(project))
	write(t, old, retiredAPIFile, []byte(ops+`  - name: GetItem
    method: GET
    path: /catalog/v1/items/{id}
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
    success: 200
    idempotency: none
`))
	write(t, next, APIFile, []byte(ops+readOp))
	result, err := InspectMigration(t.Context(), old, "", next, "")
	if err != nil {
		t.Fatal(err)
	}
	prior := inventoryEntry(t, result.Baseline, "catalogd", "GetItem", "unverified")
	if prior.Source != retiredAPIFile || prior.Envelope != "flat" || prior.Idempotency != "none" || len(result.Changes) == 0 {
		t.Fatal(prior)
	}
	if _, err := Plan(t.Context(), old); err == nil {
		t.Fatal("retired input accepted by generator")
	}
	write(t, old, APIFile, []byte(empty))
	if _, err := InspectMigration(t.Context(), old, "", "", ""); err == nil {
		t.Fatal("ambiguous legacy input")
	}
	write(t, next, APIFile, []byte("version: PRIVATE_DATA"))
	if _, err := InspectMigration(t.Context(), next, "", "", ""); err == nil || strings.Contains(err.Error(), "PRIVATE_DATA") || strings.Contains(err.Error(), next) {
		t.Fatalf("unsafe error %v", err)
	}
}

func TestMigrationInspectionNestedAndRPC(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, APIFile, []byte(ops+readOp))
	ordinary, err := InspectMigration(t.Context(), dir, "", "", "")
	if err != nil || ordinary.Baseline.Entries[0].Next != "preview" {
		t.Fatal(err, ordinary)
	}
	write(t, dir, declaration, []byte(rpcProject))
	write(t, dir, "contract/greet/contract.yaml", []byte(rpcSource))
	write(t, dir, APIFile, []byte(ops+readOp+"    rules: {title: {fields: {text: {max_length: 20}}}}\n"))
	mixed, err := InspectMigration(t.Context(), dir, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	row := inventoryEntry(t, mixed.Baseline, "catalogd", "GetItem", "unmounted")
	if row.Next != "review" || !slices.Contains(row.Review, "nested_fields") || row.Rules["title"].Fields["text"].MaxLength != 20 {
		t.Fatal(row)
	}
	if len(mixed.Baseline.Entries) != 3 {
		t.Fatal(mixed)
	}
	for _, r := range mixed.Baseline.Entries[1:] {
		if r.Kind != "rpc" || r.Source != "contract/greet/contract.yaml" || r.Next != "verify" || r.Audience != "internal" {
			t.Fatal(r)
		}
	}
}

func TestMigrationInspectionConfirmationAudience(t *testing.T) {
	const api = "{audience: api, provider: signed, scheme: merchant, policy: create}"
	const service = "{audience: service}"
	const user = "{audience: user}"
	tenant := ops + strings.Replace(writeOp, "inbox: catalog.item.create.v1", "confirmation: approve_item", 1) + typedRoutes
	platform := strings.Replace(tenantAPI(), "invalidateLocal: true", "scope: platform\n    confirmation: approve_item", 1)
	dispatch := ops + recallDispatch + typedRoutes
	for _, tc := range []struct{ name, spec, operation, binding, status string }{
		{"tenant-service", tenant, "CreateItem", service, "unverified"},
		{"tenant-api", tenant, "CreateItem", api, "mounted"},
		{"tenant-unselected", tenant, "CreateItem", "", "unmounted"},
		{"platform-api", platform, "CreateItem", api, "unverified"},
		{"platform-user", platform, "CreateItem", user, "mounted"},
		{"dispatch-api", dispatch, "DispatchRecall", api, "unverified"},
		{"dispatch-user", dispatch, "DispatchRecall", user, "mounted"},
		{"no-confirmation", ops + writeOp + typedRoutes, "CreateItem", service, "mounted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := packageProject(t)
			config := tenantProject
			if tc.binding != "" {
				config += "exposure:\n  catalog." + tc.operation + ": " + tc.binding + "\n"
			}
			write(t, dir, declaration, []byte(config))
			write(t, dir, APIFile, []byte(tc.spec))
			report, err := InspectMigration(t.Context(), dir, "", "", "")
			if err != nil {
				t.Fatal(err)
			}
			row := inventoryEntry(t, report.Baseline, "catalogd", tc.operation, tc.status)
			if tc.status == "unverified" {
				if row.Reason != "confirmation_audience_mismatch" || row.Next != "verify" {
					t.Fatal(row)
				}
			} else if row.Reason != "" {
				t.Fatal(row)
			}
		})
	}
}

func TestMigrationInspectionHistoricalContract(t *testing.T) {
	old, next, host := t.TempDir(), packageProject(t), t.TempDir()
	write(t, old, declaration, []byte(project))
	write(t, old, retiredAPIFile, []byte(empty+`protocols:
- name: Adapter
  routes:
  - pattern: /internal/v1/items/
    internal: true
`))
	write(t, old, APIFile, []byte(ops+readOp))
	write(t, next, APIFile, []byte(ops+readOp))
	write(t, host, declaration, []byte(`version: 2
kind: system
system: shop
module: example.org/shop
modules: [{path: example.org/catalog, postgres: true}]
targets: [{name: shop, mode: postgres}]
`))
	check := func() string {
		t.Helper()
		result, err := InspectMigration(t.Context(), old, "", next, "")
		if err != nil {
			t.Fatal(err)
		}
		prior := inventoryEntry(t, result.Baseline, "catalogd", "Adapter", "unverified")
		if prior.Method != "" || prior.Path != "/internal/v1/items/" || prior.Source != retiredAPIFile || len(result.Baseline.Entries) != 1 ||
			len(result.Baseline.ParallelContractSHA256) != 64 || !slices.Contains(result.Baseline.Review, "parallel_contract_unverified") ||
			result.Candidate.ParallelContractSHA256 != "" {
			t.Fatal(result)
		}
		return result.Baseline.ParallelContractSHA256
	}
	digest := check()
	write(t, old, APIFile, []byte("not parsed: PRIVATE_DATA"))
	if check() == digest {
		t.Fatal("stale contract digest")
	}
	result, err := InspectMigration(t.Context(), host, old, host, next)
	if err != nil || result.Baseline.ParallelContractSHA256 == "" {
		t.Fatal(result, err)
	}
	inventoryEntry(t, result.Baseline, "shop", "Adapter", "unverified")
	for _, args := range [][4]string{{old, "", "", ""}, {next, "", old, ""}, {host, old, host, ""}, {host, next, host, old}} {
		if _, err := InspectMigration(t.Context(), args[0], args[1], args[2], args[3]); err == nil || strings.Contains(err.Error(), "PRIVATE_DATA") {
			t.Fatal("unexpected mixed input result", err)
		}
	}
	if _, err := Plan(t.Context(), old); err == nil {
		t.Fatal("mixed input accepted by generator")
	}
	write(t, old, "contract/items.appkit", []byte("invalid"))
	if _, err := InspectMigration(t.Context(), old, "", next, ""); err == nil {
		t.Fatal("mixed DSL")
	}
}
