// Package delegation ties a generated command to its tenant writer.
// No principal or permission is granted by the writer itself.
package delegation

import (
	"context"
	"sync/atomic"
)

type writerKey struct{}
type commandKey struct{}
type binding struct {
	tenant string
	live   func(context.Context) bool
}
type command struct {
	auditSystem, auditUser, auditTenant string
	writer                              *binding
	authorized                          func(context.Context) bool
	active                              atomic.Bool
}

// Bind is installed by a single-tenant atomic writer. Nested writers replace it.
func Bind(ctx context.Context, tenant string, live func(context.Context) bool) context.Context {
	return context.WithValue(ctx, writerKey{}, &binding{tenant, live})
}

// Begin refuses a missing, different or expired writer and nested delegation.
func Begin(ctx context.Context, target string, authorized func(context.Context) bool) (context.Context, func(), bool) {
	return BeginAudited(ctx, target, authorized, "", "", "")
}

// BeginAudited binds attribution to this writer only. No Actor or service
// principal is installed on the recipient.
func BeginAudited(ctx context.Context, target string, authorized func(context.Context) bool, system, user, source string) (context.Context, func(), bool) {
	b, _ := ctx.Value(writerKey{}).(*binding)
	if b == nil || target == "" || b.tenant != target || !b.live(ctx) || ctx.Value(commandKey{}) != nil || !authorized(ctx) {
		return ctx, nil, false
	}
	c := &command{writer: b, authorized: authorized, auditSystem: system, auditUser: user, auditTenant: source}
	c.active.Store(true)
	return context.WithValue(ctx, commandKey{}, c), func() { c.active.Store(false) }, true
}

// Current distinguishes an ordinary write from a stale or altered command.
func Current(ctx context.Context) (present, valid bool) {
	c, _ := ctx.Value(commandKey{}).(*command)
	if c == nil {
		return false, false
	}
	return true, c.active.Load() && ctx.Value(writerKey{}) == c.writer && c.authorized(ctx) && c.writer.live(ctx)
}

// AuditUser is only for lifecycle attribution within a live, authorized writer.
func AuditUser(ctx context.Context, schema string) (user, source string) {
	if _, ok := Current(ctx); !ok {
		return "", ""
	}
	c := ctx.Value(commandKey{}).(*command)
	if c.auditSystem != schema {
		return "", ""
	}
	return c.auditUser, c.auditTenant
}
