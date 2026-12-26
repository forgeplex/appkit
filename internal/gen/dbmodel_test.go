package gen

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseMigrationTables(t *testing.T) {
	tables, err := ParseMigrationTables("issue", map[string][]byte{
		"002.sql": []byte(`
			ALTER TABLE "issue"."issues" ADD COLUMN IF NOT EXISTS scope_id uuid,
				DROP COLUMN obsolete;
			ALTER TABLE issues ADD COLUMN IF NOT EXISTS scope_id text;
			ALTER TABLE issues ENABLE ROW LEVEL SECURITY;
			CREATE POLICY isolate ON issues USING (tenant_id = current_setting('tenant'));
			DROP TABLE IF EXISTS issue.old;
		`),
		"001.sql": []byte(`
			-- CREATE TABLE ignored(id int);
			/* CREATE TABLE ignored2(id int); */
			Create Table IF NOT EXISTS "issue"."issues" (
				"id" uuid, tenant_id text
				NOT NULL, obsolete text, url character varying(100) DEFAULT 'a,;--',
				CONSTRAINT issues_pk PRIMARY KEY ("id")
			);
			CREATE TABLE issue.old(id int);
			CREATE TABLE other.items(id int);
			CREATE TABLE boxes(id int);
			CREATE TABLE categories(id int);
			CREATE TABLE entries(id int);
			CREATE TABLE statuses(id int);
			CREATE TABLE address(id int);
			CREATE TABLE outbox(id int);
			CREATE TABLE inbox(id int);
			CREATE TABLE idempotency_keys(id int);
			CREATE TABLE audit_log(id int);
			CREATE TABLE schema_migrations(id int);
			CREATE TABLE retention_state(id int);
			CREATE TABLE retention_runs(id int);
			CREATE TABLE appkit_jobs(id int);
		`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range tables {
		names = append(names, table.GoName)
	}
	if strings.Join(names, ",") != "Address,Box,Category,Entry,Issue,Status" {
		t.Fatalf("tables %v", names)
	}
	issue := tables[4]
	if issue.Schema != "issue" || issue.Name != "issues" || !issue.HasTenantID || len(issue.Columns) != 4 {
		t.Fatalf("%+v", issue)
	}
	for i, want := range []string{"ID string", "TenantID string", "URL *string", "ScopeID *string"} {
		c := issue.Columns[i]
		if c.GoName+" "+c.GoType != want || c.PrimaryKey != (i == 0) || c.HasDefault != (i == 2) || c.NotNull != (i < 2) {
			t.Errorf("column %d = %+v, want %s", i, c, want)
		}
	}
}

func TestParseMigrationTypes(t *testing.T) {
	tables, err := ParseMigrationTables("issue", map[string][]byte{"001.sql": []byte(`
		CREATE TABLE issues (
			id bigserial PRIMARY KEY, count bigint, enabled boolean NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now() AT TIME ZONE 'UTC', meta jsonb, price numeric(12, 2),
			updated_at timestamp(3) with time zone, data bytea, rating double precision,
			state custom_enum, attempts int, amount decimal NOT NULL
		);`)})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"int64", "*int64", "bool", "time.Time", "json.RawMessage", "*string", "*time.Time", "[]byte", "*float64", "*string", "*int", "string"}
	if len(tables) != 1 || len(tables[0].Columns) != len(want) {
		t.Fatalf("%+v", tables)
	}
	for i, c := range tables[0].Columns {
		if c.GoType != want[i] || c.HasDefault != (i == 0 || i == 3) {
			t.Errorf("%+v, want %s", c, want[i])
		}
	}
}

func TestRenderDBModelAndInfra(t *testing.T) {
	tables, err := ParseMigrationTables("issue", map[string][]byte{"001.sql": []byte(`
		CREATE TABLE issues(id uuid PRIMARY KEY, tenant_id text NOT NULL, meta jsonb, created_at timestamptz DEFAULT now());
		CREATE TABLE entries(id int, issue_id uuid, PRIMARY KEY(id,issue_id));
		CREATE TABLE labels(name text PRIMARY KEY);
		CREATE TABLE boxes(id serial PRIMARY KEY);
	`)})
	if err != nil {
		t.Fatal(err)
	}
	files, err := RenderDBModelAndInfra("example.com/transportfixture", "issue", true, tables)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(files["gen/infra/crud.gen.sql"])
	for _, want := range []string{"-- name: AutoGetIssueByID :one", "-- name: AutoCreateIssue :one", "-- name: AutoDeleteIssue :exec",
		`INSERT INTO "issue"."issues" ("id", "tenant_id", "meta") VALUES ($1, $2, $3) RETURNING *`,
		`INSERT INTO "issue"."boxes" DEFAULT VALUES RETURNING *`} {
		if !strings.Contains(sql, want) {
			t.Errorf("missing %q in %s", want, sql)
		}
	}
	if strings.Count(sql, "-- name:") != 6 || strings.Contains(sql, "Entry") || strings.Contains(sql, "Label") || strings.Count(sql, "WHERE id = $1 AND tenant_id = $2") != 2 {
		t.Fatal(sql)
	}
	model := strings.Join(strings.Fields(string(files["gen/model/model.gen.go"])), " ")
	if !strings.Contains(model, "type NewIssue struct { ID string TenantID string Meta json.RawMessage }") || !strings.Contains(model, "type NewEntry struct") {
		t.Fatal(model)
	}
	dir := newTransportFixture(t)
	for _, path := range []string{"gen/model/model.gen.go", "gen/infra/deps.gen.go"} {
		if _, err := parser.ParseFile(token.NewFileSet(), path, files[path], parser.AllErrors); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(out), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, files[path], 0600); err != nil {
			t.Fatal(err)
		}
	}
	runTransportFixture(t, dir)
}

func TestRenderDBModelEmpty(t *testing.T) {
	files, err := RenderDBModelAndInfra("example.com/test", "issue", false, nil)
	if err != nil || len(files) != 0 {
		t.Fatalf("%v %v", files, err)
	}
}

func TestParseMigrationPartitionedTables(t *testing.T) {
	tables, err := ParseMigrationTables("transfer", map[string][]byte{
		"0002_schema.sql": []byte(`
CREATE TABLE "transfer".transfer_merchant_order_refs (
	tenant_id text NOT NULL,
	order_id  uuid NOT NULL,
	bucket    int  NOT NULL,
	PRIMARY KEY (tenant_id, order_id, bucket)
) PARTITION BY LIST (bucket);

CREATE TABLE "transfer".transfer_merchant_order_refs_p0
	PARTITION OF "transfer".transfer_merchant_order_refs
	FOR VALUES IN (0, 1, 2, 3);
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 || tables[0].Name != "transfer_merchant_order_refs" || len(tables[0].Columns) != 3 {
		t.Fatalf("unexpected tables: %+v", tables)
	}
}

func TestRenderDBModelTenantCompositePK(t *testing.T) {
	tables, err := ParseMigrationTables("issue", map[string][]byte{
		"0002_issues.sql": []byte(`
CREATE TABLE "issue".milestones (
	tenant_id text NOT NULL,
	id        text NOT NULL,
	title     text NOT NULL,
	PRIMARY KEY (tenant_id, id)
);
`),
	})
	if err != nil {
		t.Fatal(err)
	}
	files, err := RenderDBModelAndInfra("example.com/issue", "issue", true, tables)
	if err != nil {
		t.Fatal(err)
	}
	sql := string(files["gen/infra/crud.gen.sql"])
	for _, want := range []string{"AutoGetMilestoneByID", "AutoCreateMilestone", "AutoDeleteMilestone", "WHERE id = $1 AND tenant_id = $2"} {
		if !strings.Contains(sql, want) {
			t.Fatalf("missing %q in %s", want, sql)
		}
	}
	deps := string(files["gen/infra/deps.gen.go"])
	for _, want := range []string{"type MilestoneRepo interface", "GetByID(ctx context.Context, id string, tenantID string) (model.Milestone, error)", "Milestone MilestoneRepo"} {
		if !strings.Contains(deps, want) {
			t.Fatalf("missing %q in %s", want, deps)
		}
	}
}
