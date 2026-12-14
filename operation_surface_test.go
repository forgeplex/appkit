package appkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHostOperationBinding(t *testing.T) {
	user := OperationBinding{Operation: "files.Read", Audience: "user"}
	public := OperationBinding{Operation: "files.Status", Audience: "public"}
	for _, tc := range []struct {
		name     string
		bindings []OperationBinding
		invalid  bool
	}{
		{"hidden", nil, false}, {"public", []OperationBinding{public}, false}, {"user", []OperationBinding{user}, false},
		{"missing", []OperationBinding{{Operation: "files.Missing", Audience: "user"}}, true},
		{"downgrade", []OperationBinding{{Operation: "files.Read", Audience: "public"}}, true},
		{"duplicate", []OperationBinding{user, user}, true},
		{"incomplete", []OperationBinding{{Operation: "files.Read", Audience: "api"}}, true},
		{"unregistered", []OperationBinding{{Operation: "files.Read", Audience: "api", Scheme: "merchant", Policy: "read"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := 0
			m := ModuleFunc("files", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "files:read", Name: "Read", Category: "files"})
				handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
				r.MountOperation("Read", "GET /read", "files:read", handler)
				r.MountOperation("Status", "GET /status", "", handler)
				r.Setup(func(context.Context) error { setup++; return nil })
				return nil
			})
			a := New([]Module{m}, Security(SecurityMixed), ExposeOperations(tc.bindings...))
			err := a.BuildHandlers(t.Context())
			if tc.invalid {
				if err == nil || setup != 0 {
					t.Fatal("invalid binding reached setup", err, setup)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, url := range []string{"/read", "/status"} {
				w := httptest.NewRecorder()
				a.Handler().ServeHTTP(w, httptest.NewRequest("GET", url, nil))
				want := 404
				if tc.name == "public" && url == "/status" {
					want = 204
				}
				if tc.name == "user" && url == "/read" {
					want = 401
				}
				if w.Code != want {
					t.Fatal(url, w.Code, want)
				}
			}
		})
	}
}

func TestMachineOperationActor(t *testing.T) {
	for _, audience := range []string{"service", "api"} {
		for _, tc := range []struct {
			user, tenant string
			want         int
		}{{"svc", "t", 204}, {"other", "t", 401}, {"svc", "other", 401}, {"", "", 401}} {
			b := OperationBinding{Audience: audience, Scheme: "external", Policy: "read"}
			ctx := WithActor(t.Context(), Actor{UserID: tc.user, TenantID: tc.tenant})
			if audience == "service" {
				ctx = WithServicePrincipal(ctx, ServicePrincipal{Subject: "svc", TenantID: "t"})
			} else {
				ctx = WithAuthPrincipal(ctx, AuthPrincipal{SubjectID: "svc", TenantID: "t", Scheme: b.Scheme, Policy: b.Policy})
			}
			w := httptest.NewRecorder()
			b.bindActor(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/", nil))
			if w.Code != tc.want {
				t.Fatal(audience, tc, w.Code)
			}
		}
	}
}

func TestServiceOperationCannotBorrowUserGrants(t *testing.T) {
	b := OperationBinding{Audience: "service"}
	p := ServicePrincipal{Subject: "svc", TenantID: "t", OperationPermissions: []string{"files:read"}}
	ctx := WithServicePrincipal(t.Context(), p)
	p.OperationPermissions[0] = "files:write"
	copyOfPrincipal, _ := ServicePrincipalFrom(ctx)
	copyOfPrincipal.OperationPermissions[0] = "files:write"
	ctx = WithActor(ctx, Actor{UserID: "svc", TenantID: "t", Perms: []string{"files:write"}, StepUpAt: time.Now()})
	w := httptest.NewRecorder()
	b.bindActor(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actor, ok := ActorFrom(r.Context())
		if !ok || len(actor.Perms) != 1 || actor.Perms[0] != "files:read" || !actor.StepUpAt.IsZero() {
			t.Fatal("borrowed actor grants")
		}
		w.WriteHeader(http.StatusNoContent)
	})).ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/read", nil))
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
}
