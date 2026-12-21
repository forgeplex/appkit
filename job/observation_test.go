package job

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/internal/dbtest"
	"github.com/forgeplex/appkit/internal/metrics"
)

// The framework binds all instruments on first use. Install a single reader
// before any scheduler starts, and compare deltas in non-parallel tests.
var executionReader = sdkmetric.NewManualReader()

func TestMain(m *testing.M) {
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(executionReader)))
	os.Exit(m.Run())
}

func executionCounts(t *testing.T) map[string]int64 {
	t.Helper()
	var data metricdata.ResourceMetrics
	if err := executionReader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "appkit.job.execution" {
				continue
			}
			for _, pt := range m.Data.(metricdata.Sum[int64]).DataPoints {
				source, _ := pt.Attributes.Value(metrics.AttrJobSource)
				stage, _ := pt.Attributes.Value(metrics.AttrJobStage)
				outcome, _ := pt.Attributes.Value(metrics.AttrOutcome)
				if pt.Attributes.Len() != 3 {
					t.Fatal(pt.Attributes)
				}
				got[source.AsString()+"/"+stage.AsString()+"/"+outcome.AsString()] += pt.Value
			}
		}
	}
	return got
}

func checkDelta(t *testing.T, before, want map[string]int64) {
	t.Helper()
	got := executionCounts(t)
	for k, n := range before {
		got[k] -= n
		if got[k] == 0 {
			delete(got, k)
		}
	}
	if !maps.Equal(got, want) {
		t.Fatalf("observed %v want %v", got, want)
	}
}

func TestExecutionStages(t *testing.T) {
	now := time.Unix(50, 0)
	const key = "hidden-key"
	ready := Execution{Key: key, Phase: Ready}
	checking := Execution{Key: key, Phase: Checking, Attempts: 1}
	storage := errors.New("do not expose storage details")
	stale := fmt.Errorf("confidential: %w", ErrRevisionConflict)
	for _, tc := range []struct {
		name     string
		initial  Execution
		verdict  Verdict
		failSave int
		wantErr  error
		want     string
	}{
		{"commit", ready, Succeeded, 0, nil, "claim/checking dispatch/succeeded save/complete"},
		{"claim conflict", ready, Succeeded, 1, stale, "claim/conflict"},
		{"failed claim", ready, Succeeded, 1, storage, "claim/error"},
		{"lost commit", ready, Succeeded, 2, storage, "claim/checking dispatch/succeeded save/error"},
		{"late commit", ready, Succeeded, 2, context.DeadlineExceeded, "claim/checking dispatch/succeeded save/timeout"},
		{"unconfirmed", ready, Unknown, 0, nil, "claim/checking dispatch/unknown save/checking"},
		{"fresh retry", ready, SafeToRetry, 0, nil, "claim/checking dispatch/safe_to_retry save/ready"},
		{"rejected", ready, PermanentFailure, 0, nil, "claim/checking dispatch/permanent_failure save/dead"},
		{"checked", checking, Succeeded, 0, nil, "verify/succeeded save/complete"},
		{"stale verification", checking, Succeeded, 1, stale, "verify/succeeded save/conflict"},
		{"verify failed", checking, Succeeded, 1, context.Canceled, "verify/succeeded save/canceled"},
		{"verify retry", checking, SafeToRetry, 0, nil, "verify/safe_to_retry save/ready"},
		{"unrecognized", checking, Verdict(255), 0, nil, "verify/unknown save/checking"},
		{"budget", Execution{Key: key, Phase: Checking, Attempts: 1, Checks: 1}, Unknown, 0, nil, "verify/unknown save/dead"},
		{"wait", Execution{Key: key, Phase: Checking, Attempts: 1, Next: now.Add(1)}, Succeeded, 0, nil, "decision/not_due"},
		{"closed", Execution{Key: key, Phase: Complete}, Succeeded, 0, nil, "decision/terminal"},
		{"cancel", ready, Succeeded, 0, context.Canceled, "decision/canceled"},
		{"cancel after claim", ready, Succeeded, 0, context.Canceled, "claim/checking decision/canceled"},
		{"cancel in call", checking, Succeeded, 0, context.Canceled, "verify/canceled"},
		{"timeout", ready, Succeeded, 0, nil, "claim/checking dispatch/timeout save/checking"},
	} {
		for _, source := range []string{sourceCaller, sourceScheduler} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var calls []string
				var saves int
				external := func(stage string) func(context.Context, string) Verdict {
					return func(run context.Context, _ string) Verdict {
						calls = append(calls, stage)
						switch tc.name {
						case "cancel in call":
							cancel()
						case "timeout":
							<-run.Done()
						}
						return tc.verdict
					}
				}
				p := Policy{MaxAttempts: 2, Timeout: time.Second, Backoff: time.Second, Dispatch: external("dispatch"), Verify: external("verify"),
					Save: func(_ context.Context, v Execution, prev int64) error {
						saves++
						if v.Revision != prev+1 {
							t.Fatal(v, prev)
						}
						if saves == 1 && tc.initial.Phase == Ready {
							calls = append(calls, "claim")
						} else {
							calls = append(calls, "save")
						}
						if tc.name == "cancel after claim" {
							cancel()
						}
						if saves == tc.failSave {
							return tc.wantErr
						}
						return nil
					},
				}
				switch tc.name {
				case "timeout":
					p.Timeout = time.Millisecond
				case "cancel":
					cancel()
				}
				before := executionCounts(t)
				_ = p.Inspect(tc.initial, now)
				var err error
				if source == sourceCaller {
					err = p.Advance(ctx, tc.initial, now)
				} else {
					err = p.advance(ctx, tc.initial, now, sourceScheduler)
				}
				if err != tc.wantErr {
					t.Fatalf("got %v want %v", err, tc.wantErr)
				}
				want := map[string]int64{}
				var order []string
				for _, label := range strings.Fields(tc.want) {
					stage, _, _ := strings.Cut(label, "/")
					if stage != "decision" {
						order = append(order, stage)
					}
					want[source+"/"+label]++
				}
				if strings.Join(order, " ") != strings.Join(calls, " ") {
					t.Fatalf("called %v want %v", calls, order)
				}
				checkDelta(t, before, want)
			})
		}
	}
}

func TestRecoveryObservation(t *testing.T) {
	p := Policy{MaxAttempts: 1, Timeout: time.Second, Backoff: time.Second,
		Dispatch: func(context.Context, string) Verdict { panic("unexpected dispatch") },
		Verify:   func(context.Context, string) Verdict { panic("unexpected verification") },
	}
	e := Execution{Key: "private", Phase: Dead, Attempts: 1}
	saves := 0
	p.Save = func(_ context.Context, next Execution, rev int64) error {
		saves++
		if rev != e.Revision || next.Phase != Checking || !next.Recovery {
			t.Fatal(next)
		}
		if saves == 1 {
			return ErrRevisionConflict
		}
		e = next
		return nil
	}
	before := executionCounts(t)
	if p.Recover(t.Context(), e) != ErrRevisionConflict || p.Recover(t.Context(), e) != nil || p.Recover(t.Context(), e) == nil || saves != 2 {
		t.Fatal(saves, e)
	}
	checkDelta(t, before, map[string]int64{"caller/recover/conflict": 1, "caller/recover/checking": 1, "caller/recover/invalid": 1})
}

func TestSameRevisionObservation(t *testing.T) {
	e := Execution{Key: "private", Phase: Ready}
	var revision, effects atomic.Int64
	p := Policy{MaxAttempts: 2, Timeout: time.Second, Backoff: time.Second,
		Dispatch: func(context.Context, string) Verdict { effects.Add(1); return Succeeded },
		Verify:   func(context.Context, string) Verdict { panic("unexpected verification") },
		Save: func(_ context.Context, next Execution, rev int64) error {
			if !revision.CompareAndSwap(rev, next.Revision) {
				return ErrRevisionConflict
			}
			return nil
		},
	}
	const workers = 16
	before := executionCounts(t)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			err := p.advance(t.Context(), e, time.Unix(100, 0), sourceScheduler)
			if err != nil && err != ErrRevisionConflict {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if effects.Load() != 1 || revision.Load() != 2 {
		t.Fatal(effects.Load(), revision.Load())
	}
	checkDelta(t, before, map[string]int64{"scheduler/claim/checking": 1, "scheduler/dispatch/succeeded": 1, "scheduler/save/complete": 1, "scheduler/claim/conflict": workers - 1})
}

// Run the real registered worker under a PostgreSQL lock. Failure to save
// the result must fail the old round metric too, without a second dispatch.
func TestRegisteredJobObservation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db := dbtest.Pool(t)
	name := dbtest.Schema(t, db, "observe", nil)
	observed := make(chan struct{})
	var reads int
	var effects atomic.Int32
	next := func(ctx context.Context) (*Work, error) {
		reads++
		if reads != 1 {
			// This barrier is entered after runOnce has recorded the first
			// round. Stop here so no second round can be counted.
			if reads == 2 {
				close(observed)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return &Work{
			Execution: Execution{Key: "record", Phase: Ready},
			Dispatch:  func(context.Context, string) Verdict { effects.Add(1); return Succeeded },
			Verify:    func(context.Context, string) Verdict { t.Error("unexpected verify"); return Unknown },
			Save: func(_ context.Context, e Execution, _ int64) error {
				if e.Phase == Complete {
					return errors.New("storage down")
				}
				return nil
			},
		}, nil
	}
	m := appkit.ModuleFunc("example", func(r *appkit.Registry) error {
		return Register(r, db, name, 10*time.Millisecond, 5*time.Second, time.Second, 2, next)
	})
	before := executionCounts(t)
	host, err := appkit.New([]appkit.Module{m}, appkit.Headless(), appkit.SkipMigrations()).Start(ctx)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-observed:
	case <-ctx.Done():
	}
	stop, stopCancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer stopCancel()
	if err := host.Shutdown(stop); err != nil || ctx.Err() != nil || effects.Load() != 1 {
		t.Fatal(err, ctx.Err(), effects.Load())
	}
	checkDelta(t, before, map[string]int64{"scheduler/claim/checking": 1, "scheduler/dispatch/succeeded": 1, "scheduler/save/error": 1})
	var data metricdata.ResourceMetrics
	if err := executionReader.Collect(t.Context(), &data); err != nil {
		t.Fatal(err)
	}
	var rounds uint64
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "appkit.job.run.duration" {
				continue
			}
			for _, pt := range m.Data.(metricdata.Histogram[float64]).DataPoints {
				job, _ := pt.Attributes.Value(metrics.AttrJob)
				outcome, _ := pt.Attributes.Value(metrics.AttrOutcome)
				if job.AsString() != name {
					continue
				}
				if outcome.AsString() != metrics.OutcomeError {
					t.Fatal(pt.Attributes)
				}
				rounds += pt.Count
			}
		}
	}
	if rounds != 1 {
		t.Fatal(rounds)
	}
}
