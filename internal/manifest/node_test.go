package manifest

import "testing"

func TestInstalledPackageImports(t *testing.T) {
	p := Project{Kind: "system", Module: "example.org/shop"}
	for _, path := range []string{"node_modules", "node_modules/ui", "apps/site/node_modules/ui", "apps/Node_Modules/ui/lib"} {
		if p.AllowsImport(p.Module + "/" + path) {
			t.Errorf("allowed local dependency tree %q", path)
		}
	}
	if !p.AllowsImport(p.Module + "/internal/node_modules_report") {
		t.Error("blocked unrelated local package")
	}
}
