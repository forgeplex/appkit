package job

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestInspectMatchesAdvanceAndRecover(t *testing.T) {
	const key = "private-do-not-print"
	now := time.Unix(100, 0).UTC()
	later := now.Add(time.Nanosecond)
	ready := Execution{Key: key, Phase: Ready, Next: now}
	checking := Execution{Key: key, Phase: Checking, Attempts: 2, Next: now, Revision: 2}
	dead := Execution{Key: key, Phase: Dead, Attempts: 2, Checks: 2}
	with := func(e Execution, edit func(*Execution)) Execution { edit(&e); return e }
	for _, tc := range []struct {
		name  string
		e     Execution
		want  Decision
		order string
	}{
		{"initial", Execution{Key: key, Phase: Ready}, Decision{ActionDispatch, "ready", time.Time{}, false}, "claim dispatch complete"},
		{"due", ready, Decision{ActionDispatch, "ready", now, false}, "claim dispatch complete"},
		{"early", with(ready, func(e *Execution) { e.Next = later }), Decision{ActionWait, "waiting_dispatch", later, false}, ""},
		{"last check due", checking, Decision{ActionVerify, "checking", now, false}, "verify complete"},
		{"early verification", with(checking, func(e *Execution) { e.Next = later }), Decision{ActionWait, "waiting_verify", later, false}, ""},
		{"late recovery", with(checking, func(e *Execution) { e.Next = now.Add(-time.Minute); e.Recovery = true }), Decision{ActionVerify, "checking", now.Add(-time.Minute), false}, "verify complete"},
		{"complete", Execution{Key: key, Phase: Complete, Next: later}, Decision{Action: ActionStop, Reason: "complete"}, ""},
		{"manual", dead, Decision{Action: ActionStop, Reason: "dead", CanRecover: true}, ""},
		{"invalid for recovery", Execution{Key: key, Phase: Dead}, Decision{Action: ActionStop, Reason: "dead"}, ""},
		{"zero", Execution{}, Decision{Action: ActionInvalid, Reason: "invalid_execution"}, ""},
		{"unknown", Execution{Key: key, Phase: Phase(key)}, Decision{Action: ActionInvalid, Reason: "unknown_phase"}, ""},
		{"exhausted attempts", with(ready, func(e *Execution) { e.Attempts = 2 }), Decision{Action: ActionInvalid, Reason: "attempts_exhausted"}, ""},
		{"exhausted checks", with(checking, func(e *Execution) { e.Checks = 2 }), Decision{Action: ActionInvalid, Reason: "checks_exhausted"}, ""},
		{"no attempt", with(checking, func(e *Execution) { e.Attempts = 0 }), Decision{Action: ActionInvalid, Reason: "missing_attempt"}, ""},
		{"negative attempts", with(ready, func(e *Execution) { e.Attempts = -1 }), Decision{Action: ActionInvalid, Reason: "invalid_counts"}, ""},
		{"negative checks", with(checking, func(e *Execution) { e.Checks = -1 }), Decision{Action: ActionInvalid, Reason: "invalid_counts"}, ""},
		{"lower budget", with(checking, func(e *Execution) { e.Attempts = 3 }), Decision{Action: ActionInvalid, Reason: "invalid_counts"}, ""},
		{"manual after lower check budget", with(dead, func(e *Execution) { e.Checks = 3 }), Decision{Action: ActionInvalid, Reason: "invalid_counts", CanRecover: true}, ""},
		{"negative revision", with(dead, func(e *Execution) { e.Revision = -1 }), Decision{Action: ActionInvalid, Reason: "invalid_revision"}, ""},
		{"claim overflow", with(ready, func(e *Execution) { e.Revision = math.MaxInt64 - 1 }), Decision{Action: ActionInvalid, Reason: "invalid_revision"}, ""},
		{"result overflow", with(checking, func(e *Execution) { e.Revision = math.MaxInt64 }), Decision{Action: ActionInvalid, Reason: "invalid_revision"}, ""},
		{"last recoverable revision", with(dead, func(e *Execution) { e.Revision = math.MaxInt64 - 2 }), Decision{Action: ActionStop, Reason: "dead", CanRecover: true}, ""},
		{"recover cannot verify", with(dead, func(e *Execution) { e.Revision = math.MaxInt64 - 1 }), Decision{Action: ActionStop, Reason: "dead"}, ""},
		{"recover overflow", with(dead, func(e *Execution) { e.Revision = math.MaxInt64 }), Decision{Action: ActionStop, Reason: "dead"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var saved Execution
			p := Policy{
				Timeout: time.Second, Backoff: time.Second, MaxAttempts: 2,
				Dispatch: func(context.Context, string) Verdict { calls = append(calls, "dispatch"); return Succeeded },
				Verify:   func(context.Context, string) Verdict { calls = append(calls, "verify"); return Succeeded },
				Save: func(_ context.Context, e Execution, _ int64) error {
					saved = e
					switch {
					case e.Recovery && e.Phase == Checking:
						calls = append(calls, "recover")
					case e.Phase == Checking:
						calls = append(calls, "claim")
					default:
						calls = append(calls, string(e.Phase))
					}
					return nil
				},
			}
			before := tc.e
			d := p.Inspect(tc.e, now)
			b, err := json.Marshal(d)
			if err != nil || d != tc.want || p.Inspect(tc.e, now) != d || strings.Contains(string(b), key) || len(calls) != 0 || tc.e != before {
				t.Fatalf("decision %s want %+v err=%v calls=%v", b, tc.want, err, calls)
			}
			err = p.Advance(t.Context(), tc.e, now)
			if (err != nil) != (d.Action == ActionInvalid) || strings.Join(calls, " ") != tc.order {
				t.Fatalf("Advance %v %v, want %s", calls, err, tc.order)
			}
			calls = nil
			if err = p.Recover(t.Context(), tc.e); (err == nil) != d.CanRecover {
				t.Fatal(err, d)
			}
			if d.CanRecover {
				if strings.Join(calls, " ") != "recover" || !saved.Recovery || saved.Phase != Checking || p.Inspect(saved, now).Action != ActionVerify {
					t.Fatalf("recovery %v %+v", calls, saved)
				}
			} else if len(calls) > 0 {
				t.Fatalf("unexpected recovery %v", calls)
			}
		})
	}
}

func TestInspectReadOnly(t *testing.T) {
	now := time.Unix(42, 0)
	e := Execution{Key: "private", Phase: Ready, Next: now.Add(time.Second)}
	var p Policy
	if d := p.Inspect(e, now); d.Action != ActionInvalid || d.Reason != "invalid_policy" || p.Advance(t.Context(), e, now) == nil {
		t.Fatal(d)
	}
	p = Policy{
		Timeout: time.Second, Backoff: time.Second, MaxAttempts: 1,
		Save:     func(context.Context, Execution, int64) error { panic("unexpected save") },
		Verify:   func(context.Context, string) Verdict { panic("unexpected check") },
		Dispatch: func(context.Context, string) Verdict { panic("unexpected dispatch") },
	}
	if d := p.Inspect(e, time.Time{}); d.Action != ActionInvalid || p.Advance(t.Context(), e, time.Time{}) == nil {
		t.Fatal(d)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// Cancellation precedes early return for a valid record, but not a terminal one.
	if err := p.Advance(ctx, e, now); err != context.Canceled {
		t.Fatal(err)
	}
	if err := p.Advance(ctx, Execution{Key: e.Key, Phase: Complete}, now); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 64 {
		wg.Go(func() {
			if d := p.Inspect(e, now.Add(time.Duration(i)*time.Second)); (d.Action == ActionWait) != (i == 0) || (d.Action == ActionDispatch) != (i > 0) {
				t.Error(d)
			}
		})
	}
	wg.Wait()
}

func ExamplePolicy_Inspect() {
	policy := Policy{
		Timeout: time.Second, Backoff: time.Minute, MaxAttempts: 2,
		Save:     func(context.Context, Execution, int64) error { panic("no save") },
		Dispatch: func(context.Context, string) Verdict { panic("no dispatch") },
		Verify:   func(context.Context, string) Verdict { panic("no verification") },
	}
	due := time.Unix(100, 0)
	snapshot := Execution{Key: "private", Phase: Checking, Attempts: 2, Revision: 3, Next: due}
	before, at := policy.Inspect(snapshot, due.Add(-time.Second)), policy.Inspect(snapshot, due)
	fmt.Println(before.Action, before.Due.Unix(), at.Action, at.CanRecover)
	// Output: wait 100 verify false
}
