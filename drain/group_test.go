package drain_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/drain"
)

func TestHostDrain(t *testing.T) {
	g := new(drain.Group)
	app := appkit.New([]appkit.Module{appkit.ModuleFunc("test", func(r *appkit.Registry) error {
		return r.ManagedService("work", appkit.ServiceCritical, func(*appkit.Registry) (appkit.ManagedService, error) { return g, nil })
	})}, appkit.Headless())
	host, err := app.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	observer, release, err := g.Observe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	task, finish, err := g.Track(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- host.Shutdown(ctx) }()
	select {
	case <-observer.Done():
	case <-ctx.Done():
		t.Fatal("observer still active")
	}
	if !errors.Is(context.Cause(observer), drain.ErrDraining) || task.Err() != nil {
		t.Fatal("wrong drain order")
	}
	release()
	release()
	if _, _, err := g.Track(t.Context()); !errors.Is(err, drain.ErrDraining) {
		t.Fatal("late admission")
	}
	select {
	case <-stopped:
		t.Fatal("lost running work")
	default:
	}
	finish()
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentDeadline(t *testing.T) {
	var g drain.Group
	work, finish, _ := g.Track(t.Context())
	defer finish()
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Go(func() {
			ctx, end, err := g.Observe(t.Context())
			if err == nil {
				defer end()
				select {
				case <-ctx.Done():
				case <-time.After(time.Second):
					t.Error("lost observer")
				}
			} else if !errors.Is(err, drain.ErrDraining) {
				t.Error(err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := g.Drain(ctx); !errors.Is(err, context.Canceled) || work.Err() == nil {
		t.Fatal("work not canceled")
	}
	wg.Wait()
	finish()
	if err := g.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestReleasedWorkWinsOverExpiredBudget(t *testing.T) {
	var g drain.Group
	_, release, err := g.Track(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	g.BeginDrain()
	ctx, cancel := context.WithCancel(t.Context())
	release()
	cancel()
	for range 100 {
		if err := g.Drain(ctx); err != nil {
			t.Fatalf("completed work reported as pending: %v", err)
		}
	}
}
