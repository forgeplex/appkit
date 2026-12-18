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
		{"unregistered", []OperationBinding{{Operation: "files.Read", Audience: "api", Provider: "gateway", Scheme: "merchant", Policy: "read"}}, true},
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

func TestAPIOperationProviderSelection(t *testing.T) {
	api := OperationBinding{Operation: "items.Submit", Audience: "api", Scheme: "signed", Provider: "gateway", Policy: "send"}
	other := OperationBinding{Operation: "items.Info", Audience: "public"}
	for _, tc := range []struct {
		name, target                      string
		gateway, policy, success, exposed bool
	}{
		{"full", "all", true, true, true, true},
		{"selected", "items, gateway", true, true, true, true},
		{"only other provider", "items,backup", false, false, true, false},
		{"excluded", "items", true, true, true, false},
		{"missing", "all", false, false, false, false},
		{"unowned policy", "all", true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := false
			var used string
			provider := func(name string, declare bool) Module {
				return ModuleFunc(name, func(r *Registry) error {
					r.AuthScheme(AuthSchemeDecl{Name: "signed", DisplayName: "Signed", Mechanism: "signed"}, func(policy string, next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
							used = name
							ctx := WithAuthPrincipal(req.Context(), AuthPrincipal{Scheme: "signed", Policy: policy, SubjectID: "caller", TenantID: "tenant"})
							next.ServeHTTP(w, req.WithContext(WithActor(ctx, Actor{UserID: "caller", TenantID: "tenant", Perms: []string{"items:send"}})))
						})
					})
					if declare {
						r.AuthPolicies(AuthPolicyDecl{Scheme: "signed", Code: "send", Name: "Send", Category: "items", Scopes: []string{"items:send"}})
					}
					return nil
				})
			}
			items := ModuleFunc("items", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "items:send", Name: "Send", Category: "items"})
				ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
				r.MountOperation("Submit", "POST /items", "items:send", ok)
				r.MountOperation("Info", "GET /info", "", ok)
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			mods := []Module{items, provider("backup", true)}
			if tc.gateway {
				mods = append(mods, provider("gateway", tc.policy))
			}
			a := New(mods, Target(tc.target), Security(SecurityMixed), ExposeOperations(api, other))
			if err := a.BuildHandlers(t.Context()); (err == nil) != tc.success || setup != tc.success {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
			if !tc.success {
				return
			}
			code := func(method, path string) int {
				w := httptest.NewRecorder()
				a.Handler().ServeHTTP(w, httptest.NewRequest(method, path, nil))
				return w.Code
			}
			if code("GET", "/info") != 204 {
				t.Fatal("unrelated exposure lost")
			}
			got := code("POST", "/items")
			if tc.exposed && (got != 204 || used != "gateway") || !tc.exposed && (got != 404 || used != "") {
				t.Fatalf("status=%d via=%q", got, used)
			}
		})
	}
}

func TestUserQueriesOnly(t *testing.T) {
	checked := 0
	sessions := ModuleFunc("sessions", func(r *Registry) error {
		r.UserSessionPolicy("portal", func(_ context.Context, _ UserSessionRequest) error { checked++; return nil })
		r.MountPublic("GET /elsewhere", http.NotFoundHandler())
		return nil
	})
	selected := OperationBinding{Operation: "files.Read", Audience: "user", Provider: "sessions", Policy: "portal"}
	for _, tc := range []struct {
		name, method string
		binding      OperationBinding
		protocol, ok bool
	}{
		{"read", "GET", selected, false, true},
		{"omitted", "GET", OperationBinding{}, false, true},
		{"protocol", "GET", selected, true, false},
		{"write", "POST", selected, false, false},
		{"missing-session", "GET", OperationBinding{Operation: "files.Read", Audience: "user"}, false, false},
		{"service", "GET", OperationBinding{Operation: "files.Read", Audience: "service"}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := 0
			h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			files := ModuleFunc("files", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "files:read", Name: "Read", Category: "files"})
				if tc.protocol {
					r.MountUserProtocol("Read", "GET /read", "files:read", h)
				} else {
					r.MountOperation("Read", tc.method+" /read", "files:read", h)
				}
				r.MountInternalService("POST /internal", h)
				r.MountPermission("GET /legacy", "files:read", h)
				r.MountPublic("GET /public", h)
				r.Setup(func(context.Context) error { setup++; r.MountPublic("GET /late", h); return nil })
				return nil
			})
			var actor Actor
			opts := []Option{Security(SecurityMixed), Middleware(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next.ServeHTTP(w, r.WithContext(WithActor(r.Context(), actor)))
				})
			})}
			if tc.binding.Operation != "" {
				opts = append(opts, ExposeOperations(tc.binding))
			}
			a := New([]Module{sessions, UserQueriesOnly(files)}, opts...)
			err := a.BuildHandlers(t.Context())
			if !tc.ok {
				if err == nil || setup != 0 {
					t.Fatalf("invalid binding reached setup: %d %v", setup, err)
				}
				return
			}
			if err != nil || setup != 1 {
				t.Fatalf("setup %d: %v", setup, err)
			}
			for _, r := range []struct{ method, path string }{{"POST", "/internal"}, {"GET", "/legacy"}, {"GET", "/public"}, {"GET", "/late"}} {
				w := httptest.NewRecorder()
				a.Handler().ServeHTTP(w, httptest.NewRequest(r.method, r.path, nil))
				if w.Code != 404 {
					t.Fatal(r.path, w.Code)
				}
			}
			for _, perms := range [][]string{nil, {"files:read"}} {
				w := httptest.NewRecorder()
				actor = Actor{UserID: "u", TenantID: "t", Perms: perms}
				a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/read", nil))
				want := 404
				if tc.name == "read" {
					want = 403
					if len(perms) > 0 {
						want = 204
					}
				}
				if w.Code != want {
					t.Fatal(w.Code, want)
				}
			}
			for _, nested := range []Module{WithoutHTTP(UserQueriesOnly(files)), UserQueriesOnly(WithoutHTTP(files))} {
				if err := New([]Module{sessions, nested}, opts...).BuildHandlers(t.Context()); err == nil {
					t.Fatal("nested restrictions accepted")
				}
			}
		})
	}
	if checked != 1 {
		t.Fatal("session checks", checked)
	}
}

func TestUserOperationsOnly(t *testing.T) {
	const op = "records.Update"
	selected := OperationBinding{Operation: op, Audience: "user", Provider: "sessions", Policy: "portal"}
	for _, tc := range []struct {
		name, method string
		binding      OperationBinding
		valid        bool
	}{
		{"query", "GET", selected, true},
		{"create", "POST", selected, true},
		{"replace", "PUT", selected, true},
		{"patch", "PATCH", selected, true},
		{"delete", "DELETE", selected, true},
		{"other", "CONNECT", selected, false},
		{"public", "POST", OperationBinding{Operation: op, Audience: "public"}, false},
		{"service", "POST", OperationBinding{Operation: op, Audience: "service"}, false},
		{"sessionless", "POST", OperationBinding{Operation: op, Audience: "user"}, false},
		{"missing-verifier", "POST", selected, false},
		{"protocol", "GET", selected, true},
		{"protocol-no-session", "GET", OperationBinding{Operation: op, Audience: "user"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked, setup := 0, 0
			sessions := ModuleFunc("sessions", func(r *Registry) error {
				r.UserSessionPolicy("portal", func(context.Context, UserSessionRequest) error { checked++; return nil })
				return nil
			})
			records := ModuleFunc("records", func(r *Registry) error {
				h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
				r.Permissions(PermissionDecl{Code: "records:write", Name: "Write", Category: "records"})
				r.MountUserProtocol("Download", "GET /download", "records:write", h)
				if tc.name == "protocol" || tc.name == "protocol-no-session" {
					r.MountUserProtocol("Update", "GET /records", "records:write", h)
				} else {
					if tc.method != "GET" && tc.binding.Audience == "user" {
						r.CommandConfirmation("Update", "approval", "tenant")
					}
					perm := "records:write"
					if tc.name == "public" {
						perm = ""
					}
					r.MountOperation("Update", tc.method+" /records", perm, h)
				}
				r.MountOperation("Other", "GET /other", "records:write", h)
				r.MountInternalService("POST /internal", h)
				r.MountPublic("GET /public", h)
				r.Setup(func(context.Context) error { setup++; r.MountPermission("GET /late", "records:write", h); return nil })
				return nil
			})
			auth := Middleware(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ctx := WithActor(r.Context(), Actor{UserID: "user", TenantID: "tenant", Perms: []string{"records:write"}})
					next.ServeHTTP(w, r.WithContext(ctx))
				})
			})
			opts := []Option{Security(SecurityMixed), auth, ExposeOperations(tc.binding)}
			if tc.name != "missing-verifier" {
				opts = append(opts, ConfirmCommands("approval", func(context.Context, ConfirmationRequest) error { return nil }))
			}
			build := func(m Module) (*App, error) {
				a := New([]Module{sessions, m}, opts...)
				return a, a.BuildHandlers(t.Context())
			}
			a, err := build(UserOperationsOnly(records))
			if !tc.valid {
				if err == nil || setup != 0 {
					t.Fatalf("invalid binding reached setup %d: %v", setup, err)
				}
				return
			}
			if err != nil || setup != 1 {
				t.Fatalf("setup %d: %v", setup, err)
			}
			for _, r := range []struct {
				method, path string
				want         int
			}{{tc.method, "/records", 204}, {"GET", "/download", 404}, {"POST", "/internal", 404}, {"GET", "/public", 404}, {"GET", "/other", 404}, {"GET", "/late", 404}} {
				w := httptest.NewRecorder()
				a.Handler().ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), r.method, r.path, nil))
				if w.Code != r.want {
					t.Fatalf("%s: %d", r.path, w.Code)
				}
			}
			if checked != 1 {
				t.Fatalf("session calls %d", checked)
			}
			for _, mixed := range []Module{WithoutHTTP(UserOperationsOnly(records)), UserOperationsOnly(WithoutHTTP(records)), UserQueriesOnly(UserOperationsOnly(records)), UserOperationsOnly(UserQueriesOnly(records))} {
				if _, err := build(mixed); err == nil {
					t.Fatal("conflicting restrictions accepted")
				}
			}
		})
	}
}
