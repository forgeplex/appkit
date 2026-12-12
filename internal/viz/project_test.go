package viz

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanRequiresTheSameManifestAsGeneration(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, ".appkit.yml")
	for _, doc := range []string{"version: 1\nkind: domain\ndomain: catalog", "version: 2\nkind: system\nsystem: shop\nmodule: example.com/shop\nextra: true"} {
		if err := os.WriteFile(p, []byte(doc), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := ScanWorkspace(dir); err == nil || !strings.Contains(err.Error(), ".appkit.yml") {
			t.Fatalf("accepted invalid project: %v", err)
		}
	}
}

func TestDomainsAreClassifiedByDeclaration(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"billing", "audit", "reports", "catalog"} {
		sub := filepath.Join(dir, name)
		if err := os.Mkdir(sub, 0755); err != nil {
			t.Fatal(err)
		}
		source := "version: 2\nkind: domain\ndomain: " + name + "\nmodule: example.com/" + name + "\n"
		if err := os.WriteFile(filepath.Join(sub, ".appkit.yml"), []byte(source), 0644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := ScanWorkspace(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Repos) != 4 {
		t.Fatalf("got %d repositories", len(s.Repos))
	}
	for _, r := range s.Repos {
		if r.Category != "domain" {
			t.Errorf("%s classified as %s", r.Name, r.Category)
		}
	}
	if group := inferRouteDomain(&RepoInfo{Kind: "system"}, "internal/bff/support/routes.go"); group != "bff-support" {
		t.Errorf("got %s", group)
	}
}
