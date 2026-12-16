package appkit

import (
	"context"
	"github.com/forgeplex/appkit/apperr"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserPolicyClosesBeforeInput(t *testing.T) {
	setup, checks, executions := 0, 0, 0
	allowed := false
	policy := func(ctx context.Context, method, path string) error {
		checks++
		actor, ok := ActorFrom(ctx)
		if !ok || actor.UserID != "current" || method != "POST" || path != "/items/1" {
			t.Fatal("unexpected session request")
		}
		if !allowed {
			return apperr.PermissionDenied("inactive")
		}
		return nil
	}
	usecase := ModuleFunc("catalog", func(r *Registry) error {
		r.Permissions(PermissionDecl{Code: "catalog:write", Name: "Write", Category: "catalog"})
		r.MountOperation("Change", "POST /items/{id}", "catalog:write", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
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
		app.Handler().ServeHTTP(w, httptest.NewRequest("POST", "/items/1?extra=private", nil))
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
