package delegation_test

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract/delegation"
	"github.com/forgeplex/appkit/tx"
)

func TestDelegatedBoundary(t *testing.T) {
	type private struct{}
	const perm = "catalog:manage"
	base := callctx.With(context.WithValue(t.Context(), private{}, true), callctx.Meta{TenantID: "tenant", Caller: "service"})
	expires := time.Now().Add(time.Minute)
	subject := appkit.ServicePrincipal{Subject: "subject", Issuer: "issuer", Audience: []string{"catalog"}, TenantID: "tenant", OperationPermissions: []string{perm, "catalog:other"}, ExpiresAt: expires}
	api := appkit.AuthPrincipal{SubjectID: "subject", TenantID: "tenant", Scheme: "management", Policy: "write", Scopes: []string{"write"}}
	a := appkit.Actor{TenantID: "tenant", UserID: "subject", StepUpAt: time.Now(), Perms: []string{perm, "catalog:other"}}
	verified := appkit.WithServicePrincipal(base, subject)
	withoutExpiry := appkit.WithActor(appkit.WithAuthPrincipal(base, api), a)
	mapped := appkit.WithIdentityExpiry(withoutExpiry, expires)
	calls := 0
	invoke := func(ctx context.Context, permission string) error {
		_, err := delegation.Call(ctx, "catalog", "Create", permission, 2*time.Minute, func(bound context.Context) (int, error) {
			calls++
			grant, ok := appkit.ActorFrom(bound)
			if !ok || grant.UserID != "subject" || grant.TenantID != "tenant" || len(grant.Perms) != 1 || !appkit.Check(bound, perm) || !grant.StepUpAt.IsZero() {
				t.Fatal("wrong authority")
			}
			if bound.Value(private{}) != nil || callctx.From(bound) != callctx.From(base) {
				t.Fatal("firewall")
			}
			if _, ok := appkit.ServicePrincipalFrom(bound); ok {
				t.Fatal("service identity forwarded")
			}
			if _, ok := appkit.AuthPrincipalFrom(bound); ok {
				t.Fatal("API identity forwarded")
			}
			if end, ok := bound.Deadline(); !ok || end.After(expires) {
				t.Fatal("deadline")
			}
			return 1, nil
		})
		return err
	}
	for _, ctx := range []context.Context{verified, mapped} {
		if err := invoke(ctx, perm); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
	deny := func(ctx context.Context) {
		t.Helper()
		if err := invoke(ctx, perm); !apperr.Is(err, apperr.CodePermissionDenied) {
			t.Fatal(err)
		}
	}
	for _, ctx := range []context.Context{withoutExpiry, appkit.WithIdentityExpiry(mapped, time.Time{}), base, appkit.WithActor(base, a), appkit.WithAuthPrincipal(base, api), callctx.With(verified, callctx.Meta{TenantID: "elsewhere"}), appkit.WithIdentityExpiry(mapped, time.Now().Add(-time.Second))} {
		deny(ctx)
	}
	for _, change := range []func(*appkit.ServicePrincipal){
		func(p *appkit.ServicePrincipal) { p.OperationPermissions = nil },
		func(p *appkit.ServicePrincipal) { p.MerchantID = "restricted" },
		func(p *appkit.ServicePrincipal) { p.Subject = "" },
		func(p *appkit.ServicePrincipal) { p.ExpiresAt = time.Now().Add(-time.Second) },
	} {
		candidate := subject
		change(&candidate)
		deny(appkit.WithServicePrincipal(base, candidate))
		if candidate.Subject != "" {
			deny(appkit.WithServicePrincipal(mapped, candidate))
		}
	}
	api.Scopes = nil
	deny(appkit.WithAuthPrincipal(mapped, api))
	a.UserID = "different"
	deny(appkit.WithActor(mapped, a))
	if err := invoke(tx.With(verified, 1), perm); !apperr.Is(err, apperr.CodeTxBoundary) {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(verified)
	cancel()
	if err := invoke(canceled, perm); !apperr.Is(err, apperr.CodeUnavailable) {
		t.Fatal(err)
	}
	if err := invoke(verified, "other:manage"); !apperr.Is(err, apperr.CodePermissionDenied) {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal("denied request reached provider")
	}
}
