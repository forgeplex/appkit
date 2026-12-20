package job

import (
	"context"
	"errors"
	"time"
)

// Phase is persisted with the original business identifier. Checking is
// durable before dispatch, so a restart cannot imply an automatic resend.
type Phase string

const (
	Ready    Phase = "ready"
	Checking Phase = "checking"
	Complete Phase = "complete"
	Dead     Phase = "dead"
)

type Execution struct {
	Key      string
	Phase    Phase
	Attempts int
	Checks   int
	Recovery bool
	Next     time.Time
	Revision int64
}

// Verdict is returned by the domain after execution or reconciliation.
type Verdict uint8

const (
	Unknown Verdict = iota
	Succeeded
	SafeToRetry
	PermanentFailure
)

// Save must durably compare-and-swap the prior revision before returning.
// Scheduled callbacks run under the task's cluster lock. A synchronous
// first attempt may race the scheduler and relies on the same revision CAS.
type Policy struct {
	Timeout, Backoff time.Duration
	MaxAttempts      int
	Dispatch, Verify func(context.Context, string) Verdict
	Save             func(context.Context, Execution, int64) error
}

func (p Policy) validate() error {
	if p.Timeout <= 0 || p.Backoff <= 0 || p.Backoff > time.Hour || p.MaxAttempts < 1 || p.MaxAttempts > 100 || p.Dispatch == nil || p.Verify == nil || p.Save == nil {
		return errors.New("job: incomplete execution policy")
	}
	return nil
}
func (p Policy) save(ctx context.Context, e Execution) error {
	expected := e.Revision
	e.Revision++
	return p.Save(ctx, e, expected)
}

// delay uses a separate counter for each dispatch and its verification series.
func (p Policy) delay(doublings int) time.Duration {
	delay := p.Backoff
	for i := 0; i < doublings && delay < time.Hour; i++ {
		delay = min(2*delay, time.Hour)
	}
	return delay
}

// Advance performs at most one dispatch or verification. It never sleeps
// inside the transaction or keeps database locks over an external call.
func (p Policy) Advance(ctx context.Context, e Execution, now time.Time) error {
	if err := p.validate(); err != nil {
		return err
	}
	if e.Key == "" || e.Revision < 0 || e.Checks < 0 || e.Checks > p.MaxAttempts || e.Attempts < 0 || e.Attempts > p.MaxAttempts || now.IsZero() {
		return errors.New("job: invalid execution")
	}
	switch e.Phase {
	case Complete, Dead:
		return nil
	case Ready:
		if e.Attempts >= p.MaxAttempts {
			return errors.New("job: exhausted execution")
		}
	case Checking:
		if e.Checks >= p.MaxAttempts {
			return errors.New("job: exhausted verification")
		}
		if e.Attempts == 0 {
			return errors.New("job: missing prior attempt")
		}
	default:
		return errors.New("job: unknown phase")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if now.Before(e.Next) {
		return nil
	}
	call := p.Verify
	dispatch := e.Phase == Ready
	if dispatch {
		e.Phase = Checking
		e.Attempts++
		e.Checks = 0
		e.Next = now.Add(p.Timeout)
		if err := p.save(ctx, e); err != nil {
			return err
		}
		e.Revision++
		call = p.Dispatch
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	run, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	result := call(run, e.Key)
	if run.Err() != nil {
		result = Unknown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.Next = time.Time{}
	switch result {
	case Succeeded:
		e.Phase = Complete
	case PermanentFailure:
		e.Phase = Dead
	case SafeToRetry:
		if e.Recovery {
			e.Recovery = false
			e.Attempts = 0
		}
		if e.Attempts >= p.MaxAttempts {
			e.Phase = Dead
		} else {
			e.Phase = Ready
			e.Next = now.Add(p.delay(e.Attempts - 1))
		}
	default:
		e.Phase = Checking
		if !dispatch {
			e.Checks++
		}
		if e.Checks >= p.MaxAttempts {
			e.Phase = Dead
		} else {
			// Recovery verifies immediately, without consuming the first delay.
			doublings := e.Checks
			if e.Recovery && !dispatch {
				doublings--
			}
			e.Next = now.Add(p.delay(doublings))
		}
	}
	return p.save(ctx, e)
}

// Recover reopens a terminal failure for verification only. It never
// resets an uncertain dispatch directly to Ready.
func (p Policy) Recover(ctx context.Context, e Execution) error {
	if err := p.validate(); err != nil {
		return err
	}
	if e.Key == "" || e.Phase != Dead || e.Attempts < 1 || e.Revision < 0 {
		return errors.New("job: expected a failed execution")
	}
	e.Phase = Checking
	e.Checks = 0
	e.Recovery = true
	e.Next = time.Time{}
	return p.save(ctx, e)
}

// Work provides a single due record and the domain callbacks for that record.
// Generated registration supplies the policy limits.
type Work struct {
	Execution        Execution
	Dispatch, Verify func(context.Context, string) Verdict
	Save             func(context.Context, Execution, int64) error
}
