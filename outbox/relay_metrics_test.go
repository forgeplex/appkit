package outbox

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/internal/metrics"
)

// The framework binds the global provider once. Collect deltas and discard
// prior values before each (non-parallel) case, including under -count.
var relayReader = sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(sdkmetric.DeltaTemporalitySelector))

func TestMain(m *testing.M) {
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(relayReader)))
	os.Exit(m.Run())
}

func relayDeltas(t *testing.T) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := relayReader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch m.Name {
			case "appkit.outbox.relay.events":
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					stage, s := p.Attributes.Value(metrics.AttrOutboxStage)
					outcome, o := p.Attributes.Value(metrics.AttrOutcome)
					if !s || !o || p.Attributes.Len() != 2 {
						t.Fatalf("unexpected relay labels %v", p.Attributes.ToSlice())
					}
					counts[stage.AsString()+"/"+outcome.AsString()] += p.Value
				}
			case "appkit.outbox.delivery.duration":
				for _, p := range m.Data.(metricdata.Histogram[float64]).DataPoints {
					outcome, _ := p.Attributes.Value(metrics.AttrOutcome)
					counts["legacy/"+outcome.AsString()] += int64(p.Count)
				}
			case "appkit.outbox.dead":
				for _, p := range m.Data.(metricdata.Sum[int64]).DataPoints {
					counts["legacy/dead"] += p.Value
				}
			}
		}
	}
	return counts
}

func TestRelayDeliveryMetrics(t *testing.T) {
	for _, tc := range []struct {
		name       string
		meta       string
		publishErr error
		want       map[string]int64
	}{
		{"decode", `{"invalid":1}`, nil, map[string]int64{"decode/error": 1}},
		{"panic", "", nil, map[string]int64{"publish/started": 1, "publish/panic": 1}},
		{"ack", "", nil, map[string]int64{"publish/started": 1, "publish/ok": 1, "legacy/ok": 1}},
		{"error", "", errors.New("private cause"), map[string]int64{"publish/started": 1, "publish/error": 1, "legacy/error": 1}},
		{"cancel", "", fmt.Errorf("bus: %w", context.Canceled), map[string]int64{"publish/started": 1, "publish/canceled": 1, "legacy/error": 1}},
		{"timeout", "", context.DeadlineExceeded, map[string]int64{"publish/started": 1, "publish/timeout": 1, "legacy/error": 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			r := NewRelay(nil, "ledger", busFunc(func(ctx context.Context, evt appkit.Event) error {
				switch tc.name {
				case "panic":
					panic("consumer panic")
				case "cancel":
					cancel()
				case "decode":
					t.Fatal("bus reached after invalid metadata")
				}
				return tc.publishErr
			}))
			relayDeltas(t)
			err := r.deliver(ctx, claimedEvent{id: "private", topic: "sample", payload: []byte("secret"), meta: []byte(tc.meta)})
			if (err == nil) != (tc.name == "ack") || (tc.publishErr != nil && !errors.Is(err, tc.publishErr)) {
				t.Fatalf("deliver err = %v", err)
			}
			if got := relayDeltas(t); !maps.Equal(got, tc.want) {
				t.Fatalf("metrics = %v want %v", got, tc.want)
			}
		})
	}
}

// Claim five messages. The third publish fails. Before the first worker
// finalizes, a second worker claims one acknowledged row, the failed row
// and an unattempted row. Each SQL statement must report its own row count.
func TestRelayPartialSettlementMetrics(t *testing.T) {
	pool := dbtest.Pool(t)
	for _, tc := range []struct {
		name                           string
		takeover, dead, remove, reject bool
	}{
		{name: "retry"},
		{name: "delete_and_dead", remove: true, dead: true},
		{name: "late_retry", takeover: true},
		{name: "late_dead_and_delete", takeover: true, remove: true, dead: true},
		{name: "database_error", reject: true},
		{name: "database_error_dead", reject: true, dead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			schema := dbtest.Schema(t, pool, "relay_metrics", MigrationSQL)
			table := schema + ".outbox"
			if _, err := pool.Exec(ctx, `INSERT INTO `+table+` (id,topic,payload,created_at)
                SELECT gen_random_uuid(), 'sample', to_jsonb(i), now() + i * interval '1 second' FROM generate_series(1,5) i`); err != nil {
				t.Fatal(err)
			}
			if tc.reject {
				if _, err := pool.Exec(ctx, `ALTER TABLE `+table+` ADD CHECK (published_at IS NULL AND attempts = 0)`); err != nil {
					t.Fatal(err)
				}
			}
			fail := errors.New("publish refused")
			calls := 0
			var newToken string
			r := NewRelay(pool, schema, busFunc(func(ctx context.Context, evt appkit.Event) error {
				calls++
				if calls != 3 {
					return nil
				}
				if tc.takeover {
					if _, err := pool.Exec(ctx, `UPDATE `+table+` SET claimed_until=now()-interval '1 second'
                           WHERE payload IN ('2','3','4')`); err != nil {
						t.Fatal(err)
					}
					second, err := NewRelay(pool, schema, nil).claim(ctx)
					if err != nil || len(second) != 3 {
						t.Fatalf("takeover=%d err=%v", len(second), err)
					}
					newToken = second[0].claimToken
				}
				return fail
			}), WithDeleteOnPublish(tc.remove), WithInterval(time.Minute))
			if tc.dead {
				r.maxAttempts = 1
			}
			relayDeltas(t)
			n, err := r.relayOnce(ctx)
			if n != 5 || calls != 3 || !errors.Is(err, fail) || errors.Is(err, errRelayLeaseLost) != tc.takeover {
				t.Fatalf("claimed=%d calls=%d err=%v", n, calls, err)
			}

			mark, failure := "mark", "retry"
			if tc.remove {
				mark = "delete"
			}
			if tc.dead {
				failure = "dead"
			}
			want := map[string]int64{"claim/ok": 5, "publish/started": 3, "publish/ok": 2, "publish/error": 1, "legacy/ok": 2, "legacy/error": 1}
			switch {
			case tc.reject:
				want["mark/error"], want[failure+"/error"], want["release/ok"] = 2, 1, 2
			case tc.takeover:
				want[mark+"/ok"], want[mark+"/lease_lost"] = 1, 1
				want[failure+"/lease_lost"] = 1
				want["release/ok"], want["release/lease_lost"] = 1, 1
			default:
				want[mark+"/ok"], want[failure+"/ok"], want["release/ok"] = 2, 1, 2
				if tc.dead {
					want["legacy/dead"] = 1
				}
			}
			if got := relayDeltas(t); !maps.Equal(got, want) {
				t.Fatalf("metrics = %v want %v", got, want)
			}
			// Read each category back independently. Unattempted rows can
			// lose ownership too, but their attempts must remain at zero.
			var rows, marked, owned, taken, released, retried, dead int64
			if err := pool.QueryRow(ctx, `SELECT count(*), count(published_at),
                count(claim_token), count(*) FILTER (WHERE claim_token::text=$1),
                count(*) FILTER (WHERE payload IN ('4','5') AND claimed_until IS NULL AND attempts=0),
                count(*) FILTER (WHERE attempts=1 AND next_attempt_at>now()),
                count(*) FILTER (WHERE attempts=1 AND failed_at IS NOT NULL)
                FROM `+table, newToken).Scan(&rows, &marked, &owned, &taken, &released, &retried, &dead); err != nil {
				t.Fatal(err)
			}
			lost := want[mark+"/lease_lost"] + want[failure+"/lease_lost"] + want["release/lease_lost"]
			if 5-rows != want["delete/ok"] || marked != want["mark/ok"] || taken != lost ||
				owned != lost+want["mark/error"]+want[failure+"/error"] || released != want["release/ok"] ||
				retried != want["retry/ok"] || dead != want["dead/ok"] {
				t.Fatalf("rows=%d marked=%d owned=%d taken=%d released=%d retried=%d dead=%d want=%v", rows, marked, owned, taken, released, retried, dead, want)
			}
		})
	}
}
