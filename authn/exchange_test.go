package authn

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/contract/delegation"
	"github.com/forgeplex/appkit/tx"
)

func TestSubjectExchange(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	const issuer = "https://identity.example.test/"
	grant := new(SubjectExchange)
	options := OIDCVerifierOptions{SubjectExchange: grant, now: func() time.Time { return now }, Realms: []OIDCRealm{{Issuer: issuer, Audience: "portal", StaticKeys: map[string]crypto.PublicKey{"k-ed": pub}}}}
	expires := now.Add(time.Minute)
	raw := oidcSign(t, priv, jwt.MapClaims{"iss": issuer, "sub": "reader", "aud": "portal", "org_id": "team", "permissions": []string{"team:read", "team:manage"}, "exp": expires.Unix()})
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	check := func(token string) context.Context {
		t.Helper()
		v, err := NewOIDCVerifier(options)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequestWithContext(parent, "GET", "/team", nil)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return v.CheckRequest(httptest.NewRecorder(), r)
	}
	deny := func(x *SubjectExchange, c context.Context) {
		t.Helper()
		if token, ok := x.SubjectToken(c, issuer, "portal"); ok || token != "" {
			t.Fatal("unexpected exchange")
		}
	}
	deny(grant, check(""))
	deny(grant, check("invalid"))
	ctx := check(raw)
	if ctx == nil {
		t.Fatal("valid user rejected")
	}
	if token, ok := grant.SubjectToken(ctx, issuer, "portal"); !ok || token != raw {
		t.Fatal("missing subject")
	}
	if strings.Contains(fmt.Sprint(ctx), raw) {
		t.Fatal("printable credential")
	}
	if _, ok := grant.SubjectToken(ctx, "other", "portal"); ok {
		t.Fatal("issuer mismatch")
	}
	if _, ok := grant.SubjectToken(ctx, issuer, "other"); ok {
		t.Fatal("audience mismatch")
	}
	deny(new(SubjectExchange), ctx)
	deny(nil, ctx)
	options.SubjectExchange = nil
	deny(grant, check(raw))
	deny(grant, appkit.WithServicePrincipal(ctx, appkit.ServicePrincipal{Subject: "worker"}))
	deny(grant, callctx.With(ctx, callctx.Meta{TenantID: "other"}))
	deny(grant, tx.WithReadAllTenants(ctx))
	deny(grant, appkit.WithIdentityExpiry(ctx, expires.Add(time.Hour)))
	actor, _ := appkit.ActorFrom(ctx)
	if len(actor.Perms) != 2 || actor.TenantID != "team" || callctx.From(ctx).TenantID != "team" {
		t.Fatal("incomplete verified identity")
	}
	// A different permission set in either direction cannot reuse the verified subject.
	for _, permissions := range [][]string{{"team:read"}, {"team:read", "team:manage", "team:other"}} {
		changed := actor
		changed.Perms = permissions
		deny(grant, appkit.WithActor(ctx, changed))
	}
	changed := actor
	changed.TenantID = "other"
	deny(grant, appkit.WithActor(ctx, changed))
	deny(grant, callctx.With(appkit.WithActor(ctx, changed), callctx.Meta{TenantID: "other"}))
	mapped := appkit.WithAuthPrincipal(ctx, appkit.AuthPrincipal{SubjectID: actor.UserID, TenantID: actor.TenantID, Scheme: "management", Policy: "read", Scopes: []string{"read"}})
	called, err := delegation.Call(mapped, "team", "Browse", "team:read", time.Second, func(bound context.Context) (bool, error) {
		if !appkit.Check(bound, "team:read") || appkit.Check(bound, "team:manage") {
			t.Fatal("unexpected delegation")
		}
		deny(grant, bound)
		return true, nil
	})
	if err != nil || !called {
		t.Fatalf("delegation not exercised: %v", err)
	}
	other := actor
	other.UserID = "other"
	deny(grant, appkit.WithActor(ctx, other))
	other = actor
	other.Perms = []string{"team:manage"}
	deny(grant, appkit.WithActor(ctx, other))
	now = expires
	deny(grant, ctx)
	now = expires.Add(-time.Second)
	cancel()
	deny(grant, context.WithoutCancel(ctx))
}
