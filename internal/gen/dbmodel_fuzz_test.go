package gen

import (
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/contract/wire"
)

func FuzzParseMigrationTables(f *testing.F) {
	f.Add(`CREATE TABLE items (id uuid PRIMARY KEY, tenant_id text NOT NULL, tags text[] NOT NULL);`)
	f.Add(`CREATE TABLE items (id text PRIMARY KEY, title text); ALTER TABLE items RENAME COLUMN title TO name;`)
	f.Add(`CREATE TABLE items (id serial PRIMARY KEY, amount numeric(12,2)); ALTER TABLE items ALTER COLUMN amount SET DATA TYPE bigint;`)
	f.Add(`CREATE TABLE items (id int PRIMARY KEY, x int[]); ALTER TABLE items DROP COLUMN x;`)
	f.Add(`CREATE TABLE bad (`)
	f.Add(`CREATE TABLE "x""y" ("a" text PRIMARY KEY);`)

	f.Fuzz(func(t *testing.T, sql string) {
		tables, err := ParseMigrationTables("demo", map[string][]byte{"001.sql": []byte(sql)})
		if err != nil {
			return
		}
		// If parsing succeeds, rendered Go model must be syntactically valid Go.
		files, err := RenderDBModelAndInfra("example.com/demo", "demo", true, tables)
		if err != nil {
			return
		}
		for path, content := range files {
			if !strings.HasSuffix(path, ".go") {
				continue
			}
			fset := token.NewFileSet()
			if _, err := parser.ParseFile(fset, path, content, parser.AllErrors); err != nil {
				t.Fatalf("generated %s failed go/parser for SQL %q: %v\n%s", path, sql, err, content)
			}
		}
	})
}

// TestGoRuleParseTagRuleRoundTrip verifies the property that struct tags emitted
// by goRule are always accepted by wire.ParseTagRule across scalar, nullable,
// optional, and nested array combinations (prevents regressions like A-B06).
func TestGoRuleParseTagRuleRoundTrip(t *testing.T) {
	type sampleCase struct {
		name string
		rule wire.Rule
		typ  reflect.Type
	}
	cases := []sampleCase{
		{"required_string", wire.Rule{MinLength: 1, MaxLength: 64}, reflect.TypeFor[string]()},
		{"optional_nullable_string", wire.Rule{Optional: true, Nullable: true, MaxLength: 32}, reflect.TypeFor[*string]()},
		{"optional_nullable_int64", wire.Rule{Optional: true, Nullable: true, Type: "int64", Min: "0", Max: "100"}, reflect.TypeFor[*int64]()},
		{"required_array_with_elem_rule", wire.Rule{MinItems: 1, MaxItems: 10, Items: &wire.Rule{MinLength: 2, MaxLength: 20}}, reflect.TypeFor[[]string]()},
		{"optional_nullable_array_with_elem_rule", wire.Rule{Optional: true, Nullable: true, MaxItems: 10, Items: &wire.Rule{MaxLength: 20}}, reflect.TypeFor[[]string]()},
		{"enum_string", wire.Rule{Enum: []string{"pending", "done"}}, reflect.TypeFor[string]()},
		{"string_map", wire.Rule{Optional: true, Nullable: true, StringMapBytes: 1024}, reflect.TypeFor[map[string]string]()},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, attrs := goRule(tc.rule, "", fieldDoc{})
			tag := strings.Join(attrs, ",")
			jsonTag := "field"
			if tc.rule.Optional {
				jsonTag += ",omitempty"
			}
			parsed, err := wire.ParseTagRule(tc.typ, jsonTag, tag, "")
			if err != nil {
				t.Fatalf("ParseTagRule(%v, %q) failed: %v", tc.typ, tag, err)
			}
			if parsed.Nullable != tc.rule.Nullable {
				t.Fatalf("Nullable mismatch for tag %q: got %v, want %v", tag, parsed.Nullable, tc.rule.Nullable)
			}
			if tc.rule.Items != nil {
				if parsed.Items == nil {
					t.Fatalf("expected Items rule for tag %q", tag)
				}
				if parsed.Items.MaxLength != tc.rule.Items.MaxLength || parsed.Items.Nullable != tc.rule.Items.Nullable {
					t.Fatalf("Items mismatch for tag %q: got %+v, want %+v", tag, *parsed.Items, *tc.rule.Items)
				}
			}
		})
	}
}
