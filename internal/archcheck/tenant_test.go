package archcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfflineTenantEvidence(t *testing.T) {
	const table = `CREATE TABLE "catalog"."items" (price numeric(9,2), tenant_id text NOT NULL, id text);`
	const index = `CREATE INDEX lookup ON catalog.items (tenant_id, id);`
	for _, tc := range []struct {
		name, first, later, problem string
		pending                     bool
	}{
		{"prefix", table, index, "", false},
		{"quoted", table, `CREATE UNIQUE INDEX IF NOT EXISTS lookup ON "catalog".items USING btree ("tenant_id" DESC, id);`, "", false},
		{"primary", `CREATE TABLE items(id text, "tenant_id" text, CONSTRAINT pk PRIMARY KEY(tenant_id,id))`, "", "", false},
		{"inline", `CREATE TABLE items(tenant_id text primary key)`, "", "", false},
		{"missing", `CREATE TABLE items(id integer, note text default 'tenant_id text NOT NULL')`, "", `类型=""`, false},
		{"type", strings.Replace(table, "text NOT", "uuid NOT", 1), index, "uuid", false},
		{"nullable", strings.Replace(table, "NOT NULL", "DEFAULT 'NOT NULL'", 1), index, "NOT NULL=false", false},
		{"partial", table, index[:len(index)-1] + " WHERE id IS NOT NULL;", "索引=false", false},
		{"wrong order", table, "CREATE INDEX bad ON items(id,tenant_id)", "索引=false", false},
		{"hash", table, "CREATE INDEX bad ON items USING hash(tenant_id)", "索引=false", false},
		{"dropped", table + index, "DROP INDEX catalog.lookup;", "索引=false", false},
		{"nullable later", table + index, "ALTER TABLE items ALTER COLUMN tenant_id DROP NOT NULL;", "NOT NULL=false", false},
		{"repair", strings.Replace(table, "NOT NULL", "", 1), "ALTER TABLE items ALTER COLUMN tenant_id SET NOT NULL;" + index, "", false},
		{"partition", table + index, "CREATE TABLE catalog.child PARTITION OF catalog.items DEFAULT;", "", true},
		{"dynamic", "DO $$ BEGIN EXECUTE 'CREATE TABLE x()'; END $$;", "", "", true},
		{"framework name", `CREATE TABLE catalog.outbox(id uuid)`, "", "", false},
		{"framework name with tenant", `CREATE TABLE catalog.inbox(tenant_id text NOT NULL)`, "", "索引=false", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			migrations := filepath.Join(dir, "db", "migrations")
			if err := os.MkdirAll(migrations, 0755); err != nil {
				t.Fatal(err)
			}
			for file, sql := range map[string]string{"0001_base.sql": tc.first, "0002_next.sql": tc.later} {
				if err := os.WriteFile(filepath.Join(migrations, file), []byte(sql), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var hints []Violation
			vs, err := checkMigrationDDL(dir, &hints, &tenantDDL{schema: "catalog", tables: make(map[string]*tenantTable)})
			if err != nil || (len(hints) > 0) != tc.pending || (len(vs) > 0) != (tc.problem != "") {
				t.Fatalf("errors=%v advice=%v err=%v", vs, hints, err)
			}
			if tc.problem != "" && (len(vs) != 1 || !strings.Contains(vs[0].Msg, tc.problem) || !strings.Contains(vs[0].Msg, "catalog.") || !strings.Contains(vs[0].Msg, "追加迁移") || vs[0].Line < 1) {
				t.Fatalf("want %q got %v", tc.problem, vs)
			}
		})
	}
}
