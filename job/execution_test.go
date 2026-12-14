package job

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/forgeplex/appkit/internal/dbtest"
	"testing"
	"time"
)

func TestDurableExecution(t *testing.T) {
	ctx := t.Context()
	now := time.Unix(500, 0)
	state := Execution{Key: "original", Phase: Ready}
	var dispatched, verified int
	crash := errors.New("lost result")
	policy := Policy{Timeout: time.Second, Backoff: time.Minute, MaxAttempts: 2,
		Save: func(_ context.Context, next Execution, expected int64) error {
			if expected != state.Revision || next.Revision != expected+1 {
				return errors.New("stale revision")
			}
			if next.Revision == 2 && verified == 0 {
				return crash
			}
			state = next
			return nil
		},
		Dispatch: func(_ context.Context, key string) Verdict {
			if state.Phase != Checking || key != state.Key {
				t.Fatal(state)
			}
			dispatched++
			return Succeeded
		},
		Verify: func(_ context.Context, key string) Verdict {
			if key != state.Key {
				t.Fatal(key)
			}
			verified++
			return Unknown
		},
	}
	old := state
	if err := policy.Advance(ctx, state, now); !errors.Is(err, crash) {
		t.Fatal(err)
	}
	if err := policy.Advance(ctx, old, now); err == nil {
		t.Fatal("repeated stale dispatch")
	}
	tick := func() {
		if err := policy.Advance(ctx, state, now); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	if verified != 0 || dispatched != 1 {
		t.Fatal(state)
	}
	now = state.Next
	tick()
	now = state.Next
	tick()
	if state.Phase != Dead || verified != 2 || dispatched != 1 {
		t.Fatal(state)
	}
	if err := policy.Recover(ctx, state); err != nil {
		t.Fatal(err)
	}
	policy.Verify = func(context.Context, string) Verdict { return Succeeded }
	tick()
	if state.Phase != Complete || dispatched != 1 {
		t.Fatal(state)
	}
}

func TestTaskTimeoutAndRetry(t *testing.T) {
	e := Execution{Key: "action", Phase: Ready}
	now := time.Now()
	p := Policy{MaxAttempts: 2, Timeout: time.Millisecond, Backoff: time.Second,
		Dispatch: func(ctx context.Context, _ string) Verdict { <-ctx.Done(); return SafeToRetry },
		Verify:   func(context.Context, string) Verdict { return SafeToRetry },
		Save:     func(_ context.Context, v Execution, _ int64) error { e = v; return nil }}
	tick := func() {
		if err := p.Advance(t.Context(), e, now); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	if e.Phase != Checking {
		t.Fatal(e)
	}
	now = e.Next
	tick()
	if e.Phase != Ready || !e.Next.Equal(now.Add(time.Second)) {
		t.Fatal(e)
	}
	p.Dispatch = p.Verify
	now = e.Next
	tick()
	if e.Phase != Dead || e.Attempts != 2 {
		t.Fatal(e)
	}
	if err := p.Recover(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	tick()
	if e.Phase != Ready || e.Attempts != 0 {
		t.Fatal(e)
	}
}

func TestExecutionRecoveryPostgres(t *testing.T) {
	ctx := t.Context()
	db := dbtest.Pool(t)
	schema := dbtest.Schema(t, db, "job_run", func(s string) string {
		return "CREATE TABLE " + s + ".tasks(id text PRIMARY KEY,revision bigint NOT NULL,body jsonb NOT NULL)"
	})
	key := "invoice:17"
	now := time.Now().UTC()
	first := Execution{Key: key, Phase: Ready}
	data, err := json.Marshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "INSERT INTO "+schema+".tasks VALUES($1,0,$2)", key, data); err != nil {
		t.Fatal(err)
	}
	load := func() Execution {
		var b []byte
		if err := db.QueryRow(ctx, "SELECT body FROM "+schema+".tasks WHERE id=$1", key).Scan(&b); err != nil {
			t.Fatal(err)
		}
		var v Execution
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	save := func(ctx context.Context, v Execution, rev int64) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		tag, err := db.Exec(ctx, "UPDATE "+schema+".tasks SET revision=$1,body=$2 WHERE id=$3 AND revision=$4", v.Revision, b, v.Key, rev)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("stale")
		}
		return nil
	}
	attempts := 0
	interrupted := errors.New("interrupted")
	p := Policy{Timeout: time.Second, Backoff: time.Minute, MaxAttempts: 2,
		Save: func(c context.Context, v Execution, r int64) error {
			if v.Phase == Complete {
				return interrupted
			}
			return save(c, v, r)
		},
		Dispatch: func(context.Context, string) Verdict { attempts++; return Succeeded },
		Verify: func(_ context.Context, id string) Verdict {
			if id != key {
				t.Fatal(id)
			}
			return Succeeded
		}}
	if err := p.Advance(ctx, load(), now); !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	p.Save = save
	if err := p.Advance(ctx, first, now); err == nil {
		t.Fatal("stale dispatch")
	}
	if err := p.Advance(ctx, load(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || load().Phase != Complete {
		t.Fatal(attempts, load())
	}
}

func TestVerificationBackoffAcrossRestarts(t *testing.T) {
	now := time.Unix(100, 0)
	state := Execution{Key: "pending", Phase: Ready}
	sends, checks := 0, 0
	p := Policy{Timeout: time.Second, Backoff: 15 * time.Minute, MaxAttempts: 5,
		Dispatch: func(context.Context, string) Verdict { sends++; return Unknown },
		Verify:   func(context.Context, string) Verdict { checks++; return Unknown },
		Save: func(_ context.Context, e Execution, prev int64) error {
			if e.Revision != prev+1 || prev != state.Revision {
				t.Fatalf("unexpected revision: %+v after %+v", e, state)
			}
			state = e
			return nil
		},
	}
	tick := func(at time.Time) {
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		var restored Execution
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatal(err)
		}
		if err := p.Advance(t.Context(), restored, at); err != nil {
			t.Fatal(err)
		}
	}
	for i, minutes := range []int{15, 30, 60, 60, 60} {
		tick(now)
		want := now.Add(time.Duration(minutes) * time.Minute)
		if !state.Next.Equal(want) || state.Phase != Checking || state.Checks != i || checks != i || sends != 1 {
			t.Fatalf("step %d: %+v sends=%d checks=%d", i, state, sends, checks)
		}
		revision := state.Revision
		tick(want.Add(-time.Nanosecond))
		if state.Revision != revision || checks != i || sends != 1 {
			t.Fatal("early verification")
		}
		now = want
	}
	tick(now)
	if state.Phase != Dead || checks != 5 || !state.Next.IsZero() || sends != 1 {
		t.Fatal(state)
	}
	invalid := state
	invalid.Phase = Checking
	if err := p.Advance(t.Context(), invalid, now); err == nil || checks != 5 {
		t.Fatal("exhausted checking state executed")
	}
	if err := p.Recover(t.Context(), state); err != nil {
		t.Fatal(err)
	}
	if !state.Next.IsZero() || state.Checks != 0 {
		t.Fatal("recovery must be immediately eligible")
	}
	for i, minutes := range []int{15, 30, 60, 60} {
		tick(now)
		if state.Phase != Checking || sends != 1 || checks != 6+i || state.Checks != 1+i || !state.Next.Equal(now.Add(time.Duration(minutes)*time.Minute)) {
			t.Fatal(state)
		}
		now = state.Next
	}
	tick(now)
	if state.Phase != Dead || sends != 1 || checks != 10 || state.Checks != 5 {
		t.Fatal(state)
	}
}
