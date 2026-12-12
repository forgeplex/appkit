package retention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/idem"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/job"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixture struct {
	t             *testing.T
	admin, worker *pgxpool.Pool
	s, role       string
	p             Policy
}

func setup(t *testing.T, partition bool) *fixture {
	admin := dbtest.Pool(t)
	ctx := t.Context()
	role := "cleanup_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	pw := uuid.NewString()
	f := &fixture{t: t, admin: admin, role: role, p: Policy{OutboxDays: 7, InboxDays: 7, CompletedDays: 7, AuditDays: 7, Batch: 100}}
	f.exec("CREATE ROLE " + role + " LOGIN PASSWORD '" + pw + "' NOSUPERUSER NOBYPASSRLS")
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP ROLE "+role); err != nil {
			t.Error(err)
		}
	})
	f.s = dbtest.Schema(t, admin, "lifecycle", func(s string) string {
		ddl := outbox.MigrationSQL(s)
		if partition {
			ddl = strings.Replace(ddl, "\n);", "\n) PARTITION BY HASH(id);", 1)
			for i := range 2 {
				ddl += fmt.Sprintf("CREATE TABLE %s.part%d PARTITION OF %s.outbox FOR VALUES WITH (modulus 2,remainder %d);", s, i, s, i)
			}
		}
		return ddl + idem.MigrationSQL(s) + audit.MigrationSQL(s) + MigrationSQL(s)
	})
	f.exec("GRANT USAGE ON SCHEMA {s} TO " + role + "; GRANT SELECT,DELETE,UPDATE,INSERT ON {s}.outbox,{s}.inbox,{s}.audit_log,{s}.idempotency_keys TO " + role +
		"; GRANT SELECT,UPDATE(next_at) ON {s}.retention_control TO " + role + "; GRANT INSERT,SELECT ON {s}.retention_log TO " + role)
	cfg := admin.Config()
	cfg.ConnConfig.User, cfg.ConnConfig.Password = role, pw
	cfg.ConnConfig.RuntimeParams["timezone"] = "Pacific/Auckland"
	cfg.MaxConns = 8
	var err error
	f.worker, err = pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.worker.Close)
	return f
}

func (f *fixture) exec(sql string) {
	f.t.Helper()
	if _, err := f.admin.Exec(f.t.Context(), strings.ReplaceAll(sql, "{s}", f.s)); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) count(relation string, want int) {
	f.t.Helper()
	var got int
	err := f.admin.QueryRow(f.t.Context(), "SELECT count(*) FROM "+f.s+"."+relation).Scan(&got)
	if err != nil || got != want {
		f.t.Fatalf("count %s=%d want %d: %v", relation, got, want, err)
	}
}

func (f *fixture) approve() {
	f.t.Helper()
	if err := SetApproval(f.t.Context(), f.admin, f.s, f.p, f.p.Digest(f.s), "test review"); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) cycle() {
	f.t.Helper()
	if err := Cycle(f.t.Context(), f.worker, f.s, f.p); err != nil {
		f.t.Fatal(err)
	}
}
func (f *fixture) advance() { f.exec("UPDATE {s}.retention_control SET next_at='-infinity'") }

// A staged tenant binary must still start after the migration, even when no
// retention job is registered and the service cannot read the control tables.
func TestTenantRollbackWithRetainedMigration(t *testing.T) {
	f := setup(t, false)
	f.exec(pgtx.TenantScopeSQL(f.s))
	f.exec("CREATE TABLE {s}.items(tenant_id text NOT NULL, id text NOT NULL, PRIMARY KEY(tenant_id,id))")
	f.exec(pgtx.TenantPolicySQL(f.s, "items"))
	f.exec("REVOKE ALL ON {s}.retention_control,{s}.retention_log FROM " + f.role)
	f.exec("REVOKE UPDATE(next_at) ON {s}.retention_control FROM " + f.role)
	verify := func() error {
		return pgtx.VerifyTenantRLS(t.Context(), f.worker, f.s, pgtx.TenantTarget(f.role))
	}
	if err := verify(); err != nil {
		t.Fatal(err)
	}
	f.count("retention_control WHERE approved IS NULL", 4)
	f.exec("ALTER TABLE {s}.retention_log DROP COLUMN checksum")
	if err := verify(); err == nil || !strings.Contains(err.Error(), "retention_log") || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("invalid retained table accepted or wrong diagnostic: %v", err)
	}
}

func TestWindowAndReplay(t *testing.T) {
	f := setup(t, false)
	ctx := t.Context()
	f.exec(`INSERT INTO {s}.outbox(id,topic,payload,published_at,failed_at,claim_token) VALUES
	(gen_random_uuid(),'old','{}',now()-interval '8 days',NULL,NULL),
	(gen_random_uuid(),'recent','{}',now()-interval '6 days',NULL,NULL),
	(gen_random_uuid(),'pending','{}',NULL,NULL,NULL),
	(gen_random_uuid(),'dead','{}',NULL,now()-interval '20 days',NULL),
	(gen_random_uuid(),'claimed','{}',now()-interval '20 days',NULL,gen_random_uuid())`)
	calls := 0
	consume := outbox.InboxWithTransactor(f.worker, pgtx.New(f.worker), f.s, "consumer", func(context.Context, appkit.Event) error { calls++; return nil })
	e := appkit.Event{ID: uuid.NewString(), Topic: "item.created"}
	deliver := func(want int) {
		t.Helper()
		if err := consume(ctx, e); err != nil || calls != want {
			t.Fatalf("calls=%d want=%d: %v", calls, want, err)
		}
	}
	deliver(1)
	deliver(1)
	store := idem.NewStore(f.worker, f.s)
	hash := []byte("same")
	for _, key := range []string{"complete", "progress", "unknown", "recent"} {
		ok, token, _, err := store.Claim(ctx, key, hash)
		if !ok || err != nil {
			t.Fatal(key, err)
		}
		switch key {
		case "complete", "recent":
			err = store.Complete(ctx, key, token, 200, nil, []byte("done"))
		case "unknown":
			err = store.MarkExecuted(ctx, key, token, 200)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	f.exec(`UPDATE {s}.idempotency_keys SET created_at=now()-interval '40 days', completed_at=CASE WHEN state='in_progress' THEN NULL ELSE now()-interval '8 days' END WHERE key<>'recent'`)
	preview, err := Inspect(ctx, f.worker, f.s, f.p)
	if err != nil || preview.Items[0].State != "paused" || preview.Items[0].Candidates != 1 || preview.Items[2].Candidates != 1 {
		t.Fatal(preview, err)
	}
	f.cycle()
	f.count("outbox", 5)
	f.count("idempotency_keys", 4)
	if err := SetApproval(ctx, f.admin, f.s, f.p, "stale", "review"); err == nil {
		t.Fatal("stale preview approved")
	}
	f.approve()
	other := f.p
	other.InboxDays = 8
	if err := SetApproval(ctx, f.admin, f.s, other, other.Digest(f.s), "new"); err == nil {
		t.Fatal("replaced another active policy")
	}
	if err := Cycle(ctx, f.worker, f.s, other); err != nil {
		t.Fatal(err)
	}
	f.count("outbox", 5)
	f.cycle()
	f.count("outbox", 4)
	f.count("outbox WHERE topic='old'", 0)
	f.count("idempotency_keys", 3)
	ok, _, _, err := store.Claim(ctx, "complete", hash)
	if !ok || err != nil {
		t.Fatalf("expired key was not reusable: %v", err)
	}
	deliver(1)
	f.exec("UPDATE {s}.inbox SET processed_at=now()-interval '8 days'")
	f.cycle() // the same interval is already consumed
	deliver(1)
	f.advance()
	f.cycle()
	deliver(2)
	deliver(2)
}

func TestExactCutoffAndDefaultKeep(t *testing.T) {
	f := setup(t, false)
	ctx := t.Context()
	tx, err := f.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "INSERT INTO "+f.s+`.inbox(consumer,event_id,topic,processed_at)
		SELECT 'test',gen_random_uuid(),'x',transaction_timestamp()-interval '168 hours'+duration
		FROM (VALUES (interval '-1 microsecond'),(interval '0'),(interval '1 microsecond')) AS d(duration)`); err != nil {
		t.Fatal(err)
	}
	c := f.p.classes()[1]
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM (SELECT 1"+c.candidates(f.s)+") q", 7, 3).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.p = Policy{}
	f.approve()
	f.cycle()
	f.count("inbox", 3)
}

func TestAuditRequiresPriorRestorableCopy(t *testing.T) {
	f := setup(t, false)
	ctx := t.Context()
	f.exec(`INSERT INTO {s}.audit_log(at,actor,action,entity,entity_id,before,after,meta)
	VALUES(now()-interval '9 days','worker','set','item','A',NULL,'{"n":123.456}', '{"flag":true}')`)
	f.approve()
	f.exec("REVOKE INSERT ON {s}.retention_log FROM " + f.role)
	if err := Cycle(ctx, f.worker, f.s, f.p); err == nil {
		t.Fatal("archive failure ignored")
	}
	f.count("audit_log", 1)
	f.count("retention_log WHERE kind='audit'", 0)
	f.exec("GRANT INSERT ON {s}.retention_log TO " + f.role)
	f.cycle()
	f.count("audit_log", 1)
	f.count("retention_log WHERE kind='audit'", 1)
	// Even an elevated worker may not use a mutable ledger to authorize deletion.
	f.advance()
	f.exec("GRANT UPDATE(content) ON {s}.retention_log TO " + f.role)
	if err := Cycle(ctx, f.worker, f.s, f.p); err == nil {
		t.Fatal("mutable ledger allowed")
	}
	f.exec("REVOKE UPDATE(content) ON {s}.retention_log FROM " + f.role)
	if _, err := f.admin.Exec(ctx, "DELETE FROM "+f.s+".retention_log"); err == nil {
		t.Fatal("append-only trigger inactive")
	}
	if err := SetApproval(ctx, f.admin, f.s, f.p, "", "hold"); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	f.count("audit_log", 1)
	f.approve()
	f.exec("UPDATE {s}.audit_log SET entity_id='B'")
	if err := Cycle(ctx, f.worker, f.s, f.p); err == nil {
		t.Fatal("content drift ignored")
	}
	f.count("audit_log", 1)
	f.exec("UPDATE {s}.audit_log SET entity_id='A'")
	f.cycle()
	f.count("audit_log", 0)
	raw, err := Restore(ctx, f.admin, f.s, "audit", "1")
	var doc struct {
		Content struct {
			ID       int
			Actor    string
			EntityID string `json:"entity_id"`
		}
	}
	if err != nil || json.Unmarshal(raw, &doc) != nil || doc.Content.ID != 1 || doc.Content.Actor != "worker" || doc.Content.EntityID != "A" {
		t.Fatal(string(raw), err)
	}
	f.advance()
	f.cycle()
	f.count("retention_log WHERE kind='audit'", 1)
}

func TestPartitionedBatchLockBudget(t *testing.T) {
	f := setup(t, true)
	ctx := t.Context()
	f.p = Policy{OutboxDays: 1, Batch: 100}
	f.exec(`INSERT INTO {s}.outbox(id,topic,payload,published_at)
	SELECT gen_random_uuid(),'old','{}',now()-interval '5 days' FROM generate_series(1,50000)`)
	f.approve()
	// A concurrent operator holding the control row must not make the worker
	// wait or touch source rows. Exercise this even on an otherwise idle DB.
	control, err := f.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer control.Rollback(ctx)
	if _, err := control.Exec(ctx, "SELECT 1 FROM "+f.s+".retention_control WHERE kind='outbox' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	f.cycle()
	f.count("outbox", 50000)
	if err := control.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	held, err := f.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Rollback(ctx)
	var id string
	if err := held.QueryRow(ctx, "SELECT id FROM "+f.s+".outbox ORDER BY published_at,id LIMIT 1 FOR UPDATE").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := held.Exec(ctx, "INSERT INTO "+f.s+".outbox(id,topic,payload) VALUES(gen_random_uuid(),'writing','{}')"); err != nil {
		t.Fatal(err)
	}
	second, err := pgxpool.NewWithConfig(ctx, f.worker.Config())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := job.WithLock(ctx, f.worker, f.s+".retention", func(ctx context.Context) error {
		err := job.WithLock(ctx, second, f.s+".retention", func(context.Context) error { t.Fatal("duplicate lock"); return nil })
		if !errors.Is(err, job.ErrLocked) {
			return fmt.Errorf("second lock: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	begin := time.Now()
	var wg sync.WaitGroup
	for _, pool := range []*pgxpool.Pool{f.worker, second} {
		wg.Go(func() {
			if err := Cycle(ctx, pool, f.s, f.p); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	t.Logf("50,000 rows, two partitions, two pools, 100 rows per batch, wall time including lock acquisition and commit = %s", time.Since(begin))
	f.count("outbox", 49900)
	f.count("outbox WHERE id='"+id+"'", 1)
	if err := held.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.advance()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := Cycle(cancelled, f.worker, f.s, f.p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	f.count("outbox", 49901)
	f.cycle()
	f.count("outbox", 49801)
	f.count("outbox WHERE id='"+id+"'", 0)
	f.count("outbox WHERE topic='writing'", 1)
}
