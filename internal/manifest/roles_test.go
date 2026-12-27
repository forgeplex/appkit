package manifest

import (
	"strings"
	"testing"
)

func TestRoleCatalog(t *testing.T) {
	p := &Project{Kind: "domain", Module: "github.com/team/catalog"}
	const valid = `version: 1
project: github.com/team/catalog
modules:
  - {path: github.com/team/catalog, kind: domain, scope: shared}
  - {path: github.com/team/pay, kind: domain, scope: product, contractVersions: [v0.2.0]}
  - {path: github.com/team/pay/sdk, kind: library, versions: [v1.0.0]}
`
	roles, err := ParseModuleRoles([]byte(valid), p)
	if err != nil || roles["github.com/team/pay/contract"].Scope != "product" || roles["github.com/team/pay/sdk"].Scope != "" {
		t.Fatal(roles, err)
	}
	for _, bad := range []string{
		strings.Replace(valid, "scope: shared", "scope: unknown", 1),
		strings.Replace(valid, "scope: product", "scope: ''", 1),
		strings.Replace(valid, "[v1.0.0]", "[v1.0.0, v1.0.0]", 1),
		strings.Replace(valid, "v1.0.0", "latest", 1),
		strings.Replace(valid, "kind: library", "kind: service", 1),
		strings.Replace(valid, "project: github.com/team/catalog", "project: github.com/team/pay", 1),
		valid + "  - {path: github.com/team/pay/contract, kind: library, versions: [v0.2.0]}\n",
		valid + "  - {path: github.com/team/pay, kind: system, versions: [v1.0.0]}\n",
		valid + "allowRequires: []\n",
		valid + "---\nversion: 1\n",
	} {
		if _, err := ParseModuleRoles([]byte(bad), p); err == nil {
			t.Errorf("accepted invalid catalog %s", bad)
		}
	}
}

func TestHostSubjects(t *testing.T) {
	p := &Project{Kind: "domain", Module: "example.org/catalog"}
	const base = "version: 1\nproject: example.org/catalog\nmodules:\n  - {path: example.org/catalog, kind: domain, scope: shared}\n"
	const host = "  - {path: example.org/shop, kind: system, subjects: [store, backoffice]}\n"
	roles, err := ParseModuleRoles([]byte(base+host), p)
	if err != nil || len(roles["example.org/shop"].Subjects) != 2 {
		t.Fatal(roles, err)
	}
	if err := roles.Selected("example.org/shop", "v1.0.0", nil); err == nil || !strings.Contains(err.Error(), "未覆盖选中版本") {
		t.Fatalf("identity registration must not authorize a module version: %v", err)
	}
	for _, bad := range []string{
		strings.Replace(host, "kind: system", "kind: library, versions: [v1.0.0]", 1),
		strings.Replace(host, "kind: system", "kind: domain, scope: product, versions: [v1.0.0]", 1),
		strings.Replace(host, "store, backoffice", "", 1),
		strings.Replace(host, "store,", "'',", 1),
		strings.Replace(host, "store,", "'store-*',", 1),
		strings.Replace(host, "store,", "'store ',", 1),
		strings.Replace(host, "store,", "backoffice,", 1),
		host + "  - {path: example.org/other, kind: system, subjects: [store]}\n",
	} {
		if _, err := ParseModuleRoles([]byte(base+bad), p); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
