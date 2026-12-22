package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
)

func TestMigrateSyntaxFlags(t *testing.T) {
	for _, flags := range [][]string{{"-migrate-syntax=false"}, {"-migrate-syntax", "-apply="}, {"-check", "-migrate-syntax"}, {"-migrate-syntax", "-fmt"}, {"-migrate-syntax", "-inspect-migration"}, {"-migrate-syntax", "extra"}} {
		if err := runGen(append([]string{"app", "-dir", t.TempDir()}, flags...)); err == nil || !strings.Contains(err.Error(), "gen app -migrate-syntax") {
			t.Fatal(flags, err)
		}
	}
}

func TestLocalServiceMigrationCLI(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "contract"), 0755); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{
		".appkit.yml":    "version: 2\nkind: domain\ndomain: catalog\nmodule: example.org/catalog\npostgres: true\n",
		assembly.APIFile: "version: 1\noperations: []\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runGen([]string{"app", "-dir", dir}); err != nil {
		t.Fatal(err)
	}
	preview, err := assembly.PlanSyntaxMigration(t.Context(), dir)
	if err != nil || preview.Digest == "" {
		t.Fatal(err)
	}
	run := func(digest string) error {
		return runGen([]string{"app", "-dir", dir, "-migrate-syntax", "-apply", digest})
	}
	if err := run("stale"); err == nil || !strings.Contains(err.Error(), "plan changed") {
		t.Fatal(err)
	}
	if err := run(preview.Digest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, assembly.APIFile)); !os.IsNotExist(err) {
		t.Fatal("legacy file remains", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "contract/catalog.appkit")); err != nil {
		t.Fatal(err)
	}
	if err := run(preview.Digest); err != nil {
		t.Fatal(err)
	}
}
