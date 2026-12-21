package appkit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/forgeplex/appkit/callctx"
)

// Check the same declaration against both the report and actual startup.
func inspectConfirmation(t *testing.T, m Module, pass bool, opts ...Option) *App {
	t.Helper()
	options := append([]Option{Security(SecurityMixed)}, opts...)
	report, err := InspectOperations([]Module{m}, options...)
	if err != nil || report.HasFailures() == pass {
		t.Fatalf("inspection expected pass=%v, report=%+v err=%v", pass, report, err)
	}
	return New([]Module{m}, options...)
}

func TestCommandConfirmationPreflight(t *testing.T) {
	const op = "records.CloseRecord"
	user := ExposeOperations(OperationBinding{Operation: op, Audience: "user"})
	valid := ConfirmCommands("close_record", func(context.Context, ConfirmationRequest) error {
		t.Fatal("verifier called during preflight")
		return nil
	})
	for _, tc := range []struct {
		name    string
		pass    bool
		options []Option
	}{
		{"hidden", true, nil},
		{"selected", true, []Option{user, valid}},
		{"missing", false, []Option{user}},
		{"platform verifier", false, []Option{user, ConfirmPlatformCommands("close_record", func(context.Context, ConfirmationRequest) error { return nil })}},
		{"nil", false, []Option{user, ConfirmCommands("close_record", nil)}},
		{"other", false, []Option{user, ConfirmCommands("other", func(context.Context, ConfirmationRequest) error { return nil })}},
		{"duplicate", false, []Option{user, valid, valid}},
		{"service", false, []Option{ExposeOperations(OperationBinding{Operation: op, Audience: "service"}), valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := false
			m := ModuleFunc("records", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "records:close", Name: "close", Category: "records"})
				r.CommandConfirmation("CloseRecord", "close_record", "tenant")
				r.MountOperation("CloseRecord", "POST /records/v1/closed", "records:close", http.NotFoundHandler())
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			app := inspectConfirmation(t, m, tc.pass, tc.options...)
			if err := app.BuildHandlers(t.Context()); (err == nil) != tc.pass || setup != tc.pass {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
		})
	}
}

func TestCommandConfirmationOnce(t *testing.T) {
	const op = "records.CloseRecord"
	actor := Actor{UserID: "u", TenantID: "t"}
	ctx := WithActor(callctx.With(t.Context(), callctx.Meta{TenantID: "t"}), actor)
	checks := 0
	confirm := CommandConfirmation{operation: op, verify: func(ctx context.Context, r ConfirmationRequest) error {
		checks++
		if fmt.Sprintf("%v %#v", r, r) != "[REDACTED] [REDACTED]" {
			t.Error("request should be redacted")
		}
		return nil
	}}
	for _, ids := range [][]string{nil, {""}, {"a", "b"}, {"a,b"}} {
		r := httptest.NewRequest("POST", "/records/v1/closed", nil).WithContext(ctx)
		for _, id := range ids {
			r.Header.Add("X-Action-Auth-ID", id)
		}
		if _, err := confirm.Confirm(r, nil); err == nil {
			t.Fatal("accepted missing or ambiguous confirmation")
		}
	}
	r := httptest.NewRequest("POST", "/records/v1/closed", nil).WithContext(ctx)
	r.Header.Set("X-Action-Auth-ID", "value")
	r.Header.Set("User-Agent", "original client")
	approved, err := confirm.Confirm(r, nil)
	r.Header.Set("User-Agent", "changed")
	if _, ok := ConfirmedOrigin(approved, op); ok {
		t.Fatal("origin before admission")
	}
	if err != nil || checks != 1 {
		t.Fatal(err, checks)
	}
	if ConsumeConfirmation(approved, "another.Operation") == nil {
		t.Fatal("wrong operation")
	}
	if ConsumeConfirmation(WithActor(approved, Actor{TenantID: "t", UserID: "other"}), op) == nil {
		t.Fatal("wrong actor")
	}
	if ConsumeConfirmation(callctx.With(approved, callctx.Meta{TenantID: "other"}), op) == nil {
		t.Fatal("wrong tenant")
	}
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if ConsumeConfirmation(approved, op) == nil {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 1 {
		t.Fatal("authorized calls", admitted.Load())
	}
	origin, ok := ConfirmedOrigin(approved, op)
	if !ok || origin.UserAgent != "original client" || origin.Host != r.Host || origin.RemoteAddr != r.RemoteAddr {
		t.Fatal("wrong audit origin")
	}
	if _, ok := ConfirmedOrigin(approved, "another.Operation"); ok {
		t.Fatal("origin for another operation")
	}
	if _, ok := ConfirmedOrigin(WithActor(approved, Actor{TenantID: "t", UserID: "other"}), op); ok {
		t.Fatal("origin for another actor")
	}
}

func TestAPIConfirmationBinding(t *testing.T) {
	const op = "records.CloseRecord"
	api := ExposeOperations(OperationBinding{Operation: op, Audience: "api", Provider: "records", Scheme: "partner", Policy: "write"})
	user := ExposeOperations(OperationBinding{Operation: op, Audience: "user"})
	calls := 0
	verify := func(ctx context.Context, req ConfirmationRequest) error {
		calls++
		principal, _ := AuthPrincipalFrom(ctx)
		if principal.CredentialID != "a" || req.ID != "once" || req.Operation != op || string(req.Body) != "input" {
			t.Fatal("unexpected confirmation")
		}
		return nil
	}
	valid := ConfirmAPICommands("partner", "write", "approve", verify)
	unrelated := ConfirmCommands("approve", func(context.Context, ConfirmationRequest) error { t.Fatal("wrong verifier"); return nil })
	var confirm CommandConfirmation
	for _, tc := range []struct {
		name string
		pass bool
		opts []Option
	}{
		{"user verifier", false, []Option{api, unrelated}},
		{"api verifier", false, []Option{user, valid}},
		{"other scheme", false, []Option{api, ConfirmAPICommands("alternate", "write", "approve", verify)}},
		{"other policy", false, []Option{api, ConfirmAPICommands("partner", "read", "approve", verify)}},
		{"absent", false, []Option{api}},
		{"nil", false, []Option{api, ConfirmAPICommands("partner", "write", "approve", nil)}},
		{"duplicate", false, []Option{api, valid, valid}},
		{"selected", true, []Option{api, unrelated, valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := false
			m := ModuleFunc("records", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "records:close", Name: "Close", Category: "records"})
				r.AuthScheme(AuthSchemeDecl{Name: "partner", DisplayName: "Partner", Mechanism: "signed"}, func(_ string, h http.Handler) http.Handler { return h })
				r.AuthPolicies(AuthPolicyDecl{Scheme: "partner", Code: "write", Name: "Write", Category: "records", Scopes: []string{"records:close"}})
				confirm = r.CommandConfirmation("CloseRecord", "approve", "tenant")
				r.MountOperation("CloseRecord", "POST /records/v1/closed", "records:close", http.NotFoundHandler())
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			app := inspectConfirmation(t, m, tc.pass, tc.opts...)
			if err := app.BuildHandlers(t.Context()); (err == nil) != tc.pass || setup != tc.pass {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
		})
	}
	if calls != 0 {
		t.Fatal("confirmation during setup")
	}
	ctx := WithActor(callctx.With(t.Context(), callctx.Meta{TenantID: "t"}), Actor{TenantID: "t", UserID: "u"})
	p := AuthPrincipal{SubjectID: "u", TenantID: "t", CredentialID: "a", Scheme: "partner", Policy: "write"}
	req := httptest.NewRequest("POST", "/records/v1/closed", nil)
	req.Header.Set("X-Action-Auth-ID", "once")
	approved, err := confirm.Confirm(req.WithContext(WithAuthPrincipal(ctx, p)), []byte("input"))
	if err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*AuthPrincipal){
		func(p *AuthPrincipal) { *p = AuthPrincipal{} },
		func(p *AuthPrincipal) { p.CredentialID = " " },
		func(p *AuthPrincipal) { p.SubjectID = "other" },
		func(p *AuthPrincipal) { p.TenantID = "other" },
		func(p *AuthPrincipal) { p.Scheme = "other" },
		func(p *AuthPrincipal) { p.Policy = "read" },
	} {
		bad := p
		mutate(&bad)
		if _, err := confirm.Confirm(req.WithContext(WithAuthPrincipal(ctx, bad)), nil); err == nil {
			t.Fatal("invalid principal approved")
		}
		if ConsumeConfirmation(WithAuthPrincipal(approved, bad), op) == nil {
			t.Fatal("invalid principal consumed proof")
		}
	}
	p.CredentialID = "b"
	if ConsumeConfirmation(WithAuthPrincipal(approved, p), op) == nil {
		t.Fatal("same subject, different credential")
	}
	if calls != 1 || ConsumeConfirmation(approved, op) != nil || ConsumeConfirmation(approved, op) == nil {
		t.Fatal("expected one confirmation and one use")
	}
}

func TestPlatformConfirmation(t *testing.T) {
	const op = "records.CloseRecord"
	user := ExposeOperations(OperationBinding{Operation: op, Audience: "user"})
	api := ExposeOperations(OperationBinding{Operation: op, Audience: "api", Provider: "records", Scheme: "partner", Policy: "write"})
	checks := 0
	verify := func(context.Context, ConfirmationRequest) error { checks++; return nil }
	platform := ConfirmPlatformCommands("close", verify)
	tenant := ConfirmCommands("close", func(context.Context, ConfirmationRequest) error { t.Fatal("wrong verifier"); return nil })
	for _, tc := range []struct {
		name, scope string
		pass        bool
		opts        []Option
	}{
		{"tenant verifier", "platform", false, []Option{user, tenant}},
		{"wrong audience", "platform", false, []Option{api, platform, ConfirmAPICommands("partner", "write", "close", verify)}},
		{"duplicate", "platform", false, []Option{user, platform, platform}},
		{"unknown scope", "", false, []Option{user, platform, tenant}},
		{"distinct verifiers", "platform", true, []Option{user, tenant, platform}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c CommandConfirmation
			setup := false
			m := ModuleFunc("records", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "records:close", Name: "close", Category: "records"})
				c = r.CommandConfirmation("CloseRecord", "close", tc.scope)
				r.MountOperation("CloseRecord", "POST /records/v1/closed", "records:close", http.NotFoundHandler())
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			app := inspectConfirmation(t, m, tc.pass, tc.opts...)
			if err := app.BuildHandlers(t.Context()); (err == nil) != tc.pass || setup != tc.pass {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
			if !tc.pass {
				return
			}
			ctx := WithActor(t.Context(), Actor{UserID: "u"})
			request := func(ctx context.Context) (context.Context, error) {
				req := httptest.NewRequestWithContext(ctx, "POST", "/records/v1/closed", nil)
				req.Header.Set("X-Action-Auth-ID", "ok")
				return c.Confirm(req, nil)
			}
			badScopes := func(ctx context.Context) []context.Context {
				tenant := WithActor(ctx, Actor{UserID: "u", TenantID: "t"})
				return []context.Context{tenant, callctx.With(tenant, callctx.Meta{TenantID: "t"}), callctx.With(ctx, callctx.Meta{TenantID: "t"}),
					WithServicePrincipal(ctx, ServicePrincipal{Subject: "service"}), WithAuthPrincipal(ctx, AuthPrincipal{Scheme: "api", SubjectID: "u"})}
			}
			for _, bad := range badScopes(ctx) {
				if _, err := request(bad); err == nil {
					t.Fatal("invalid identity reached verifier")
				}
			}
			approved, err := request(ctx)
			if err != nil || checks != 1 {
				t.Fatal(err, checks)
			}
			for _, bad := range badScopes(approved) {
				if ConsumeConfirmation(bad, op) == nil {
					t.Fatal("confirmation transferred to another scope")
				}
			}
			if ConsumeConfirmation(approved, op) != nil || ConsumeConfirmation(approved, op) == nil {
				t.Fatal("expected a single use")
			}
		})
	}
}

func TestDispatchRequiresUserConfirmationBeforeSetup(t *testing.T) {
	const operation = "records.DispatchRecall"
	verify := func(context.Context, ConfirmationRequest) error { t.Fatal("confirmation during setup"); return nil }
	for _, tc := range []struct {
		name     string
		binding  OperationBinding
		provider Option
		ok       bool
	}{
		{"tenant", OperationBinding{Operation: operation, Audience: "user"}, ConfirmCommands("recall", verify), true},
		{"cross scope", OperationBinding{Operation: operation, Audience: "user"}, ConfirmPlatformCommands("recall", verify), false},
		{"API", OperationBinding{Operation: operation, Audience: "api", Provider: "records", Scheme: "partner", Policy: "write"}, ConfirmAPICommands("partner", "write", "recall", verify), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup := false
			m := ModuleFunc("records", func(r *Registry) error {
				r.Permissions(PermissionDecl{Code: "records:manage", Name: "Manage", Category: "records"})
				r.AuthScheme(AuthSchemeDecl{Name: "partner", DisplayName: "Partner", Mechanism: "signed"}, func(_ string, h http.Handler) http.Handler { return h })
				r.AuthPolicies(AuthPolicyDecl{Scheme: "partner", Code: "write", Name: "Write", Category: "records", Scopes: []string{"records:manage"}})
				r.CommandConfirmation("DispatchRecall", "recall", "tenant-user")
				r.MountOperation("DispatchRecall", "POST /records/v1/recalls/dispatch", "records:manage", http.NotFoundHandler())
				r.Setup(func(context.Context) error { setup = true; return nil })
				return nil
			})
			app := inspectConfirmation(t, m, tc.ok, ExposeOperations(tc.binding), tc.provider)
			if err := app.BuildHandlers(t.Context()); (err == nil) != tc.ok || setup != tc.ok {
				t.Fatalf("setup=%v err=%v", setup, err)
			}
		})
	}
}
