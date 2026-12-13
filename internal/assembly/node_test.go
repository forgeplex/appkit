package assembly

import (
	"os"
	"path/filepath"
	"testing"
)

func nodeLink(t *testing.T, dir, name, target string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(filepath.Dir(file), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, file); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
}

func TestDomainRejectsInstalledPackageLinks(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, declaration, []byte(project))
	write(t, dir, APIFile, []byte(empty))
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "ui/package.json", []byte("{}"))
	nodeLink(t, dir, "node_modules/ui", filepath.Join(dir, "ui"))
	if err := Generate(t.Context(), dir, true); err == nil {
		t.Fatal("accepted link in a domain")
	}
}

func TestSystemInstalledPackages(t *testing.T) {
	dir := systemFixture(t)
	for name, target := range map[string]string{
		"node_modules/tool":               "node_modules/.pnpm/tool@1/node_modules/tool",
		"apps/site/node_modules/@team/ui": "packages/ui",
	} {
		write(t, dir, target+"/package.json", []byte("{}"))
		nodeLink(t, dir, name, filepath.Join(dir, target))
	}
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSystemRejectsMisplacedPackages(t *testing.T) {
	for _, name := range []string{"node_modules", "cmd/shop/link", "apps/site/node_modules/dep/sub", "node_modules/t.go", "node_modules/go.mod", "node_modules/raw.sql", "node_modules/@scope", "node_modules/outside", "node_modules/broken", "node_modules/file", "node_modules/nested"} {
		t.Run(name, func(t *testing.T) {
			dir := systemFixture(t)
			target := filepath.Join(dir, "ui")
			if name == "node_modules/outside" {
				target = t.TempDir()
			}
			write(t, target, "package.json", []byte("{}"))
			switch name {
			case "node_modules/broken":
				target = filepath.Join(dir, "missing")
			case "node_modules/file":
				target = filepath.Join(target, "package.json")
			case "node_modules/nested":
				write(t, target, "go.mod", []byte("module example.org/other\n"))
			}
			nodeLink(t, dir, name, target)
			if err := Generate(t.Context(), dir, true); err == nil {
				t.Fatal("accepted unexpected link")
			}
		})
	}
	for _, file := range []string{"node_modules/pkg/extra.go", "web/node_modules/@team/pkg/extra_test.go", "web/node_modules/pkg/ddl.sql", "web/node_modules/pkg/go.mod"} {
		t.Run(file, func(t *testing.T) {
			dir := systemFixture(t)
			write(t, dir, file, []byte("package extra\n"))
			if err := Generate(t.Context(), dir, true); err == nil {
				t.Fatal("accepted backend source inside node_modules")
			}
		})
	}
}
