package scaffold

import (
	"os"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/ruleset"
)

func TestMaterializedRulesExactContracts(t *testing.T) {
	if os.Getenv(rulesE2EEnv) == "" {
		t.Skip("make test-rules")
	}
	dir := t.TempDir()
	const shared = "github.com/forgeplex/sample-contracts/go"
	const nested = "github.com/forgeplex/domain-bravo/contract"
	mod := "module github.com/forgeplex/domain-alpha\n\ngo 1.27.4\n"
	yaml := "version: 2\nkind: domain\ndomain: alpha\nmodule: github.com/forgeplex/domain-alpha\ncontracts: " + shared + "\npackages:\n"
	for idx, path := range []string{shared, nested} {
		rel := []string{"fixture1", "fixture2"}[idx]
		mod += "require " + path + " v0.1.0\nreplace " + path + " => ./" + rel + "\n"
		yaml += "  - path: " + path + "/catalogv1\n"
		writeFiles(t, dir, map[string]string{rel + "/go.mod": "module " + path + "\n\ngo 1.27.4\n"})
		for _, sub := range []string{"catalogv1", "catalogv1/sub", "catalogv10", "stockv1"} {
			writeFiles(t, dir, map[string]string{rel + "/" + sub + "/lib.go": "package lib\nconst X=1\n"})
		}
	}
	writeFiles(t, dir, map[string]string{".appkit.yml": yaml, "go.mod": mod})
	if _, err := ruleset.SyncPinned(dir, "v0.19.0", strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	file := "internal/alpha/use.go"
	writeFiles(t, dir, map[string]string{file: "package alpha\nimport (a \"" + shared + "/catalogv1\"; b \"" + nested + "/catalogv1\")\nconst Value=a.X+b.X\n"})
	mustCompile(t, dir, "off")
	if out, err := runLinter(t, dir, "off", "golangci"); err != nil {
		t.Fatal(err, out)
	}
	for _, path := range []string{shared, nested} {
		for _, sub := range []string{"catalogv1/sub", "catalogv10", "stockv1"} {
			name := path + "/" + sub
			writeFiles(t, dir, map[string]string{"internal/alpha/use_test.go": "package alpha_test\nimport p \"" + name + "\"\nconst Fixture=p.X\n"})
			out, err := runLinter(t, dir, "off", "golangci")
			if err == nil || !hasLineWith(out, "use_test.go", "depguard") || !strings.Contains(out, name) {
				t.Fatalf("missing depguard rejection of %s: %v\n%s", name, err, out)
			}
		}
	}
}
