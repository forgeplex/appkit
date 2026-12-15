package pgtx_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/pgtx"
)

func TestVerifyRoleValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := pgtx.VerifyRole(ctx, nil, "bad-schema", "app_role"); err == nil {
		t.Fatal("expected error for invalid schema")
	}
	if err := pgtx.VerifyRole(ctx, nil, "catalog", "app_role"); err == nil {
		t.Fatal("expected error for nil db")
	}
	var nilPool *pgxpool.Pool
	if err := pgtx.VerifyRole(ctx, nilPool, "catalog", "app_role"); err == nil {
		t.Fatal("expected error for typed nil pool")
	}
}

func TestVerifyRoleDatabase(t *testing.T) {
	admin := dbtest.Pool(t)
	ctx := t.Context()

	plain := testRole(t, admin, "plain_app")
	plainUser := plain.Config().ConnConfig.User

	other := testRole(t, admin, "other_app")
	otherUser := other.Config().ConnConfig.User

	bypass := testRole(t, admin, "bypass_app")
	bypassUser := bypass.Config().ConnConfig.User
	if _, err := admin.Exec(ctx, "ALTER ROLE "+bypassUser+" BYPASSRLS"); err != nil {
		t.Fatalf("alter bypassrls role: %v", err)
	}

	// Plain non-tenant schema: business table without tenant_id and without RLS.
	schema := dbtest.Schema(t, admin, "plainrole", func(s string) string {
		return fmt.Sprintf(`
CREATE TABLE %[1]s.items (id text PRIMARY KEY, title text NOT NULL);
GRANT USAGE ON SCHEMA %[1]s TO %[2]s, %[3]s, %[4]s;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %[1]s TO %[2]s, %[3]s, %[4]s;
`, s, plainUser, otherUser, bypassUser)
	})

	// Empty schema should also pass for a valid non-privileged role.
	emptySchema := dbtest.Schema(t, admin, "emptyrole", func(s string) string {
		return fmt.Sprintf("GRANT USAGE ON SCHEMA %s TO %s;", s, plainUser)
	})

	t.Run("low privilege role passes without tenant RLS", func(t *testing.T) {
		if err := pgtx.VerifyRole(ctx, plain, schema, plainUser); err != nil {
			t.Fatalf("expected matching low-priv role to pass, got %v", err)
		}
		if err := pgtx.VerifyRole(ctx, plain, schema, ""); err != nil {
			t.Fatalf("expected empty login with low-priv role to pass, got %v", err)
		}
		if err := pgtx.VerifyRole(ctx, plain, emptySchema, plainUser); err != nil {
			t.Fatalf("expected empty schema to pass, got %v", err)
		}
	})

	t.Run("rejects superuser", func(t *testing.T) {
		adminUser := admin.Config().ConnConfig.User
		for _, login := range []string{"", adminUser} {
			err := pgtx.VerifyRole(ctx, admin, schema, login)
			if err == nil || !strings.Contains(err.Error(), "BYPASSRLS") {
				t.Fatalf("login=%q: expected superuser rejection, got %v", login, err)
			}
		}
	})

	t.Run("rejects BYPASSRLS role", func(t *testing.T) {
		for _, login := range []string{"", bypassUser} {
			err := pgtx.VerifyRole(ctx, bypass, schema, login)
			if err == nil || !strings.Contains(err.Error(), "BYPASSRLS") {
				t.Fatalf("login=%q: expected BYPASSRLS rejection, got %v", login, err)
			}
		}
	})

	t.Run("rejects mismatched login role", func(t *testing.T) {
		err := pgtx.VerifyRole(ctx, other, schema, plainUser)
		if err == nil || !strings.Contains(err.Error(), plainUser) || !strings.Contains(err.Error(), otherUser) {
			t.Fatalf("expected role mismatch error, got %v", err)
		}
	})

	t.Run("rejects SET LOCAL ROLE mismatch with session_user", func(t *testing.T) {
		tx, err := admin.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+plainUser); err != nil {
			t.Fatal(err)
		}
		err = pgtx.VerifyRole(ctx, tx, schema, plainUser)
		if err == nil || !strings.Contains(err.Error(), "session_user") {
			t.Fatalf("expected session_user mismatch error, got %v", err)
		}
	})

	t.Run("rejects missing schema", func(t *testing.T) {
		err := pgtx.VerifyRole(ctx, plain, "missing_schema_xyz", plainUser)
		if err == nil || !strings.Contains(err.Error(), "schema 不存在") {
			t.Fatalf("expected missing schema error, got %v", err)
		}
	})
}
