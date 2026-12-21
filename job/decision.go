package job

import (
	"errors"
	"math"
	"time"
)

// Action describes the next step of Advance for one snapshot.
type Action string

const (
	ActionInvalid  Action = "invalid"
	ActionStop     Action = "stop"
	ActionWait     Action = "wait"
	ActionDispatch Action = "dispatch"
	ActionVerify   Action = "verify"
)

// Decision omits the execution key. Due is the persisted deadline (UTC), or
// zero when no deadline applies. CanRecover describes Recover's input check,
// independently of automatic advancement, operator authority and the save CAS.
type Decision struct {
	Action     Action    `json:"action"`
	Reason     string    `json:"reason"`
	Due        time.Time `json:"due,omitzero"`
	CanRecover bool      `json:"canRecover"`
}

// Inspect explains what Advance would attempt with a live context. It uses
// the same policy (including callback presence) without running callbacks,
// acquiring locks or emitting metrics. Dispatch still requires a successful
// claim. Inspect cannot establish that the supplied revision is current.
func (p Policy) Inspect(e Execution, now time.Time) Decision {
	d, _ := p.decide(e, now)
	return d
}

// recoverable is independent of the clock and the automatic retry budget.
// Existing recovery resets the check count and starts with verification.
// The transition needs a revision to reopen and another to save its result.
func recoverable(e Execution) bool {
	return e.Key != "" && e.Phase == Dead && e.Attempts >= 1 && e.Revision >= 0 && e.Revision <= math.MaxInt64-2
}

func (p Policy) decide(e Execution, now time.Time) (Decision, error) {
	if err := p.validate(); err != nil {
		return Decision{Action: ActionInvalid, Reason: "invalid_policy"}, err
	}
	d := Decision{Action: ActionInvalid, CanRecover: recoverable(e)}
	switch {
	case e.Key == "" || now.IsZero():
		d.Reason = "invalid_execution"
		return d, errors.New("job: invalid execution")
	case e.Revision < 0:
		d.Reason = "invalid_revision"
		return d, errors.New("job: invalid execution")
	case e.Checks < 0 || e.Checks > p.MaxAttempts || e.Attempts < 0 || e.Attempts > p.MaxAttempts:
		d.Reason = "invalid_counts"
		return d, errors.New("job: invalid execution")
	}
	switch e.Phase {
	case Complete, Dead:
		d.Action, d.Reason = ActionStop, string(e.Phase)
		return d, nil
	case Ready:
		if e.Attempts >= p.MaxAttempts {
			d.Reason = "attempts_exhausted"
			return d, errors.New("job: exhausted execution")
		}
		// Reserve one revision for the claim and one for its result.
		if e.Revision > math.MaxInt64-2 {
			d.Reason = "invalid_revision"
			return d, errors.New("job: invalid execution")
		}
		d.Action, d.Reason = ActionDispatch, "ready"
	case Checking:
		if e.Checks >= p.MaxAttempts {
			d.Reason = "checks_exhausted"
			return d, errors.New("job: exhausted verification")
		}
		if e.Attempts == 0 {
			d.Reason = "missing_attempt"
			return d, errors.New("job: missing prior attempt")
		}
		if e.Revision == math.MaxInt64 {
			d.Reason = "invalid_revision"
			return d, errors.New("job: invalid execution")
		}
		d.Action, d.Reason = ActionVerify, "checking"
	default:
		d.Reason = "unknown_phase"
		return d, errors.New("job: unknown phase")
	}
	d.Due = e.Next.UTC()
	if now.Before(e.Next) {
		d.Action, d.Reason = ActionWait, "waiting_"+string(d.Action)
	}
	return d, nil
}
