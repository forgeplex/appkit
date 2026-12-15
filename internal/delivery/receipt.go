// Package delivery tracks the audit source of a registered event callback.
// It carries no principal, permission, request payload or parent context.
package delivery

import (
	"context"

	"github.com/forgeplex/appkit/callctx"
)

type key struct{}

type Receipt struct {
	Consumer, Topic, Event, Tenant, Request string
}

type scope struct {
	anonymous func(context.Context) bool
	Receipt
	deliveryDone <-chan struct{}
	callDone     <-chan struct{}
}

// Without masks a surrounding delivery when a subscriber is invoked recursively.
func Without(ctx context.Context) context.Context {
	if _, ok := ctx.Value(key{}).(scope); ok {
		return context.WithValue(ctx, key{}, scope{})
	}
	return ctx
}

func Begin(parent context.Context, r Receipt, anonymous func(context.Context) bool) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	return context.WithValue(ctx, key{}, scope{Receipt: r, anonymous: anonymous, deliveryDone: ctx.Done()}), cancel
}

func Current(ctx context.Context) (Receipt, bool) {
	s, ok := ctx.Value(key{}).(scope)
	if !ok || s.anonymous == nil || !s.anonymous(ctx) || s.deliveryDone == nil || ctx.Err() != nil {
		return Receipt{}, false
	}
	m := callctx.From(ctx)
	if s.Consumer == "" || s.Event == "" || s.Topic == "" || s.Tenant == "" || s.Request == "" ||
		m.TenantID != s.Tenant || m.RequestID != s.Request {
		return Receipt{}, false
	}
	select {
	case <-s.deliveryDone:
		return Receipt{}, false
	case <-s.callDone:
		return Receipt{}, false
	default:
		return s.Receipt, true
	}
}

// ForCall binds just the audit receipt to one synchronous local recipient.
// A second hop, a detached call or a changed routing scope cannot reuse it.
func ForCall(from, to context.Context) context.Context {
	s, ok := from.Value(key{}).(scope)
	if !ok || s.callDone != nil || to.Done() == nil {
		return to
	}
	if _, live := Current(from); !live {
		return to
	}
	s.callDone = to.Done()
	return context.WithValue(to, key{}, s)
}
