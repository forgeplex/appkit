package boundary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func nestedCheckout(t *testing.T, project string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, project)
	if err := os.MkdirAll(filepath.Dir(dir), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(checkout(t), dir); err != nil {
		t.Fatal(err)
	}
	write(t, root, ".github/workflows/ci.yml", "name: protected\n")
	return root
}

func TestNestedProjectBoundary(t *testing.T) {
	const project = "services/api"
	a, b := nestedCheckout(t, project), nestedCheckout(t, project)
	write(t, b, "web/index.html", "ordinary change")
	write(t, b, project+"/internal/alpha/logic.go", "package alpha\nconst value = 2\n")
	same, err := Compare(ctx, a, b)
	if err != nil || same.Require("") != nil {
		t.Fatalf("ordinary change: %v %v", same, err)
	}

	check := func(want, stale string) string {
		t.Helper()
		diff, err := Compare(ctx, a, b)
		if err != nil || diff.Require(stale) == nil || diff.Require(diff.Digest) != nil ||
			!strings.Contains(strings.Join(diff.Changes, "\n"), want) {
			t.Fatalf("expected independent approval for %q: %v %v", want, diff, err)
		}
		return diff.Digest
	}
	if err := os.Remove(filepath.Join(b, ".github/workflows/ci.yml")); err != nil {
		t.Fatal(err)
	}
	first := check(".github/workflows/ci.yml", "")
	write(t, b, "services/go.work", "go 1.27.0\nuse ./api\n")
	second := check("services/go.work", first)
	write(t, b, project+"/go.mod", strings.Replace(mod, "v0.19.0", "v0.18.0", 1))
	check("v0.18.0", second)
}

func TestBoundaryRejectsAmbiguousProject(t *testing.T) {
	base := nestedCheckout(t, "server")
	for _, extra := range []string{".appkit.yml", "other/.appkit.yml", "server/sub/.appkit.yml"} {
		t.Run(extra, func(t *testing.T) {
			b := nestedCheckout(t, "server")
			write(t, b, extra, decl)
			if _, err := Compare(ctx, base, b); err == nil {
				t.Fatal("accepted a second declaration")
			}
		})
	}
	for _, bad := range []string{t.TempDir(), checkout(t), nestedCheckout(t, "moved")} {
		if _, err := Compare(ctx, base, bad); err == nil {
			t.Fatal("accepted missing or moved declaration")
		}
	}
}

func TestNestedProjectRejectsLinkOutsideModule(t *testing.T) {
	a, b := nestedCheckout(t, "server"), nestedCheckout(t, "server")
	if err := os.Symlink("server", filepath.Join(b, "alias")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Compare(ctx, a, b); err == nil {
		t.Fatal("accepted a link in the repository")
	}
}

func TestIndependentCheckoutRejectsInstalledPackages(t *testing.T) {
	a, b := checkout(t), checkout(t)
	write(t, b, "packages/ui/package.json", "{}")
	if err := os.Mkdir(filepath.Join(b, "node_modules"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../packages/ui", filepath.Join(b, "node_modules", "ui")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if _, err := Compare(ctx, a, b); err == nil || !strings.Contains(err.Error(), "node_modules/ui") {
		t.Fatalf("expected link rejection, got %v", err)
	}
}
