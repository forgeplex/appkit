package tx_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/forgeplex/appkit/tx"
)

func TestRetryWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		start := time.Now()
		if tx.WaitForRetry(tx.With(ctx, 1), time.Hour) == nil || tx.WaitForRetry(ctx, 0) == nil {
			t.Fatal("invalid wait accepted")
		}
		if err := tx.WaitForRetry(ctx, time.Second); err != nil || time.Since(start) != time.Second {
			t.Fatal(err, time.Since(start))
		}
		limited, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := tx.WaitForRetry(limited, time.Hour); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 2*time.Second {
			t.Fatal(err, time.Since(start))
		}
		if err := tx.WaitForRetry(limited, time.Second); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 2*time.Second {
			t.Fatal(err)
		}
	})
}
