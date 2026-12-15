package pgtx_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/forgeplex/appkit/tx"
)

// Only disposable test databases are used. Each connection actually logs in
// as the role under test. SET ROLE on an owner session is not equivalent.
func testRole(t *testing.T, admin *pgxpool.Pool, suffix string) *pgxpool.Pool {
	t.Helper()
	name := "ak_" + suffix + "_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	password := uuid.NewString()
	if _, err := admin.Exec(t.Context(), "CREATE ROLE "+pgx.Identifier{name}.Sanitize()+" LOGIN INHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE PASSWORD '"+password+"'"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if _, err := admin.Exec(ctx, "DROP OWNED BY "+name+"; DROP ROLE "+name); err != nil {
			t.Errorf("role cleanup: %v", err)
		}
	})
	cfg := admin.Config()
	cfg.ConnConfig.User = name
	cfg.ConnConfig.Password = password
	p, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	var ok bool
	if err := p.QueryRow(t.Context(), "SELECT current_user=session_user AND NOT rolsuper AND NOT rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&ok); err != nil || !ok {
		t.Fatalf("restricted login: %v %v", ok, err)
	}
	return p
}

func TestAtomicWriterDatabaseFacts(t *testing.T) {
	admin := dbtest.Pool(t)
	p := testRole(t, admin, "domain")
	schema := dbtest.Schema(t, admin, "atomic", func(s string) string {
		return outbox.MigrationSQL(s) + audit.MigrationSQL(s) + fmt.Sprintf(`
   CREATE SEQUENCE %[1]s.attempts;
   CREATE TABLE %[1]s.items (id bigint DEFAULT nextval('%[1]s.attempts') PRIMARY KEY);
   GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
   GRANT INSERT,SELECT ON ALL TABLES IN SCHEMA %[1]s TO %[2]s;
   GRANT USAGE ON ALL SEQUENCES IN SCHEMA %[1]s TO %[2]s;`, s, p.Config().ConnConfig.User)
	})
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "alpha"})
	runner := pgtx.NewTenant(p)
	insert := "INSERT INTO " + schema + ".items DEFAULT VALUES"
	event := appkit.Event{Topic: "fixture.changed"}
	observed := func(attempts, items, events, logs, inbox int) {
		t.Helper()
		var got [5]int
		query := fmt.Sprintf(`SELECT CASE WHEN is_called THEN last_value ELSE 0 END, (SELECT count(*) FROM %[1]s.items), (SELECT count(*) FROM %[1]s.outbox), (SELECT count(*) FROM %[1]s.audit_log), (SELECT count(*) FROM %[1]s.inbox) FROM %[1]s.attempts`, schema)
		if err := admin.QueryRow(ctx, query).Scan(&got[0], &got[1], &got[2], &got[3], &got[4]); err != nil {
			t.Fatal(err)
		}
		want := [5]int{attempts, items, events, logs, inbox}
		if got != want {
			t.Fatalf("attempts,items,outbox,audit,inbox=%v want %v", got, want)
		}
		t.Logf("attempts=%d committed items/outbox/audit/inbox=%v", attempts, got[1:])
	}
	// Use a real restricted login and a non-transactional sequence as a
	// witness: rollback alone would leave the sequence increment visible.
	for _, tc := range []struct {
		name string
		arg  func(context.Context) context.Context
		pool *pgxpool.Pool
	}{
		{"outer context", func(context.Context) context.Context { return ctx }, p},
		{"stripped context", tx.Strip, p},
		{"foreign handle", func(c context.Context) context.Context { return tx.With(c, struct{}{}) }, p},
		{"unrelated pool", func(c context.Context) context.Context { return c }, admin},
	} {
		t.Run("Do/"+tc.name, func(t *testing.T) {
			err := runner.Do(ctx, func(tcCtx context.Context) error {
				arg := tc.arg(tcCtx)
				_, err := pgtx.Bound(arg, tc.pool).Exec(arg, insert)
				if err == nil {
					t.Fatal("detached write succeeded")
				}
				return err
			})
			if !errors.Is(err, pgtx.ErrWriterScope) {
				t.Fatal(err)
			}
			observed(0, 0, 0, 0, 0)
		})
	}
	for _, bad := range []context.Context{context.Background(), tx.WithReadAllTenants(ctx)} {
		if err := runner.Atomic(bad, func(context.Context, *pgtx.Writer) error {
			t.Fatal("tenant writer was issued outside a single tenant scope")
			return nil
		}); !errors.Is(err, pgtx.ErrWriterScope) {
			t.Fatal(err)
		}
		observed(0, 0, 0, 0, 0)
	}
	for _, mode := range []string{"outer", "other tx", "wrong handle", "tenant", "read-all", "GUC", "independent publisher", "invalid row", "invalid batch"} {
		t.Run(mode, func(t *testing.T) {
			err := runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
				switch mode {
				case "outer":
					_, _ = w.Exec(ctx, insert) // even swallowing this must poison the write set
				case "other tx":
					return runner.Do(ctx, func(other context.Context) error { _, e := w.Exec(other, insert); return e })
				case "wrong handle":
					_, _ = w.Query(tx.With(tc, struct{}{}), insert)
				case "tenant":
					_, _ = w.Exec(callctx.With(tc, callctx.Meta{TenantID: "beta"}), insert)
				case "read-all":
					_, _ = w.Exec(tx.WithReadAllTenants(tc), insert)
				case "GUC":
					if _, err := w.Exec(tc, "SELECT set_config('app.tenant_id','other',true)"); err != nil {
						return err
					}
					_, _ = w.Exec(tc, insert)
				case "independent publisher":
					return pgtx.CheckWriter(tc, p)
				case "invalid row":
					return w.QueryRow(ctx, insert+" RETURNING id").Scan(new(int))
				case "invalid batch":
					b := &pgx.Batch{}
					b.Queue(insert)
					return w.SendBatch(ctx, b).Close()
				}
				return nil
			})
			if !errors.Is(err, pgtx.ErrWriterScope) {
				t.Fatal(mode, err)
			}
			observed(0, 0, 0, 0, 0)
		})
	}
	if err := runner.Do(ctx, func(tc context.Context) error {
		return pgtx.NewTenant(admin).Atomic(tc, func(context.Context, *pgtx.Writer) error { t.Fatal("wrong pool"); return nil })
	}); !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatal(err)
	}
	var saved *pgtx.Writer
	var old context.Context
	if err := runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error { saved = w; old = tc; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := saved.Exec(old, insert); !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatal(err)
	}
	observed(0, 0, 0, 0, 0)
	failure := errors.New("after successful writes")
	write := func(tc context.Context, w *pgtx.Writer) error {
		derived, cancel := context.WithCancel(tc)
		defer cancel()
		if _, err := w.Exec(derived, insert); err != nil {
			return err
		}
		if err := runner.Do(tc, func(child context.Context) error { return outbox.Publish(child, w, schema, event) }); err != nil {
			return err
		}
		return audit.Record(tc, w, schema, audit.Entry{Actor: "tester", Action: "created", Entity: "item"})
	}
	err := runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
		if err := write(tc, w); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	observed(1, 0, 0, 0, 0)
	err = runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
		if _, err := w.Exec(tc, insert); err != nil {
			return err
		}
		_ = outbox.Publish(ctx, w, schema, event)
		return nil
	})
	if !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatal(err)
	}
	observed(2, 0, 0, 0, 0)
	if err := runner.Atomic(ctx, write); err != nil {
		t.Fatal(err)
	}
	observed(3, 1, 1, 1, 0)
	count := 0
	h := outbox.InboxWithTransactor(p, runner, schema, "catalog", func(tc context.Context, _ appkit.Event) error {
		count++
		if err := runner.Atomic(tc, write); err != nil {
			return err
		}
		if count == 1 {
			return failure
		}
		return nil
	})
	incoming := appkit.Event{ID: uuid.NewString(), Topic: "fixture.command"}
	if err := h(ctx, incoming); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	observed(4, 1, 1, 1, 0)
	for range 2 {
		if err := h(ctx, incoming); err != nil {
			t.Fatal(err)
		}
	}
	if count != 2 {
		t.Fatalf("unexpected deliveries: %d", count)
	}
	observed(5, 2, 2, 2, 1)
}

func TestEffectiveObjectPrivileges(t *testing.T) {
	admin := dbtest.Pool(t)
	domain, system, worker := testRole(t, admin, "domain"), testRole(t, admin, "system"), testRole(t, admin, "worker")
	ctx := t.Context()
	role := func(p *pgxpool.Pool) string { return p.Config().ConnConfig.User }
	other := testRole(t, admin, "other")
	group := "ak_group_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec := func(sql string) {
		t.Helper()
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE ROLE " + group + " NOLOGIN")
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP ROLE "+group); err != nil {
			t.Error(err)
		}
	})
	s := dbtest.Schema(t, admin, "objects", nil)
	exec(fmt.Sprintf(`CREATE TABLE %[1]s.items(id int, hidden text);
 GRANT USAGE ON SCHEMA %[1]s TO %[2]s, %[3]s, %[4]s;
 GRANT INSERT(id) ON %[1]s.items TO %[5]s;
 GRANT %[5]s TO %[2]s;`, s, role(domain), role(system), role(worker), group))
	insert := "INSERT INTO " + s + ".items(id) VALUES (7)"
	if err := pgtx.New(domain).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error { _, e := w.Exec(tc, insert); return e }); err != nil {
		t.Fatal(err)
	}
	denied := func(p *pgxpool.Pool, sql string) {
		t.Helper()
		_, err := p.Exec(ctx, sql)
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Fatalf("expected permission denial: %v", err)
		}
	}
	// The second domain has its own schema and login. Grant USAGE to all
	// four roles so each denial is an effective object-level check.
	peer := dbtest.Schema(t, admin, "peer", nil)
	exec(fmt.Sprintf(`CREATE TABLE %[1]s.items(id int);
 GRANT USAGE ON SCHEMA %[1]s TO %[2]s, %[3]s, %[4]s, %[5]s;
 GRANT USAGE ON SCHEMA %[6]s TO %[5]s;
 GRANT INSERT ON %[1]s.items TO %[5]s;`, peer, role(domain), role(system), role(worker), role(other), s))
	peerInsert := "INSERT INTO " + peer + ".items(id) VALUES (9)"
	if err := pgtx.New(other).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error { _, err := w.Exec(tc, peerInsert); return err }); err != nil {
		t.Fatal(err)
	}
	denied(other, insert)
	for _, r := range []*pgxpool.Pool{domain, system, worker} {
		denied(r, peerInsert)
	}
	denied(domain, "INSERT INTO "+s+".items(hidden) VALUES ('x')")
	denied(system, insert)
	denied(worker, insert)
	exec("GRANT INSERT(id) ON " + s + ".items TO PUBLIC")
	if _, err := worker.Exec(ctx, insert); err != nil {
		t.Fatal(err)
	}
	exec("REVOKE INSERT(id) ON " + s + ".items FROM PUBLIC")
	denied(worker, insert)
	// Give the effective role enough privileges for the exact same INSERT.
	// A sequence advance survives rollback, so zero committed rows alone
	// cannot satisfy the rejection check.
	exec("CREATE SEQUENCE " + s + ".role_attempts; GRANT USAGE ON SCHEMA " + s + " TO " + group + "; GRANT USAGE ON SEQUENCE " + s + ".role_attempts TO " + group)
	probe := "INSERT INTO " + s + ".items(id) VALUES (nextval('" + s + ".role_attempts'))"
	// Positive control using the same role and statement, then roll back.
	func() {
		tx, err := domain.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := tx.Rollback(ctx); err != nil {
				t.Errorf("rollback role control: %v", err)
			}
		}()
		if _, err := tx.Exec(ctx, "SET LOCAL ROLE "+group); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, probe); err != nil {
			t.Fatal(err)
		}
	}()
	err := pgtx.New(domain).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
		if _, err := w.Exec(tc, "SET LOCAL ROLE "+group); err != nil {
			return err
		}
		_, err := w.Exec(tc, probe)
		return err
	})
	if !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatalf("changed effective role: %v", err)
	}
	var attempts int64
	if err := admin.QueryRow(ctx, "SELECT CASE WHEN is_called THEN last_value ELSE 0 END FROM "+s+".role_attempts").Scan(&attempts); err != nil || attempts != 1 {
		t.Fatalf("expected only the control INSERT to reach PostgreSQL, attempts=%d: %v", attempts, err)
	}
	var a, b int
	if err := admin.QueryRow(ctx, "SELECT (SELECT count(*) FROM "+s+".items),(SELECT count(*) FROM "+peer+".items)").Scan(&a, &b); err != nil || a != 2 || b != 1 {
		t.Fatalf("committed after grants and denials %d/%d: %v", a, b, err)
	}
}

func TestViewCannotBeUsedForWrites(t *testing.T) {
	pool := dbtest.Pool(t)
	s := dbtest.Schema(t, pool, "readonly", func(s string) string { return "CREATE TABLE " + s + ".things(id int)" })
	runner := pgtx.New(pool)
	err := runner.View(t.Context(), func(ctx context.Context, db pgtx.DB) error {
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM "+s+".things").Scan(&n); err != nil {
			return err
		}
		_, err := db.Exec(ctx, "INSERT INTO "+s+".things VALUES (1)")
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "25006" {
		t.Fatalf("expected read-only transaction: %v", err)
	}
	err = runner.Atomic(t.Context(), func(tc context.Context, _ *pgtx.Writer) error {
		return runner.View(tc, func(context.Context, pgtx.DB) error { t.Error("View re-entered"); return nil })
	})
	if !errors.Is(err, pgtx.ErrWriterScope) {
		t.Fatal(err)
	}
}

func TestAtomicSinkAdapters(t *testing.T) {
	admin := dbtest.Pool(t)
	p := testRole(t, admin, "adapters")
	schema := dbtest.Schema(t, admin, "adapters", func(s string) string {
		return outbox.MigrationSQL(s) + audit.MigrationSQL(s) + fmt.Sprintf(`
 CREATE TABLE %[1]s.items (id int PRIMARY KEY);
 GRANT USAGE ON SCHEMA %[1]s TO %[2]s;
 GRANT INSERT,SELECT ON ALL TABLES IN SCHEMA %[1]s TO %[2]s;
 GRANT USAGE ON ALL SEQUENCES IN SCHEMA %[1]s TO %[2]s;`, s, p.Config().ConnConfig.User)
	})
	ctx := callctx.With(t.Context(), callctx.Meta{TenantID: "alpha"})
	runner := pgtx.NewTenant(p)
	if pgtx.Bound(ctx, p) != nil {
		t.Fatal("outside a transaction Bound must refuse the pool")
	}
	if err := runner.Do(ctx, func(tc context.Context) error {
		if pgtx.Bound(tc, p) == nil {
			t.Fatal("ordinary Do must supply a scoped writer")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	event := appkit.Event{Topic: "fixture.changed"}
	entry := audit.Entry{Actor: "tester", Action: "created", Entity: "item"}
	publisher, recorder := outbox.NewPublisher(p, schema), audit.NewRecorder(p, schema)
	write := func(tc context.Context, w *pgtx.Writer) error {
		if _, err := w.Exec(tc, "INSERT INTO "+schema+".items VALUES (1)"); err != nil {
			return err
		}
		if err := runner.Do(tc, func(child context.Context) error {
			return publisher.Publish(child, event)
		}); err != nil {
			return err
		}
		return recorder.Record(tc, entry)
	}
	check := func(want int) {
		t.Helper()
		for _, table := range []string{"items", "outbox", "audit_log"} {
			var got int
			if err := admin.QueryRow(ctx, "SELECT count(*) FROM "+schema+"."+table).Scan(&got); err != nil || got != want {
				t.Fatalf("%s: got %d want %d, err=%v", table, got, want, err)
			}
		}
	}
	rollback := errors.New("after adapters")
	if err := runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
		if err := write(tc, w); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatalf("same-pool adapters failed before rollback: %v", err)
	}
	check(0)
	// Even a different pool with the same login must not silently participate.
	other, err := pgxpool.NewWithConfig(ctx, p.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	for _, call := range []func(context.Context) error{
		func(tc context.Context) error { return outbox.NewPublisher(other, schema).Publish(tc, event) },
		func(tc context.Context) error { return audit.NewRecorder(other, schema).Record(tc, entry) },
	} {
		err = runner.Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
			if pgtx.Bound(tc, p) != w {
				t.Fatal("Bound must retain the bound writer")
			}
			if err := call(tc); !errors.Is(err, pgtx.ErrWriterScope) {
				t.Fatalf("other pool: %v", err)
			}
			return nil // discarding the adapter error must still abort the operation
		})
		if !errors.Is(err, pgtx.ErrWriterScope) {
			t.Fatalf("invalid writer committed: %v", err)
		}
		check(0)
	}
	if err := runner.Atomic(ctx, write); err != nil {
		t.Fatal(err)
	}
	check(1)
}
