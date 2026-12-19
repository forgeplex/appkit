package authn

import (
	"context"
	"slices"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/tx"
)

// SubjectExchange is a private capability shared by an OIDC verifier and
// its trusted token exchange adapter. Use a separate instance per trust
// boundary. Never publish the instance to business code or RPC handlers.
type SubjectExchange struct{ _ byte } // distinct pointers must not alias

type subjectKey struct{ owner *SubjectExchange }
type lookupSubject func(context.Context, string, string) (string, bool)

func (x *SubjectExchange) bind(parent context.Context, user verifiedUser, now func() time.Time, raw string) context.Context {
	actor, expiry := user.actor, user.expiry
	permissions := slices.Clone(actor.Perms)
	// Keep the credential out of printable context values and Actor.
	lookup := lookupSubject(func(ctx context.Context, issuer, audience string) (string, bool) {
		if issuer != user.issuer || audience != user.audience {
			return "", false
		}
		a, ok := appkit.ActorFrom(ctx)
		if !ok || a.UserID != actor.UserID || a.TenantID != actor.TenantID ||
			!a.IssuedAt.Equal(actor.IssuedAt) || !a.StepUpAt.Equal(actor.StepUpAt) ||
			!slices.Equal(a.Perms, permissions) || callctx.From(ctx).TenantID != actor.TenantID {
			return "", false
		}
		exp, valid := appkit.IdentityExpiryFrom(ctx)
		if !valid || !exp.Equal(expiry) || !now().Before(expiry) || parent.Err() != nil {
			return "", false
		}
		return raw, true
	})
	return context.WithValue(parent, subjectKey{x}, lookup)
}

// SubjectToken supplies the verified OIDC user credential solely for exchange
// with the exact verified issuer and audience. Never log, persist, or forward it to another service.
// The caller must still enforce live session, operation and object permissions.
func (x *SubjectExchange) SubjectToken(ctx context.Context, issuer, audience string) (string, bool) {
	if x == nil || ctx == nil || ctx.Err() != nil || tx.HasTx(ctx) || tx.ReadsAllTenants(ctx) {
		return "", false
	}
	if _, service := appkit.ServicePrincipalFrom(ctx); service {
		return "", false
	}
	lookup, ok := ctx.Value(subjectKey{x}).(lookupSubject)
	if !ok {
		return "", false
	}
	return lookup(ctx, issuer, audience)
}
