package pgtest_test

import (
	"errors"
	"testing"

	"github.com/forgeplex/appkit/apptest/pgtest"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRestrictedLogin(t *testing.T) {
	admin := dbtest.Pool(t)
	schema := dbtest.Schema(t, admin, "restricted", func(s string) string { return "CREATE TABLE " + s + ".items (id bigint, label text)" })
	var name string
	t.Run("column access", func(t *testing.T) {
		db := pgtest.Login(t, admin)
		name = db.Config().ConnConfig.User
		if _, err := admin.Exec(t.Context(), "GRANT USAGE ON SCHEMA "+schema+" TO "+name+"; GRANT INSERT (id) ON "+schema+".items TO "+name); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(t.Context(), "INSERT INTO "+schema+".items (id) VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		_, err := db.Exec(t.Context(), "INSERT INTO "+schema+".items (label) VALUES ('restricted')")
		var pgerr *pgconn.PgError
		if !errors.As(err, &pgerr) || pgerr.Code != "42501" {
			t.Fatalf("unexpected write result: %v", err)
		}
	})
	var exists bool
	if err := admin.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_roles WHERE rolname=$1)", name).Scan(&exists); err != nil || exists {
		t.Fatalf("role remains: %v", err)
	}
}
