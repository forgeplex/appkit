package tx

import (
	"context"
	"errors"
	"time"
)

// WaitForRetry waits once between local transaction attempts. It refuses
// to hold a transaction open during backoff. The caller must establish that
// replay is safe and recheck persisted state in the next Do callback.
// This function neither classifies errors nor repeats an operation.
func WaitForRetry(ctx context.Context, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if HasTx(ctx) {
		return errors.New("tx: retry wait inside a transaction")
	}
	if delay <= 0 {
		return errors.New("tx: expected positive retry delay")
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
	return ctx.Err()
}
