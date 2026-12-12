package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
)

func TestInputIsEvidenceOnly(t *testing.T) {
	dir := t.TempDir()
	write := func(k, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, k), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.org/catalog\n")
	for _, tc := range []struct {
		src  string
		want input
	}{
		{"version: 1\ndomain: catalog\n", input{1, "domain", false}},
		{"version: 1\nkind: system\n", input{1, "system", false}},
		{"version: 2\nkind: domain\ndomain: catalog\npostgres: true\nmodule: example.org/catalog\n", input{2, "domain", true}},
		{"version: 2\nkind: domain\ndomain: catalog\nmodule: example.org/wrong\n", input{}},
		{"version: 1\n---\nversion: 2", input{}},
		{"version: 1\nkind: unknown", input{}},
		{"version: 3", input{}},
	} {
		write(".appkit.yml", tc.src)
		got, err := readInput(dir)
		if got != tc.want || (err != nil) != (tc.want == input{}) {
			t.Fatalf("%s => %+v, %v", tc.src, got, err)
		}
		if got.Version == 1 {
			if _, err := archcheck.LoadConfig(dir); err == nil {
				t.Fatal("historical input became eligible for generation")
			}
			p := report{Manifest: got.Version}
			p.compare()
			if !strings.Contains(strings.Join(p.Review, "\n"), "version: 2") {
				t.Fatal(p.Review)
			}
		}
	}
}
