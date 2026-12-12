package cli

// Unadopted repositories keep the shared-CI opt-in notice. Once adopted,
// domain repositories reconstruct and check the schema docs normally.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDomainRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/forgeplex/rbac\n"), 0600); err != nil {
		t.Fatal(err)
	}
	yml := "version: 2\nkind: domain\ndomain: rbac\nmodule: github.com/forgeplex/rbac\n"
	if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSchemaCheckSkipsUnadopted(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	if err := runSchema([]string{"-dir", dir, "-check"}); err != nil {
		t.Fatalf("未启用的域 schema -check 应跳过，得到: %v", err)
	}
}

func TestSchemaRequiresDSN(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	err := runSchema([]string{"-dir", dir})
	if err == nil || !strings.Contains(err.Error(), "连接串") {
		t.Fatalf("生成 schema 文档应要求连接串，得到: %v", err)
	}
}

func TestSchemaAdoptedIsNotSkipped(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	if err := os.MkdirAll(filepath.Join(dir, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db", "SCHEMA.md"), []byte("adopted"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runSchema([]string{"-dir", dir, "-check"})
	if err == nil || !strings.Contains(err.Error(), "连接串") {
		t.Fatalf("已启用的 schema 文档不能跳过，应继续检查并要求 DSN: %v", err)
	}
}

func TestSchemaModeAndArguments(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	for _, flags := range [][]string{
		{"-mode", "unknown"}, {"-mode", "logical-template"}, {"-timeout", "0"}, {"extra"},
	} {
		if err := runSchema(append([]string{"-dir", dir, "-check"}, flags...)); err == nil {
			t.Errorf("invalid arguments accepted: %v", flags)
		}
	}
	if err := runSchema([]string{"-dir", dir, "-check", "-mode", "schema"}); err != nil {
		t.Fatalf("explicit matching mode should reach unadopted notice: %v", err)
	}
}

func TestSchemaGenerateAndCheckPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置")
	}
	dir := writeDomainRepo(t)
	migrationDir := filepath.Join(dir, "db", "migrations")
	if err := os.MkdirAll(migrationDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migrationDir, "0001.sql"), []byte("CREATE TABLE rbac.probe (id bigint PRIMARY KEY); COMMENT ON TABLE rbac.probe IS 'fixture';"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"-dir", dir, "-dsn", dsn, "-mode", "schema"}
	if err := runSchema(args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(filepath.Join(dir, "db", "SCHEMA.md")); err != nil {
		t.Fatalf("missing SCHEMA.md: %v", err)
	}
	if err := runSchema(append(args, "-check")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "db", "SCHEMA.md"), []byte("drift"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runSchema(append(args, "-check")); err == nil {
		t.Fatal("adopted drift silently skipped")
	}
}
