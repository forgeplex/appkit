package appkit

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit/health"
)

func TestMultiSurfaceIsolationAndLokiMode(t *testing.T) {
	defaultMod := ModuleFunc("domains", func(reg *Registry) error {
		reg.MountPublic("GET /domains/ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("domains"))
		}))
		return nil
	})
	authMod := ModuleFunc("authd", func(reg *Registry) error {
		s := reg.Surface("authd")
		s.MountPublic("GET /ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("authd-ping"))
		}))
		s.MountPublic("GET /auth-only", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("auth-only"))
		}))
		return nil
	})
	mgmtMod := ModuleFunc("mgmtd", func(reg *Registry) error {
		s := reg.Surface("mgmtd")
		// 允许不同 Surface 挂载完全相同的 path（互不冲突）
		s.MountPublic("GET /ping", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("mgmtd-ping"))
		}))
		s.MountPublic("GET /mgmt-only", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("mgmt-only"))
		}))
		return nil
	})

	app := New(
		[]Module{defaultMod, authMod, mgmtMod},
		HTTPAddr("127.0.0.1:0"),
		Security(SecurityUserFacing),
		Surface("authd", "127.0.0.1:0"),
		Surface("mgmtd", "127.0.0.1:0"),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host, err := app.Start(ctx)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer shutCancel()
		if err := host.Shutdown(shutCtx); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	}()

	if got := host.Surfaces(); !slices.Equal(got, []string{"authd", "mgmtd"}) {
		t.Fatalf("Surfaces() = %v, want [authd mgmtd]", got)
	}
	defaultAddr := host.Addr()
	authAddr, ok := host.SurfaceAddr("authd")
	if !ok || authAddr == "" {
		t.Fatalf("expected authd addr, got (%q, %v)", authAddr, ok)
	}
	mgmtAddr, ok := host.SurfaceAddr("mgmtd")
	if !ok || mgmtAddr == "" {
		t.Fatalf("expected mgmtd addr, got (%q, %v)", mgmtAddr, ok)
	}
	if defaultAddr == authAddr || authAddr == mgmtAddr || defaultAddr == mgmtAddr {
		t.Fatalf("all three listeners must bind distinct addresses: default=%s auth=%s mgmt=%s", defaultAddr, authAddr, mgmtAddr)
	}

	mustGet := func(addr, path string, wantStatus int, wantBody string) {
		t.Helper()
		resp, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatalf("GET http://%s%s: %v", addr, path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != wantStatus {
			t.Fatalf("GET %s%s status=%d want=%d body=%q", addr, path, resp.StatusCode, wantStatus, string(body))
		}
		if wantBody != "" && string(body) != wantBody {
			t.Fatalf("GET %s%s body=%q want=%q", addr, path, string(body), wantBody)
		}
	}

	mustGet(defaultAddr, "/domains/ping", http.StatusOK, "domains")
	mustGet(defaultAddr, "/auth-only", http.StatusNotFound, "")
	mustGet(authAddr, "/ping", http.StatusOK, "authd-ping")
	mustGet(authAddr, "/auth-only", http.StatusOK, "auth-only")
	mustGet(authAddr, "/mgmt-only", http.StatusNotFound, "")
	mustGet(authAddr, "/healthz", http.StatusOK, "ok")
	mustGet(authAddr, "/readyz", http.StatusOK, "")
	mustGet(mgmtAddr, "/ping", http.StatusOK, "mgmtd-ping")
	mustGet(mgmtAddr, "/mgmt-only", http.StatusOK, "mgmt-only")
	mustGet(mgmtAddr, "/auth-only", http.StatusNotFound, "")
	mustGet(mgmtAddr, "/healthz", http.StatusOK, "ok")
}

func TestHeadlessStillServesNamedSurfacesAndRejectsDefaultRoutes(t *testing.T) {
	authMod := ModuleFunc("authd", func(reg *Registry) error {
		reg.Surface("authd").MountPublic("GET /login", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}))
		return nil
	})
	mgmtMod := ModuleFunc("mgmtd", func(reg *Registry) error {
		reg.Surface("mgmtd").MountPublic("GET /admin", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("admin"))
		}))
		return nil
	})

	// Headless + -target=authd: 只启动 authd，不启动默认端口也不启动未激活的 mgmtd
	app := New(
		[]Module{authMod, mgmtMod},
		Target("authd"),
		Headless(),
		Surface("authd", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)),
		Surface("mgmtd", "127.0.0.1:0", SurfaceSecurityMode(SecurityInternalService)),
	)
	host, err := app.Start(context.Background())
	if err != nil {
		t.Fatalf("Start headless with named surface failed: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = host.Shutdown(shutCtx)
	}()

	if host.Addr() != "" || host.Handler() != nil {
		t.Fatalf("headless app must not start default HTTP listener: addr=%q handler=%v", host.Addr(), host.Handler())
	}
	if _, ok := host.SurfaceAddr("mgmtd"); ok {
		t.Fatalf("inactive surface mgmtd must not listen when -target=authd")
	}
	if _, ok := host.SurfaceHandler("mgmtd"); ok {
		t.Fatalf("inactive surface mgmtd must not have handler")
	}
	authAddr, ok := host.SurfaceAddr("authd")
	if !ok {
		t.Fatal("expected authd surface to be listening")
	}
	resp, err := http.Get("http://" + authAddr + "/login")
	if err != nil {
		t.Fatalf("GET authd /login: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}

	// Headless 依然拒绝默认监听面上的路由
	badDefault := ModuleFunc("bad", func(reg *Registry) error {
		reg.MountPublic("GET /default", http.NotFoundHandler())
		return nil
	})
	badApp := New([]Module{badDefault}, Headless(), Surface("authd", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)))
	if err := badApp.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "Headless 不支持 HTTP 路由") {
		t.Fatalf("headless must still reject default-surface route, got %v", err)
	}
}

func TestSurfaceAlwaysServeAndFallbackAndProbes(t *testing.T) {
	customHealth := health.NewRegistry()
	customHealth.Add("dep", health.CheckFunc(func(context.Context) error { return nil }))

	fallback := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fallback:" + r.URL.Path))
	})

	app := New(
		nil,
		Headless(),
		Surface("probe", "", SurfaceSecurityMode(SecurityDisabled), SurfaceAlwaysServe(), SurfaceHealth(customHealth)),
		Surface("legacy", "", SurfaceSecurityMode(SecurityDisabled), SurfaceProbes(false), SurfaceFallback(fallback)),
	)
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("BuildHandlers: %v", err)
	}

	probeH := app.SurfaceHandler("probe")
	if probeH == nil {
		t.Fatal("expected probe surface handler")
	}
	rec := httptest.NewRecorder()
	probeH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("probe /readyz = %d, want 200", rec.Code)
	}

	legacyH := app.SurfaceHandler("legacy")
	if legacyH == nil {
		t.Fatal("expected legacy surface handler")
	}
	// SurfaceProbes(false) 时 /healthz 落到 fallback
	rec = httptest.NewRecorder()
	legacyH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "fallback:/healthz" {
		t.Fatalf("legacy /healthz = (%d, %q), want (200, fallback:/healthz)", rec.Code, rec.Body.String())
	}
}

func TestSurfaceIndependentMiddlewareOrder(t *testing.T) {
	tagMW := func(tag string) func(http.Handler) http.Handler {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Add("X-Trace", tag)
				next.ServeHTTP(w, r)
			})
		}
	}

	mod := ModuleFunc("multi", func(reg *Registry) error {
		reg.MountPublic("GET /check", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		a := reg.Surface("authd")
		a.Middleware(tagMW("auth-reg-1"), tagMW("auth-reg-2"))
		a.MountPublic("GET /check", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))

		m := reg.Surface("mgmtd")
		m.Middleware(tagMW("mgmt-reg-1"))
		m.MountPublic("GET /check", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		return nil
	})

	app := New(
		[]Module{mod},
		Security(SecurityUserFacing),
		Middleware(tagMW("default-root")),
		Surface("authd", "", SurfaceMiddleware(tagMW("auth-cfg-1"), tagMW("auth-cfg-2"))),
		Surface("mgmtd", "", SurfaceMiddleware(tagMW("mgmt-cfg-1"))),
	)
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("BuildHandlers: %v", err)
	}

	checkTrace := func(name string, h http.Handler, want []string) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/check", nil))
		if got := rec.Header().Values("X-Trace"); !slices.Equal(got, want) {
			t.Fatalf("%s middleware order = %v, want %v", name, got, want)
		}
	}

	checkTrace("default", app.Handler(), []string{"default-root"})
	checkTrace("authd", app.SurfaceHandler("authd"), []string{"auth-cfg-1", "auth-cfg-2", "auth-reg-1", "auth-reg-2"})
	checkTrace("mgmtd", app.SurfaceHandler("mgmtd"), []string{"mgmt-cfg-1", "mgmt-reg-1"})
}

func TestSurfaceMountAuthSchemeAndIdentityBoundary(t *testing.T) {
	const (
		schemeName = "oidc-client"
		policyCode = "token_exchange"
	)

	var seenTenantHeader string
	var seenPreActor bool
	var seenPrincipal AuthPrincipal
	var seenPrincipalOK bool

	mod := ModuleFunc("authd", func(reg *Registry) error {
		reg.Permissions(PermissionDecl{Code: "users:read", Name: "Read Users", Category: "users"})
		reg.AuthScheme(AuthSchemeDecl{
			Name:        schemeName,
			DisplayName: "OIDC Client Auth",
			Mechanism:   "client_secret_basic",
		}, func(policy string, next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Client-Key") != "valid-key" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				ctx := WithAuthPrincipal(r.Context(), AuthPrincipal{
					Scheme:    schemeName,
					Policy:    policy,
					SubjectID: "client-42",
					TenantID:  "tenant-verified",
				})
				next.ServeHTTP(w, r.WithContext(ctx))
			})
		})
		reg.AuthPolicies(AuthPolicyDecl{
			Scheme:   schemeName,
			Code:     policyCode,
			Name:     "Token Exchange",
			Category: "oidc",
		})

		s := reg.Surface("authd")
		s.MountAuthScheme("POST /oauth/token", schemeName, policyCode, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			seenTenantHeader = r.Header.Get("X-Tenant-Id")
			_, seenPreActor = ActorFrom(r.Context())
			seenPrincipal, seenPrincipalOK = AuthPrincipalFrom(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		s.MountPermission("GET /users", "users:read", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		}))
		return nil
	})

	app := New(
		[]Module{mod},
		Headless(),
		Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)),
	)
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("BuildHandlers: %v", err)
	}
	h := app.SurfaceHandler("authd")

	// 1) 未带合法凭证应被 RouteAuthWrapper 拦截 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/token", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing credential status = %d, want 401", rec.Code)
	}

	// 2) 伪造 X-Tenant-Id 与预置 Actor/AuthPrincipal 必须被最外层 identityBoundary 清空，
	//    随后由 RouteAuthWrapper 重建合法 AuthPrincipal
	spoofCtx := WithActor(context.Background(), Actor{UserID: "spoofed-user"})
	spoofCtx = WithAuthPrincipal(spoofCtx, AuthPrincipal{Scheme: "spoof", SubjectID: "evil"})
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", nil).WithContext(spoofCtx)
	req.Header.Set("X-Tenant-Id", "spoofed-tenant")
	req.Header.Set("X-Client-Key", "valid-key")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid auth scheme request status = %d, want 200", rec.Code)
	}
	if seenTenantHeader != "" {
		t.Fatalf("identityBoundary must strip X-Tenant-Id header, got %q", seenTenantHeader)
	}
	if seenPreActor {
		t.Fatal("identityBoundary must clear pre-populated Actor from ctx")
	}
	if !seenPrincipalOK || seenPrincipal.Scheme != schemeName || seenPrincipal.Policy != policyCode || seenPrincipal.SubjectID != "client-42" {
		t.Fatalf("unexpected AuthPrincipal: (%+v, %v)", seenPrincipal, seenPrincipalOK)
	}

	// 3) MountPermission 路由无 Actor 时 401
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("MountPermission without actor status = %d, want 401", rec.Code)
	}
}

func TestSurfaceSecurityAndAuthValidationErrors(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	t.Run("missing auth scheme on surface", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("authd").MountAuthScheme("POST /token", "undeclared-scheme", "p", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `Surface "authd"`) || !strings.Contains(err.Error(), "undeclared-scheme") {
			t.Fatalf("expected undeclared scheme error on surface, got %v", err)
		}
	})

	t.Run("missing auth policy on surface", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.AuthScheme(AuthSchemeDecl{Name: "s1"}, func(_ string, next http.Handler) http.Handler { return next })
			reg.Surface("authd").MountAuthScheme("POST /token", "s1", "missing-policy", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `Surface "authd"`) || !strings.Contains(err.Error(), "missing-policy") {
			t.Fatalf("expected undeclared policy error on surface, got %v", err)
		}
	})

	t.Run("missing permission on surface", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("mgmtd").MountPermission("GET /users", "users:undeclared", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("mgmtd", "", SurfaceSecurityMode(SecurityUserFacing)))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), "users:undeclared") {
			t.Fatalf("expected undeclared permission error, got %v", err)
		}
	})

	t.Run("incompatible security mode on surface", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("authd").MountInternalService("POST /internal", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `Surface "authd"`) || !strings.Contains(err.Error(), "InternalService") {
			t.Fatalf("expected security mode mismatch error, got %v", err)
		}
	})

	t.Run("per-surface security mode overrides app mode", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("authd").MountAuthenticated("GET /me", ok)
			reg.Surface("internal").MountInternalService("POST /sync", ok)
			return nil
		})
		app := New(
			[]Module{mod},
			Headless(),
			Security(SecurityUserFacing),
			Surface("authd", ""), // inherits SecurityUserFacing
			Surface("internal", "", SurfaceSecurityMode(SecurityInternalService)),
		)
		if err := app.BuildHandlers(context.Background()); err != nil {
			t.Fatalf("expected per-surface security mode override to succeed, got %v", err)
		}
	})

	t.Run("missing security mode on active surface", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("authd").MountPublic("GET /ping", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("authd", ""))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `Surface "authd"`) || !strings.Contains(err.Error(), "未声明 HTTP 安全模式") {
			t.Fatalf("expected missing security mode error on surface, got %v", err)
		}
	})

	t.Run("pprof rejected on user_facing surface", func(t *testing.T) {
		app := New(nil, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing), SurfacePprof()))
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), "pprof") {
			t.Fatalf("expected pprof rejected on user_facing surface, got %v", err)
		}
	})

	t.Run("undeclared surface route fails fast", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("ghost").MountPublic("GET /x", ok)
			return nil
		})
		app := New([]Module{mod}, Headless())
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `未声明的 HTTP Surface "ghost"`) {
			t.Fatalf("expected undeclared surface error, got %v", err)
		}
	})

	t.Run("undeclared surface middleware fails fast", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("ghost").Middleware(func(next http.Handler) http.Handler { return next })
			return nil
		})
		app := New([]Module{mod}, Headless())
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `未声明的 HTTP Surface "ghost"`) {
			t.Fatalf("expected undeclared surface middleware error, got %v", err)
		}
	})

	t.Run("duplicate surface declaration fails fast", func(t *testing.T) {
		app := New(nil, Headless(),
			Surface("authd", "127.0.0.1:0", SurfaceSecurityMode(SecurityDisabled)),
			Surface("authd", "127.0.0.1:0", SurfaceSecurityMode(SecurityDisabled)),
		)
		err := app.BuildHandlers(context.Background())
		if err == nil || !strings.Contains(err.Error(), `重复声明 HTTP Surface "authd"`) {
			t.Fatalf("expected duplicate surface error, got %v", err)
		}
	})

	t.Run("empty addr rejected on Start", func(t *testing.T) {
		mod := ModuleFunc("m", func(reg *Registry) error {
			reg.Surface("authd").MountPublic("GET /ping", ok)
			return nil
		})
		app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
		_, err := app.Start(context.Background())
		if err == nil || !strings.Contains(err.Error(), `监听地址不能为空`) {
			t.Fatalf("expected empty addr error on Start, got %v", err)
		}
	})
}

func TestSurfaceDuplicateRouteConflict(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mod := ModuleFunc("dup", func(reg *Registry) error {
		reg.Surface("authd").MountPublic("GET /same", ok)
		reg.Surface("authd").MountPublic("GET /same", ok)
		return nil
	})
	app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
	err := app.BuildHandlers(context.Background())
	if err == nil || !strings.Contains(err.Error(), `Surface "authd" 路由挂载失败`) {
		t.Fatalf("expected duplicate route error on same surface, got %v", err)
	}
}

func TestSurfaceServerTimeoutsAndHandlerProtection(t *testing.T) {
	var seenServer *http.Server
	app := New(
		nil,
		Headless(),
		Surface("authd", ":8081",
			SurfaceSecurityMode(SecurityDisabled),
			SurfaceReadHeaderTimeout(3*time.Second),
			SurfaceReadTimeout(11*time.Second),
			SurfaceWriteTimeout(22*time.Second),
			SurfaceIdleTimeout(33*time.Second),
			SurfaceHTTPServer(func(s *http.Server) {
				s.MaxHeaderBytes = 1 << 16
				s.Handler = http.NotFoundHandler() // 必须被框架强制恢复
				seenServer = s
			}),
		),
	)
	realHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("protected"))
	})
	srv := app.buildSurfaceServer(app.cfg.surfaces[0], realHandler)
	if seenServer != srv {
		t.Fatal("SurfaceHTTPServer callback was not invoked")
	}
	if srv.ReadHeaderTimeout != 3*time.Second || srv.ReadTimeout != 11*time.Second ||
		srv.WriteTimeout != 22*time.Second || srv.IdleTimeout != 33*time.Second ||
		srv.MaxHeaderBytes != 1<<16 {
		t.Fatalf("unexpected server config: %+v", srv)
	}
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != "protected" {
		t.Fatalf("SurfaceHTTPServer must not replace root handler, got %q", rec.Body.String())
	}
}

func TestMultiSurfaceGracefulShutdown(t *testing.T) {
	authEntered := make(chan struct{})
	mgmtEntered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })

	mod := ModuleFunc("slow", func(reg *Registry) error {
		reg.Surface("authd").MountPublic("GET /slow", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(authEntered)
			<-release
			_, _ = w.Write([]byte("auth-done"))
		}))
		reg.Surface("mgmtd").MountPublic("GET /slow", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(mgmtEntered)
			<-release
			_, _ = w.Write([]byte("mgmt-done"))
		}))
		return nil
	})

	app := New(
		[]Module{mod},
		Headless(),
		ShutdownTimeout(3*time.Second),
		Surface("authd", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)),
		Surface("mgmtd", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)),
	)
	host, err := app.Start(context.Background())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	authAddr, _ := host.SurfaceAddr("authd")
	mgmtAddr, _ := host.SurfaceAddr("mgmtd")

	type res struct {
		body string
		err  error
	}
	authRes := make(chan res, 1)
	mgmtRes := make(chan res, 1)
	go func() {
		resp, err := http.Get("http://" + authAddr + "/slow")
		if err != nil {
			authRes <- res{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		authRes <- res{body: string(b)}
	}()
	go func() {
		resp, err := http.Get("http://" + mgmtAddr + "/slow")
		if err != nil {
			mgmtRes <- res{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		mgmtRes <- res{body: string(b)}
	}()

	<-authEntered
	<-mgmtEntered

	shutDone := make(chan error, 1)
	go func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		shutDone <- host.Shutdown(shutCtx)
	}()

	// 给 Shutdown 一点时间进入等待在途请求，确认还没提前结束
	select {
	case err := <-shutDone:
		t.Fatalf("Shutdown finished before in-flight requests drained: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	releaseOnce.Do(func() { close(release) })

	if err := <-shutDone; err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if r := <-authRes; r.err != nil || r.body != "auth-done" {
		t.Fatalf("auth in-flight request failed: %+v", r)
	}
	if r := <-mgmtRes; r.err != nil || r.body != "mgmt-done" {
		t.Fatalf("mgmt in-flight request failed: %+v", r)
	}
}

func TestMultiSurfaceBindFailureRollsBackStartedSurface(t *testing.T) {
	// 占用一个端口，故意让第二个 Surface 绑定失败
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	defer occupied.Close()

	mod := ModuleFunc("m", func(reg *Registry) error {
		reg.Surface("first").MountPublic("GET /ok", http.NotFoundHandler())
		reg.Surface("second").MountPublic("GET /ok", http.NotFoundHandler())
		return nil
	})
	app := New(
		[]Module{mod},
		Headless(),
		Surface("first", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)),
		Surface("second", occupied.Addr().String(), SurfaceSecurityMode(SecurityUserFacing)),
	)
	_, err = app.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), `监听 Surface "second"`) {
		t.Fatalf("expected bind failure on second surface, got %v", err)
	}
	firstAddr, ok := app.surfaceState.getSurfaceAddr("first")
	if !ok || firstAddr == "" {
		t.Fatal("expected first surface to have bound before rollback")
	}
	// first surface 必须已被关停释放，不能残留监听
	conn, dialErr := net.DialTimeout("tcp", firstAddr, 200*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		t.Fatalf("first surface %s should have been closed during rollback", firstAddr)
	}
	var opErr *net.OpError
	if !errors.As(dialErr, &opErr) {
		t.Logf("dial error after rollback: %v", dialErr)
	}
}

func TestSurfaceFrozenRegistryGuard(t *testing.T) {
	var surf *SurfaceRegistry
	mod := ModuleFunc("m", func(reg *Registry) error {
		surf = reg.Surface("authd")
		surf.MountPublic("GET /ok", http.NotFoundHandler())
		return nil
	})
	app := New([]Module{mod}, Headless(), Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)))
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("BuildHandlers: %v", err)
	}
	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if r := recover(); r == nil {
				t.Fatalf("%s after freeze should panic", name)
			}
		}()
		fn()
	}
	assertPanics("MountPublic", func() { surf.MountPublic("GET /late", http.NotFoundHandler()) })
	assertPanics("Middleware", func() { surf.Middleware(func(next http.Handler) http.Handler { return next }) })
}

func TestSurfaceCustomProbesDoNotConflictWithBuiltInProbes(t *testing.T) {
	mod := ModuleFunc("ops", func(reg *Registry) error {
		// authd 自定义 GET /healthz 和 GET /readyz，同时保留默认 SurfaceProbes(true)
		auth := reg.Surface("authd")
		auth.MountPublic("GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		auth.MountPublic("GET /readyz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ready":true,"checks":{}}`))
		}))

		// mgmtd 只自定义 /healthz，未挂载 /readyz 时内置 /readyz 自动兜底
		mgmt := reg.Surface("mgmtd")
		mgmt.MountPublic("/healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":"mgmt-ok"}`))
		}))
		return nil
	})

	app := New(
		[]Module{mod},
		Headless(),
		Surface("authd", "", SurfaceSecurityMode(SecurityUserFacing)),
		Surface("mgmtd", "", SurfaceSecurityMode(SecurityUserFacing)),
	)
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("custom probes must not conflict with built-in probes: %v", err)
	}

	// authd custom JSON probes
	rec := httptest.NewRecorder()
	app.SurfaceHandler("authd").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("authd /healthz = (%d, %q)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	app.SurfaceHandler("authd").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"ready":true,"checks":{}}` {
		t.Fatalf("authd /readyz = (%d, %q)", rec.Code, rec.Body.String())
	}

	// mgmtd custom /healthz + built-in /readyz fallback
	rec = httptest.NewRecorder()
	app.SurfaceHandler("mgmtd").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"status":"mgmt-ok"}` {
		t.Fatalf("mgmtd /healthz = (%d, %q)", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	app.SurfaceHandler("mgmtd").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ready"`) {
		t.Fatalf("mgmtd built-in /readyz fallback = (%d, %q)", rec.Code, rec.Body.String())
	}
}

func TestSurfaceRoutesIntrospection(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mod := ModuleFunc("mgmtd", func(reg *Registry) error {
		reg.Permissions(PermissionDecl{Code: "users:read", Name: "Read Users", Category: "users"})
		reg.AuthScheme(AuthSchemeDecl{Name: "sso-mgmt"}, func(_ string, next http.Handler) http.Handler { return next })
		reg.AuthPolicies(AuthPolicyDecl{Scheme: "sso-mgmt", Code: "read:users", Name: "Read Users", Category: "users"})

		reg.MountPublic("GET /default-ping", ok)
		s := reg.Surface("mgmtd")
		s.MountPublic("GET /healthz", ok)
		s.MountPermission("GET /api/v2/perms", "users:read", ok)
		s.MountAuthScheme("GET /api/v2/users", "sso-mgmt", "read:users", ok)
		s.MountAuthenticated("GET /api/v2/me", ok)
		return nil
	})

	app := New(
		[]Module{mod},
		Security(SecurityUserFacing),
		Surface("mgmtd", ""),
	)
	if err := app.BuildHandlers(context.Background()); err != nil {
		t.Fatalf("BuildHandlers: %v", err)
	}

	all := app.Routes()
	if len(all) != 5 {
		t.Fatalf("len(Routes()) = %d, want 5: %+v", len(all), all)
	}
	defRoutes := app.SurfaceRoutes("")
	if len(defRoutes) != 1 || defRoutes[0].Pattern != "GET /default-ping" || defRoutes[0].Security != "public" {
		t.Fatalf("unexpected default routes: %+v", defRoutes)
	}
	mgmtRoutes := app.SurfaceRoutes("mgmtd")
	if len(mgmtRoutes) != 4 {
		t.Fatalf("len(SurfaceRoutes(mgmtd)) = %d, want 4: %+v", len(mgmtRoutes), mgmtRoutes)
	}
	// Mutating returned slice must not affect internal state
	mgmtRoutes[0].Pattern = "MUTATED"
	mgmtRoutes2 := app.SurfaceRoutes("mgmtd")
	if mgmtRoutes2[0].Pattern != "GET /healthz" {
		t.Fatalf("SurfaceRoutes must return defensive copy, got %+v", mgmtRoutes2[0])
	}
	if mgmtRoutes2[1].Security != "permission" || mgmtRoutes2[1].Permission != "users:read" {
		t.Fatalf("unexpected permission route meta: %+v", mgmtRoutes2[1])
	}
	if mgmtRoutes2[2].Security != "auth_scheme" || mgmtRoutes2[2].AuthScheme != "sso-mgmt" || mgmtRoutes2[2].AuthPolicy != "read:users" || mgmtRoutes2[2].Module != "mgmtd" {
		t.Fatalf("unexpected auth_scheme route meta: %+v", mgmtRoutes2[2])
	}
	if mgmtRoutes2[3].Security != "authenticated" {
		t.Fatalf("unexpected authenticated route meta: %+v", mgmtRoutes2[3])
	}
}
