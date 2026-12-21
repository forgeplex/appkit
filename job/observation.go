package job

import (
	"context"
	"errors"

	"github.com/forgeplex/appkit/internal/metrics"
)

// ErrRevisionConflict can be returned or wrapped by Save when the expected
// revision no longer owns the row. Other storage failures must stay distinct.
// Advance and Recover propagate the original error and never retry the CAS.
var ErrRevisionConflict = errors.New("job: revision conflict")

const (
	sourceCaller    = "caller"
	sourceScheduler = "scheduler"
)

func failureOutcome(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return metrics.OutcomeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return metrics.OutcomeTimeout
	case errors.Is(err, ErrRevisionConflict):
		return "conflict"
	default:
		return metrics.OutcomeError
	}
}

func verdictOutcome(v Verdict) string {
	switch v {
	case Succeeded:
		return "succeeded"
	case PermanentFailure:
		return "permanent_failure"
	case SafeToRetry:
		return "safe_to_retry"
	default:
		return "unknown"
	}
}
