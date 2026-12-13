package viz

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSchemaUsesMigrationsEvenWhenOldOutputRemains(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "db")
	if err := os.MkdirAll(filepath.Join(base, "migrations"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, stmt := range map[string]string{
		"migrations/0001_create.sql": "CREATE TABLE sample.current_table (id bigint PRIMARY KEY);",
		"schema.sql":                 "CREATE TABLE sample.retired_table (id bigint PRIMARY KEY);",
	} {
		if err := os.WriteFile(filepath.Join(base, file), []byte(stmt), 0600); err != nil {
			t.Fatal(err)
		}
	}
	migrations, tables, _ := scanSchemaDir(dir, "sample")
	if len(migrations) != 1 || len(tables) != 1 || tables[0].Name != "current_table" {
		t.Fatalf("migrations=%v tables=%v", migrations, tables)
	}
}

func TestMigrationLintReportsSchemaAndFiltersByOwner(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "store")
	if err := os.MkdirAll(filepath.Join(dir, "db", "migrations"), 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{
		".appkit.yml":                  "version: 2\nkind: domain\ndomain: catalog\nmodule: example.com/catalog\npostgres: true\n",
		"db/migrations/001_tables.sql": scopedTables + `CREATE TABLE y.orders (tenant_id text); ALTER TABLE y.orders FORCE ROW LEVEL SECURITY;`,
		"db/migrations/002_enable.sql": scopedLoop + `ALTER TABLE x.other ENABLE ROW LEVEL SECURITY;`,
		"db/migrations/003_revoke.sql": `ALTER TABLE x.orders NO FORCE ROW LEVEL SECURITY;`,
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := ScanWorkspace(root)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Summary.RLSTableCount != 3 {
		t.Fatalf("FORCE alone does not enable RLS: %+v", snap.Summary)
	}
	report := BuildUnifiedLintReport(snap, LintOptions{Repos: []string{"catalog"}, Categories: []string{"rls"}})
	want := map[string]string{"x.orders": "rls-missing-force", "x.other": "rls-missing-force", "y.orders": "rls-missing-enable"}
	for _, issue := range report.Issues {
		if issue.Domain != "catalog" || issue.Repo != "store" || want[issue.Target] != issue.Rule || !strings.Contains(issue.Fix, "appkit schema -check") {
			t.Errorf("unexpected finding %+v", issue)
		}
		delete(want, issue.Target)
	}
	if len(want) > 0 {
		t.Fatalf("missing findings %v", want)
	}
}
