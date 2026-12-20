package boundary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func projectsCheckout(t *testing.T) string {
	t.Helper()
	root := nestedCheckout(t, "apps/api")
	if err := os.Rename(checkout(t), filepath.Join(root, "jobs")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestProtectedProjectSet(t *testing.T) {
	a, b := projectsCheckout(t), projectsCheckout(t)
	const list = "jobs,apps/api"
	for _, setting := range []string{"", "jobs", "jobs,jobs", "jobs,apps/api,extra", "jobs,../apps/api", "jobs, apps/api", "jobs,apps/./api", "jobs,apps/api,"} {
		if r, e := CompareProjects(ctx, a, b, setting); e == nil || r.Digest != "" {
			t.Fatalf("accepted %q: %+v %v", setting, r, e)
		}
	}
	write(t, b, "jobs/internal/alpha/logic.go", "package alpha\nconst Added=1\n")
	write(t, b, "apps/api/internal/alpha/logic.go", "package alpha\nconst Added=2\n")
	if r, e := CompareProjects(ctx, a, b, list); e != nil || r.Require("") != nil {
		t.Fatalf("ordinary changes: %+v %v", r, e)
	}
	var digest string
	for _, dir := range []string{"jobs", "apps/api"} {
		write(t, b, dir+"/go.mod", strings.Replace(mod, "v0.19.0", "v0.18.0", 1))
		r, e := CompareProjects(ctx, a, b, list)
		if e != nil || r.Require(digest) == nil || !strings.Contains(strings.Join(r.Changes, "\n"), "应用 \""+dir+"\" go.mod") {
			t.Fatalf("missing change %s: %+v %v", dir, r, e)
		}
		digest = r.Digest
	}
	sorted, e := CompareProjects(ctx, a, b, "apps/api,jobs")
	if e != nil || sorted.Require(digest) != nil {
		t.Fatalf("order changed report: %+v %v", sorted, e)
	}
	write(t, b, ".github/workflows/ci.yml", "name: replacement\n")
	r, e := CompareProjects(ctx, a, b, list)
	if e != nil || r.Require(digest) == nil || !strings.Contains(strings.Join(r.Changes, "\n"), "仓库 .github/workflows/ci.yml") {
		t.Fatalf("missing workflow: %+v %v", r, e)
	}
	write(t, b, "jobs/internal/alpha/logic.go", "package alpha\n//nolint:example\n")
	waived, e := CompareProjects(ctx, a, b, list)
	if e != nil || waived.Require(r.Digest) == nil || !strings.Contains(strings.Join(waived.Changes, "\n"), "例外 应用 \"jobs\"") {
		t.Fatalf("missing waiver: %+v %v", waived, e)
	}
	if clean, e := CompareProjects(ctx, b, a, list); e != nil || !strings.Contains(strings.Join(clean.Inventory, "\n"), "例外 应用 \"jobs\"") {
		t.Fatalf("missing inventory: %+v %v", clean, e)
	}
}

func TestProtectedProjectsFailClosed(t *testing.T) {
	base := projectsCheckout(t)
	const list = "apps/api,jobs"
	for name, change := range map[string]func(string){
		"extra": func(b string) { write(t, b, "other/.appkit.yml", decl) },
		"missing": func(b string) {
			if err := os.Remove(filepath.Join(b, "jobs/.appkit.yml")); err != nil {
				t.Fatal(err)
			}
		},
		"changed": func(b string) { write(t, b, "jobs/.appkit.yml", "invalid: [\n") },
		"link": func(b string) {
			if err := os.Symlink("README", filepath.Join(b, "jobs/link")); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := projectsCheckout(t)
			change(b)
			if r, e := CompareProjects(ctx, base, b, list); e == nil || r.Digest != "" {
				t.Fatalf("unexpected report %+v %v", r, e)
			}
		})
	}
	for _, names := range []string{"jobs,apps/api,apps/api/nested", "apps/api,jobs,."} {
		b := projectsCheckout(t)
		nested := "apps/api/nested"
		if strings.HasSuffix(names, ",.") {
			nested = "."
		}
		write(t, b, nested+"/.appkit.yml", decl)
		if _, e := projectDirs(b, names); e == nil {
			t.Fatal("overlapping applications", names)
		}
	}
}
