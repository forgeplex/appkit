package appkit_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/httpserver"
)

func TestHTTPContractIsolation(t *testing.T) {
	var actor appkit.Actor
	var revoked bool
	calls := 0
	login := appkit.Middleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(appkit.WithActor(r.Context(), actor)))
		})
	})
	provider := appkit.ModuleFunc("sessions", func(r *appkit.Registry) error {
		for _, name := range []string{"opsSession", "selfSession"} {
			r.UserSessionPolicy(name, func(ctx context.Context, _ appkit.UserSessionRequest) error {
				if revoked {
					return apperr.PermissionDenied("revoked")
				}
				return nil
			})
		}
		return nil
	})
	domain := appkit.ModuleFunc("merchant", func(r *appkit.Registry) error {
		for op, code := range map[string]string{"Profile": "merchant:profile_read", "Detail": "merchant:detail_read"} {
			r.Permissions(appkit.PermissionDecl{Code: code, Name: op, Category: "merchant"})
			var binding map[string]string
			binding = r.MountContractOperation(op, "GET", code, map[string]string{"id": "path.id", "filter": "query.filter"}, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				fields, err := httpserver.JSONFields(req, binding, map[string]wire.Rule{"filter": {Optional: true}})
				if err != nil {
					apperr.WriteProblem(w, err)
					return
				}
				calls++
				_, _ = w.Write([]byte(op + "/" + fields["id"] + fields["filter"]))
			}))
		}
		return nil
	})
	makeApp := func(opts ...appkit.Option) (*appkit.App, error) {
		app := appkit.New([]appkit.Module{provider, domain}, append([]appkit.Option{appkit.Security(appkit.SecurityMixed), login}, opts...)...)
		return app, app.BuildHandlers(t.Context())
	}
	self := appkit.ContractRoute{Infer: true, Binding: appkit.OperationBinding{Operation: "merchant.Profile", Audience: "user", Policy: "selfSession", Provider: "sessions"}, Path: "/v1/me", Method: "GET", Inputs: map[string]string{"id": "principal.tenant_id"}}
	ops := appkit.ContractRoute{Infer: true, Binding: appkit.OperationBinding{Operation: "merchant.Detail", Audience: "user", Policy: "opsSession", Provider: "sessions"}, Path: "/v1/me", Method: "GET", Inputs: map[string]string{"id": "principal.tenant_id"}}
	allowed := []string{"merchant:profile_read"}
	for _, invalid := range []appkit.Option{
		appkit.ExposeOperations(self.Binding),
		appkit.ExposeContractRoutes(allowed, ops),
		appkit.ExposeContractRoutes([]string{"merchant:*"}, self),
		appkit.ExposeContractRoutes(allowed, self, self),
		appkit.ExposeContractRoutes(allowed, appkit.ContractRoute{Binding: self.Binding, Method: "GET", Path: "/v1/me"}),
	} {
		if _, err := makeApp(invalid); err == nil {
			t.Fatal("invalid route passed preflight")
		}
	}
	selfOpt := appkit.ExposeContractRoutes(allowed, self)
	self.Inputs["id"] = "query.id"
	allowed[0] = "merchant:detail_read"
	a, err := makeApp(selfOpt)
	if err != nil {
		t.Fatal(err)
	}
	b, err := makeApp(appkit.ExposeContractRoutes([]string{"merchant:detail_read"}, ops))
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := makeApp()
	if err != nil {
		t.Fatal(err)
	}
	check := func(app *appkit.App, path, body, header string, status int, text string) {
		t.Helper()
		r := httptest.NewRequest("GET", path, strings.NewReader(body))
		if header != "" {
			r.Header.Set(header, "forged")
		}
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, r)
		if w.Code != status || text != "" && (w.Body.String() != text || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
	}
	actor = appkit.Actor{UserID: "alice", TenantID: "one", Perms: []string{"merchant:profile_read"}}
	check(hidden, "/v1/me", "", "", 404, "")
	check(a, "/v1/me", "", "", 200, "Profile/one")
	check(b, "/v1/me", "", "", 403, "")
	check(a, "/v1/me?filter=ok", "", "", 200, "Profile/oneok")
	check(a, "/v1/me?id=two", "", "", 422, "")
	check(a, "/v1/me", `{"id":"two"}`, "", 422, "")
	check(a, "/v1/me", "", "X-Tenant-ID", 422, "")
	actor.TenantID = ""
	check(a, "/v1/me", "", "", 403, "")
	actor.TenantID = "two"
	actor.Perms = []string{"merchant:detail_read"}
	check(b, "/v1/me", "", "", 200, "Detail/two")
	revoked = true
	check(b, "/v1/me", "", "", 403, "")
	if calls != 3 {
		t.Fatalf("%d executions", calls)
	}
}
