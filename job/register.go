package job

import (
	"context"
	"errors"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Register installs one generated scheduler. A nil record means no due work.
func Register(reg *appkit.Registry, pool *pgxpool.Pool, name string, interval, timeout, backoff time.Duration, attempts int, next func(context.Context) (*Work, error)) error {
	if pool == nil || pool.Config().MaxConns < 2 || name == "" || interval <= 0 || timeout <= 0 || backoff <= 0 || backoff > time.Hour || attempts < 1 || attempts > 100 || next == nil {
		return errors.New("job: invalid managed task configuration")
	}
	reg.Worker(name, Every(pool, Task{Name: name, Interval: interval, Run: func(ctx context.Context) error {
		read, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		work, err := next(read)
		if err != nil || work == nil {
			return err
		}
		if err := read.Err(); err != nil {
			return err
		}
		policy := Policy{MaxAttempts: attempts, Timeout: timeout, Backoff: backoff, Dispatch: work.Dispatch, Verify: work.Verify, Save: work.Save}
		return policy.advance(ctx, work.Execution, time.Now().UTC(), sourceScheduler)
	}}))
	return nil
}
