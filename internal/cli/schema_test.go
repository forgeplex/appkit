package cli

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
	yml := "version: 2\nkind: domain\npostgres: true\ndomain: rbac\nmodule: github.com/forgeplex/rbac\n"
	if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSchemaWithoutPostgresDoesNotConnect(t *testing.T) {
	dir := writeDomainRepo(t)
	cfg := filepath.Join(dir, ".appkit.yml")
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(b), "postgres: true", "postgres: false", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_DATABASE_URL", "invalid")
	if err := runSchema([]string{"-dir", dir, "-check"}); err != nil {
		t.Fatal(err)
	}
	if err := runSchema([]string{"-dir", dir}); err == nil || !strings.Contains(err.Error(), "无数据库域") {
		t.Fatalf("no db: %v", err)
	}
}

func TestSchemaCheckRequiresDatabaseBeforeDocsAreAdopted(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	if err := runSchema([]string{"-dir", writeDomainRepo(t), "-check"}); err == nil || !strings.Contains(err.Error(), "连接串") {
		t.Fatalf("missing DSN: %v", err)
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
		{"-mode", "schema"}, {"-mode", "auto"}, {"-mode", "unknown"}, {"-mode", "logical-template"}, {"-timeout", "0"}, {"extra"},
	} {
		if err := runSchema(append([]string{"-dir", dir, "-check"}, flags...)); err == nil {
			t.Errorf("invalid arguments accepted: %v", flags)
		}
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
	args := []string{"-dir", dir, "-dsn", dsn}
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

func TestSchemaCheckReplaysWithoutDocs(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("TEST_DATABASE_URL 未设置")
	}
	dir := writeDomainRepo(t)
	mig := filepath.Join(dir, "db", "migrations")
	if err := os.MkdirAll(mig, 0700); err != nil {
		t.Fatal(err)
	}
	sql := filepath.Join(mig, "0001.sql")
	args := []string{"-dir", dir, "-check"}
	// Migration replay must not require that the optional documentation
	// renderer understand every kind of PostgreSQL relation.
	if err := os.WriteFile(sql, []byte("CREATE TABLE rbac.entries (id bigint) PARTITION BY HASH (id);CREATE TABLE rbac.entries_0 PARTITION OF rbac.entries FOR VALUES WITH (MODULUS 1, REMAINDER 0);"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSchema(args); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sql, []byte("ALTER TABLE rbac.missing ADD COLUMN id bigint;"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runSchema(args); err == nil || !strings.Contains(err.Error(), "db/migrations") {
		t.Fatalf("invalid migration: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "db", "SCHEMA.md")); !os.IsNotExist(err) {
		t.Fatalf("unexpected docs: %v", err)
	}
}
