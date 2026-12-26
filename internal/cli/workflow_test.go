package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIExplicitWorkflowRefIsOffline(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".appkit.yml"), []byte("version: 2\nkind: domain\ndomain: sample\nmodule: example.org/sample\npostgres: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSync([]string{"-dir", root, "-workflow-ref", agentWorkflowRef}); err != nil {
		t.Fatalf("direct sync explicit ref: %v", err)
	}
	if err := runSync([]string{"-dir", root, "-workflow-ref", agentWorkflowRef, "-check"}); err != nil {
		t.Fatalf("direct sync check explicit ref: %v", err)
	}
	generated := filepath.Join(t.TempDir(), "sample")
	if err := runNew([]string{"domain", "sample", "-dir", generated, "-workflow-ref", agentWorkflowRef}); err != nil {
		t.Fatalf("direct new explicit ref: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(generated, ".github/workflows/ci.yml"))
	if err != nil || !strings.Contains(string(content), "@"+agentWorkflowRef) {
		t.Fatalf("direct new did not pin workflow: %s %v", content, err)
	}
}
