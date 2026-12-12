package dbaccess

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only this isolated fixture creates logins or grants and executes writes.
// Verify uses an actual login connection, with no admin connection or SET ROLE.
func TestVerifyEffectiveAccess(t *testing.T) {
	ctx := t.Context()
	admin := dbtest.Pool(t)
	prefix := "acct_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	login, perm, parent := prefix+"_app", prefix+"_perm", prefix+"_parent"
	worker, system, peer := prefix+"_worker", prefix+"_system", prefix+"_peer"
	password := uuid.NewString()
	exec := func(sql string) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []string{login, worker, system, peer, parent, perm} {
		options := "NOLOGIN"
		if role != parent && role != perm {
			options = "LOGIN PASSWORD '" + password + "'"
		}
		exec("CREATE ROLE " + role + " INHERIT NOSUPERUSER NOBYPASSRLS " + options)
		t.Cleanup(func() {
			if _, err := admin.Exec(context.Background(), "DROP ROLE "+role); err != nil {
				t.Error(err)
			}
		})
	}
	s := dbtest.Schema(t, admin, "catalog", func(schema string) string {
		return pgtx.TenantScopeSQL(schema) +
			"CREATE TABLE " + schema + ".items (tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY (tenant_id,id));" +
			pgtx.TenantPolicySQL(schema, "items") +
			"CREATE TABLE " + schema + ".history(id int,detail text); CREATE TABLE " + schema + ".versions(id int);" +
			"ALTER TABLE " + schema + ".versions ENABLE ROW LEVEL SECURITY; ALTER TABLE " + schema + ".versions FORCE ROW LEVEL SECURITY;" +
			"CREATE POLICY show_versions ON " + schema + ".versions FOR SELECT USING (true);" +
			"CREATE FUNCTION " + schema + ".version(text) RETURNS text LANGUAGE sql AS 'SELECT $1';" +
			"CREATE SEQUENCE " + schema + ".serial_no;"
	})
	exec("GRANT USAGE ON SCHEMA " + s + " TO " + strings.Join([]string{parent, system, worker, peer}, ","))
	exec("GRANT " + parent + " TO " + perm + "; GRANT " + perm + " TO " + login)
	exec("GRANT SELECT,INSERT ON " + s + ".items TO " + perm + "; GRANT SELECT (id) ON " + s + ".history TO " + parent + "; GRANT USAGE ON " + s + ".serial_no TO " + perm)
	connect := func(user string) *pgxpool.Pool {
		cfg := admin.Config()
		cfg.ConnConfig.User = user
		cfg.ConnConfig.Password = password
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		return pool
	}
	app := connect(login)
	other := dbtest.Schema(t, admin, "library", func(schema string) string {
		return pgtx.TenantScopeSQL(schema) +
			"CREATE TABLE " + schema + ".books(tenant_id text NOT NULL, id int) PARTITION BY RANGE(id);" +
			"CREATE TABLE " + schema + ".recent PARTITION OF " + schema + ".books DEFAULT;" +
			pgtx.TenantPolicySQL(schema, "books") + pgtx.TenantPolicySQL(schema, "recent")
	})
	exec("GRANT USAGE ON SCHEMA " + other + " TO " + peer + "," + login)
	exec("GRANT SELECT,INSERT ON " + other + ".books TO " + peer)
	library := connect(peer)
	verify := func(pool *pgxpool.Pool, role string, want ...string) {
		t.Helper()
		err := pgtx.VerifyTenantRLS(ctx, pool, other, pgtx.TenantTarget(role))
		if len(want) == 0 && err != nil {
			t.Fatal(err)
		}
		for _, msg := range want {
			if err == nil || !strings.Contains(err.Error(), msg) {
				t.Fatalf("want %q: %v", msg, err)
			}
		}
	}
	verify(library, peer, ".books", ".recent", "索引=false")
	exec("CREATE INDEX part ON " + other + ".books(tenant_id) WHERE id>0; CREATE INDEX wrong ON " + other + ".books(id,tenant_id)")
	verify(library, peer, ".books", ".recent", "索引=false")
	exec("CREATE INDEX lookup ON " + other + ".books(tenant_id,id)")
	verify(library, peer)
	verify(library, login, "current_user", login)
	verify(admin, "", "BYPASSRLS")
	exec("ALTER TABLE " + other + ".books ALTER COLUMN tenant_id DROP NOT NULL")
	verify(library, peer, ".books", ".recent", "NOT NULL=false")
	exec("ALTER TABLE " + other + ".books ALTER COLUMN tenant_id SET NOT NULL")
	exec("CREATE TABLE " + other + ".drafts(tenant_id varchar(64) NOT NULL)")
	verify(library, peer, ".drafts", "character varying", "db/migrations")
	exec("DROP TABLE " + other + ".drafts")
	exec("ALTER TABLE " + other + ".recent SET SCHEMA " + s)
	verify(library, peer, "分区", "recent")
	exec("ALTER TABLE " + s + ".recent SET SCHEMA " + other)
	verify(library, peer)
	write := func(pool *pgxpool.Pool, sql string, allowed bool) {
		t.Helper()
		tx := pgtx.NewTenant(pool)
		err := tx.Do(callctx.With(ctx, callctx.Meta{TenantID: "a"}), func(tc context.Context) error {
			if err := tx.Do(callctx.With(tc, callctx.Meta{TenantID: "b"}), func(context.Context) error {
				t.Fatal("nested tenant change ran")
				return nil
			}); err == nil {
				t.Fatal("nested tenant change accepted")
			}
			_, err := pgtx.Bound(tc, pool).Exec(tc, sql)
			return err
		})
		if allowed {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42501" {
			t.Fatalf("unexpected write result: %v", err)
		}
	}
	write(library, "INSERT INTO "+other+".books VALUES ('a',1)", true)
	write(library, "INSERT INTO "+other+".books VALUES ('b',2)", false)
	write(app, "INSERT INTO "+other+".books VALUES ('a',3)", false)
	m := Manifest{
		Version: 1, Service: "catalog", Roles: Roles{
			Login:      Role{Name: login, Attributes: RoleAttributes{Login: true, Inherit: true}},
			Permission: Role{Name: perm, Managed: true, Attributes: RoleAttributes{Inherit: true}},
		},
		Memberships: Memberships{Required: []string{parent}, Forbidden: []string{system}},
		Grants: Grants{
			Schemas:   map[string][]string{s: {"USAGE"}},
			Tables:    map[string][]string{s + ".items": {"SELECT", "INSERT"}},
			Columns:   []ColumnGrant{{Schema: s, Table: "history", Column: "id", Privileges: []string{"SELECT"}}},
			Sequences: map[string][]string{s + ".serial_no": {"USAGE"}},
			Functions: []FunctionGrant{{Schema: s, Name: "version", Arguments: []string{"text"}, Privileges: []string{"EXECUTE"}}},
		},
		RLS: map[string]RLSRequirement{s + ".versions": {Enabled: true, Forced: true, ExactPolicies: true, Policies: []RLSPolicyContract{
			{Name: "show_versions", Mode: "PERMISSIVE", Command: "SELECT", Roles: []string{"PUBLIC"}, Using: stringPointer("true")},
		}}},
		Forbidden: Forbidden{RoleAttributes: mandatoryForbiddenRoleAttributes, Privileges: []string{"TRIGGER"}, Mutations: []string{s + ".history"}},
	}
	check := func(pool *pgxpool.Pool, want ...string) Report {
		t.Helper()
		c, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Release()
		report, err := Verify(ctx, c.Conn(), m)
		if err != nil {
			t.Fatal(err)
		}
		if c.Conn().PgConn().TxStatus() != 'I' {
			t.Fatal("left transaction open")
		}
		if len(want) == 0 && (len(report.Differences) != 0 || report.Checked < 20 || report.Checked != len(report.Checks)) {
			t.Fatalf("%+v", report)
		}
		if len(want) != len(report.Differences) {
			t.Fatalf("want %v got %+v", want, report)
		}
		for i, w := range want {
			if report.Differences[i].Check != w {
				t.Fatalf("want %v got %v", want, report.Differences)
			}
		}
		return report
	}
	check(app)
	check(admin, "session_user", "current_user")
	for _, role := range []string{system, worker, peer} {
		write(connect(role), "INSERT INTO "+s+".items VALUES ('a','one')", false)
	}
	write(app, "INSERT INTO "+s+".items VALUES ('a','one')", true)
	write(app, "INSERT INTO "+s+".items VALUES ('b','another')", false)
	if err := pgtx.NewTenant(app).Do(callctx.With(ctx, callctx.Meta{TenantID: "b"}), func(tc context.Context) error {
		var count int
		err := pgtx.Bound(tc, app).QueryRow(tc, "SELECT count(*) FROM "+s+".items").Scan(&count)
		if count != 0 {
			t.Fatal("another tenant observed the item")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	exec("GRANT UPDATE (detail) ON " + s + ".history TO " + parent)
	check(app, "any column UPDATE")
	exec("REVOKE UPDATE (detail) ON " + s + ".history FROM " + parent + "; GRANT INSERT (id) ON " + s + ".history TO PUBLIC")
	if got := check(app, "any column INSERT").PublicGrants; len(got) != 1 || got[0] != s+".history.id INSERT" {
		t.Fatalf("PUBLIC grants=%v", got)
	}
	exec("REVOKE INSERT (id) ON " + s + ".history FROM PUBLIC; ALTER POLICY show_versions ON " + s + ".versions USING (false)")
	check(app, "USING matches")
	// A second read sees the difference; verification never reconciles it.
	check(app, "USING matches")
	exec("ALTER POLICY show_versions ON " + s + ".versions USING (true); GRANT " + system + " TO " + parent)
	check(app, "inherited", "membership")
	exec("REVOKE " + system + " FROM " + parent)
	check(app)
}
