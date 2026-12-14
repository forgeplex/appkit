// Package batch drains bounded, best-effort buffers on each host. It provides
// no durability or retries. Use the transactional outbox for required effects.
package batch

import (
	"context"
	"errors"
	"time"
)

// Policy limits the batch size, wait from the first item and shutdown grace.
type Policy struct {
	Size     int
	Wait     time.Duration
	Shutdown time.Duration
}

// Drain runs synchronously as a registered worker. Stop producers before
// cancellation. Only this worker may receive from input. Flush must honor its
// context, report its own write failures and never retain the borrowed slice.
// On cancellation the current buffer and pending queue share one grace period.
func Drain[T any](ctx context.Context, input <-chan T, p Policy, flush func(context.Context, []T)) error {
	if input == nil || cap(input) == 0 || p.Size <= 0 || p.Wait <= 0 || p.Shutdown <= 0 || flush == nil {
		return errors.New("batch: need buffered input, positive limits and a flush function")
	}
	buf := make([]T, 0, min(p.Size, cap(input)))
	var timer *time.Timer
	var due <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	send := func(c context.Context) {
		if len(buf) == 0 {
			return
		}
		if due != nil {
			timer.Stop()
			due = nil
		}
		flush(c, buf)
		clear(buf)
		buf = buf[:0]
	}
running:
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-due:
			if ctx.Err() != nil {
				break running
			}
			send(ctx)
		case item, ok := <-input:
			if !ok {
				if ctx.Err() != nil {
					break running
				}
				send(ctx)
				return nil
			}
			buf = append(buf, item)
			if ctx.Err() != nil {
				break running
			}
			if len(buf) == p.Size {
				send(ctx)
			} else if len(buf) == 1 {
				if timer == nil {
					timer = time.NewTimer(p.Wait)
				} else {
					timer.Reset(p.Wait)
				}
				due = timer.C
			}
		}
	}
	grace, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.Shutdown)
	defer cancel()
	pending := len(input)
	if len(buf) == p.Size {
		send(grace)
	}
	for range pending {
		if err := grace.Err(); err != nil {
			return err
		}
		buf = append(buf, <-input)
		if len(buf) == p.Size {
			send(grace)
		}
	}
	send(grace)
	return grace.Err()
}
