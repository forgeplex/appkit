package viz

import (
	"go/parser"
	"go/token"
	"slices"
	"strings"
	"testing"
)

func TestCatalogCodesMatchRegistry(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "policies.go", `package sample
 import (
  kit "github.com/forgeplex/appkit"
  other "example.org/unrelated"
 )
 func protocolPermissions() []kit.PermissionDecl {
  return []kit.PermissionDecl{
    {Code:"sample.secret.read"}, {Code:"sample:write"}, {Code:""}, {Code:Runtime()},
  }
 }
 var declared = kit.PermissionDecl{Code:"inspect"}
 var unrelated = other.PermissionDecl{Code:"sample:missing"}
 `, 0)
	if err != nil {
		t.Fatal(err)
	}
	repo := new(RepoInfo)
	extractPermissions(&parsedGoFile{pkg: "sample", file: file}, repo, nil, map[string]bool{})
	var codes []string
	for _, p := range repo.Permissions {
		codes = append(codes, p.Code)
	}
	if !slices.Equal(codes, []string{"sample.secret.read", "sample:write", "inspect"}) {
		t.Fatalf("declared codes %q", codes)
	}
}

const scopedTables = `CREATE TABLE x.orders (tenant_id text);
CREATE TABLE x.lines(tenant_id text);
CREATE TABLE x.other(tenant_id text);`

const scopedLoop = `DO $setup$
DECLARE item text;
BEGIN
 FOREACH item IN ARRAY ARRAY['orders',
    'lines'] LOOP
   EXECUTE format('DROP TRIGGER IF EXISTS %I_check ON "x".%I', item, item);
   EXECUTE format('ALTER TABLE "x".%I ENABLE ROW LEVEL SECURITY', item);
   EXECUTE format('ALTER TABLE x.%I FORCE ROW LEVEL SECURITY', item);
   EXECUTE format(
       'CREATE POLICY tenant ON x.%I USING (tenant_id = current_user)',item);
 END LOOP;
END
$setup$;`

func TestStaticRLSLoop(t *testing.T) {
	for _, tt := range []struct {
		name, sql     string
		enable, force bool
	}{
		{"literal tables", scopedLoop, true, true},
		{"anonymous tag", strings.ReplaceAll(scopedLoop, "$setup$", "$$"), true, true},
		{"different schema", strings.ReplaceAll(scopedLoop, `"x".%I`, `"y".%I`), false, true},
		{"later disable", scopedLoop + `ALTER TABLE x.orders DISABLE ROW LEVEL SECURITY;
  ALTER TABLE x.orders NO FORCE ROW LEVEL SECURITY;`, false, false},
		{"other table disable", scopedLoop + `ALTER TABLE y.orders DISABLE ROW LEVEL SECURITY;`, true, true},
		{"missing force", strings.ReplaceAll(scopedLoop, "ALTER TABLE x.%I FORCE", "ALTER TABLE x.%I NO FORCE"), true, false},
		{"dynamic names", strings.Replace(scopedLoop, "'orders'", "current_table", 1), false, false},
		{"wrong argument", strings.ReplaceAll(scopedLoop, ", item);", ", another);"), false, false},
		{"conditional", strings.NewReplacer("LOOP\n   EXECUTE", "LOOP\n   IF false THEN EXECUTE", "END LOOP;", "END IF; END LOOP;").Replace(scopedLoop), false, false},
		{"not executed", strings.Replace(scopedLoop, "DO $setup$", "CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql AS $setup$", 1), false, false},
		{"comment", "/* " + scopedLoop + " */", false, false},
		{"nested comment", "/* /* */ ;ALTER TABLE x.orders ENABLE ROW LEVEL SECURITY; */", false, false},
		{"quoted identifier", `SELECT 1 AS ";ALTER TABLE x.orders ENABLE ROW LEVEL SECURITY;";`, false, false},
		{"quoted placeholder", strings.Replace(scopedLoop, `x.%I FORCE`, `x."%I" FORCE`, 1), false, false},
		{"exit loop", strings.Replace(scopedLoop, `END LOOP`, `EXIT; END LOOP`, 1), false, false},
		{"nonliteral body", strings.Replace(scopedLoop, "'ALTER TABLE x.%I FORCE ROW LEVEL SECURITY'", "get_ddl()", 1), false, false},
		{"mismatched loop variable", strings.Replace(scopedLoop, "FOREACH item", "FOREACH next", 1), false, false},
		{"empty list member", strings.Replace(scopedLoop, "'lines'", "''", 1), false, false},
		{"disable after force", scopedLoop + `ALTER TABLE IF EXISTS ONLY "x".orders DISABLE ROW LEVEL SECURITY;`, false, true},
		{"escaped literal", `SELECT E'\';ALTER TABLE x.orders ENABLE ROW LEVEL SECURITY;';`, false, false},
		{"literal SQL", `SELECT 'ALTER TABLE x.orders ENABLE ROW LEVEL SECURITY';`, false, false},
		{"unrelated schema", `ALTER TABLE y.orders ENABLE ROW LEVEL SECURITY;`, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tables := parseSQLTables(scopedTables+tt.sql, "x", "migration")
			if len(tables) != 3 {
				t.Fatalf("tables %v", tables)
			}
			for _, r := range tables {
				if r.Name == "orders" && (r.EnableRLS != tt.enable || r.ForceRLS != tt.force) {
					t.Errorf("orders enable=%v force=%v", r.EnableRLS, r.ForceRLS)
				}
				if r.Name == "lines" && (tt.sql == scopedLoop || tt.name == "later disable") && (!r.EnableRLS || !r.ForceRLS) {
					t.Errorf("lines %+v", r)
				}
				if r.Name == "other" && (r.EnableRLS || r.ForceRLS) {
					t.Errorf("unlisted table %+v", r)
				}
			}
		})
	}
}

func TestSchemaIdentity(t *testing.T) {
	tables := parseSQLTables(`
 CREATE TABLE x.orders(tenant_id text) PARTITION BY LIST (tenant_id);
 CREATE TABLE y.orders(id integer);
 CREATE TABLE "x"."Orders"(tenant_id text);
 CREATE TABLE "x".east PARTITION OF x.orders FOR VALUES IN ('east');
 ALTER TABLE X.ORDERS ENABLE ROW LEVEL SECURITY;
 ALTER TABLE ONLY orders FORCE ROW LEVEL SECURITY;
 ALTER TABLE y.orders ADD COLUMN tenant_id text;
 ALTER TABLE y.orders ADD CONSTRAINT fk FOREIGN KEY(id) REFERENCES x.customer(id);
 CREATE INDEX by_id ON y.orders(id);
 `, "x", "migration")
	if len(tables) != 3 {
		t.Fatalf("tables %+v", tables)
	}
	for _, tbl := range tables {
		if !tbl.HasTenantID {
			t.Errorf("tenant column missing %+v", tbl)
		}
		switch tbl.Schema + "." + tbl.Name {
		case "x.orders":
			if !tbl.EnableRLS || !tbl.ForceRLS || tbl.PartitionCount != 1 || len(tbl.ForeignKeys) != 0 || tbl.IndexCount != 0 {
				t.Errorf("default %+v", tbl)
			}
		case "y.orders":
			if tbl.EnableRLS || tbl.ForceRLS || tbl.IndexCount != 1 || tbl.PartitionCount != 0 || !slices.Equal(tbl.ForeignKeys, []ForeignKey{{Column: "id", RefTable: "customer", RefColumn: "id"}}) {
				t.Errorf("second %+v", tbl)
			}
		case "x.Orders":
			if tbl.EnableRLS || tbl.ForceRLS || tbl.IndexCount != 0 || tbl.PartitionCount != 0 {
				t.Errorf("quoted %+v", tbl)
			}
		default:
			t.Errorf("unexpected %+v", tbl)
		}
	}
}
