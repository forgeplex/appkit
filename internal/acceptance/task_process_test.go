package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/job"
	"github.com/forgeplex/appkit/pgmigrate"
	"github.com/forgeplex/appkit/pgtx"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestManagedTaskProcessRecovery uses the generated awaitJob HTTP handler and
// registered worker. Each invocation starts with a fresh address space. Only
// PostgreSQL and an independent provider survive the two deliberate exits.
func TestManagedTaskProcessRecovery(t *testing.T) {
	root := dbtest.Pool(t)
	w := newWorkspace(t)
	dir := w.scaffoldProject(t, "catalog", false, true, true)
	write(t, filepath.Join(dir, assembly.APIFile), []byte(`version: 1
operations:
  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {command_id: body.command_id}
    rules: {command_id: {format: uuid}}
    output: [id]
    permission: catalog:create
    awaitJob: Decide
`))
	write(t, filepath.Join(dir, "db/migrations/0003_tasks.sql"), []byte(`CREATE TABLE catalog.tasks(
 tenant_id text NOT NULL DEFAULT catalog.appkit_current_tenant(),
 id text NOT NULL, revision bigint NOT NULL, state jsonb NOT NULL,
 PRIMARY KEY(tenant_id,id));`+pgtx.TenantPolicySQL("catalog", "tasks")))
	write(t, filepath.Join(dir, "db/queries/tasks.sql"), []byte(`-- name: StartTask :exec
INSERT INTO catalog.tasks (id,revision,state) VALUES ($1,0,$2)
ON CONFLICT (tenant_id,id) DO NOTHING;
-- name: LoadTask :one
SELECT revision,state FROM catalog.tasks WHERE id=$1;
-- name: SaveTask :execrows
UPDATE catalog.tasks SET state=sqlc.arg(state), revision=sqlc.arg(revision)
WHERE id=sqlc.arg(id) AND revision=sqlc.arg(prior);
`))
	for path, src := range map[string]string{
		"internal/catalog/store.go": "task_domain.go.tmpl",
		"internal/postgres/task.go": "task_store.go.tmpl",
		"cmd/catalogd/task_test.go": "task_host.go.tmpl",
	} {
		write(t, filepath.Join(dir, path), render(t, src, nil))
	}
	declare(t, dir, func(s string) string {
		return s + `
jobs:
  - {name: Decide, intervalSeconds: 1, timeoutSeconds: 2, backoffSeconds: 1, maxAttempts: 2}
`
	})
	if err := assembly.Generate(t.Context(), dir, true); err != nil {
		t.Fatal(err)
	}
	cache := strings.TrimSpace(string(w.goOK(t, w.root, nil, "env", "GOMODCACHE")))
	proxy := (&url.URL{Scheme: "file", Path: filepath.Join(cache, "cache", "download")}).String()
	w.goOK(t, dir, []string{"GOPROXY=" + proxy}, "run", "github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0", "generate")
	bin := filepath.Join(t.TempDir(), "task")
	w.goOK(t, dir, nil, "mod", "tidy")
	w.goOK(t, dir, nil, "test", "-c", "-mod=readonly", "-o", bin, "./cmd/catalogd")
	admin, dsn := taskDatabase(t, root, dir)
	for _, mode := range []string{"before", "after", "cancel", "race"} {
		t.Run(mode, func(t *testing.T) { exerciseTask(t, admin, dsn, bin, mode) })
	}
}

// Only the supervisor holds migration credentials. Even the manual recovery
// process uses the same restricted login as the HTTP and scheduler processes.
func taskDatabase(t *testing.T, root *pgxpool.Pool, dir string) (*pgxpool.Pool, string) {
	t.Helper()
	db := "task" + strings.ReplaceAll(uuid.NewString(), "-", "")
	role, password := db+"_app", uuid.NewString()
	run := func(pool *pgxpool.Pool, q string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run(root, "CREATE ROLE "+role+" LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD '"+password+"'")
	t.Cleanup(func() { run(root, "DROP ROLE "+role) })
	run(root, "CREATE DATABASE "+db)
	t.Cleanup(func() { run(root, "DROP DATABASE "+db+" WITH (FORCE)") })
	cfg := root.Config()
	cfg.ConnConfig.Database = db
	admin, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	set := appkit.MigrationSet{Schema: "catalog", Module: "catalog", FS: os.DirFS(filepath.Join(dir, "db/migrations"))}
	if err := pgmigrate.Runner(admin)(ctx, []appkit.MigrationSet{set}); err != nil {
		t.Fatal(err)
	}
	run(admin, "GRANT USAGE ON SCHEMA catalog TO "+role+"; GRANT SELECT, INSERT, UPDATE ON catalog.tasks, catalog.idempotency_keys TO "+role)
	conn := cfg.ConnConfig
	params := url.Values{}
	params.Set("host", conn.Host)
	params.Set("port", strconv.Itoa(int(conn.Port)))
	dsn := url.URL{Scheme: "postgres", User: url.UserPassword(role, password), Path: "/" + db, RawQuery: params.Encode()}
	return admin, dsn.String()
}

type taskResult struct {
	metrics map[string]int64
	err     error
}

func exerciseTask(t *testing.T, admin *pgxpool.Pool, dsn, bin, mode string) {
	id := uuid.NewString()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	// Deliberately no provider-side deduplication. Each POST is a real effect.
	var mu sync.Mutex
	var calls string
	loaded := map[string]bool{}
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if source, ok := strings.CutPrefix(r.URL.Path, "/barrier/"); ok {
			// Both processes have entered Save for revision zero. Neither may commit
			// a claim before the other reaches its CAS with the same expected revision.
			mu.Lock()
			if loaded[source] || mode != "race" || source != "race-caller" && source != "race-worker" {
				mu.Unlock()
				t.Error("unexpected claim", source)
				w.WriteHeader(409)
				return
			}
			loaded[source] = true
			if len(loaded) == 2 {
				close(release)
			}
			mu.Unlock()
			select {
			case <-release:
				w.WriteHeader(204)
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		}
		var state job.Execution
		err := admin.QueryRow(ctx, "SELECT state FROM catalog.tasks WHERE id=$1 AND tenant_id='fixture'", id).Scan(&state)
		if r.URL.Path != "/"+id || err != nil || state.Phase != job.Checking || state.Key != id || state.Revision < 1 {
			t.Errorf("effect without committed claim: %v %v", state, err)
			w.WriteHeader(409)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "POST":
			calls += "P"
			w.WriteHeader(201)
		case "GET":
			calls += "V"
			switch {
			case mode == "cancel" && strings.Count(calls, "V") <= 2:
				w.WriteHeader(503)
			case strings.Contains(calls, "P"):
				w.WriteHeader(200)
			default:
				w.WriteHeader(404)
			}
		default:
			w.WriteHeader(405)
		}
	}))
	defer srv.Close()

	start := func(action string, exit int) <-chan taskResult {
		done := make(chan taskResult, 1)
		go func() {
			child, stop := context.WithTimeout(ctx, 20*time.Second)
			defer stop()
			cmd := exec.CommandContext(child, bin, "-test.run=^TestManagedTaskHost$", id, action, srv.URL)
			cmd.Env = []string{"TASK_DATABASE_URL=" + dsn, "GORACE=atexit_sleep_ms=0 halt_on_error=1"}
			output, err := cmd.Output()
			var failure *exec.ExitError
			if errors.As(err, &failure) && exit != 0 && failure.ExitCode() == exit {
				err = nil
			}
			if child.Err() != nil || err != nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != exit {
				var detail string
				if failure != nil {
					detail = strings.ReplaceAll(string(failure.Stderr), dsn, "[redacted]")
				}
				done <- taskResult{err: fmt.Errorf("%s expected exit %d: %v %v %s", action, exit, err, child.Err(), detail)}
				return
			}
			var counts map[string]int64
			err = json.Unmarshal(bytes.TrimSuffix(output, []byte("PASS\n")), &counts)
			done <- taskResult{counts, err}
		}()
		return done
	}
	check := func(res taskResult, source string, stages ...string) {
		t.Helper()
		want := map[string]int64{}
		for _, stage := range stages {
			want[source+"/"+stage]++
		}
		if res.err != nil || res.metrics == nil || !maps.Equal(want, res.metrics) {
			t.Fatalf("metrics got %v want %v error %v", res.metrics, want, res.err)
		}
		t.Logf("process metrics %v", res.metrics)
	}
	state := func(rev int64, phase job.Phase, attempts, checks int, recovery bool, history string) {
		t.Helper()
		var row job.Execution
		var version int64
		if err := admin.QueryRow(ctx, "SELECT revision,state FROM catalog.tasks WHERE id=$1 AND tenant_id='fixture'", id).Scan(&version, &row); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		scheduled := phase == job.Ready || phase == job.Checking && !recovery
		if row.Key != id || version != rev || row.Revision != rev || row.Phase != phase || row.Checks != checks || row.Attempts != attempts || row.Recovery != recovery || row.Next.IsZero() == scheduled || calls != history {
			t.Fatalf("unexpected committed state rev=%d %+v provider=%q", version, row, calls)
		}
		t.Logf("revision=%d phase=%s attempts=%d checks=%d recovery=%t provider=%s", rev, phase, attempts, checks, recovery, calls)
	}
	worker := func(stages ...string) { t.Helper(); check(<-start("worker", 0), "scheduler", stages...) }
	switch mode {
	case "before":
		check(<-start("before", 23), "caller", "claim/checking")
		state(1, job.Checking, 1, 0, false, "")
		worker("verify/safe_to_retry", "save/ready")
		state(2, job.Ready, 1, 0, false, "V")
		worker("claim/checking", "dispatch/succeeded", "save/complete")
		state(4, job.Complete, 2, 0, false, "VP")
	case "after":
		check(<-start("after", 24), "caller", "claim/checking", "dispatch/succeeded")
		state(1, job.Checking, 1, 0, false, "P")
		worker("verify/succeeded", "save/complete")
		state(2, job.Complete, 1, 0, false, "PV")
	case "cancel":
		check(<-start("cancel", 0), "caller", "claim/checking", "dispatch/canceled")
		state(1, job.Checking, 1, 0, false, "P")
		worker("verify/unknown", "save/checking")
		state(2, job.Checking, 1, 1, false, "PV")
		worker("verify/unknown", "save/dead")
		state(3, job.Dead, 1, 2, false, "PVV")
		check(<-start("recover", 0), "caller", "recover/checking")
		state(4, job.Checking, 1, 0, true, "PVV")
		worker("verify/succeeded", "save/complete")
		state(5, job.Complete, 1, 0, true, "PVVV")
	case "race":
		caller, scheduler := start("race-caller", 0), start("race-worker", 0)
		a, b := <-caller, <-scheduler
		winner, loser := "caller", "scheduler"
		if b.metrics["scheduler/claim/checking"] == 1 {
			a, b = b, a
			winner, loser = loser, winner
		}
		check(a, winner, "claim/checking", "dispatch/succeeded", "save/complete")
		check(b, loser, "claim/conflict")
		state(2, job.Complete, 1, 0, false, "P")
	}
	check(<-start("replay", 0), "caller")
	mu.Lock()
	defer mu.Unlock()
	if strings.Count(calls, "P") != 1 || (mode == "race" && len(loaded) != 2) {
		t.Fatal("unexpected provider effects", calls)
	}
}
