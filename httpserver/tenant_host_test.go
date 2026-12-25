package httpserver

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

func TestTenantSlugFromHost(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		host       string
		baseDomain string
		wantSlug   string
		wantOK     bool
	}{
		{"local dev with port", "dev.localhost:8081", "localhost:8081", "dev", true},
		{"prod without port", "acme.sso.example.com", "sso.example.com", "acme", true},
		{"case normalization both sides", "ACME.SSO.EXAMPLE.COM", "SSO.EXAMPLE.COM", "acme", true},
		{"base with port request without", "dev.localhost", "localhost:8081", "dev", true},
		{"request with port base without", "dev.localhost:8081", "localhost", "dev", true},
		{"digits and hyphen", "acme-corp2.sso.example.com", "sso.example.com", "acme-corp2", true},

		// Rejected inputs.
		{"bare base domain", "sso.example.com", "sso.example.com", "", false},
		{"bare localhost with port", "localhost:8081", "localhost:8081", "", false},
		{"multi-level subdomain", "evil.acme.sso.example.com", "sso.example.com", "", false},
		{"different domain", "acme.attacker.com", "sso.example.com", "", false},
		{"missing dot separator", "acmesso.example.com", "sso.example.com", "", false},
		{"base domain as prefix", "sso.example.com.attacker.com", "sso.example.com", "", false},
		{"empty host", "", "sso.example.com", "", false},
		{"empty baseDomain", "acme.sso.example.com", "", "", false},
		{"leading hyphen", "-acme.sso.example.com", "sso.example.com", "", false},
		{"trailing hyphen", "acme-.sso.example.com", "sso.example.com", "", false},
		{"slug too short", "a.sso.example.com", "sso.example.com", "", false},
		{"underscore in slug", "ac_me.sso.example.com", "sso.example.com", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			slug, ok := TenantSlugFromHost(tt.host, tt.baseDomain)
			if ok != tt.wantOK || slug != tt.wantSlug {
				t.Fatalf("TenantSlugFromHost(%q, %q) = (%q, %v), want (%q, %v)",
					tt.host, tt.baseDomain, slug, ok, tt.wantSlug, tt.wantOK)
			}
		})
	}
}

func TestTenantSlugFromHostRejectsOverlongSlug(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", maxTenantSlugLen+1)
	if _, ok := TenantSlugFromHost(long+".sso.example.com", "sso.example.com"); ok {
		t.Fatal("overlong DNS label should be rejected")
	}
	exact := strings.Repeat("a", maxTenantSlugLen)
	if slug, ok := TenantSlugFromHost(exact+".sso.example.com", "sso.example.com"); !ok || slug != exact {
		t.Fatalf("max-length DNS label should be accepted, got (%q, %v)", slug, ok)
	}
}

func TestValidTenantSlug(t *testing.T) {
	t.Parallel()

	valid := []string{"ab", "dev", "acme-corp", "a1", "tenant123"}
	for _, s := range valid {
		if !ValidTenantSlug(s) {
			t.Errorf("%q should be valid slug", s)
		}
	}

	invalid := []string{"", "a", "-ab", "ab-", "AB", "a.b", "a_b", "a b", "ab/", "ab%2f"}
	for _, s := range invalid {
		if ValidTenantSlug(s) {
			t.Errorf("%q should be invalid slug", s)
		}
	}
}

func TestResolveHostTenant(t *testing.T) {
	t.Parallel()

	type extraKey struct{}

	t.Run("subdomain resolution populates callctx, origin, and OnResolved", func(t *testing.T) {
		t.Parallel()
		var (
			gotMeta   callctx.Meta
			gotOrigin HostTenantOrigin
			gotOK     bool
			gotExtra  string
		)
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			ResolveBySlug: func(_ context.Context, slug string) (HostTenantInfo, error) {
				if slug != "acme" {
					return HostTenantInfo{}, ErrHostTenantNotFound
				}
				return HostTenantInfo{TenantID: "t-acme", Slug: slug, Extra: "realm-1"}, nil
			},
			OnResolved: func(ctx context.Context, info HostTenantInfo, _ HostTenantOrigin) context.Context {
				return context.WithValue(ctx, extraKey{}, info.Extra)
			},
		})
		h := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMeta = callctx.From(r.Context())
			gotOrigin, gotOK = HostTenantOriginFrom(r.Context())
			gotExtra, _ = r.Context().Value(extraKey{}).(string)
			w.WriteHeader(http.StatusOK)
		}), RequestID(), mw)

		req := httptest.NewRequest(http.MethodGet, "https://ACME.sso.example.com/authorize", nil)
		req.Header.Set(callctx.HeaderRequestID, "req-42")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if gotMeta.TenantID != "t-acme" || gotMeta.RequestID != "req-42" {
			t.Fatalf("callctx.Meta = %+v", gotMeta)
		}
		if !gotOK {
			t.Fatal("expected HostTenantOrigin in context")
		}
		if gotOrigin.TenantID != "t-acme" || gotOrigin.Slug != "acme" || gotOrigin.Host != "acme.sso.example.com" || gotOrigin.CustomDomain {
			t.Fatalf("unexpected origin: %+v", gotOrigin)
		}
		if gotOrigin.BaseURL() != "https://acme.sso.example.com/" {
			t.Fatalf("BaseURL = %q", gotOrigin.BaseURL())
		}
		if gotExtra != "realm-1" {
			t.Fatalf("OnResolved extra = %q, want realm-1", gotExtra)
		}
	})

	t.Run("custom domain fallback strips port for lookup and preserves port in origin", func(t *testing.T) {
		t.Parallel()
		var (
			lookupHost string
			gotOrigin  HostTenantOrigin
			gotTenant  string
		)
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			Scheme:     "http",
			ResolveBySlug: func(_ context.Context, _ string) (HostTenantInfo, error) {
				t.Error("ResolveBySlug should not be called for custom domain")
				return HostTenantInfo{}, ErrHostTenantNotFound
			},
			ResolveByDomain: func(_ context.Context, host string) (HostTenantInfo, error) {
				lookupHost = host
				return HostTenantInfo{TenantID: "t-custom", Slug: "custom"}, nil
			},
		})
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotTenant = callctx.From(r.Context()).TenantID
			gotOrigin, _ = HostTenantOriginFrom(r.Context())
			w.WriteHeader(http.StatusOK)
		}))

		req := httptest.NewRequest(http.MethodGet, "http://Login.Custom.IO:8443/authorize", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if lookupHost != "login.custom.io" {
			t.Fatalf("lookupHost = %q, want login.custom.io", lookupHost)
		}
		if gotTenant != "t-custom" {
			t.Fatalf("TenantID = %q, want t-custom", gotTenant)
		}
		if !gotOrigin.CustomDomain || gotOrigin.Host != "login.custom.io:8443" || gotOrigin.BaseURL() != "http://login.custom.io:8443/" {
			t.Fatalf("unexpected custom origin: %+v", gotOrigin)
		}
	})

	t.Run("not found defaults to RFC 9457 404 problem", func(t *testing.T) {
		t.Parallel()
		called := false
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			ResolveBySlug: func(_ context.Context, _ string) (HostTenantInfo, error) {
				return HostTenantInfo{}, ErrHostTenantNotFound
			},
		})
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))

		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "https://missing.sso.example.com/", nil))
		if called {
			t.Fatal("handler should not be called on unresolved tenant")
		}
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		if p := decodeProblem(t, rec); p.Code != apperr.CodeNotFound {
			t.Fatalf("problem code = %q, want %q", p.Code, apperr.CodeNotFound)
		}
	})

	t.Run("internal error defaults to 500 without leaking cause", func(t *testing.T) {
		t.Parallel()
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			ResolveBySlug: func(_ context.Context, _ string) (HostTenantInfo, error) {
				return HostTenantInfo{}, errors.New("postgres://secret-dsn connection refused")
			},
		})
		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(
			rec,
			httptest.NewRequest(http.MethodGet, "https://acme.sso.example.com/", nil),
		)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-dsn") {
			t.Fatalf("internal error detail leaked: %s", rec.Body.String())
		}
	})

	t.Run("custom OnError receives error matching ErrHostTenantNotFound and CodeNotFound", func(t *testing.T) {
		t.Parallel()
		var gotErr error
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			OnError: func(w http.ResponseWriter, _ *http.Request, err error) {
				gotErr = err
				w.WriteHeader(http.StatusTeapot)
			},
		})
		rec := httptest.NewRecorder()
		mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(
			rec,
			httptest.NewRequest(http.MethodGet, "https://unknown.other.io/", nil),
		)
		if rec.Code != http.StatusTeapot {
			t.Fatalf("status = %d, want 418", rec.Code)
		}
		if !errors.Is(gotErr, ErrHostTenantNotFound) || !apperr.Is(gotErr, apperr.CodeNotFound) {
			t.Fatalf("unexpected error passed to OnError: %v", gotErr)
		}
	})

	t.Run("HostTenantOriginFrom on empty context returns false", func(t *testing.T) {
		t.Parallel()
		if o, ok := HostTenantOriginFrom(context.Background()); ok || o.BaseURL() != "" {
			t.Fatalf("expected empty origin, got (%+v, %v)", o, ok)
		}
	})

	t.Run("rejects host header injection and malformed ports", func(t *testing.T) {
		t.Parallel()
		mw := ResolveHostTenant(HostTenantConfig{
			BaseDomain: "sso.example.com",
			ResolveBySlug: func(_ context.Context, slug string) (HostTenantInfo, error) {
				return HostTenantInfo{TenantID: "t-" + slug, Slug: slug}, nil
			},
			ResolveByDomain: func(_ context.Context, host string) (HostTenantInfo, error) {
				return HostTenantInfo{TenantID: "t-custom", Host: host}, nil
			},
		})
		for _, badHost := range []string{
			"acme.sso.example.com:@evil.com",
			"custom.example.com:@evil.com",
			"acme.sso.example.com:notaport",
			"acme.sso.example.com:99999",
			"acme.sso.example.com:0",
			"acme.sso.example.com/path",
		} {
			req := httptest.NewRequest(http.MethodGet, "https://sso.example.com/", nil)
			req.Host = badHost
			rec := httptest.NewRecorder()
			mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("Host %q: status = %d, want 404", badHost, rec.Code)
			}
			if _, ok := TenantSlugFromHost(badHost, "sso.example.com"); ok {
				t.Errorf("TenantSlugFromHost(%q) unexpectedly succeeded", badHost)
			}
		}
	})
}
