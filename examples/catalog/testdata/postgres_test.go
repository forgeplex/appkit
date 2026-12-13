package consumer_test

import (
	"context"
	"errors"
	"github.com/jackc/pgx/v5"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/pgtx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type postgres struct{ pool *pgxpool.Pool }

func (s postgres) Read(ctx context.Context, key string) (string, error) {
	var title string
	err := s.pool.QueryRow(ctx, "SELECT title FROM items WHERE id=$1", key).Scan(&title)
	return title, err
}

const insert = "INSERT INTO items(id,title) VALUES($1,$2) ON CONFLICT DO NOTHING"

func (s postgres) Insert(ctx context.Context, key, title string) (string, error) {
	var actual string
	err := pgtx.New(s.pool).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
		if _, err := w.Exec(tc, insert, key, title); err != nil {
			return err
		}
		return w.QueryRow(tc, "SELECT title FROM items WHERE id=$1", key).Scan(&actual)
	})
	return actual, err
}

type watchInsert struct{ attempts atomic.Int64 }

func (w *watchInsert) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if d.SQL == insert {
		w.attempts.Add(1)
	}
	return ctx
}
func (*watchInsert) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestRestricted(t *testing.T) {
	ctx := t.Context()
	root, err := pgxpool.New(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(root.Close)
	id := "catalog" + strings.ReplaceAll(uuid.NewString(), "-", "")
	role := id + "_app"
	password := uuid.NewString()
	exec := func(q string) {
		t.Helper()
		if _, err := root.Exec(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE ROLE " + role + " LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS PASSWORD '" + password + "'")
	t.Cleanup(func() { exec("DROP ROLE " + role) })
	exec("CREATE SCHEMA " + id)
	t.Cleanup(func() { exec("DROP SCHEMA " + id + " CASCADE") })
	exec("CREATE TABLE " + id + ".items(id text primary key,title text not null)")
	exec("GRANT USAGE ON SCHEMA " + id + " TO " + role)
	exec("GRANT SELECT, INSERT ON " + id + ".items TO " + role)
	cfg := root.Config()
	watch := new(watchInsert)
	cfg.ConnConfig.Tracer = watch
	cfg.ConnConfig.User = role
	cfg.ConnConfig.Password = password
	cfg.ConnConfig.RuntimeParams["search_path"] = id
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var user string
	if err := pool.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil || user != role {
		t.Fatalf("role %s: %v", user, err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM items"); err == nil {
		t.Fatal("unexpected delete permission")
	}
	err = pgtx.New(pool).Atomic(ctx, func(_ context.Context, w *pgtx.Writer) error {
		_, e := w.Exec(ctx, insert, "wrong", "wrong")
		return e
	})
	if !errors.Is(err, pgtx.ErrWriterScope) || watch.attempts.Load() != 0 {
		t.Fatalf("scope mismatch: err=%v attempts=%d", err, watch.attempts.Load())
	}
	exercise(t, postgres{pool})
	if watch.attempts.Load() != 6 {
		t.Fatalf("expected six insert attempts, got %d", watch.attempts.Load())
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows %d: %v", n, err)
	}
}
