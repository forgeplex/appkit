package appkit_test

import (
	"context"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apptest"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract"
	"github.com/forgeplex/appkit/internal/delegation"
	"github.com/forgeplex/appkit/tx"
)

func TestRecipientRPCGrant(t *testing.T) {
	const system, method = "catalog", "Inspect"
	ctx := callctx.With(t.Context(), callctx.Meta{Caller: "reader", TenantID: "tenant", RequestID: "request"})
	p := appkit.ServicePrincipal{Subject: "reader", Issuer: "issuer", TenantID: "tenant", ExpiresAt: time.Now().Add(time.Minute), OperationPermissions: []string{appkit.RPCPermission(system, method)}}
	verified := appkit.WithServicePrincipal(ctx, p)
	probe := func(c context.Context) bool {
		t.Helper()
		v, err := contract.Call(c, system, method, 0, func(bound context.Context) (bool, error) {
			if _, ok := appkit.ServicePrincipalFrom(bound); ok {
				t.Fatal("principal forwarded")
			}
			if _, ok := appkit.ActorFrom(bound); ok {
				t.Fatal("actor forwarded")
			}
			return appkit.ServiceRPCAllowed(bound, system, method), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if !probe(verified) || probe(ctx) || probe(tx.WithReadAllTenants(verified)) || probe(contract.Firewall(verified)) {
		t.Fatal("service grant not confined")
	}
	for _, mutate := range []func(*appkit.ServicePrincipal){
		func(p *appkit.ServicePrincipal) { p.OperationPermissions = nil },
		func(p *appkit.ServicePrincipal) { p.OperationPermissions = []string{"catalog:rpc_Other"} },
		func(p *appkit.ServicePrincipal) { p.MerchantID = "narrow" },
		func(p *appkit.ServicePrincipal) { p.TenantID = "different" },
		func(p *appkit.ServicePrincipal) { p.Subject = "other" },
		func(p *appkit.ServicePrincipal) { p.Issuer = "" },
		func(p *appkit.ServicePrincipal) { p.ExpiresAt = time.Now().Add(-time.Second) },
	} {
		bad := p
		mutate(&bad)
		if probe(appkit.WithServicePrincipal(ctx, bad)) {
			t.Fatal("invalid grant accepted")
		}
	}
	var escaped context.Context
	actor := appkit.Actor{UserID: "reviewer", TenantID: "tenant", Perms: []string{"catalog:review", "other:admin"}}
	dual := appkit.WithIdentityExpiry(appkit.WithActor(verified, actor), p.ExpiresAt)
	if probe(dual) {
		t.Fatal("mixed identity used service-only grant")
	}
	user := func(c context.Context) bool {
		id, ok := appkit.DelegatedRPCUser(c, system, method, "catalog:review")
		return ok && id == "reviewer"
	}
	_, err := contract.Call(dual, system, method, 0, func(bound context.Context) (int, error) {
		escaped = context.WithoutCancel(bound)
		if !user(bound) || probe(bound) || user(callctx.Merge(bound, callctx.Meta{TenantID: "other"})) {
			t.Fatal("wrong delegation lifetime or scope")
		}
		if _, ok := appkit.DelegatedRPCUser(bound, system, method, "other:admin"); ok {
			t.Fatal("foreign permission")
		}
		if _, ok := appkit.DelegatedRPCUser(bound, system, method, "catalog:review", "catalog:delegate"); ok {
			t.Fatal("missing co-permission")
		}
		if _, ok := appkit.DelegatedRPCUser(bound, system, "Other", "catalog:review"); ok {
			t.Fatal("wrong method")
		}
		return 0, nil
	})
	if err != nil || user(escaped) {
		t.Fatal("grant escaped call", err)
	}
	for _, bad := range []context.Context{
		appkit.WithActor(verified, actor), appkit.WithIdentityExpiry(dual, time.Now().Add(-time.Second)),
		appkit.WithActor(dual, appkit.Actor{UserID: "reviewer", TenantID: "other", Perms: actor.Perms}),
	} {
		got, err := contract.Call(bad, system, method, 0, func(c context.Context) (bool, error) {
			return user(c) || appkit.ServiceRPCAllowed(c, system, method), nil
		})
		if err != nil || got {
			t.Fatal("invalid user or service fallback", err)
		}
	}
}

func TestReadScopeFirewall(t *testing.T) {
	const system, method, perm = "audit", "History", "audit:read_all"
	now := time.Now()
	admin := appkit.WithIdentityExpiry(appkit.WithActor(t.Context(), appkit.Actor{UserID: "admin", Perms: []string{perm, "other:read_all"}}), now.Add(time.Minute))
	probe := func(ctx context.Context, restricted, global bool) {
		t.Helper()
		_, err := contract.Call(ctx, system, method, 0, func(c context.Context) (int, error) {
			if appkit.RPCTenantRestricted(c, system, method) != restricted || appkit.PlatformRPCUserAllowed(c, system, method, perm) != global {
				t.Fatal("incorrect scope")
			}
			if appkit.ServiceRPCAllowed(c, system, method) || appkit.PlatformRPCUserAllowed(c, system, "Other", perm) || appkit.PlatformRPCUserAllowed(c, system, method, "other:read_all") {
				t.Fatal("grant widened")
			}
			if _, ok := appkit.ActorFrom(c); ok {
				t.Fatal("actor leaked")
			}
			if _, ok := appkit.DelegatedRPCUser(c, system, method, perm); ok {
				t.Fatal("user granted dual authority")
			}
			if appkit.PlatformRPCUserAllowed(contract.Firewall(c), system, method, perm) {
				t.Fatal("nested grant")
			}
			return 0, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	probe(admin, false, true)
	probe(appkit.WithActor(t.Context(), appkit.Actor{UserID: "admin", Perms: []string{perm}}), false, false)
	probe(appkit.WithIdentityExpiry(admin, now.Add(-time.Minute)), true, false)
	probe(appkit.WithActor(admin, appkit.Actor{UserID: "user", TenantID: "a", Perms: []string{perm}}), true, false)
	p := appkit.ServicePrincipal{Subject: "reader", Issuer: "issuer", TenantID: "a", ExpiresAt: now.Add(time.Minute)}
	c := callctx.With(t.Context(), callctx.Meta{Caller: p.Subject, TenantID: "a"})
	probe(appkit.WithServicePrincipal(c, p), false, false)
	p.MerchantID = "narrow"
	probe(tx.WithReadAllTenants(appkit.WithServicePrincipal(c, p)), true, false)
	probe(tx.WithReadAllTenants(admin), true, false)
	probe(appkit.WithServicePrincipal(c, p), true, false)
	p.MerchantID = ""
	p.ExpiresAt = now.Add(-time.Second)
	probe(appkit.WithServicePrincipal(c, p), true, false)
}

func TestDelegatedWriterAttribution(t *testing.T) {
	const system, method, permission, delegate = "catalog", "Review", "catalog:review", "catalog:delegate"
	for _, tc := range []struct {
		source, target  string
		delegate, allow bool
	}{
		{"shop", "shop", false, true}, {"shop", "other", true, false}, {"", "shop", false, false}, {"", "shop", true, true},
	} {
		meta := callctx.Meta{TenantID: tc.source, Caller: "review-agent", RequestID: "request"}
		original, cancel := context.WithCancel(callctx.With(t.Context(), meta))
		until := time.Now().Add(time.Minute)
		actor := appkit.Actor{UserID: "operator", TenantID: tc.source, Perms: []string{permission}}
		if tc.delegate {
			actor.Perms = append(actor.Perms, delegate)
		}
		dual := appkit.WithIdentityExpiry(appkit.WithActor(original, actor), until)
		dual = appkit.WithServicePrincipal(dual, appkit.ServicePrincipal{Subject: meta.Caller, Issuer: "issuer", TenantID: tc.source, ExpiresAt: until, OperationPermissions: []string{appkit.RPCPermission(system, method)}})
		_, err := contract.Call(dual, system, method, 0, func(c context.Context) (int, error) {
			meta.TenantID = tc.target
			var saved context.Context
			ran := false
			err := apptest.InMemoryWrite(callctx.With(c, meta), func(w context.Context, _ int) error {
				reject := func(context.Context) error { t.Fatal("invalid binding"); return nil }
				if e := appkit.RunDelegatedRPCCommand(c, w, system, "Other", permission, delegate, reject); e == nil {
					t.Fatal("wrong operation")
				}
				if e := appkit.RunDelegatedRPCCommand(c, w, system, method, permission, delegate, func(bound context.Context) error {
					ran = true
					saved = bound
					if _, ok := appkit.ActorFrom(bound); ok {
						t.Fatal("actor forwarded")
					}
					if id, origin := delegation.AuditUser(bound, system); id != "operator" || origin != tc.source {
						t.Fatal("attribution", id, origin)
					}
					if id, _ := delegation.AuditUser(bound, "other"); id != "" {
						t.Fatal("wrong schema")
					}
					if e := appkit.RunDelegatedRPCCommand(c, bound, system, method, permission, delegate, reject); e == nil {
						t.Fatal("nested writer")
					}
					cancel()
					if id, _ := delegation.AuditUser(bound, system); id != "" {
						t.Fatal("cancelled caller")
					}
					return nil
				}); (e == nil) != tc.allow {
					t.Fatalf("case %+v: %v", tc, e)
				}
				return nil
			}, 0)
			if ran != tc.allow {
				t.Fatal(tc)
			}
			if saved != nil {
				if id, _ := delegation.AuditUser(saved, system); id != "" {
					t.Fatal("escaped writer")
				}
			}
			return 0, err
		})
		cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}
