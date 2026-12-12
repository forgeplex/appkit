package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectCommandsRejectUnmanagedInputs(t *testing.T) {
	for _, cfg := range []string{
		"version: 1\nkind: domain\ndomain: items",
		"version: 1\nkind: system\nsystem: shop",
		"kind: domain\ndomain: items",
		"version: 3\nkind: domain\ndomain: items",
	} {
		dir := t.TempDir()
		original := cfg + "\nmodule: example.com/catalog\n"
		path := filepath.Join(dir, ".appkit.yml")
		if err := os.WriteFile(path, []byte(original), 0644); err != nil {
			t.Fatal(err)
		}
		for name, cmd := range map[string]func() error{
			"check":       func() error { return runCheck([]string{"-dir", dir}) },
			"sync":        func() error { return runSync([]string{"-dir", dir, "-workflow-ref", agentWorkflowRef}) },
			"generate":    func() error { return runGen([]string{"app", "-dir", dir}) },
			"sqlc":        func() error { return runGen([]string{"sqlc", "-dir", dir}) },
			"schema-tool": func() error { return runSchemaTool([]string{"-dir", dir}) },
			"plan":        func() error { return executeAgent("plan", []string{"app", "-dir", dir}, io.Discard, io.Discard) },
		} {
			err := cmd()
			if err == nil || !strings.Contains(err.Error(), "version: 2") {
				t.Errorf("%s accepted or misclassified %q: %v", name, cfg, err)
			}
			b, e := os.ReadFile(path)
			if e != nil || string(b) != original {
				t.Fatalf("%s changed manifest: %v", name, e)
			}
			entries, e := os.ReadDir(dir)
			if e != nil || len(entries) != 1 {
				t.Fatalf("%s wrote files: %v %v", name, entries, e)
			}
		}
	}
}
