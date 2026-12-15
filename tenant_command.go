package appkit

import (
	"context"
	"strings"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
)

// RunTenantCommand is the generated tenantFrom write boundary. It preserves
// the original actor for lifecycle audit. The generated Service checks the
// declared scope and object authorization before opening the transaction.
func RunTenantCommand(caller, tc context.Context, target, permission, delegate string, fn func(context.Context) error) error {
	deny := func() error { return apperr.PermissionDenied("invalid tenant command scope") }
	if caller == nil || tc == nil || fn == nil || caller.Err() != nil || strings.TrimSpace(target) == "" || target == "00000000-0000-0000-0000-000000000000" || permission == "" || delegate == "" || delegate == permission {
		return deny()
	}
	a, ok := ActorFrom(caller)
	meta := callctx.From(caller)
	if !ok || strings.TrimSpace(a.UserID) == "" || a.TenantID != meta.TenantID {
		return deny()
	}
	allowed := func(ctx context.Context) bool {
		return Check(ctx, permission) && (target == a.TenantID || Check(ctx, delegate))
	}
	if !allowed(caller) {
		return deny()
	}
	meta.TenantID = target
	authorized := func(ctx context.Context) bool {
		cur, present := ActorFrom(ctx)
		return present && cur.UserID == a.UserID && cur.TenantID == a.TenantID && callctx.From(ctx) == meta && allowed(ctx)
	}
	ctx, end, ok := delegation.Begin(tc, target, authorized)
	if !ok {
		return deny()
	}
	defer end()
	return fn(ctx)
}
