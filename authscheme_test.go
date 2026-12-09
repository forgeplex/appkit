package appkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuthSchemeEndToEndAndBoundaryClearing(t *testing.T) {
	scheme := AuthSchemeDecl{
		Name:        "merchant-api",
		DisplayName: "Merchant Open API",
		Mechanism:   "HMAC-SHA256 / Ed25519",
		Description: "Merchant gateway signature authentication",
	}
	policies := []AuthPolicyDecl{
		{
			Scheme:   "merchant-api",
			Code:     "payin_create",
			Name:     "Create Payin",
			Category: "collection",
			Scopes:   []string{"invoice:write"},
			Flags:    []string{"rate-limit:write"},
		},
	}

	var gotPolicy string
	var gotPrincipal AuthPrincipal
	var hadPriorPrincipal bool

	mod := ModuleFunc("collectiongw", func(reg *Registry) error {
		reg.AuthScheme(scheme, func(policy string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, hadPriorPrincipal = AuthPrincipalFrom(r.Context())
				if r.Header.Get("X-API-Key") != "valid" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				ctx := WithAuthPrincipal(r.Context(), AuthPrincipal{
					Scheme:       "merchant-api",
					Policy:       policy,
					SubjectID:    "acct_123",
					TenantID:     "tenant_1",
					CredentialID: "cred_1",
					Scopes:       []string{"invoice:write"},
				})
				next.ServeHTTP(w, r.WithContext(ctx))
			})
		})
		reg.AuthPolicies(policies...)
		reg.MountAuthScheme("POST /v1/payment_intents", "merchant-api", "payin_create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := AuthPrincipalFrom(r.Context())
			if !ok {
				t.Errorf("expected AuthPrincipal in handler")
			}
			gotPrincipal = p
			gotPolicy = p.Policy
			w.WriteHeader(http.StatusCreated)
		}))
		return nil
	})

	app := New([]Module{mod}, Security(SecurityUserFacing), HTTPAddr("127.0.0.1:0"))
	enabled, err := app.enabledModules()
	if err != nil {
		t.Fatalf("enabledModules: %v", err)
	}
	if err := app.register(enabled); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := app.reg.validateRouteSecurity(app.cfg.securityMode, false); err != nil {
		t.Fatalf("validateRouteSecurity: %v", err)
	}
	if err := app.reg.validateAuthSchemes(); err != nil {
		t.Fatalf("validateAuthSchemes: %v", err)
	}
	mux, err := app.buildMux()
	if err != nil {
		t.Fatalf("buildMux: %v", err)
	}
	handler := app.wrap(mux)

	// 1. Missing API key fails closed even if caller pre-populates AuthPrincipal in ctx
	forgedCtx := WithAuthPrincipal(context.Background(), AuthPrincipal{
		Scheme:    "merchant-api",
		Policy:    "payin_create",
		SubjectID: "forged",
	})
	req1 := httptest.NewRequest(http.MethodPost, "/v1/payment_intents", nil).WithContext(forgedCtx)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without valid key, got %d", rec1.Code)
	}
	if hadPriorPrincipal {
		t.Fatalf("identityBoundary must clear pre-existing AuthPrincipal before auth wrapper runs")
	}

	// 2. Valid key succeeds and injects principal with bound policy
	req2 := httptest.NewRequest(http.MethodPost, "/v1/payment_intents", nil).WithContext(forgedCtx)
	req2.Header.Set("X-API-Key", "valid")
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201 with valid key, got %d", rec2.Code)
	}
	if gotPolicy != "payin_create" || gotPrincipal.SubjectID != "acct_123" || gotPrincipal.TenantID != "tenant_1" {
		t.Fatalf("unexpected principal: %+v", gotPrincipal)
	}

	// 3. Decls snapshot sorted and immutable
	schemes := app.reg.AuthSchemeDecls()
	if len(schemes) != 1 || schemes[0].Name != "merchant-api" {
		t.Fatalf("unexpected schemes: %+v", schemes)
	}
	pols := app.reg.AuthPolicyDecls()
	if len(pols) != 1 || pols[0].Code != "payin_create" {
		t.Fatalf("unexpected policies: %+v", pols)
	}
}

func TestAuthSchemeMultiModuleCoexistence(t *testing.T) {
	decl := AuthSchemeDecl{Name: "merchant-api", DisplayName: "Merchant API"}
	polCollection := AuthPolicyDecl{Scheme: "merchant-api", Code: "payin_create"}
	polPayout := AuthPolicyDecl{Scheme: "merchant-api", Code: "payout_create"}

	var hitMod string
	m1 := ModuleFunc("collectiongw", func(reg *Registry) error {
		reg.AuthScheme(decl, func(policy string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hitMod = "collectiongw:" + policy
				next.ServeHTTP(w, r)
			})
		})
		reg.AuthPolicies(polCollection, polPayout)
		reg.MountAuthScheme("POST /v1/payment_intents", "merchant-api", "payin_create", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		return nil
	})
	m2 := ModuleFunc("payoutgw", func(reg *Registry) error {
		reg.AuthScheme(decl, func(policy string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hitMod = "payoutgw:" + policy
				next.ServeHTTP(w, r)
			})
		})
		// Identical re-declaration across modules is idempotent
		reg.AuthPolicies(polCollection, polPayout)
		reg.MountAuthScheme("POST /v1/payouts", "merchant-api", "payout_create", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		return nil
	})

	app := New([]Module{m1, m2}, Security(SecurityMixed), HTTPAddr("127.0.0.1:0"))
	enabled, _ := app.enabledModules()
	if err := app.register(enabled); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := app.reg.validateAuthSchemes(); err != nil {
		t.Fatalf("validateAuthSchemes: %v", err)
	}
	mux, err := app.buildMux()
	if err != nil {
		t.Fatalf("buildMux: %v", err)
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/payment_intents", nil))
	if hitMod != "collectiongw:payin_create" {
		t.Fatalf("expected collectiongw wrapper, got %q", hitMod)
	}

	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/payouts", nil))
	if hitMod != "payoutgw:payout_create" {
		t.Fatalf("expected payoutgw wrapper, got %q", hitMod)
	}
}

func TestAuthSchemeStartupValidationErrors(t *testing.T) {
	noopWrap := func(_ string, next http.Handler) http.Handler { return next }
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	t.Run("undeclared scheme", func(t *testing.T) {
		m := ModuleFunc("gw", func(reg *Registry) error {
			reg.MountAuthScheme("POST /v1/x", "merchant-api", "payin_create", okHandler)
			return nil
		})
		app := New([]Module{m}, Security(SecurityUserFacing), HTTPAddr("127.0.0.1:0"))
		err := app.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "未声明的 AuthScheme") {
			t.Fatalf("expected undeclared scheme error, got %v", err)
		}
	})

	t.Run("undeclared policy", func(t *testing.T) {
		m := ModuleFunc("gw", func(reg *Registry) error {
			reg.AuthScheme(AuthSchemeDecl{Name: "merchant-api"}, noopWrap)
			reg.MountAuthScheme("POST /v1/x", "merchant-api", "typo_policy", okHandler)
			return nil
		})
		app := New([]Module{m}, Security(SecurityUserFacing), HTTPAddr("127.0.0.1:0"))
		err := app.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "未声明的认证策略") {
			t.Fatalf("expected undeclared policy error, got %v", err)
		}
	})

	t.Run("policy references undeclared scheme", func(t *testing.T) {
		m := ModuleFunc("gw", func(reg *Registry) error {
			reg.AuthPolicies(AuthPolicyDecl{Scheme: "ghost", Code: "x"})
			return nil
		})
		app := New([]Module{m}, Security(SecurityUserFacing), HTTPAddr("127.0.0.1:0"))
		err := app.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "所属 AuthScheme \"ghost\" 未声明") {
			t.Fatalf("expected orphan policy error, got %v", err)
		}
	})

	t.Run("rejected in internal_service security mode", func(t *testing.T) {
		m := ModuleFunc("gw", func(reg *Registry) error {
			reg.AuthScheme(AuthSchemeDecl{Name: "merchant-api"}, noopWrap)
			reg.AuthPolicies(AuthPolicyDecl{Scheme: "merchant-api", Code: "payin_read"})
			reg.MountAuthScheme("GET /v1/x", "merchant-api", "payin_read", okHandler)
			return nil
		})
		app := New([]Module{m}, Security(SecurityInternalService), HTTPAddr("127.0.0.1:0"))
		err := app.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "外部 API 鉴权路由") {
			t.Fatalf("expected internal_service rejection, got %v", err)
		}
	})

	t.Run("ambiguous multi-module wrapper for third module", func(t *testing.T) {
		decl := AuthSchemeDecl{Name: "merchant-api"}
		m1 := ModuleFunc("gw1", func(reg *Registry) error {
			reg.AuthScheme(decl, noopWrap)
			reg.AuthPolicies(AuthPolicyDecl{Scheme: "merchant-api", Code: "p1"})
			return nil
		})
		m2 := ModuleFunc("gw2", func(reg *Registry) error {
			reg.AuthScheme(decl, noopWrap)
			return nil
		})
		m3 := ModuleFunc("third", func(reg *Registry) error {
			reg.MountAuthScheme("GET /v1/x", "merchant-api", "p1", okHandler)
			return nil
		})
		app := New([]Module{m1, m2, m3}, Security(SecurityMixed), HTTPAddr("127.0.0.1:0"))
		err := app.Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "多个不同模块的认证包装器") {
			t.Fatalf("expected ambiguous wrapper error, got %v", err)
		}
	})
}
