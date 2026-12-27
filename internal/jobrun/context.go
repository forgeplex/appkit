// Package jobrun marks one scheduled callback for lifecycle audit attribution.
// Its private context value is neither a principal nor a permission.
package jobrun

import (
	"context"
	"crypto/rand"

	"github.com/forgeplex/appkit/callctx"
)

type key struct{}
type run struct {
	anonymous       func(context.Context) bool
	name, id        string
	done, callDone  <-chan struct{}
	tenant, request string
}

// Scheduled is entered only by the scheduler after acquiring the cluster lock.
func Scheduled(ctx context.Context, name string, anonymous func(context.Context) bool, fn func(context.Context) error) error {
	if !anonymous(ctx) {
		return fn(context.WithValue(ctx, key{}, run{}))
	}
	scope, cancel := context.WithCancel(ctx)
	defer cancel()
	return fn(context.WithValue(scope, key{}, run{anonymous: anonymous, name: name, id: rand.Text(), done: scope.Done()}))
}

// Current also checks the original scope when a caller detached cancellation.
func Current(ctx context.Context) (name, id string) {
	r, ok := ctx.Value(key{}).(run)
	if !ok || r.done == nil || ctx.Err() != nil || r.anonymous == nil || !r.anonymous(ctx) {
		return "", ""
	}
	if r.callDone != nil {
		m := callctx.From(ctx)
		if m.TenantID != r.tenant || m.RequestID != r.request {
			return "", ""
		}
	}
	select {
	case <-r.done:
		return "", ""
	case <-r.callDone:
		return "", ""
	default:
		return r.name, r.id
	}
}

// ForCall attributes only a synchronous local operation. No parent context,
// user identity, privilege or job payload crosses the contract boundary.
func ForCall(from, to context.Context) context.Context {
	r, ok := from.Value(key{}).(run)
	if !ok || r.callDone != nil || from.Done() == nil || to.Done() == nil {
		return to
	}
	if name, _ := Current(from); name == "" {
		return to
	}
	m := callctx.From(from)
	if m.RequestID == "" {
		return to
	}
	r.tenant, r.request, r.callDone = m.TenantID, m.RequestID, to.Done()
	return context.WithValue(to, key{}, r)
}

// Active excludes audit-only attribution inherited by a contract.
func Active(ctx context.Context, name string) bool {
	r, ok := ctx.Value(key{}).(run)
	n, _ := Current(ctx)
	return ok && r.callDone == nil && name != "" && name == n
}
