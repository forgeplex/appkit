package batch

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := make(chan int, 6)
		got := make(chan []int, 4)
		done := make(chan error, 1)
		go func() {
			done <- Drain(ctx, q, Policy{2, time.Second, time.Minute}, func(c context.Context, b []int) {
				if c.Err() != nil {
					t.Error(c.Err())
				}
				got <- slices.Clone(b)
			})
		}()
		q <- 1
		q <- 2
		q <- 3
		synctest.Wait()
		if len(got) != 1 || !slices.Equal(<-got, []int{1, 2}) {
			t.Fatal(got)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if len(got) != 1 || !slices.Equal(<-got, []int{3}) {
			t.Fatal(got)
		}
		q <- 4
		synctest.Wait()
		cancel()
		if err := <-done; err != nil || len(got) != 1 || (<-got)[0] != 4 {
			t.Fatal(err, got)
		}
	})
}
func TestShutdownAndClosure(t *testing.T) {
	for _, stop := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		q := make(chan int, 3)
		q <- 1
		q <- 2
		q <- 3
		close(q)
		if stop {
			cancel()
		}
		var got []int
		err := Drain(ctx, q, Policy{2, time.Hour, time.Second}, func(c context.Context, b []int) {
			if len(b) > 2 || len(b) == 0 || c.Err() != nil {
				t.Error(b, c.Err())
			}
			got = append(got, b...)
		})
		cancel()
		if err != nil || !slices.Equal(got, []int{1, 2, 3}) {
			t.Fatal(got, err)
		}
	}
	if Drain[int](t.Context(), nil, Policy{}, nil) == nil {
		t.Fatal("invalid")
	}
}
func TestSingleShutdownBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		q := make(chan int, 2)
		q <- 1
		q <- 2
		err := Drain(ctx, q, Policy{1, time.Hour, time.Second}, func(c context.Context, _ []int) { <-c.Done() })
		if !errors.Is(err, context.DeadlineExceeded) || len(q) != 1 {
			t.Fatal(err, len(q))
		}
	})
}
