// Package drain coordinates work owned by an embedded host. Group implements
// appkit.ManagedService and can also be driven by an external listener owner.
package drain

import (
	"context"
	"errors"
	"sync"
)

// ErrDraining is the cancellation cause of passive observers on shutdown.
var ErrDraining = errors.New("host is draining")

// Group admits work until BeginDrain. The zero value is usable. Do not copy or
// reopen a Group after use. A new generation needs a new Group.
type Group struct {
	mu       sync.Mutex
	active   map[*ticket]bool
	done     chan struct{}
	draining bool
}

type ticket struct{ cancel context.CancelCauseFunc }

// Observe registers a passive subscription. BeginDrain cancels its context.
func (g *Group) Observe(parent context.Context) (context.Context, func(), error) {
	return g.admit(parent, true)
}

// Track registers work that may finish during drain. Always defer release,
// even if the context is canceled. The release function is idempotent.
func (g *Group) Track(parent context.Context) (context.Context, func(), error) {
	return g.admit(parent, false)
}

func (g *Group) admit(parent context.Context, observer bool) (context.Context, func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining {
		return nil, nil, ErrDraining
	}
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	if g.active == nil {
		g.active = make(map[*ticket]bool)
	}
	ctx, cancel := context.WithCancelCause(parent)
	t := &ticket{cancel}
	g.active[t] = observer
	return ctx, sync.OnceFunc(func() {
		cancel(nil)
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.active, t)
		if g.draining && len(g.active) == 0 {
			close(g.done)
		}
	}), nil
}

// BeginDrain closes admission atomically with registration and cancels observers.
func (g *Group) BeginDrain() {
	g.mu.Lock()
	if g.draining {
		g.mu.Unlock()
		return
	}
	g.draining = true
	g.done = make(chan struct{})
	if len(g.active) == 0 {
		close(g.done)
	}
	var pending []*ticket
	for t, passive := range g.active {
		if passive {
			pending = append(pending, t)
		}
	}
	g.mu.Unlock()
	for _, t := range pending {
		t.cancel(ErrDraining)
	}
}

// Drain waits for every admitted caller to release. A missed deadline cancels
// unfinished work. Go callers remain responsible for responding to cancellation.
func (g *Group) Drain(ctx context.Context) error {
	g.BeginDrain()
	select {
	case <-g.done:
		return nil
	case <-ctx.Done():
		// Release and this snapshot use the same lock. If the final ticket
		// was released as the deadline expired, completion wins.
		if g.abort(ctx.Err()) {
			return ctx.Err()
		}
		return nil
	}
}

func (g *Group) abort(cause error) bool {
	g.mu.Lock()
	pending := make([]*ticket, 0, len(g.active))
	for t := range g.active {
		pending = append(pending, t)
	}
	g.mu.Unlock()
	for _, t := range pending {
		t.cancel(cause)
	}
	return len(pending) != 0
}

// Ready rejects a host that has begun shutting down.
func (g *Group) Ready(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.draining {
		return ErrDraining
	}
	return nil
}

// Start checks admission without reopening a stopped host.
func (g *Group) Start(ctx context.Context) error { return g.Ready(ctx) }

// Run stays alive until the host has drained its services.
func (g *Group) Run(ctx context.Context) error { <-ctx.Done(); return nil }

// Close cancels remaining work even if the service drain budget was exhausted.
func (g *Group) Close(context.Context) error { g.BeginDrain(); g.abort(ErrDraining); return nil }
