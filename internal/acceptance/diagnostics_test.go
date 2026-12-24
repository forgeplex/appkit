package acceptance

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
)

// Exercise the same handwritten response on both input formats. Removing
// generated files must not hide advice, and fixing drift must not fix the
// contract by accident.
func TestDiagnosticReports(t *testing.T) {
	w := newWorkspace(t)
	for _, format := range []string{"yaml", "dsl"} {
		t.Run(format, func(t *testing.T) {
			dir := w.project(t, "catalog", false, false)
			path := filepath.Join(dir, assembly.APIFile)
			spec := readItem
			dsl := format == "dsl"
			if dsl {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(dir, "contract/catalog.appkit")
				spec = `syntax = "v2"
domain catalog
type Key struct { ID string }
type Item struct { ID string Title string }

type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
service catalog {
    @handler GetItem
    get /catalog/v1/items/{id} { id = path.id }
}
`
			}
			if dsl {
				spec += `error CATALOG_NOT_FOUND 404 "missing"
`
			} else {
				spec += "errors:\n  - {code: CATALOG_NOT_FOUND, status: 404, message: missing}\n"
			}
			write(t, path, []byte(spec))
			base := filepath.Join(dir, "internal/catalog/usecase_getitem")
			write(t, base+".go", render(t, "diagnostic.go.tmpl", dsl))
			write(t, base+"_test.go", render(t, "diagnostic_test.go.tmpl", dsl))
			generate := func() {
				t.Helper()
				if err := assembly.Generate(t.Context(), dir, false); err != nil {
					t.Fatal(err)
				}
			}
			generate()
			w.goOK(t, dir, nil, "mod", "tidy")
			request := func() {
				t.Helper()
				w.goOK(t, dir, nil, "test", "-mod=readonly", "-count=1", "-run", "^Test(GetItem|TargetDependencies)$", "./internal/catalog")
			}
			request()
			cfg, err := archcheck.LoadConfig(dir)
			if err != nil {
				t.Fatal(err)
			}
			check := func(wantAdvice bool, missing ...string) {
				t.Helper()
				report, err := assembly.CheckDrift(t.Context(), dir)
				if err != nil || !report.Complete || len(report.Issues) != len(missing) {
					t.Fatalf("drift: %+v %v", report, err)
				}
				for i, name := range missing {
					if d := report.Issues[i]; d.Path != name || d.Kind != "missing" || d.Next == "" {
						t.Fatal(d)
					}
				}
				violations, advice, err := archcheck.RunWithAdvice(dir, cfg)
				if err != nil || (len(violations) > 0) != (len(missing) > 0) {
					t.Fatalf("blocking: %v %v", violations, err)
				}
				found := false
				for _, v := range advice {
					if d := v.ErrorCode; d != nil && d.Code == "SAMPLE_UNLISTED" {
						if d.Kind != "undeclared" || d.Status != 400 || v.File != "internal/catalog/usecase_getitem.go" || v.Line <= 0 {
							t.Fatal(v)
						}
						found = true
					}
				}
				if found != wantAdvice {
					t.Fatalf("unexpected advice: %+v", advice)
				}
				again, err := assembly.CheckDrift(t.Context(), dir)
				if err != nil || !reflect.DeepEqual(report, again) {
					t.Fatal("unstable drift", again, err)
				}
			}
			check(true)
			// The gate must reject the source without changing live responses
			// or requiring regeneration when a domain toggles its policy.
			project := filepath.Join(dir, ".appkit.yml")
			original := read(t, project)
			write(t, project, append(original, []byte("\nerrorCodes: strict\n")...))
			failures, err := archcheck.Run(dir)
			if err != nil || len(failures) != 1 || failures[0].RuleID != archcheck.ErrorCodes ||
				failures[0].ErrorCode == nil || failures[0].ErrorCode.Code != "SAMPLE_UNLISTED" {
				t.Fatalf("strict check: %v %v", failures, err)
			}
			request()
			write(t, project, original)
			check(true)
			lost := []string{"internal/catalog/op_getitem.gen.go", "internal/http/op_getitem.gen.go"}
			for _, name := range lost {
				if err := os.Remove(filepath.Join(dir, name)); err != nil {
					t.Fatal(err)
				}
			}
			check(true, lost...)
			generate()
			check(true)
			if dsl {
				write(t, path, []byte(spec+"error SAMPLE_UNLISTED 400 \"sample\"\n"))
			} else {
				write(t, path, []byte(spec+"  - {code: SAMPLE_UNLISTED, status: 400, message: sample}\n"))
			}
			generate()
			check(false)
			request()
		})
	}
}
