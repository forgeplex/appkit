package appkit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWithoutHTTPKeepsServicesAndLifecycle(t *testing.T) {
	type value string
	var started, stopped int
	var setupValue value
	var reg *Registry
	hidden := WithoutHTTP(ModuleFunc("domain", func(r *Registry) error {
		reg = r
		r.MountPublic("GET /domain", http.NotFoundHandler())
		r.AuthScheme(AuthSchemeDecl{Name: "internal"}, func(_ string, next http.Handler) http.Handler { return next })
		r.AuthPolicies(AuthPolicyDecl{Scheme: "internal", Code: "read"})
		r.MountAuthScheme("GET /read", "internal", "read", http.NotFoundHandler())
		Provide(r, func(r *Registry) (value, error) {
			r.MountInternalService("POST /rpc", http.NotFoundHandler())
			return "provided", nil
		})
		r.OnStart(StageInfra, func(context.Context) error { started++; return nil })
		r.OnStop(func(context.Context) error { stopped++; return nil })
		r.Setup(func(context.Context) error {
			r.MountAuthenticated("GET /late", http.NotFoundHandler())
			// A suppressed module must never modify the host's named surface.
			s := r.Surface("edge")
			s.Middleware(func(http.Handler) http.Handler { return http.NotFoundHandler() })
			s.MountPublic("GET /public", http.NotFoundHandler())
			s.MountAuthScheme("GET /late", "internal", "read", http.NotFoundHandler())
			return nil
		})
		return nil
	}))
	edge := ModuleFunc("edge", func(r *Registry) error {
		r.Setup(func(context.Context) error {
			v, err := Resolve[value](r)
			if err != nil {
				return err
			}
			setupValue = v
			r.Surface("edge").MountPublic("GET /public", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
			return nil
		})
		return nil
	})
	app := New([]Module{hidden, edge}, Headless(), Surface("edge", "127.0.0.1:0", SurfaceSecurityMode(SecurityUserFacing)))
	h, err := app.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Shutdown(t.Context()) }()
	if h.Addr() != "" || h.Handler() != nil || len(h.Routes()) != 1 || h.Routes()[0].Module != "edge" || started != 1 || setupValue != "provided" || len(reg.AuthSchemeDecls()) != 0 {
		t.Fatalf("addr=%q routes=%v start=%d value=%q auth=%v", h.Addr(), h.Routes(), started, setupValue, reg.AuthSchemeDecls())
	}
	handler, ok := h.SurfaceHandler("edge")
	if !ok {
		t.Fatal("edge missing")
	}
	for path, want := range map[string]int{"/public": 204, "/late": 404, "/domain": 404} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != want {
			t.Errorf("%s got %d want %d", path, rr.Code, want)
		}
	}
	if err := h.Shutdown(t.Context()); err != nil || stopped != 1 {
		t.Fatalf("stopped=%d err=%v", stopped, err)
	}
	defer func() {
		if recover() == nil {
			t.Error("late HTTP registration escaped frozen registry")
		}
	}()
	reg.MountPublic("GET /late", http.NotFoundHandler())
}

func TestWithoutHTTPDoesNotWeakenOtherModulesOrCapabilities(t *testing.T) {
	route := func(name string) Module {
		return ModuleFunc(name, func(r *Registry) error { r.MountPublic("GET /"+name, http.NotFoundHandler()); return nil })
	}
	domain := route("domain")
	if err := New([]Module{WithoutHTTP(domain)}, Headless()).BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, mods := range [][]Module{{domain}, {WithoutHTTP(domain), route("other")}, {route("other"), WithoutHTTP(domain)}} {
		if err := New(mods, Headless()).BuildHandlers(t.Context()); err == nil || !strings.Contains(err.Error(), "Headless") {
			t.Errorf("unsuppressed route accepted: %v", err)
		}
	}
	withoutBus := WithoutHTTP(ModuleFunc("events", func(r *Registry) error {
		r.Consumer("changed", func(context.Context, Event) error { return nil })
		return nil
	}))
	if h, err := New([]Module{withoutBus}, Headless()).Start(t.Context()); err == nil {
		_ = h.Shutdown(t.Context())
		t.Fatal("consumer lost its Bus requirement")
	}
	broken := errors.New("failed setup")
	hidden := WithoutHTTP(ModuleFunc("service", func(r *Registry) error {
		r.Setup(func(context.Context) error { return broken })
		return nil
	}))
	if err := New([]Module{hidden}, Headless()).BuildHandlers(t.Context()); !errors.Is(err, broken) {
		t.Fatalf("setup failed: %v", err)
	}
	if err := New([]Module{WithoutHTTP(nil)}, Headless()).BuildHandlers(t.Context()); err == nil {
		t.Fatal("nil module accepted")
	}
}

func TestWithoutHTTPNestedProviderRestoresRouteOwner(t *testing.T) {
	type client string
	type dependency string
	// client 排在 dependency 之前，确保这里执行嵌套构造。
	hidden := WithoutHTTP(ModuleFunc("domain", func(r *Registry) error {
		ProvideNamed(r, "nested", func(r *Registry) (dependency, error) {
			r.MountPublic("GET /hidden", http.NotFoundHandler())
			return "inner", nil
		})
		return nil
	}))
	edge := ModuleFunc("edge", func(r *Registry) error {
		Provide(r, func(r *Registry) (client, error) {
			if _, err := ResolveNamed[dependency](r, "nested"); err != nil {
				return "", err
			}
			r.MountPublic("GET /visible", http.NotFoundHandler())
			return "outer", nil
		})
		return nil
	})
	app := New([]Module{hidden, edge}, Security(SecurityUserFacing))
	if err := app.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	if routes := app.Routes(); len(routes) != 1 || routes[0].Module != "edge" || routes[0].Pattern != "GET /visible" {
		t.Fatalf("routes=%+v", routes)
	}
}

func TestWithoutHTTPDoesNotSupplyAuthForExposedRoute(t *testing.T) {
	hidden := WithoutHTTP(ModuleFunc("private", func(r *Registry) error {
		r.AuthScheme(AuthSchemeDecl{Name: "external"}, func(_ string, next http.Handler) http.Handler { return next })
		r.AuthPolicies(AuthPolicyDecl{Scheme: "external", Code: "read"})
		return nil
	}))
	exposed := ModuleFunc("public", func(r *Registry) error {
		r.MountAuthScheme("GET /read", "external", "read", http.NotFoundHandler())
		return nil
	})
	if err := New([]Module{hidden, exposed}, Security(SecurityUserFacing)).BuildHandlers(t.Context()); err == nil || !strings.Contains(err.Error(), "external") {
		t.Fatalf("route must supply its own auth: %v", err)
	}
}
