package viz

import (
	"os"
	"path/filepath"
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
