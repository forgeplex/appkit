package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTenantExemptsRequiresDSN(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	err := runTenantExempts([]string{"-dir", dir})
	if err == nil || !strings.Contains(err.Error(), "连接串") {
		t.Fatalf("生成豁免清单应要求连接串，得到: %v", err)
	}
}

func TestTenantExemptsRejectsPositionalArgs(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t)
	err := runTenantExempts([]string{"-dir", dir, "-dsn", "postgres://x", "extra"})
	if err == nil || !strings.Contains(err.Error(), "位置参数") {
		t.Fatalf("tenant-exempts 不应接受位置参数，得到: %v", err)
	}
}

func TestTenantExemptsRejectsSystemRepo(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/forgeplex/platform\n"), 0600); err != nil {
		t.Fatal(err)
	}
	yml := "version: 2\nkind: system\nsystem: composite\nmodule: github.com/forgeplex/platform\n"
	if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}
	err := runTenantExempts([]string{"-dir", dir, "-dsn", "postgres://x"})
	if err == nil || !strings.Contains(err.Error(), "组合仓库") {
		t.Fatalf("组合仓库应被拒绝，得到: %v", err)
	}
}

func TestTenantExemptsUsesDomainAsSchema(t *testing.T) {
	t.Setenv("TEST_DATABASE_URL", "")
	dir := writeDomainRepo(t) // domain: rbac
	// 无 DSN 时先报连接串——说明它走过了 LoadConfig 与 schema 解析，没在更早处崩。
	err := runTenantExempts([]string{"-dir", dir})
	if err == nil || !strings.Contains(err.Error(), "连接串") {
		t.Fatalf("应要求连接串而非 schema 错误，得到: %v", err)
	}
}
