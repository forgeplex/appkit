package assembly

import (
	"strings"
	"testing"
)

func TestRemovedLegacySourcesRejected(t *testing.T) {
	// Removed http.default.contract, legacy YAML .appkit, and v1 .appkit are all rejected.
	const path = "contract/items.appkit"
	for _, old := range []string{
		`version: 1
domain: catalog
permissions: {read: Read}
types:
  Key: {id: {}}
  Result: {title: {}}
operations:
  GetItem: {query: read, input: Key, output: Result, permission: read, resource: items}
`,
		`syntax="v1"
domain catalog
permission read "Read"
type Key {id string}
type Result {title string}
@permission(read) query GetItem(Key) returns (Result) on "items" read
`,
	} {
		dir := t.TempDir()
		write(t, dir, declaration, []byte(project))
		write(t, dir, path, []byte(old))
		if err := FormatSources(t.Context(), dir, false); err == nil {
			t.Fatal("legacy source formatted")
		}
		if _, err := Plan(t.Context(), dir); err == nil {
			t.Fatal("legacy source generated")
		}
		if _, err := InspectMigration(t.Context(), dir, "", "", ""); err == nil {
			t.Fatal("legacy source inspected")
		}
	}
}

func TestFormatCurrentSourcesOnly(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, declaration, []byte(project))
	const one = "contract/items.appkit"
	const two = "contract/types.appkit"
	const src = `syntax="v2" domain catalog permission read "Read" type Service interface { @permission(read) @query GetItem(Key) (Result,error) }`
	const types = `syntax="v2" domain catalog type Key struct { ID string } type Result struct { Title string }`
	const code = "package catalog\nfunc untouched(){}\n"
	const impl = "internal/catalog/logic.go"
	write(t, dir, one, []byte(src))
	write(t, dir, two, []byte("syntax=\"v1\" domain catalog"))
	write(t, dir, impl, []byte(code))
	if err := FormatSources(t.Context(), dir, false); err == nil {
		t.Fatal("accepted mixed syntax")
	}
	if data, _, err := required(dir, one); err != nil || string(data) != src {
		t.Fatal("partial update", err)
	}
	write(t, dir, two, []byte(types))
	if err := FormatSources(t.Context(), dir, true); err == nil || !strings.Contains(err.Error(), one) || !strings.Contains(err.Error(), two) {
		t.Fatal("missing changed paths", err)
	}
	if data, _, err := required(dir, two); err != nil || string(data) != types {
		t.Fatal("check wrote DSL", err)
	}
	for _, check := range []bool{false, true, false} {
		if err := FormatSources(t.Context(), dir, check); err != nil {
			t.Fatal(err)
		}
	}
	if data, _, err := required(dir, impl); err != nil || string(data) != code {
		t.Fatal("formatter changed Go", err)
	}
}
