package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/scaffold"
)

func TestErrorPolicy(t *testing.T) {
	for _, format := range []string{"yaml", "dsl"} {
		t.Run(format, func(t *testing.T) {
			dir := t.TempDir()
			if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, AppkitVersion: Version(), NoDatabase: true}, nil); err != nil {
				t.Fatal(err)
			}
			write := func(name, value string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			base := read(".appkit.yml")
			contract, spec := "contract/catalog.appkit", ""
			if format != "dsl" {
				if err := os.Remove(filepath.Join(dir, contract)); err != nil {
					t.Fatal(err)
				}
				contract, spec = assembly.APIFile, "version: 1\noperations: []\n"
			} else {
				spec = `syntax = "v2"
domain catalog
permission read "读取"
type Key struct { ID string }
type Item struct { ID string Title string }

type Service interface { @permission(read)
    @query GetItem(Key) (Item, error)
}
`
			}
			if format == "dsl" {
				write(contract, spec+`
error SAMPLE_PRESENT 409 "conflict"
error CATALOG_NOT_FOUND 404 "not found"
`)
			} else {
				write(contract, spec+"\nerrors:\n  - {code: SAMPLE_PRESENT, status: 409, message: conflict}\n  - {code: CATALOG_NOT_FOUND, status: 404, message: not found}\n")
			}
			if format == "dsl" {
				write("internal/catalog/usecase_getitem.go", `package catalog
import "context"
func(s *Service) AuthorizeGetItem(ctx context.Context,in GetItemInput)error{return nil}
func(s *Service) getItem(ctx context.Context,in GetItemInput)(GetItemOutput,error){
 return GetItemOutput{ID:in.ID,Title:"sample"},nil
}`)
				write("internal/catalog/usecase_getitem_test.go", `package catalog
import "testing"
func TestGetItem(t *testing.T){
 r,err:=NewService(Dependencies{}).getItem(t.Context(),GetItemInput{ID:"1"})
 if err!=nil||r.ID!="1"{t.Fatal(r,err)}
}`)
			}
			if err := assembly.Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			const source = "internal/catalog/sample.go"
			const header = "package catalog\nimport e \"github.com/forgeplex/appkit/apperr\"\n"
			const call = `_ = e.New("SAMPLE_UNLISTED",400,"redact")`
			const unknown = `_ = e.New(code,400,"redact")`
			const mismatch = `_ = e.New("SAMPLE_PRESENT",404,"redact")`
			fixture := func(lines ...string) {
				write(source, header+"func sample(code string){\n"+strings.Join(lines, "\n")+"\n}\n")
			}
			policy := func(mode string) { write(".appkit.yml", base+"\nerrorCodes: "+mode+"\n") }
			check := func(block bool, want ...string) {
				t.Helper()
				var b bytes.Buffer
				err := checkProject([]string{"-dir", dir, "-json"}, &b)
				if (err != nil) != block || strings.Contains(b.String(), "redact") {
					t.Fatalf("%v %s", err, b.String())
				}
				var ds []diagnostic
				if err := json.Unmarshal(b.Bytes(), &ds); err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, d := range ds {
					if d.Rule.ID != archcheck.ErrorCodes {
						if d.Severity == "error" {
							got = append(got, d.Rule.ID)
						}
						continue
					}
					if d.ErrorCode == nil || d.Line < 1 {
						t.Fatal(d)
					}
					k := d.ErrorCode.Kind
					if k == "status_mismatch" && (d.ErrorCode.Declaration != contract || d.ErrorCode.DeclarationLine < 1 || d.ErrorCode.DeclaredStatus != 409) {
						t.Fatal(d)
					}
					if d.ErrorCode.Baselined {
						k += "*"
					}
					got = append(got, d.Severity+"/"+k)
				}
				if strings.Join(got, " ") != strings.Join(want, " ") {
					t.Fatalf("got %v want %v\n%s", got, want, b.String())
				}
			}
			preview := func() string {
				t.Helper()
				var buf bytes.Buffer
				if err := checkProject([]string{"-dir", dir, "-preview-error-baseline"}, &buf); err != nil {
					t.Fatal(err)
				}
				if !json.Valid(buf.Bytes()) || strings.Contains(buf.String(), "redact") || strings.Contains(buf.String(), "dynamic") {
					t.Fatal(buf.String())
				}
				return buf.String()
			}
			fixture(call, mismatch, unknown)
			check(false, "advice/undeclared", "advice/status_mismatch", "advice/dynamic")
			policy("strict")
			check(true, "error/undeclared", "error/status_mismatch", "advice/dynamic")
			orig := preview()
			if !strings.Contains(orig, "SAMPLE_UNLISTED") || !strings.Contains(orig, "status_mismatch") {
				t.Fatal(orig)
			}
			const file = ".appkit-errors.json"
			policy("baseline")
			check(true, "error/baseline_invalid", "error/undeclared", "error/status_mismatch", "advice/dynamic")
			for _, raw := range []string{
				"null", "{", orig + "[]",
				strings.Replace(orig, `"count": 1`, `"count": -1`, 1),
				strings.Replace(orig, "version", "typo", 1),
				strings.Replace(orig, `"status": 400,`, "", 1),
				strings.Replace(orig, `"status": 400`, `"status": null`, 1),
				strings.Replace(orig, `"count": 1`, `"count": 1, "count": 2`, 1),
				strings.Replace(orig, `"count": 1`, `"count": 1, "Count": 2`, 1),
				strings.Replace(orig, `"version": 1`, `"version": 1, "version": 1`, 1),
			} {
				write(file, raw)
				check(true, "error/baseline_invalid", "error/undeclared", "error/status_mismatch", "advice/dynamic")
			}
			fixture(strings.Replace(call, "400", "0", 1))
			write(file, preview())
			check(false, "advice/undeclared*")
			write(file, orig)
			fixture("", "", call, mismatch, unknown)
			if preview() != orig {
				t.Fatal("movement changed baseline")
			}
			check(false, "advice/undeclared*", "advice/status_mismatch*", "advice/dynamic")
			fixture(call, call, mismatch, unknown)
			check(true, "error/undeclared", "advice/undeclared*", "advice/status_mismatch*", "advice/dynamic")
			if read(file) != orig {
				t.Fatal("automatic growth")
			}
			fixture(unknown)
			check(false, "advice/dynamic")
			write(file, preview())
			fixture(call)
			check(true, "error/undeclared")
			write(source, "package catalog\nfunc (")
			check(true, archcheck.Assembly, "error/scan_failed")
			var buf bytes.Buffer
			if err := checkProject([]string{"-dir", dir, "-preview-error-baseline"}, &buf); err == nil || buf.Len() != 0 {
				t.Fatal("incomplete baseline", err, buf.String())
			}
			fixture(call)
			write(".appkit.yml", base)
			check(false, "advice/undeclared")
			policy("typo")
			check(true, archcheck.Declaration)
			policy("strict")
			write(contract, spec)
			if err := assembly.Generate(t.Context(), dir, false); err != nil {
				t.Fatal(err)
			}
			check(false, "advice/no_catalog", "advice/no_catalog")
			// Isolate the only remaining dynamic call from the sample use case.
			const sample = "internal/catalog/errors.go"
			write(sample, strings.Replace(read(sample), `"CATALOG_NOT_FOUND"`, "apperr.CodeNotFound", 1))
			fixture(unknown)
			check(false, "advice/no_catalog", "advice/dynamic")
		})
	}
}
