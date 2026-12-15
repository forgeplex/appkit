// Package jobrun marks one scheduled callback for lifecycle audit attribution.
// Its private context value is neither a principal nor a permission.
package jobrun

import (
	"context"
	"crypto/rand"

	"github.com/forgeplex/appkit"
)

type key struct{}
type run struct {
	name, id string
	scope    context.Context
}

func anonymous(ctx context.Context) bool {
	_, actor := appkit.ActorFrom(ctx)
	_, user := appkit.AuthPrincipalFrom(ctx)
	_, service := appkit.ServicePrincipalFrom(ctx)
	return !actor && !user && !service
}

// Scheduled is entered only by the scheduler after acquiring the cluster lock.
func Scheduled(ctx context.Context, name string, fn func(context.Context) error) error {
	if !anonymous(ctx) {
		return fn(context.WithValue(ctx, key{}, run{}))
	}
	scope, cancel := context.WithCancel(ctx)
	defer cancel()
	return fn(context.WithValue(scope, key{}, run{name, rand.Text(), scope}))
}

// Current also checks the original scope when a caller detached cancellation.
func Current(ctx context.Context) (name, id string) {
	r, ok := ctx.Value(key{}).(run)
	if !ok || r.scope == nil || r.scope.Err() != nil || !anonymous(ctx) {
		return "", ""
	}
	return r.name, r.id
}
