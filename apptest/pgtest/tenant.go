package pgtest

import (
	"context"
	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/pgmigrate"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"
)

// TenantDatabase creates a separate database owned by a restricted login,
// then migrates and verifies it as that login. Do not point TEST_DATABASE_URL
// at a shared database. The database and role are removed on test cleanup.
func TenantDatabase(t testing.TB, schema string, migrations fs.FS, options ...pgtx.IsolationOption) (context.Context, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required for PostgreSQL tests")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	login := Login(t, admin)
	role := login.Config().ConnConfig.User
	database := "db_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+database+" OWNER "+role); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if _, err := admin.Exec(c, "DROP DATABASE "+database+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	cfg := login.Config()
	cfg.ConnConfig.Database = database
	cfg.MaxConns = 6
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := pgmigrate.Runner(pool)(ctx, []appkit.MigrationSet{{Module: schema, Schema: schema, FS: migrations}}); err != nil {
		t.Fatal(err)
	}
	options = append(append([]pgtx.IsolationOption(nil), options...), pgtx.TenantTarget(role))
	if err := pgtx.VerifyTenantRLS(ctx, pool, schema, options...); err != nil {
		t.Fatal(err)
	}
	return ctx, pool
}
