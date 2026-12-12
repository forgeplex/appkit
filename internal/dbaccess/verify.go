package dbaccess

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Report covers only explicitly declared objects. Checking effective rather
// than direct ACLs also accounts for PUBLIC, grants through roles and ownership.
type Report struct {
	Service      string       `json:"service"`
	Login        string       `json:"login"`
	Checked      int          `json:"checked"`
	Checks       []Comparison `json:"checks"`
	Differences  []Comparison `json:"differences"`
	PublicGrants []string     `json:"publicTableAndColumnGrants"`
}

type Comparison struct {
	Object   string `json:"object"`
	Check    string `json:"check"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

func (r *Report) check(object, name string, want, got any) {
	r.Checked++
	item := Comparison{object, name, fmt.Sprint(want), fmt.Sprint(got)}
	r.Checks = append(r.Checks, item)
	if item.Expected != item.Actual {
		r.Differences = append(r.Differences, item)
	}
}

// Verify runs only catalog queries in a single read-only snapshot. In
// particular it never runs RenderSQL, evaluates policy expressions or uses
// SET ROLE to approximate the actual connection.
func Verify(ctx context.Context, c *pgx.Conn, m Manifest) (Report, error) {
	if err := m.Validate(); err != nil {
		return Report{}, err
	}
	tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "SET LOCAL search_path = pg_catalog"); err != nil {
		return Report{}, err
	}
	r := Report{Service: m.Service, Differences: []Comparison{}, PublicGrants: []string{}}
	var session string
	if err := tx.QueryRow(ctx, "SELECT current_user::text,session_user::text").Scan(&r.Login, &session); err != nil {
		return Report{}, err
	}
	r.check("connection", "session_user", m.Roles.Login.Name, session)
	r.check("connection", "current_user", m.Roles.Login.Name, r.Login)
	if len(r.Differences) > 0 {
		return r, nil
	}
	for _, role := range []Role{m.Roles.Login, m.Roles.Permission} {
		var attrs RoleAttributes
		err := tx.QueryRow(ctx, `SELECT rolcanlogin,rolinherit,rolsuper,rolbypassrls,rolcreatedb,rolcreaterole FROM pg_roles WHERE rolname=$1`, role.Name).
			Scan(&attrs.Login, &attrs.Inherit, &attrs.Superuser, &attrs.BypassRLS, &attrs.CreateDB, &attrs.CreateRole)
		if errors.Is(err, pgx.ErrNoRows) {
			r.check(role.Name, "exists", true, false)
			continue
		}
		if err != nil {
			return Report{}, err
		}
		r.check(role.Name, "LOGIN", role.Attributes.Login, attrs.Login)
		r.check(role.Name, "INHERIT", role.Attributes.Inherit, attrs.Inherit)
		r.check(role.Name, "SUPERUSER", false, attrs.Superuser)
		r.check(role.Name, "BYPASSRLS", false, attrs.BypassRLS)
		r.check(role.Name, "CREATEDB", false, attrs.CreateDB)
		r.check(role.Name, "CREATEROLE", false, attrs.CreateRole)
	}
	required := sortedUnique(append([]string{m.Roles.Permission.Name}, m.Memberships.Required...))
	for _, role := range append(required, m.Memberships.Forbidden...) {
		var member, usable bool
		err := tx.QueryRow(ctx, `SELECT pg_has_role(oid,'MEMBER'),pg_has_role(oid,'USAGE') FROM pg_roles WHERE rolname=$1`, role).Scan(&member, &usable)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Report{}, err
		}
		want := slices.Contains(required, role)
		r.check(role, "membership", want, member)
		r.check(role, "inherited", want, usable)
	}
	if err := r.privileges(ctx, tx, m); err != nil {
		return Report{}, err
	}
	for table, rule := range m.RLS {
		if err := r.policies(ctx, tx, table, rule); err != nil {
			return Report{}, err
		}
	}
	less := func(a, b Comparison) int {
		return strings.Compare(a.Object+"\x00"+a.Check, b.Object+"\x00"+b.Check)
	}
	slices.SortFunc(r.Checks, less)
	slices.SortFunc(r.Differences, less)
	slices.Sort(r.PublicGrants)
	return r, nil
}

func (r *Report) privileges(ctx context.Context, tx pgx.Tx, m Manifest) error {
	// Names and privileges are bound as data. A missing object is a distinct
	// result even for a forbidden grant; absence cannot prove a working ACL.
	query := func(obj, check string, want bool, sql string, params ...any) error {
		var got *bool
		if err := tx.QueryRow(ctx, sql, params...).Scan(&got); err != nil {
			return err
		}
		if got == nil {
			r.check(obj, check, want, "missing")
		} else {
			r.check(obj, check, want, *got)
		}
		return nil
	}
	for _, kind := range []struct {
		label, sql string
		grants     map[string][]string
	}{
		{"schema", "SELECT has_schema_privilege(to_regnamespace($1),$2)", m.Grants.Schemas},
		{"sequence", "SELECT has_sequence_privilege(to_regclass($1),$2)", m.Grants.Sequences},
		{"table", "SELECT has_table_privilege(to_regclass($1),$2)", m.Grants.Tables},
	} {
		for obj, grants := range kind.grants {
			for _, priv := range grants {
				if err := query(obj, kind.label+" "+priv, true, kind.sql, obj, priv); err != nil {
					return err
				}
			}
		}
	}
	for _, g := range m.Grants.Functions {
		if err := query(functionIdentity(g), "function EXECUTE", true, "SELECT has_function_privilege(to_regprocedure($1),'EXECUTE')", renderFunctionIdentity(g)); err != nil {
			return err
		}
	}
	tables := map[string]bool{}
	for name := range m.Grants.Tables {
		tables[name] = true
	}
	for _, col := range m.Grants.Columns {
		obj := col.Schema + "." + col.Table
		tables[obj] = true
		for _, priv := range col.Privileges {
			if err := query(obj+"."+col.Column, "column "+priv, true, `SELECT (SELECT has_column_privilege(attrelid,attnum,$3) FROM pg_attribute WHERE attrelid=to_regclass($1) AND attname=$2 AND attnum>0 AND NOT attisdropped)`, obj, col.Column, priv); err != nil {
				return err
			}
		}
	}
	for _, name := range m.Forbidden.Mutations {
		tables[name] = true
	}
	for name := range tables {
		var relation bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_class WHERE oid=to_regclass($1)
			AND relkind IN ('r','p','v','m','f'))`, name).Scan(&relation); err != nil {
			return err
		}
		r.check(name, "table or view", true, relation)
		if !relation {
			continue
		}
		// Effective grants already include PUBLIC. Identify direct PUBLIC grants
		// separately so an inherited column write can be traced to its source.
		var grants []string
		if err := tx.QueryRow(ctx, `SELECT ARRAY(
			SELECT $1::text || ' ' || acl.privilege_type FROM pg_class c,
				LATERAL aclexplode(c.relacl) acl WHERE c.oid=to_regclass($1) AND acl.grantee=0
			UNION ALL
			SELECT $1::text || '.' || a.attname || ' ' || acl.privilege_type FROM pg_attribute a,
				LATERAL aclexplode(a.attacl) acl WHERE a.attrelid=to_regclass($1) AND acl.grantee=0
				AND a.attnum>0 AND NOT a.attisdropped)`, name).Scan(&grants); err != nil {
			return err
		}
		r.PublicGrants = append(r.PublicGrants, grants...)
		for _, priv := range tablePrivileges {
			if !slices.Contains(m.Forbidden.Privileges, priv) && !(slices.Contains(m.Forbidden.Mutations, name) && slices.Contains(mutationPrivileges, priv)) {
				continue
			}
			if err := query(name, "table "+priv, false, "SELECT has_table_privilege(to_regclass($1),$2)", name, priv); err != nil {
				return err
			}
			if slices.Contains(columnPrivileges, priv) {
				if err := query(name, "any column "+priv, false, "SELECT has_any_column_privilege(to_regclass($1),$2)", name, priv); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (r *Report) policies(ctx context.Context, tx pgx.Tx, table string, rule RLSRequirement) error {
	var enabled, forced bool
	var count int
	err := tx.QueryRow(ctx, `SELECT relrowsecurity,relforcerowsecurity,(SELECT count(*) FROM pg_policy WHERE polrelid=c.oid)
 FROM pg_class c WHERE c.oid=to_regclass($1)`, table).Scan(&enabled, &forced, &count)
	if errors.Is(err, pgx.ErrNoRows) {
		r.check(table, "exists", true, false)
		return nil
	}
	if err != nil {
		return err
	}
	r.check(table, "enabled", rule.Enabled, enabled)
	r.check(table, "forced", rule.Forced, forced)
	r.check(table, "policy count", len(rule.Policies), count)
	for _, p := range rule.Policies {
		var cmd string
		var permissive, using, withCheck bool
		var roles []string
		err := tx.QueryRow(ctx, `SELECT polcmd::text,polpermissive,
 ARRAY(SELECT CASE WHEN id=0 THEN 'PUBLIC' ELSE pg_get_userbyid(id)::text END FROM unnest(polroles) id),
 pg_get_expr(polqual,polrelid) IS NOT DISTINCT FROM $3::text,
 pg_get_expr(polwithcheck,polrelid) IS NOT DISTINCT FROM $4::text
 FROM pg_policy WHERE polrelid=to_regclass($1) AND polname=$2`, table, p.Name, p.Using, p.WithCheck).Scan(&cmd, &permissive, &roles, &using, &withCheck)
		obj := table + "." + p.Name
		if errors.Is(err, pgx.ErrNoRows) {
			r.check(obj, "exists", true, false)
			continue
		}
		if err != nil {
			return err
		}
		r.check(obj, "command", rlsPolicyCommandCode(p.Command), cmd)
		r.check(obj, "permissive", p.Mode == "PERMISSIVE", permissive)
		r.check(obj, "roles", sortedUnique(p.Roles), sortedUnique(roles))
		r.check(obj, "USING matches", true, using)
		r.check(obj, "WITH CHECK matches", true, withCheck)
	}
	return nil
}
