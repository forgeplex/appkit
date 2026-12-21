package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/internal/metrics"
	"github.com/forgeplex/appkit/outbox"
	"github.com/forgeplex/appkit/pgtx"
)

const (
	relayStageEnv  = "APPKIT_RELAY_TEST_STAGE"
	relaySchemaEnv = "APPKIT_RELAY_TEST_SCHEMA"
	relayCrashExit = 74
	relayTopic     = "sample.created"
)

// The attempts log commits outside the consumer transaction. Effects have
// no unique constraint: only Inbox can suppress a duplicate business write.
func TestRelayCrashRecovery(t *testing.T) {
	if stage := os.Getenv(relayStageEnv); stage != "" {
		runRelayChild(t, stage, os.Getenv(relaySchemaEnv))
		return
	}
	pool := dbtest.Pool(t)
	for _, first := range []string{"ack_before_mark", "rollback"} {
		t.Run(first, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			schema := dbtest.Schema(t, pool, "relay_recovery", func(s string) string {
				return outbox.MigrationSQL(s) + fmt.Sprintf(`
                    CREATE TABLE %[1]s.effects(event_id uuid NOT NULL);
                    CREATE TABLE %[1]s.attempt_log(event_id uuid NOT NULL, token uuid NOT NULL, lease timestamptz NOT NULL,
                        stage text NOT NULL, attempted_at timestamptz NOT NULL DEFAULT now());`, s)
			})
			evt := appkit.Event{ID: uuid.NewString(), Topic: relayTopic}
			if err := pgtx.New(pool).Atomic(ctx, func(tc context.Context, w *pgtx.Writer) error {
				return outbox.Publish(tc, w, schema, evt)
			}); err != nil {
				t.Fatal(err)
			}

			// The parent has a separate connection and observes committed data only.
			// A crash does not increment attempts. A real rollback followed by
			// successful retry bookkeeping does, even after eventual delivery.
			check := func(stage string) {
				t.Helper()
				var deliveries, tokens, effects, inbox, attempts int
				var published, owner, failed, eligible bool
				err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT
                    (SELECT count(*) FROM %[1]s.attempt_log WHERE event_id=o.id),
                    (SELECT count(DISTINCT token) FROM %[1]s.attempt_log WHERE event_id=o.id),
                    (SELECT count(*) FROM %[1]s.effects WHERE event_id=o.id),
                    (SELECT count(*) FROM %[1]s.inbox WHERE event_id=o.id AND consumer='catalog' AND topic=o.topic),
                    attempts, published_at IS NOT NULL,
                    claimed_until IS NOT NULL AND claim_token IS NOT NULL,
                    failed_at IS NOT NULL,
                    CASE WHEN $2='ack_before_mark' THEN EXISTS(
                        SELECT FROM %[1]s.attempt_log a WHERE a.event_id=o.id AND a.token=o.claim_token AND a.lease=o.claimed_until)
                    WHEN $2='rollback' THEN claimed_until IS NULL AND claim_token IS NULL AND last_error IS NOT NULL
                    ELSE claimed_until IS NULL AND claim_token IS NULL AND EXISTS(
                        SELECT FROM %[1]s.attempt_log a JOIN %[1]s.attempt_log b USING(event_id)
                        WHERE a.event_id=o.id AND a.stage=$3 AND b.stage='restart'
                          AND (a.stage='rollback' OR b.attempted_at >= a.lease) AND b.attempted_at>=o.next_attempt_at)
                    END FROM %[1]s.outbox o WHERE id=$1`, schema), evt.ID, stage, first).Scan(
					&deliveries, &tokens, &effects, &inbox, &attempts, &published, &owner, &failed, &eligible)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s deliveries=%d distinct leases=%d effects=%d inbox=%d attempts=%d published=%t owner=%t",
					stage, deliveries, tokens, effects, inbox, attempts, published, owner)
				wantCalls, wantEffects, wantAttempts := 1, 1, 0
				if stage == "restart" {
					wantCalls = 2
				}
				if stage == "rollback" {
					wantEffects = 0
				}
				if first == "rollback" {
					wantAttempts = 1
				}
				if deliveries != wantCalls || tokens != wantCalls || effects != wantEffects || inbox != wantEffects || attempts != wantAttempts ||
					published != (stage == "restart") || owner != (stage == "ack_before_mark") || failed || !eligible {
					t.Fatalf("unexpected persisted state at %s, failed=%t eligible=%t", stage, failed, eligible)
				}
			}

			runRelayProcess(t, ctx, first, schema, func() { check(first) })
			check(first)
			runRelayProcess(t, ctx, "restart", schema, nil)
			check("restart")
		})
	}
}

// Pause at pgx's pre-execution hook, after Publish has actually returned
// success and before the marking statement can reach PostgreSQL. No
// production relay hook or time-based guess is involved.
type beforeRelayMark struct{ stop func() }

func (b beforeRelayMark) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if strings.Contains(q.SQL, "SET published_at = now()") {
		b.stop()
	}
	return ctx
}
func (beforeRelayMark) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func runRelayChild(t *testing.T, stage, schema string) {
	if !regexp.MustCompile(`^relay_recovery_[0-9]+_[0-9]+$`).MatchString(schema) ||
		(stage != "ack_before_mark" && stage != "rollback" && stage != "restart") {
		t.Fatal("invalid relay fixture")
	}
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	// A synchronous local snapshot, not a claim that an exporter could
	// flush these metrics on an actual process crash.
	report := func() {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(t.Context(), &rm); err != nil {
			t.Fatal(err)
		}
		counts := map[string]int64{}
		for _, scope := range rm.ScopeMetrics {
			for _, m := range scope.Metrics {
				if m.Name != "appkit.outbox.relay.events" {
					continue
				}
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					s, _ := p.Attributes.Value(metrics.AttrOutboxStage)
					o, _ := p.Attributes.Value(metrics.AttrOutcome)
					counts[s.AsString()+"/"+o.AsString()] += p.Value
				}
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(counts); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if stage == "ack_before_mark" {
		cfg.MaxConns = 3 // backlog collection uses another connection
		cfg.ConnConfig.Tracer = beforeRelayMark{stop: func() {
			report()
			var signal [1]byte
			if _, err := io.ReadFull(os.Stdin, signal[:]); err != nil || signal[0] != 'X' {
				t.Fatal("missing crash signal")
			}
			os.Exit(relayCrashExit)
		}}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rollback := errors.New("controlled rollback")
	consume := outbox.InboxWithTransactor(pool, pgtx.New(pool), schema, "catalog", func(tc context.Context, e appkit.Event) error {
		if _, err := pgtx.Bound(tc, pool).Exec(tc, "INSERT INTO "+schema+".effects VALUES ($1)", e.ID); err != nil {
			return err
		}
		if stage == "rollback" {
			return rollback
		}
		return nil
	})
	bus := outbox.NewDirectBus()
	bus.Subscribe(relayTopic, func(c context.Context, e appkit.Event) error {
		defer cancel() // stop after exactly this attempt, including its final SQL
		if _, err := pool.Exec(c, fmt.Sprintf(`INSERT INTO %[1]s.attempt_log(event_id,token,lease,stage)
            SELECT id,claim_token,claimed_until,$2 FROM %[1]s.outbox WHERE id=$1`, schema), e.ID, stage); err != nil {
			t.Fatal(err)
		}
		err := consume(c, e)
		if (stage == "rollback" && !errors.Is(err, rollback)) || (stage != "rollback" && err != nil) {
			t.Fatalf("unexpected inbox result %v", err)
		}
		return err
	})
	r := outbox.NewRelay(pool, schema, bus, outbox.WithLease(400*time.Millisecond), outbox.WithInterval(20*time.Millisecond))
	if err := r.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if stage == "ack_before_mark" || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("missed relay checkpoint")
	}
	report()
}

func runRelayProcess(t *testing.T, ctx context.Context, stage, schema string, beforeCrash func()) {
	t.Helper()
	child, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, os.Args[0], "-test.run=^TestRelayCrashRecovery$", "-test.count=1")
	cmd.Env = []string{"TEST_DATABASE_URL=" + os.Getenv("TEST_DATABASE_URL"), relayStageEnv + "=" + stage, relaySchemaEnv + "=" + schema}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cancel()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Logf("%s worker stderr: %s", stage, stderr.String())
		}
	}()
	var counts map[string]int64
	if err := json.NewDecoder(output).Decode(&counts); err != nil {
		t.Fatalf("%s missed checkpoint: %v", stage, err)
	}
	t.Logf("%s metrics %v", stage, counts)
	want := map[string]int64{"claim/ok": 1, "publish/started": 1}
	switch stage {
	case "ack_before_mark":
		want["publish/ok"] = 1
	case "rollback":
		want["publish/error"], want["retry/ok"] = 1, 1
	case "restart":
		want["publish/ok"], want["mark/ok"] = 1, 1
	}
	if !maps.Equal(counts, want) {
		t.Fatalf("want %v", want)
	}
	if stage == "ack_before_mark" {
		beforeCrash()
		if _, err := input.Write([]byte("X")); err != nil {
			t.Fatal(err)
		}
	}
	_ = input.Close()
	if _, err := io.Copy(io.Discard, output); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if child.Err() != nil || (stage == "ack_before_mark" && (!errors.As(err, &exit) || exit.ExitCode() != relayCrashExit)) ||
		(stage != "ack_before_mark" && err != nil) {
		t.Fatalf("unexpected relay exit for %s: %v, deadline: %v", stage, err, child.Err())
	}
}
