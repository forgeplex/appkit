// Package delegation binds a single recipient permission to a generated unary
// RPC. It never forwards the caller's context or credentials to the provider.
package delegation

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
)

// Call applies the ordinary contract boundary before invoking fn. A service
// permission must come from the receiver. In-process API adapters must check
// their route policy and explicitly map it to the requested domain permission.
func Call[T any](ctx context.Context, system, method, permission string, timeout time.Duration, fn func(context.Context) (T, error)) (T, error) {
	actor, until, ok := grant(ctx, system, permission)
	return contract.Call(ctx, system, method, timeout, func(bound context.Context) (T, error) {
		var zero T
		if !ok || callctx.From(bound).TenantID != actor.TenantID || (!until.IsZero() && !time.Now().Before(until)) {
			return zero, apperr.PermissionDenied("RPC delegation required")
		}
		if !until.IsZero() {
			var cancel context.CancelFunc
			bound, cancel = context.WithDeadline(bound, until)
			defer cancel()
		}
		return fn(appkit.WithActor(bound, actor))
	})
}

func grant(ctx context.Context, system, permission string) (appkit.Actor, time.Time, bool) {
	tenant := callctx.From(ctx).TenantID
	denied := appkit.Actor{}
	owner, action, found := strings.Cut(permission, ":")
	if !found || system == "" || owner != system || action == "" || strings.Contains(action, ":") || strings.TrimSpace(tenant) == "" {
		return denied, time.Time{}, false
	}
	actor := appkit.Actor{TenantID: tenant, Perms: []string{permission}}
	if p, service := appkit.ServicePrincipalFrom(ctx); service {
		// Never collapse a narrower merchant delegation to the entire tenant.
		if p.TenantID != tenant || p.MerchantID != "" || p.Issuer == "" || strings.TrimSpace(p.Subject) == "" || p.ExpiresAt.IsZero() || !slices.Contains(p.OperationPermissions, permission) {
			return denied, time.Time{}, false
		}
		actor.UserID = p.Subject
		return actor, p.ExpiresAt, true
	}
	p, verified := appkit.AuthPrincipalFrom(ctx)
	a, mapped := appkit.ActorFrom(ctx)
	if !verified || !mapped || p.Policy == "" || !slices.Contains(p.Scopes, p.Policy) || strings.TrimSpace(p.SubjectID) == "" || p.SubjectID != a.UserID || p.TenantID != tenant || a.TenantID != tenant || !slices.Contains(a.Perms, permission) {
		return denied, time.Time{}, false
	}
	actor.UserID = p.SubjectID
	expiry, _ := appkit.IdentityExpiryFrom(ctx)
	return actor, expiry, true
}
