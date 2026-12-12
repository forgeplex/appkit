package domainpath

import (
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/tools/go/analysis"
)

func TestProjectVersions(t *testing.T) {
	dir := t.TempDir()
	m := &analysis.Module{Path: "example.org/catalog", Dir: dir}
	for _, tc := range []struct {
		header string
		ok     bool
	}{
		{"version: 1", true},
		{"version: 2\nkind: domain", true},
		{"version: 2\nkind: system", false},
		{"version: 2", false},
		{"version: 3\nkind: domain", false},
	} {
		if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte(tc.header+"\ndomain: catalog\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, component := range []string{"catalog", "postgres"} {
			pass := &analysis.Pass{Module: m, Pkg: types.NewPackage(m.Path+"/internal/"+component, component)}
			if Business(pass) != (tc.ok && component == "catalog") || Postgres(pass) != (tc.ok && component == "postgres") {
				t.Errorf("%s %s scope mismatch", tc.header, component)
			}
		}
	}
}
