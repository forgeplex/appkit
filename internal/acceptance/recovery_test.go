package acceptance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/idem"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

// This synthetic domain owns the reference, pending state and provider query.
// AppKit only supplies the short claim, scoped writer, audit and outbox.
func TestExternalResultRecovery(t *testing.T) {
	const crash = 23
	if port := os.Getenv("APPKIT_FIXTURE_CRASH_PORT"); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			t.Fatal(err)
		}
		client := http.Client{Timeout: 5 * time.Second}
		res, err := client.Post("http://127.0.0.1:"+port+"/requests/ref", "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusCreated {
			t.Fatal(res.Status)
		}
		os.Exit(crash) // provider confirmed; local success was never persisted
	}
	ctx := t.Context()
	pool := dbtest.Pool(t)
	schema := dbtest.Schema(t, pool, "recovery", func(s string) string {
		return idem.MigrationSQL(s) + audit.MigrationSQL(s) + outbox.MigrationSQL(s) +
			"CREATE TABLE " + s + ".pending (ref text PRIMARY KEY, answer text);" +
			"CREATE TABLE " + s + ".items (ref text PRIMARY KEY);"
	})
	if _, err := pool.Exec(ctx, "INSERT INTO "+schema+".pending(ref) VALUES ('ref')"); err != nil {
		t.Fatal(err)
	}
	store := idem.NewStore(pool, schema)
	hash := []byte("canonical")
	ok, old, _, err := store.Claim(ctx, "key", hash)
	if !ok || err != nil {
		t.Fatalf("claim %t %v", ok, err)
	}

	var attempts, queries, failures, recovered atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/requests/ref" {
			http.NotFound(w, r)
			return
		}
		switch r.Method {
		case http.MethodPost:
			attempts.Add(1)
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if queries.Add(1) == 1 {
				<-r.Context().Done()
				return
			}
			if attempts.Load() != 1 {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExternalResultRecovery$")
	child.Env = []string{"APPKIT_FIXTURE_CRASH_PORT=" + strings.TrimPrefix(srv.URL, "http://127.0.0.1:")}
	out, err := child.CombinedOutput()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != crash {
		t.Fatalf("unexpected process result: %v %s", err, out)
	}

	check := func(pending, effects int) {
		t.Helper()
		var got [5]int
		for i, table := range []string{"pending WHERE answer IS NULL", "pending WHERE answer='confirmed'", "items", "audit_log", "outbox"} {
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+schema+"."+table).Scan(&got[i]); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("pending/confirmed/items/audit/events %v", got)
		if got != [5]int{pending, effects, effects, effects, effects} || attempts.Load() != 1 {
			t.Fatalf("unexpected effects %v, provider attempts=%d", got, attempts.Load())
		}
	}
	check(1, 0)
	// Race a takeover with the same payload. A lease grants the right to
	// investigate a result, never proof that a second POST is safe.
	if _, err := pool.Exec(ctx, "UPDATE "+schema+".idempotency_keys SET created_at=now()-interval '2 days'"); err != nil {
		t.Fatal(err)
	}
	tokens := make(chan string, 6)
	var wg sync.WaitGroup
	for range cap(tokens) {
		wg.Go(func() {
			won, token, _, err := store.Claim(ctx, "key", hash)
			if err != nil {
				t.Error(err)
			} else if won {
				tokens <- token
			}
		})
	}
	wg.Wait()
	if len(tokens) != 1 {
		t.Fatalf("takeover winners %d", len(tokens))
	}
	owner := <-tokens
	if err := store.Complete(ctx, "key", old, 200, nil, nil); err == nil {
		t.Fatal("old owner completed somebody else's claim")
	}
	rollback := errors.New("interrupt before commit")
	resolve := func(ctx context.Context, interrupt bool) (err error) {
		defer func() {
			if err != nil {
				failures.Add(1)
			} else {
				recovered.Add(1)
			}
		}()
		req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/requests/ref", nil)
		if err != nil {
			return err
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return errors.New("unconfirmed external result")
		}
		return pgtx.New(pool).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
			row, err := w.Exec(tc, "UPDATE "+schema+".pending SET answer='confirmed' WHERE ref='ref' AND answer IS NULL")
			if err != nil || row.RowsAffected() == 0 {
				return err
			}
			if _, err := w.Exec(tc, "INSERT INTO "+schema+".items(ref) VALUES ('ref')"); err != nil {
				return err
			}
			if err := audit.Record(tc, w, schema, audit.Entry{Actor: "fixture", Action: "confirm", Entity: "item", EntityID: "ref"}); err != nil {
				return err
			}
			if err := outbox.Publish(tc, w, schema, appkit.Event{Topic: "item.confirmed.v1"}); err != nil {
				return err
			}
			if interrupt {
				return rollback
			}
			return nil
		})
	}
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	err = resolve(short, false)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || queries.Load() != 1 {
		t.Fatalf("expected query timeout: %v", err)
	}
	check(1, 0)
	if err := resolve(ctx, true); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	check(1, 0)
	if err := resolve(ctx, false); err != nil {
		t.Fatal(err)
	}
	check(0, 1)
	if err := store.Complete(ctx, "key", owner, 201, nil, []byte("confirmed")); err != nil {
		t.Fatal(err)
	}
	won, _, record, err := store.Claim(ctx, "key", hash)
	if err != nil || won || record == nil || record.Status != 201 || string(record.Body) != "confirmed" {
		t.Fatalf("replay %v %v", record, err)
	}
	if queries.Load() != 3 || failures.Load() != 2 || recovered.Load() != 1 {
		t.Fatal("incomplete recovery observations")
	}
	t.Logf("attempts=%d queries=%d failed=%d recovered=%d", attempts.Load(), queries.Load(), failures.Load(), recovered.Load())
}
