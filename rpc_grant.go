package appkit

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
)

// RPCPermission returns the receiver-side OperationPermissions entry for
// exactly one unary contract operation. It is never a user permission.
func RPCPermission(system, method string) string {
	for _, id := range []string{system, method} {
		if id == "" || strings.IndexFunc(id, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
		}) >= 0 {
			return ""
		}
	}
	return system + ":rpc_" + method
}

func authorizeRPC(ctx context.Context, system, method string) delegation.Grant {
	g := serviceGrant(ctx, system, method)
	meta := callctx.From(ctx)
	g.Matches = func(c context.Context) bool { return callctx.From(c) == meta }
	g.Scope = readScope(ctx, system)
	return g
}

func serviceGrant(ctx context.Context, system, method string) delegation.Grant {
	p, ok := ServicePrincipalFrom(ctx)
	meta := callctx.From(ctx)
	code := RPCPermission(system, method)
	_, api := AuthPrincipalFrom(ctx)
	_, operation := ServiceOperationFrom(ctx)
	if !ok || api || operation || code == "" || !slices.Contains(p.OperationPermissions, code) ||
		p.Issuer == "" || strings.TrimSpace(p.Subject) == "" || p.MerchantID != "" ||
		p.TenantID != meta.TenantID || strings.TrimSpace(p.TenantID) != p.TenantID ||
		p.Subject != meta.Caller || !time.Now().Before(p.ExpiresAt) {
		return delegation.Grant{}
	}
	g := delegation.Grant{Until: p.ExpiresAt}
	if a, present := ActorFrom(ctx); present {
		until, verified := IdentityExpiryFrom(ctx)
		if !verified || !time.Now().Before(until) || a.TenantID != p.TenantID ||
			strings.TrimSpace(a.UserID) == "" || a.UserID != strings.TrimSpace(a.UserID) || a.UserID == p.Subject {
			return delegation.Grant{}
		}
		if until.Before(g.Until) {
			g.Until = until
		}
		g.User = a.UserID
		for _, permission := range a.Perms {
			if strings.HasPrefix(permission, system+":") {
				g.Permissions = append(g.Permissions, permission)
			}
		}
	}
	return g
}

// ServiceRPCAllowed requires a service-only grant on the active contract call.
// A mixed user/service request cannot fall back to a background service role.
func ServiceRPCAllowed(ctx context.Context, system, method string) bool {
	g, ok := delegation.CurrentRPC(ctx, system, method)
	return ok && g.User == ""
}

// DelegatedRPCUser identifies the verified human co-authorizing this exact
// service call. The recipient must require its own user permissions explicitly.
func DelegatedRPCUser(ctx context.Context, system, method string, required ...string) (string, bool) {
	g, ok := delegation.CurrentRPC(ctx, system, method)
	if !ok || g.User == "" || len(required) == 0 {
		return "", false
	}
	for _, code := range required {
		if code == "" || !slices.Contains(g.Permissions, code) {
			return "", false
		}
	}
	return g.User, true
}

func readScope(ctx context.Context, system string) delegation.ReadScope {
	tenant := callctx.From(ctx).TenantID
	var scope delegation.ReadScope
	p, service := ServicePrincipalFrom(ctx)
	if service {
		scope.Restricted = p.MerchantID != "" || p.TenantID != tenant || p.Issuer == "" || p.ExpiresAt.IsZero()
		scope.Until = p.ExpiresAt
	}
	if a, user := ActorFrom(ctx); user {
		if a.TenantID != "" && a.TenantID != tenant || strings.TrimSpace(a.UserID) == "" {
			scope.Restricted = true
		}
		if exp, verified := IdentityExpiryFrom(ctx); verified {
			if scope.Until.IsZero() || exp.Before(scope.Until) {
				scope.Until = exp
			}
			_, api := AuthPrincipalFrom(ctx)
			_, operation := ServiceOperationFrom(ctx)
			if !scope.Restricted && !service && !api && !operation && a.TenantID == "" && tenant == "" && system != "" {
				for _, code := range a.Perms {
					if strings.HasPrefix(code, system+":") {
						scope.PlatformPermissions = append(scope.PlatformPermissions, code)
					}
				}
			}
		}
	}
	return scope
}

// RPCTenantRestricted reports a narrower, mismatched or expired identity at
// the call boundary. False is not permission to access any tenant or object.
func RPCTenantRestricted(ctx context.Context, system, method string) bool {
	if delegation.ReadConstraints(ctx, system, method).Restricted {
		return true
	}
	scope := readScope(ctx, system)
	return scope.Restricted || !scope.Until.IsZero() && !time.Now().Before(scope.Until)
}

// PlatformRPCUserAllowed checks a verified, unpartitioned user's exact
// domain permission for a local unary call. No user credential is forwarded.
func PlatformRPCUserAllowed(ctx context.Context, system, method, permission string) bool {
	scope := delegation.ReadConstraints(ctx, system, method)
	return !scope.Restricted && RPCPermission(system, method) != "" && strings.HasPrefix(permission, system+":") &&
		slices.Contains(scope.PlatformPermissions, permission)
}
