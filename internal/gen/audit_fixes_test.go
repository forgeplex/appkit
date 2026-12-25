package gen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
)

func TestParseMigrationAlterAndArrays(t *testing.T) {
	tables, err := ParseMigrationTables("shop", map[string][]byte{
		"001.sql": []byte(`
			CREATE TABLE products (
				id text PRIMARY KEY,
				title text,
				price integer NOT NULL DEFAULT 0,
				tags text[] NOT NULL,
				quantities bigint[] NOT NULL,
				flags boolean[]
			);
		`),
		"002.sql": []byte(`
			ALTER TABLE products RENAME COLUMN title TO name;
			ALTER TABLE products ALTER COLUMN name SET NOT NULL;
			ALTER TABLE products ALTER COLUMN price SET DATA TYPE bigint;
			ALTER TABLE products ALTER COLUMN price DROP DEFAULT;
		`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	cols := map[string]DBColumn{}
	for _, c := range tables[0].Columns {
		cols[c.Name] = c
	}
	if _, ok := cols["title"]; ok {
		t.Fatal("renamed column title should not remain")
	}
	if c := cols["name"]; c.GoName != "Name" || c.GoType != "string" || !c.NotNull {
		t.Fatalf("renamed column name = %+v", c)
	}
	if c := cols["price"]; c.GoType != "int64" || c.HasDefault {
		t.Fatalf("altered column price = %+v", c)
	}
	if c := cols["tags"]; c.GoType != "[]string" {
		t.Fatalf("tags = %+v, want []string", c)
	}
	if c := cols["quantities"]; c.GoType != "[]int64" {
		t.Fatalf("quantities = %+v, want []int64", c)
	}
	if c := cols["flags"]; c.GoType != "[]bool" {
		t.Fatalf("flags = %+v, want []bool", c)
	}
}

func TestNullableArrayTagOrderBeforeDive(t *testing.T) {
	r := wire.Rule{
		Optional: true,
		Nullable: true,
		MaxItems: 10,
		Items:    &wire.Rule{MaxLength: 20},
	}
	_, attrs := goRule(r, "", fieldDoc{})
	tag := strings.Join(attrs, ",")
	if !strings.HasPrefix(tag, "nullable,") || strings.Index(tag, "nullable") > strings.Index(tag, "dive") {
		t.Fatalf("nullable must appear before dive, got %q", tag)
	}
}

func TestPaginateAllowsOptionalNullableObjectColumn(t *testing.T) {
	op := Operation{
		Name:   "ListItems",
		Action: "list",
		Input:  map[string]string{},
		Output: []string{"id", "approval"},
		Rules: map[string]wire.Rule{
			"id": {},
			"approval": {
				Optional: true,
				Nullable: true,
				Fields: map[string]wire.Rule{
					"state": {},
				},
			},
		},
	}
	if err := op.paginate(); err != nil {
		t.Fatalf("paginate failed for optional nullable object column: %v", err)
	}
}

func TestContractDSLRejectsOutOfRangeInvokeMiB(t *testing.T) {
	for _, bad := range []string{"0", "65"} {
		src := `package demo
system demo
version 2

type RunRequest {
	id string
}
type RunResponse {
	ok bool
}

service {
	@doc("run")
	@rpc("/run")
	@internalRPC(service)
	@invokeMiB(` + bad + `)
	Run(RunRequest) (RunResponse)
}
`
		if _, _, _, err := parseContractDSL("test.appkit", []byte(src)); err == nil {
			t.Fatalf("@invokeMiB(%s) should have been rejected", bad)
		}
	}
}

func TestContractV2CompatibilityChecksPayloadsAndInvokeMiB(t *testing.T) {
	base := `package demo
system demo
version 2

type PreviewRequest {
	id string
}
type PreviewResponse {
	size int
}

service {
	@doc("preview")
	@rpc("/preview")
	@internalRPC(service)
	@invokeMiB(4)
	Preview(PreviewRequest) (PreviewResponse)
}
`
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	basePath := write("old.appkit", base)
	changedTypePath := write("changed_type.appkit", strings.Replace(base, "size int", "size string", 1))
	if err := CheckContractCompatibility(basePath, changedTypePath); err == nil {
		t.Fatal("expected payload field type change to be flagged as breaking")
	}
	changedMiBPath := write("changed_mib.appkit", strings.Replace(base, "@invokeMiB(4)", "@invokeMiB(2)", 1))
	if err := CheckContractCompatibility(basePath, changedMiBPath); err == nil {
		t.Fatal("expected invokeMiB change to be flagged as breaking")
	}
}

func TestDecodeFieldsDistinguishesNullFromLiteralNullString(t *testing.T) {
	rules := map[string]wire.Rule{
		"note": {Optional: true, Nullable: true},
	}
	nullFields, err := wire.DecodeFields([]byte(`{"note":null}`), rules)
	if err != nil {
		t.Fatal(err)
	}
	if nullFields["note"] != wire.NullValue {
		t.Fatalf("JSON null decoded as %q, want wire.NullValue", nullFields["note"])
	}
	strFields, err := wire.DecodeFields([]byte(`{"note":"null"}`), rules)
	if err != nil {
		t.Fatal(err)
	}
	if strFields["note"] != "null" {
		t.Fatalf(`JSON "null" decoded as %q, want "null"`, strFields["note"])
	}
}
