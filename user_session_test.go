package appkit

import (
	"context"
	"github.com/forgeplex/appkit/apperr"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserPolicyClosesBeforeInput(t *testing.T) {
	t.Run("operation", func(t *testing.T) { testPolicyBeforeInput(t, (*Registry).MountOperation) })
	t.Run("protocol", func(t *testing.T) {
		testPolicyBeforeInput(t, func(r *Registry, name, pattern, permission string, h http.Handler) {
			r.MountUserProtocol(name, pattern, permission, h)
		})
	})
}

func testPolicyBeforeInput(t *testing.T, mount func(*Registry, string, string, string, http.Handler)) {
	setup, checks, executions := 0, 0, 0
	allowed := false
	policy := func(ctx context.Context, req UserSessionRequest) error {
		checks++
		actor, ok := ActorFrom(ctx)
		if !ok || actor.UserID != "current" || req.Method != "POST" || req.Path != "/items/1" {
			t.Fatal("unexpected session request")
		}
		if req.RemoteAddr != "192.0.2.1:8042" || len(req.ForwardedFor) != 2 || req.ForwardedFor[0] != "192.0.2.5" || req.ForwardedFor[1] != "192.0.2.4, 192.0.2.3" || len(req.RealIP) != 1 || req.RealIP[0] != "192.0.2.2" {
			t.Fatal("missing or reordered peer information")
		}
		req.ForwardedFor[0] = "changed"
		req.RealIP[0] = "changed"
		if !allowed {
			return apperr.PermissionDenied("inactive")
		}
		return nil
	}
	usecase := ModuleFunc("catalog", func(r *Registry) error {
		r.Permissions(PermissionDecl{Code: "catalog:write", Name: "Write", Category: "catalog"})
		mount(r, "Change", "POST /items/{id}", "catalog:write", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			executions++
			w.WriteHeader(201)
		}))
		r.Setup(func(context.Context) error { setup++; return nil })
		return nil
	})
	provider := func(name string) Module {
		return ModuleFunc(name, func(r *Registry) error { r.UserSessionPolicy("current", policy); return nil })
	}
	actor := Actor{UserID: "current", TenantID: "alpha"}
	login := Middleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
		})
	})
	bind := OperationBinding{Operation: "catalog.Change", Audience: "user", Provider: "sessions", Policy: "current"}
	build := func(b OperationBinding, modules ...Module) (*App, error) {
		a := New(modules, Security(SecurityMixed), login, ExposeOperations(b))
		return a, a.BuildHandlers(t.Context())
	}
	for _, names := range [][]Module{{usecase}, {provider("wrong"), usecase}, {provider("a"), provider("b"), usecase}} {
		if _, err := build(bind, names...); err == nil || setup != 0 {
			t.Fatal("missing or duplicate live policy passed preflight", err)
		}
	}
	for _, audience := range []string{"service", "public"} {
		invalid := bind
		invalid.Audience = audience
		if _, err := build(invalid, provider("sessions"), usecase); err == nil || setup != 0 {
			t.Fatal("accepted user policy on", audience)
		}
	}
	split := New([]Module{usecase}, Target("catalog"), Security(SecurityMixed), login, ExposeOperations(bind))
	if err := split.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	split.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/items/1", nil))
	if w.Code != 404 || setup != 1 || executions != 0 || checks != 0 {
		t.Fatalf("unexpected split route %d", w.Code)
	}
	setup = 0
	app, err := build(bind, usecase, provider("sessions"))
	if err != nil || setup != 1 {
		t.Fatal(err, setup)
	}
	request := func(want int) {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/items/1?extra=private", nil)
		req.RemoteAddr = "192.0.2.1:8042"
		req.Header.Add("X-Forwarded-For", "192.0.2.5")
		req.Header.Add("X-Forwarded-For", "192.0.2.4, 192.0.2.3")
		req.Header.Add("X-Real-IP", "192.0.2.2")
		app.Handler().ServeHTTP(w, req)
		if req.Header.Get("X-Forwarded-For") != "192.0.2.5" || req.Header.Get("X-Real-IP") != "192.0.2.2" {
			t.Fatal("policy modified request headers")
		}
		if w.Code != want {
			t.Fatalf("status=%d expected=%d", w.Code, want)
		}
	}
	request(403)
	if checks != 0 || executions != 0 {
		t.Fatal("permission must run before live policy")
	}
	actor.Perms = []string{"catalog:write"}
	request(403)
	allowed = true
	request(201)
	allowed = false
	request(403)
	if checks != 3 || executions != 1 {
		t.Fatal("expected a fresh decision for every authorized request", checks, executions)
	}
}

func TestUserProtocolSelection(t *testing.T) {
	for _, audience := range []string{"", "user", "public", "service", "api"} {
		t.Run("audience="+audience, func(t *testing.T) {
			setup := false
			mod := ModuleFunc("catalog", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "catalog:export", Name: "Export", Category: "catalog"})
				r.MountUserProtocol("Export", "GET /export", "catalog:export", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Fatal("entered protected adapter") }))
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			var bindings []OperationBinding
			if audience != "" {
				b := OperationBinding{Operation: "catalog.Export", Audience: audience}
				if audience == "api" {
					b.Scheme = "signed"
					b.Provider = "catalog"
					b.Policy = "read"
				}
				bindings = append(bindings, b)
			}
			a := New([]Module{mod}, Security(SecurityMixed), ExposeOperations(bindings...))
			err := a.BuildHandlers(t.Context())
			if audience != "" && audience != "user" {
				if err == nil || setup {
					t.Fatal("non-user protocol reached setup", err)
				}
				return
			}
			if err != nil || !setup {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/export", nil))
			want := http.StatusUnauthorized
			if audience == "" {
				want = http.StatusNotFound
			}
			if w.Code != want {
				t.Fatalf("got %d, want %d", w.Code, want)
			}
		})
	}
}
