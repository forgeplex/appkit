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
	domain := w.newProject(t, "merchant", false, true, true)
	if err := assembly.Generate(t.Context(), domain, true); err != nil {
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
	write(t, path, append(data, []byte("// changed\n")...))
	if _, err := files.Apply(t.Context(), domain, plan); err == nil {
		t.Fatal("changed source applied")
	}
	write(t, path, data)
	write(t, filepath.Join(domain, assembly.APIFile), []byte("version: 1\noperations: []\n"))
	if err := assembly.Generate(t.Context(), domain, false); err == nil {
		t.Fatal("accepted two sources")
	}
	if err := os.Remove(filepath.Join(domain, assembly.APIFile)); err != nil {
		t.Fatal(err)
	}

	// FormatSources check + format round-trip on domain contract.appkit.
	dirty := append([]byte("// keep this comment\n"), bytes.Replace(data, []byte("syntax ="), []byte("syntax     ="), 1)...)
	write(t, path, dirty)
	if err := assembly.FormatSources(t.Context(), domain, true); err == nil || !bytes.Equal(read(t, path), dirty) {
		t.Fatal("format check changed files or missed drift")
	}
	if err := assembly.FormatSources(t.Context(), domain, false); err != nil {
		t.Fatal(err)
	}
	first := read(t, path)
	if err := assembly.FormatSources(t.Context(), domain, true); err != nil {
		t.Fatal(err)
	}
	if err := assembly.FormatSources(t.Context(), domain, false); err != nil || !bytes.Equal(first, read(t, path)) || !bytes.Contains(first, []byte("// keep this comment")) {
		t.Fatalf("format not stable: %v", err)
	}

	// Removed http.default.contract / session path is rejected.
	host := t.TempDir()
	removedConfig := `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
applications:
  shop:
    mode: postgres
    http: {default: {contract: ops}}
    session: {provider: sessions, policy: opsSession, permissions: ["merchant:profile_read"]}
`
	write(t, filepath.Join(host, ".appkit.yml"), []byte(removedConfig))
	if err := assembly.Generate(t.Context(), host, false); err == nil || !strings.Contains(err.Error(), "已移除") {
		t.Fatalf("expected removed http.default.contract/session error, got %v", err)
	}

	// Valid exposure-based system explains mounted operations cleanly.
	validConfig := `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
applications:
  shop:
    mode: postgres
    exposure:
      merchant.GetMerchantProfile: {audience: user, policy: opsSession, provider: sessions}
      merchant.UpdateMerchantFee: {audience: user, policy: opsSession, provider: sessions}
  self:
    mode: postgres
    exposure:
      merchant.GetMerchantProfile: {audience: user, policy: selfSession, provider: sessions}
`
	write(t, filepath.Join(host, ".appkit.yml"), []byte(validConfig))
	for _, name := range []string{"GetMerchantProfile", "GetMerchantDetail", "UpdateMerchantFee"} {
		e, err := assembly.Explain(t.Context(), host, domain, "merchant."+name)
		if err != nil {
			t.Fatal(err)
		}
		if len(e.Targets) != 2 || e.Targets[0].Mounted != (name != "GetMerchantDetail") || e.Targets[1].Mounted != (name == "GetMerchantProfile") || e.PermissionLocation == "" || e.ReplayWrite != (name == "UpdateMerchantFee") {
			t.Fatalf("bad explanation for %s: %+v", name, e)
		}
		for _, file := range []string{e.Entry, e.Implementation, e.Test} {
			read(t, filepath.Join(domain, file))
		}
	}
}
