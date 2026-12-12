package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/ruleset"
)

func TestMaterializedRulesExactContracts(t *testing.T) {
	if os.Getenv(rulesE2EEnv) == "" {
		t.Skip("make test-rules")
	}
	for _, org := range []string{"github.com/forgeplex", "github.com/exampleorg"} {
		t.Run(org, func(t *testing.T) {
			dir := t.TempDir()
			shared := org + "/sample-contracts/go"
			nested := org + "/domain-bravo/contract"
			mod := "module " + org + "/domain-alpha\n\ngo 1.27.4\n"
			yaml := "version: 2\nkind: domain\ndomain: alpha\nmodule: " + org + "/domain-alpha\ncontracts: " + shared + "\npackages:\n"
			for idx, path := range []string{shared, nested, org + "/domain-alpha/contract"} {
				rel := []string{"fixture1", "fixture2", "contract"}[idx]
				mod += "require " + path + " v0.1.0\nreplace " + path + " => ./" + rel + "\n"
				yaml += "  - path: " + path + "/catalogv1\n"
				writeFiles(t, dir, map[string]string{rel + "/go.mod": "module " + path + "\n\ngo 1.27.4\n"})
				for _, sub := range []string{"catalogv1", "catalogv1/sub", "catalogv10", "stockv1"} {
					writeFiles(t, dir, map[string]string{rel + "/" + sub + "/lib.go": "package lib\nconst X=1\n"})
				}
			}
			writeFiles(t, dir, map[string]string{
				".appkit.yml": yaml, "go.mod": mod,
				"export.go": "package alpha\nimport (a \"" + org + "/domain-alpha/internal/alpha\"; c \"" + org + "/domain-alpha/contract/catalogv1\")\nconst Value=a.Value+c.X\n",
			})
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

		})
	}
}

func TestMaterializedRulesNestedModuleIsolation(t *testing.T) {
	if os.Getenv(rulesE2EEnv) == "" {
		t.Skip("make test-rules")
	}
	dir := t.TempDir()
	const root = "github.com/forgeplex/domain-alpha"
	// Allow Go to resolve the implementation on purpose. Only a depguard
	// diagnostic from the actual nested module counts as a successful rejection.
	writeFiles(t, dir, map[string]string{
		".appkit.yml":            "version: 2\nkind: domain\ndomain: alpha\nmodule: " + root + "\n",
		"go.mod":                 "module " + root + "\n\ngo 1.27.4\n",
		"alpha.go":               "package alpha\nconst X=1\n",
		"internal/alpha/lib.go":  "package alpha\nconst X=2\n",
		"contract/go.mod":        "module " + root + "/contract\n\ngo 1.27.4\nrequire " + root + " v0.1.0\nreplace " + root + " => ..\n",
		"contract/labels/lib.go": "package labels\nconst X=3\n",
		"contract/api.go":        "package contract\nimport p \"" + root + "/contract/labels\"\nconst X=p.X\n",
	})
	if _, err := ruleset.SyncPinned(dir, "v0.19.0", strings.Repeat("a", 40)); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(dir, "contract")
	run := func() (string, error) {
		t.Helper()
		mustCompile(t, nested, "off")
		return runLinter(t, nested, "off", "contract")
	}
	if out, err := run(); err != nil {
		t.Fatalf("own contract package rejected: %v\n%s", err, out)
	}
	writeFiles(t, dir, map[string]string{
		"contract/api.go":             "package contract\nimport p \"" + root + "\"\nconst X=p.X\n",
		"contract/labels/lib_test.go": "package labels_test\nimport p \"" + root + "/internal/alpha\"\nconst Y=p.X\n",
	})
	out, err := run()
	for _, file := range []string{"api.go", "lib_test.go"} {
		if err == nil || !hasLineWith(out, file, "depguard") || !hasLineWith(out, file, root) {
			t.Fatalf("missing nested depguard rejection of %s: %v\n%s", file, err, out)
		}
	}
}
