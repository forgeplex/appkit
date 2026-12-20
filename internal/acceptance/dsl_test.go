package acceptance

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	files "github.com/forgeplex/appkit/internal/workspace"
)

func TestContractDSL(t *testing.T) {
	w := newWorkspace(t)
	domain := w.scaffoldProject(t, "merchant", false, true, true)
	if err := os.Remove(filepath.Join(domain, assembly.APIFile)); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(domain, "contract/merchant.appkit")
	data := read(t, "../gen/testdata/roles/contract/merchant.appkit")
	write(t, path, data)
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		plan, err := assembly.PlanAdd(t.Context(), domain, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := files.Apply(t.Context(), domain, plan); err != nil {
			t.Fatal(err)
		}
	}
	if err := assembly.Generate(t.Context(), domain, true); err != nil {
		t.Fatal(err)
	}
	w.goOK(t, domain, nil, "mod", "tidy")
	w.goOK(t, domain, nil, "build", "-mod=readonly", "./...")
	catalog := read(t, filepath.Join(domain, "contract/catalog/catalog.gen.go"))
	for _, v := range []string{"PermProfileRead", "merchant:detail_read", "merchant:fee_update", "读取商户基础资料"} {
		if !bytes.Contains(catalog, []byte(v)) {
			t.Fatalf("missing %s in catalog %s", v, catalog)
		}
	}
	plan, err := assembly.Plan(t.Context(), domain)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, append(data, []byte("# changed\n")...))
	if _, err := files.Apply(t.Context(), domain, plan); err == nil {
		t.Fatal("changed source applied")
	}
	write(t, filepath.Join(domain, assembly.APIFile), []byte("version: 1\noperations: []\n"))
	if err := assembly.Generate(t.Context(), domain, false); err == nil {
		t.Fatal("accepted two sources")
	}

	if err := os.Remove(filepath.Join(domain, assembly.APIFile)); err != nil {
		t.Fatal(err)
	}
	host := t.TempDir()
	config := `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
targets:
  - name: shop
    mode: postgres
    http: ops
    session: {provider: sessions, policy: opsSession, permissions: ["merchant:detail_read","merchant:profile_read","merchant:fee_update"]}
  - name: self
    mode: postgres
    http: self
    session: {provider: sessions, policy: selfSession, permissions: ["merchant:profile_read"]}
`
	write(t, filepath.Join(host, ".appkit.yml"), []byte(config))
	for _, name := range []string{"ops", "self"} {
		file := "http/" + name + ".appkit"
		write(t, filepath.Join(host, file), read(t, "../gen/testdata/roles/"+file))
	}
	if err := assembly.Generate(t.Context(), host, false); err != nil {
		t.Fatal(err)
	}
	testContractInstances(t, w, domain, host)
	self := string(read(t, filepath.Join(host, "cmd/self/main.go")))
	if !strings.Contains(self, "principal.tenant_id") || strings.Contains(self, "GetMerchantDetail") {
		t.Fatal(self)
	}
	write(t, filepath.Join(host, ".appkit.yml"), []byte(strings.Replace(config, "http: ops", "http: ops\n    exposure: {}", 1)))
	if err := assembly.Generate(t.Context(), host, false); err == nil {
		t.Fatal("accepted dual HTTP sources")
	}
}

func testContractInstances(t *testing.T, w *workspace, domain, host string) {
	t.Helper()
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		base := filepath.Join(domain, assembly.UseCase{Name: name}.Base("merchant"))
		if err := os.Remove(base + ".go"); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(domain, "internal/merchant/implementation.go"), read(t, "testdata/dsl_merchant.go.tmpl"))
	write(t, filepath.Join(host, "go.mod"), []byte("module example.test/shop\n\ngo 1.27.5\n"))
	write(t, filepath.Join(host, "go.sum"), w.sum)
	w.goOK(t, host, nil, "mod", "edit", "-require=example.test/merchant@v0.0.0", "-replace=example.test/merchant="+domain, "-require=github.com/forgeplex/appkit@v0.0.0", "-replace=github.com/forgeplex/appkit="+w.root)
	for target, policy := range map[string]string{"shop": "opsSession", "self": "selfSession"} {
		code := strings.NewReplacer("MIGRATIONS", filepath.ToSlash(filepath.Join(domain, "db/migrations")), "POLICY", policy).Replace(string(read(t, "testdata/dsl_target_test.go.tmpl")))
		write(t, filepath.Join(host, "cmd", target, "surface_test.go"), []byte(code))
	}
	w.goOK(t, host, nil, "mod", "tidy")
	logs := w.goOK(t, host, nil, "test", "-count=1", "-v", "./cmd/...")
	if os.Getenv("TEST_DATABASE_URL") != "" && bytes.Count(logs, []byte("--- PASS: TestSurface")) != 2 {
		t.Fatalf("missing instance results: %s", logs)
	}
}
