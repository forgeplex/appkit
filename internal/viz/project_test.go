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

func TestDeclarationInventory(t *testing.T) {
	root := t.TempDir()
	write := func(name, path, content string) {
		t.Helper()
		p := filepath.Join(root, name, path)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("shop", ".appkit.yml", "version: 2\nkind: system\nsystem: shop\nmodule: example.com/shop\n")
	write("items", ".appkit.yml", "version: 2\nkind: domain\ndomain: catalog\nmodule: example.org/catalog\npostgres: true\n")
	write("items", "contract/contract.yaml", `version: 1
operations:
  - name: GetItem
    resource: catalog/v1/items
    action: read
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {id: body.key, title: body.title, code: query.code}
    output: [id, title]
    permission: catalog:create
    inbox: catalog.item.create.v1
protocols:
  - name: Signed
    when: EnableCallback
    routes:
      - {pattern: "POST /catalog/callback", scheme: gateway, policy: callback}
  - name: Export
    unless: Headless
    routes:
      - {pattern: "GET /catalog/export", public: true}
      - {pattern: "GET /catalog/download", permission: catalog:read}
  - name: Liveness
    routes: [{pattern: "GET /catalog/ping", public: true}]
`)
	scan := func() *WorkspaceSnapshot {
		t.Helper()
		snap, err := ScanWorkspace(root)
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	snap := scan()
	rep := BuildUnifiedLintReport(snap, LintOptions{})
	if len(rep.Declarations) != 2 || rep.Summary.Errors != 0 {
		t.Fatalf("report %+v", rep)
	}
	filtered := BuildUnifiedLintReport(snap, LintOptions{Repos: []string{"catalog"}, Categories: []string{"declaration"}})
	if len(filtered.Declarations) != 1 || filtered.Declarations[0].Repo != "items" {
		t.Fatalf("filter %+v", filtered)
	}
	c := filtered.Declarations[0].Counts
	if c == nil || c.Reads != 1 || c.Writes != 1 || c.Inboxes != 1 || c.LivenessBindings != 1 || c.AdapterBindings != 3 || c.AdapterGroups != 2 {
		t.Fatalf("counts %+v", c)
	}
	a := filtered.Declarations[0].Adapters
	if len(a) != 3 || a[0].Group != "Export" || a[0].Pattern != "GET /catalog/download" || a[0].Permission != "catalog:read" || a[0].Unless != "Headless" || a[0].Public ||
		a[1].Pattern != "GET /catalog/export" || !a[1].Public ||
		a[2].Group != "Signed" || a[2].Scheme != "gateway" || a[2].Policy != "callback" || a[2].When != "EnableCallback" {
		t.Fatalf("unexpected adapter inventory: %+v", a)
	}
	if !strings.Contains(FormatUnifiedLintText(filtered, false), "adapter-bindings=3") {
		t.Fatal("missing inventory")
	}
	for _, opts := range []LintOptions{{ChangedOnly: true}, {Categories: []string{"rls"}}} {
		if len(BuildUnifiedLintReport(snap, opts).Declarations) != 0 {
			t.Fatal("leaked full inventory")
		}
	}
	for _, opts := range []LintOptions{
		{Categories: []string{"declaration"}, Repos: []string{"catalog", "missing"}},
		{Categories: []string{"declaration"}, ChangedOnly: true},
	} {
		if !ShouldFailLint(BuildUnifiedLintReport(snap, opts), "error") {
			t.Fatalf("accepted incomplete scan %+v", opts)
		}
	}
	if !ShouldFailLint(BuildUnifiedLintReport(&WorkspaceSnapshot{}, LintOptions{Categories: []string{"declaration"}}), "error") {
		t.Fatal("empty project set")
	}
	write("items", "contract/contract.yaml", "version: 1\noperations: invalid\n")
	rep = BuildUnifiedLintReport(scan(), LintOptions{Repos: []string{"items"}})
	if !ShouldFailLint(rep, "error") || rep.Summary.ByRule["declaration-invalid"] != 1 || len(rep.Declarations) != 1 || rep.Declarations[0].Counts != nil || len(rep.Declarations[0].Adapters) != 0 || rep.Declarations[0].Error == "" {
		t.Fatalf("missing failure %+v", rep)
	}
}
