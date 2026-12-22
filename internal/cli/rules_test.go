package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/scaffold"
)

func TestRulesIndex(t *testing.T) {
	var out bytes.Buffer
	if err := describeRules([]string{"-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var rules []archcheck.Rule
	if err := json.Unmarshal(out.Bytes(), &rules); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rules {
		if r.ID == "" || seen[r.ID] || r.Title == "" || r.Location == "" || r.Fix == "" || r.Example == "" || r.Mechanism == "" {
			t.Fatalf("invalid rule %+v", r)
		}
		seen[r.ID] = true
		path, name, ok := strings.Cut(r.Evidence, "#")
		if !ok || !strings.HasSuffix(path, "_test.go") || !strings.HasPrefix(name, "Test") || r.Limit == "" {
			t.Fatalf("invalid evidence %+v", r)
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("../..", path), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, decl := range file.Decls {
			if f, ok := decl.(*ast.FuncDecl); ok && f.Recv == nil && f.Name.Name == name {
				found = true
			}
		}
		if !found {
			t.Errorf("%s missing %s", r.ID, r.Evidence)
		}
		if _, err := os.Stat(filepath.Join("../..", r.ADR)); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := describeRules([]string{"-json", r.ID}, &out); err != nil {
			t.Fatal(err)
		}
		var one []archcheck.Rule
		if err := json.Unmarshal(out.Bytes(), &one); err != nil || len(one) != 1 || one[0] != r {
			t.Fatalf("%v %s", err, out.String())
		}
	}
	for i := 1; i <= 21; i++ {
		if !seen[fmt.Sprintf("AK%03d", i)] {
			t.Errorf("missing rule %d", i)
		}
	}
	if describeRules([]string{"AK999"}, &out) == nil {
		t.Fatal("empty index or unknown ID accepted")
	}
}

func TestCheckReport(t *testing.T) {
	dir := t.TempDir()
	check := func(want string) {
		t.Helper()
		var out bytes.Buffer
		err := checkProject([]string{"-dir", dir, "-json"}, &out)
		var ds []diagnostic
		if e := json.Unmarshal(out.Bytes(), &ds); e != nil {
			t.Fatalf("%v %s", e, out.String())
		}
		if want == "" {
			if err != nil || len(ds) != 0 {
				t.Fatalf("unexpected %v %s", err, out.String())
			}
			return
		}
		for _, d := range ds {
			if d.Rule.ID == want && err != nil && d.Severity == "error" && d.Reason != "" && d.File != "" && d.Line > 0 {
				return
			}
		}
		t.Fatalf("want %s, got %v %s", want, err, out.String())
	}
	check(archcheck.Declaration)
	if err := scaffold.System(scaffold.Options{Name: "shop", Module: "example.org/shop", Dir: dir, WorkflowRef: agentWorkflowRef}, nil); err != nil {
		t.Fatal(err)
	}
	check("")
	if err := os.MkdirAll(filepath.Join(dir, "internal", "misc"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "internal", "misc", "misc.go"), []byte("package misc\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check(archcheck.Assembly)
	if err := os.MkdirAll(filepath.Join(dir, "db", "queries"), 0755); err != nil {
		t.Fatal(err)
	}
	check(archcheck.Layout)
}

func TestCheckSharedTablesAdvice(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, AppkitVersion: Version()}, nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".appkit.yml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte("\nsharedTables: [items]\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := checkProject([]string{"-dir", dir}, &out); err != nil || !strings.Contains(out.String(), "[AK020 advice] [shared-tables]") {
		t.Fatalf("text: %v %s", err, out.String())
	}
	out.Reset()
	if err := checkProject([]string{"-dir", dir, "-json"}, &out); err != nil {
		t.Fatalf("json: %v %s", err, out.String())
	}
	var ds []diagnostic
	if err := json.Unmarshal(out.Bytes(), &ds); err != nil {
		t.Fatal(err)
	}
	for _, d := range ds {
		if d.Rule.ID == archcheck.SharedTables && d.Severity == "advice" && d.File == ".appkit.yml" && strings.Contains(d.Reason, "[shared-tables]") {
			return
		}
	}
	t.Fatalf("missing sharedTables advice: %s", out.String())
}

func TestCheckBusinessErrorAdvice(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, AppkitVersion: Version()}, nil); err != nil {
		t.Fatal(err)
	}
	contract := filepath.Join(dir, assembly.APIFile)
	if err := os.Remove(filepath.Join(dir, "contract/catalog.appkit")); err != nil {
		t.Fatal(err)
	}
	catalog := []byte("version: 1\noperations: []\n")
	catalog = append(catalog, []byte("\nerrors:\n  - {code: CATALOG_NOT_FOUND, status: 404, message: not found}\n")...)
	if err := os.WriteFile(contract, catalog, 0644); err != nil {
		t.Fatal(err)
	}
	if err := assembly.Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	const rel = "internal/catalog/sample.go"
	src := []byte(`package catalog
import errpkg "github.com/forgeplex/appkit/apperr"
func missing() error {
    return errpkg.New("SAMPLE_UNLISTED",400,"do not log this")
}
`)
	if err := os.WriteFile(filepath.Join(dir, rel), src, 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := checkProject([]string{"-dir", dir}, &out); err != nil || !strings.Contains(out.String(), rel+":4: [AK021 advice]") || strings.Contains(out.String(), "do not log this") {
		t.Fatalf("text: %v %s", err, out.String())
	}
	check := func(blocking bool) string {
		t.Helper()
		out.Reset()
		err := checkProject([]string{"-dir", dir, "-json"}, &out)
		if (err != nil) != blocking || strings.Contains(out.String(), "do not log this") {
			t.Fatalf("json: %v %s", err, out.String())
		}
		var ds []diagnostic
		if err := json.Unmarshal(out.Bytes(), &ds); err != nil {
			t.Fatal(err)
		}
		count, drift := 0, false
		for _, d := range ds {
			if d.Rule.ID == archcheck.Assembly && d.Severity == "error" {
				drift = true
			}
			if d.Rule.ID != archcheck.ErrorCodes {
				continue
			}
			if d.Severity != "advice" || d.File != rel || d.Line != 4 || d.Rule.Fix == "" || d.ErrorCode == nil || d.ErrorCode.Kind != "undeclared" || d.ErrorCode.Code != "SAMPLE_UNLISTED" || d.ErrorCode.Status != 400 {
				t.Fatal(out.String())
			}
			count++
		}
		if count != 1 || drift != blocking {
			t.Fatal(out.String())
		}
		return out.String()
	}
	if check(false) != check(false) {
		t.Fatal("unstable JSON")
	}
	for name, want := range map[string][]byte{contract: catalog, filepath.Join(dir, rel): src} {
		if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("modified %s: %v", name, err)
		}
	}
	// Alter the input without regenerating. Existing drift must still block.
	if err := os.WriteFile(contract, bytes.ReplaceAll(catalog, []byte("not found"), []byte("changed")), 0644); err != nil {
		t.Fatal(err)
	}
	check(true)
}
