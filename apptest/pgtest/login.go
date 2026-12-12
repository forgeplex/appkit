// Package pgtest provides PostgreSQL fixtures for tests on disposable databases.
package pgtest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Login creates a unique restricted login with no object grants. Grant just
// the privileges under test to pool.Config().ConnConfig.User. Use only with
// a disposable test database. Register admin.Close with t.Cleanup before
// calling Login so the administrative pool remains available for cleanup.
func Login(t testing.TB, admin *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	pass := uuid.NewString()
	// Both identifiers and passwords here use only fixed tokens and UUIDs.
	if _, err := admin.Exec(t.Context(), "CREATE ROLE "+name+" LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '"+pass+"'"); err != nil {
		t.Fatalf("create restricted test login: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := admin.Exec(ctx, "DROP OWNED BY "+name+"; DROP ROLE "+name); err != nil {
			t.Errorf("remove test login: %v", err)
		}
	})
	cfg := admin.Config()
	cfg.ConnConfig.User = name
	cfg.ConnConfig.Password = pass
	delete(cfg.ConnConfig.RuntimeParams, "role")
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var ok bool
	if err := pool.QueryRow(t.Context(), `SELECT current_user=session_user AND current_user=$1 AND NOT
 (rolsuper OR rolbypassrls OR rolcreatedb OR rolcreaterole OR rolreplication OR rolinherit)
 FROM pg_roles WHERE rolname=current_user`, name).Scan(&ok); err != nil || !ok {
		t.Fatalf("test connection did not authenticate as its restricted login: %v", err)
	}
	return pool
}
