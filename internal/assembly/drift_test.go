package assembly

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func driftIssues(t *testing.T, dir string) map[string]DriftIssue {
	t.Helper()
	report, err := CheckDrift(t.Context(), dir)
	if err != nil || !report.Complete || report.Error != "" || report.Issues == nil {
		t.Fatalf("incomplete report: %+v %v", report, err)
	}
	again, err := CheckDrift(t.Context(), dir)
	if err != nil || !reflect.DeepEqual(report, again) {
		t.Fatalf("unstable report: %+v %v", again, err)
	}
	index := map[string]DriftIssue{}
	var last string
	for _, d := range report.Issues {
		if d.Path <= last || filepath.IsAbs(d.Path) || d.Line < 1 || d.Message == "" || d.Source == "" || d.Next == "" {
			t.Fatalf("invalid or repeated entry: %+v", d)
		}
		last, index[d.Path] = d.Path, d
	}
	if err := Generate(t.Context(), dir, true); (err == nil) != (len(index) == 0) {
		t.Fatalf("normal -check returned %v for %+v", err, report)
	}
	return index
}

func checkRegenerated(t *testing.T, dir string) {
	t.Helper()
	if err := Generate(t.Context(), dir, false); err != nil {
		t.Fatal(err)
	}
	if issues := driftIssues(t, dir); len(issues) > 0 {
		t.Fatalf("drift after generation: %+v", issues)
	}
}

func TestDriftCombined(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, APIFile, []byte(ops+readOp+writeOp))
	checkRegenerated(t, dir)
	write(t, dir, APIFile, []byte(ops+readOp))
	const missing = "internal/catalog/op_getitem.gen.go"
	const conflict = "cmd/catalogd/main.go"
	if err := os.Remove(filepath.Join(dir, missing)); err != nil {
		t.Fatal(err)
	}
	write(t, dir, conflict, []byte("package main\nfunc main(){}\n"))
	items := driftIssues(t, dir)
	for file, kind := range map[string]string{
		missing: "missing", conflict: "conflict",
		"internal/module/module.go":             "outdated",
		"internal/inbox/op_createitem.gen.go":   "retired",
		"internal/http/op_createitem.gen.go":    "retired",
		"internal/catalog/op_createitem.gen.go": "retired",
		"contract/api/service.gen.go":           "outdated",
		"api/http.gen.md":                       "outdated",
	} {
		if items[file].Kind != kind {
			t.Errorf("want %s for %s, got %+v", kind, file, items[file])
		}
	}
	if items[missing].Source != APIFile || items[conflict].Source != declaration {
		t.Fatalf("wrong source: %+v", items)
	}
	if err := Generate(t.Context(), dir, false); err == nil {
		t.Fatal("overwrote handwritten file")
	}
	if err := os.Rename(filepath.Join(dir, conflict), filepath.Join(t.TempDir(), "handwritten.go")); err != nil {
		t.Fatal(err)
	}
	checkRegenerated(t, dir)
}

func TestDriftEvidence(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, APIFile, []byte(ops+readOp))
	checkRegenerated(t, dir)
	for file, kind := range map[string]string{
		"contract/api/openapi.yaml":          "modified",
		"api/http.gen.md":                    "modified",
		"internal/catalog/op_getitem.gen.go": "modified",
		"internal/http/op_getitem.gen.go":    "different",
		"contract/api/service.gen.go":        "different",
	} {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if kind == "different" {
			b = bytes.Replace(b, []byte("sha256: "), []byte("sha256: x"), 1)
		}
		write(t, dir, file, append(b, []byte("extra\n")...))
		issue := driftIssues(t, dir)[file]
		if issue.Kind != kind || strings.Contains(issue.Next, "appkit gen app") || strings.Contains(issue.Message, "手改") {
			t.Errorf("want %s for %s, got %+v", kind, file, issue)
		}
	}
}

func TestDriftPublishedModule(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, "contract/go.mod", []byte("module example.org/catalog/contract\n"))
	const base = "contract/fixturev2/"
	const source = base + "contract.yaml"
	write(t, dir, source, []byte(published))
	checkRegenerated(t, dir)
	if err := os.Remove(filepath.Join(dir, base+"client.gen.go")); err != nil {
		t.Fatal(err)
	}
	if d := driftIssues(t, dir)[base+"client.gen.go"]; d.Kind != "missing" || d.Source != source {
		t.Fatalf("bad source: %+v", d)
	}
	checkRegenerated(t, dir)
	if err := os.Remove(filepath.Join(dir, source)); err != nil {
		t.Fatal(err)
	}
	const other = base + "openapi.yaml"
	write(t, dir, other, []byte("some: document\n"))
	items := driftIssues(t, dir)
	if items[other].Kind != "conflict" || items[base+"client.gen.go"].Kind != "retired" || items[base+"client.gen.go"].Source != source {
		t.Fatalf("bad retirement: %+v", items)
	}
	if err := os.Rename(filepath.Join(dir, other), filepath.Join(t.TempDir(), "other.yaml")); err != nil {
		t.Fatal(err)
	}
	checkRegenerated(t, dir)
}

func TestDriftSystem(t *testing.T) {
	dir := systemFixture(t)
	checkRegenerated(t, dir)
	write(t, dir, declaration, []byte(strings.ReplaceAll(fleet, "inventory-cli", "export-cli")))
	if err := os.MkdirAll(filepath.Join(dir, "cmd/export-cli"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, "cmd/inventory-cli/program.go"), filepath.Join(dir, "cmd/export-cli/program.go")); err != nil {
		t.Fatal(err)
	}
	items := driftIssues(t, dir)
	if len(items) != 2 || items["cmd/inventory-cli/main.go"].Kind != "retired" || items["cmd/export-cli/main.go"].Kind != "missing" || items["cmd/export-cli/main.go"].Source != declaration {
		t.Fatalf("bad targets: %+v", items)
	}
	checkRegenerated(t, dir)
	if err := os.Remove(filepath.Join(dir, "cmd/export-cli/program.go")); err != nil {
		t.Fatal(err)
	}
	if issue := driftIssues(t, dir)["cmd/export-cli/program.go"]; issue.Kind != "rule" || !strings.Contains(issue.Message, "装配代码") {
		t.Fatalf("lost source policy: %+v", issue)
	}
}

func TestDriftIncomplete(t *testing.T) {
	dir := packageProject(t)
	write(t, dir, APIFile, []byte("version: invalid"))
	want := Generate(t.Context(), dir, true)
	report, err := CheckDrift(t.Context(), dir)
	if want == nil || err == nil || report.Complete || err.Error() != want.Error() || !strings.Contains(report.Error, APIFile) || strings.Contains(report.Error, "invalid") || report.Issues == nil {
		t.Fatalf("lost cause %v: %+v %v", want, report, err)
	}
}

func TestDriftDSLSources(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, declaration, []byte(project))
	const source = "contract/items.appkit"
	write(t, dir, source, []byte(`syntax = "v2"
domain catalog
permission read "读取"
type Key struct { ID string }
type Item struct { ID string Title string }

type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
`))
	checkRegenerated(t, dir)
	if err := os.Remove(filepath.Join(dir, "internal/http/op_getitem.gen.go")); err != nil {
		t.Fatal(err)
	}
	if issue := driftIssues(t, dir)["internal/http/op_getitem.gen.go"]; !strings.HasPrefix(issue.Source, source+":8:") {
		t.Fatalf("wrong operation location: %+v", issue)
	}
	host := systemFixture(t)
	write(t, host, declaration, []byte(strings.Replace(fleet, "commandFlags: true", "commandFlags: true, http: {default: {services: [{service: internal/web, module: host}]}}", 1)))
	write(t, host, "internal/web/site.go", []byte(`package web
import "net/http"
type Handler struct{}
func NewHandler()*Handler{return &Handler{}}
func(*Handler)Ping(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)}`))
	write(t, host, "http/web.appkit", []byte(`syntax = "v2"
@server(adapter: "internal/web")
service Web {
    @public
    @handler Ping
    get /v1/ping
}
`))
	if d := driftIssues(t, host)["cmd/shop/main.go"]; d.Source != declaration || d.Kind != "outdated" {
		t.Fatalf("wrong target source: %+v", d)
	}
	checkRegenerated(t, host)
}

func TestDriftPartial(t *testing.T) {
	dir := packageProject(t)
	checkRegenerated(t, dir)
	const broken = "api/http.gen.md"
	const missing = "internal/module/module.go"
	for _, name := range []string{broken, missing} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, broken), 0755); err != nil {
		t.Fatal(err)
	}
	report, err := CheckDrift(t.Context(), dir)
	if err == nil || report.Complete || !strings.Contains(report.Error, broken) || strings.Contains(report.Error, dir) || len(report.Issues) != 1 || report.Issues[0].Path != missing || report.Issues[0].Kind != "missing" {
		t.Fatalf("partial result: %+v %v", report, err)
	}
}

func TestDriftUnreadableRetirement(t *testing.T) {
	for _, tc := range []struct {
		path             string
		system, blockDir bool
	}{
		{"internal/postgres/isolation.gen.go", false, false},
		{"internal/postgres/lifecycle_item.gen.go", false, false},
		{"internal/catalog/aggregate/item/lifecycle.gen.go", false, false},
		{"internal/http", false, true},
		{deploymentFile, true, false},
		{"cmd/former/main.go", true, false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			fixture, missing := packageProject, "internal/module/module.go"
			if tc.system {
				fixture, missing = systemFixture, "cmd/shop/main.go"
			}
			dir := fixture(t)
			checkRegenerated(t, dir)
			absent := filepath.Join(dir, missing)
			if err := os.Remove(absent); err != nil {
				t.Fatal(err)
			}
			broken := filepath.Join(dir, tc.path)
			if tc.blockDir {
				if err := os.Rename(broken, filepath.Join(t.TempDir(), "saved")); err != nil {
					t.Fatal(err)
				}
				write(t, dir, tc.path, []byte("not a directory"))
			} else if err := os.MkdirAll(broken, 0755); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				report, err := CheckDrift(t.Context(), dir)
				if err == nil || report.Complete || !strings.Contains(report.Error, tc.path) || strings.Contains(report.Error, dir) {
					t.Fatalf("missing or unredacted read error: %+v, %v", report, err)
				}
				if len(report.Issues) != 1 || report.Issues[0].Path != missing || report.Issues[0].Kind != "missing" {
					t.Fatalf("unrelated difference lost: %+v", report)
				}
			}
			// An incomplete report must never relax a normal writer's guards.
			if err := Generate(t.Context(), dir, false); err == nil {
				t.Fatal("accepted unreadable output")
			}
			if _, err := os.Stat(absent); !os.IsNotExist(err) {
				t.Fatalf("unexpected write: %v", err)
			}
		})
	}
}
