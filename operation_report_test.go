package appkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	ak "github.com/forgeplex/appkit"
)

func TestInspectOperationsCollectsConfirmationFailures(t *testing.T) {
	registered := 0
	verify := func(context.Context, ak.ConfirmationRequest) error { t.Fatal("confirmation called"); return nil }
	records := ak.ModuleFunc("records", func(r *ak.Registry) error {
		registered++
		r.Permissions(ak.PermissionDecl{Code: "records:edit", Name: "Edit", Category: "records"})
		for _, name := range []string{"Wrong", "Missing", "Duplicate", "Hidden", "Valid"} {
			r.CommandConfirmation(name, name, "tenant")
			r.MountOperation(name, "POST /"+name, "records:edit", http.NotFoundHandler())
		}
		r.RequireRuntime(errors.New("private connection string"))
		return nil
	})
	opts := []ak.Option{
		ak.Security(ak.SecurityMixed),
		ak.ExposeOperations(
			ak.OperationBinding{Operation: "records.Wrong", Audience: "user"},
			ak.OperationBinding{Operation: "records.Unknown", Audience: "user"},
			ak.OperationBinding{Operation: "records.Duplicate", Audience: "user"},
			ak.OperationBinding{Operation: "records.Valid", Audience: "user"},
			ak.OperationBinding{Operation: "records.Missing", Audience: "user"},
		),
		ak.ConfirmPlatformCommands("Wrong", verify),
		ak.ConfirmCommands("Duplicate", verify),
		ak.ConfirmCommands("Duplicate", verify),
		ak.ConfirmCommands("Valid", verify),
	}
	report, err := ak.InspectOperations([]ak.Module{records}, opts...)
	if err != nil || registered != 1 || !report.HasFailures() || report.Target != "all" || report.Runtime != "not_verified" || report.Dependencies.RuntimeFailures["records"] != 4 {
		t.Fatal(report, err, registered)
	}
	want := []ak.OperationIssue{
		{Operation: "records.Duplicate", Code: "confirmation_duplicate"},
		{Operation: "records.Missing", Code: "confirmation_missing"},
		{Operation: "records.Unknown", Code: "operation_unbound"},
		{Operation: "records.Wrong", Code: "confirmation_mismatch"},
	}
	if !slices.Equal(report.Issues, want) || len(report.Operations) != 6 {
		t.Fatal(report)
	}
	for i, op := range report.Operations {
		if i > 0 && report.Operations[i-1].Operation >= op.Operation {
			t.Fatal(report)
		}
		switch op.Operation {
		case "records.Hidden":
			if op.Bound || op.Selection != "not_exposed" || op.Confirmation != "Hidden" {
				t.Fatal(op)
			}
		case "records.Unknown":
			if op.Bound || op.Selection != "selected" {
				t.Fatal(op)
			}
		default:
			if !op.Bound || op.Selection != "selected" || op.Scope != "tenant" || op.Operation != "records."+op.Confirmation {
				t.Fatal(op)
			}
		}
	}
	raw, err := json.Marshal(report)
	if err != nil || strings.Contains(string(raw), "private") {
		t.Fatalf("unsafe report %s, %v", raw, err)
	}
	// Startup still returns the first route failure before runtime prerequisites.
	if err := ak.New([]ak.Module{records}, opts...).BuildHandlers(t.Context()); err == nil || !strings.Contains(err.Error(), "records.Unknown") {
		t.Fatal(err)
	}
}

func TestInspectOperationsSelectionMatchesHTTP(t *testing.T) {
	checked := 0
	sessions := ak.ModuleFunc("sessions", func(r *ak.Registry) error {
		r.UserSessionPolicy("portal", func(context.Context, ak.UserSessionRequest) error { checked++; return nil })
		return nil
	})
	records := ak.ModuleFunc("records", func(r *ak.Registry) error {
		r.Permissions(ak.PermissionDecl{Code: "records:read", Name: "Read", Category: "records"})
		r.MountContractOperation("Read", "GET", "records:read", nil, http.NotFoundHandler())
		r.MountHandshake("Handshake", "POST /handshake", "records:read", http.NotFoundHandler())
		r.MountUserProtocol("Stream", "GET /stream", "records:read", http.NotFoundHandler())
		return nil
	})
	route := ak.ContractRoute{Binding: ak.OperationBinding{Operation: "records.Read", Audience: "user", Provider: "sessions", Policy: "portal"}, Method: "GET", Path: "/records"}
	for _, tc := range []struct {
		target, selection string
		status            int
	}{
		{"all", "selected", 401}, {"sessions", "module_excluded", 404}, {"records", "provider_excluded", 404},
	} {
		opts := []ak.Option{ak.Security(ak.SecurityMixed), ak.Target(tc.target), ak.ExposeContractRoutes([]string{"records:read"}, route)}
		mods := []ak.Module{records, sessions}
		report, err := ak.InspectOperations(mods, opts...)
		if err != nil || report.HasFailures() || report.Target != tc.target {
			t.Fatal(report, err)
		}
		other, err := ak.InspectOperations([]ak.Module{sessions, records}, opts...)
		if err != nil || !reflect.DeepEqual(report, other) {
			t.Fatal(report, other, err)
		}
		want := []ak.OperationStatus{{Operation: "records.Read", Audience: "user", Selection: tc.selection, Bound: tc.status == 401, Provider: "sessions", Policy: "portal"}}
		if tc.target != "sessions" {
			want = append([]ak.OperationStatus{{Operation: "records.Handshake", Selection: "not_exposed"}}, want...)
			want = append(want, ak.OperationStatus{Operation: "records.Stream", Selection: "not_exposed"})
		}
		if !slices.Equal(report.Operations, want) {
			t.Fatal(report)
		}
		app := ak.New(mods, opts...)
		if err := app.BuildHandlers(t.Context()); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		app.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/records", nil))
		if w.Code != tc.status || checked != 0 {
			t.Fatal(tc, w.Code, checked)
		}
	}
}

func TestInspectOperationsNeverExecutesRegisteredCallbacks(t *testing.T) {
	p := &phases{}
	session := ak.ModuleFunc("session", func(r *ak.Registry) error {
		r.AuthScheme(ak.AuthSchemeDecl{Name: "signed", DisplayName: "Signed", Mechanism: "signed"}, func(string, http.Handler) http.Handler { t.Fatal("wrapper executed"); return nil })
		r.AuthPolicies(ak.AuthPolicyDecl{Scheme: "signed", Code: "edit", Name: "Edit", Category: "records", Scopes: []string{"records:edit"}})
		return nil
	})
	records := ak.ModuleFunc("records", func(r *ak.Registry) error {
		if !r.InspectingDependencies() {
			t.Fatal("external mount enabled")
		}
		r.Permissions(ak.PermissionDecl{Code: "records:edit", Name: "Edit", Category: "records"})
		r.CommandConfirmation("Edit", "strong", "tenant")
		r.MountOperation("Edit", "POST /records", "records:edit", http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("handler executed") }))
		r.OnStart(ak.StageInfra, func(context.Context) error { t.Fatal("hook executed"); return nil })
		return nil
	})
	opts := append(p.options()[1:], ak.Security(ak.SecurityMixed),
		ak.ExposeOperations(ak.OperationBinding{Operation: "records.Edit", Audience: "api", Provider: "session", Scheme: "signed", Policy: "edit"}),
		ak.ConfirmAPICommands("signed", "edit", "strong", func(context.Context, ak.ConfirmationRequest) error { t.Fatal("confirmation executed"); return nil }),
		ak.RemoteNamed("blue", func(*ak.Registry) (catalog, error) { p.remote++; return catalog{}, nil }),
		ak.Middleware(func(http.Handler) http.Handler { t.Fatal("middleware executed"); return nil }))
	mods := []ak.Module{p.consumer(false), records, session}
	report, err := ak.InspectOperations(mods, opts...)
	if err != nil || report.HasFailures() || *p != (phases{}) || len(report.Dependencies.Bindings) != 1 || report.Dependencies.Bindings[0].Status != "remote_pending" {
		t.Fatal(report, p, err)
	}
	report, err = ak.InspectOperations(mods[:2], opts...)
	if err != nil || !slices.Equal(report.Issues, []ak.OperationIssue{{Operation: "records.Edit", Code: "api_provider_missing"}}) || *p != (phases{}) {
		t.Fatal(report, p, err)
	}
}

func TestInspectOperationsRouteFailures(t *testing.T) {
	binding := ak.OperationBinding{Operation: "records.Read", Audience: "user", Provider: "sessions", Policy: "portal"}
	unused := ak.OperationBinding{Operation: "records.Missing", Audience: "user", Provider: "sessions", Policy: "missing"}
	common := []ak.Option{ak.Security(ak.SecurityMixed), ak.ExposeOperations(binding, unused)}
	modules := []ak.Module{ak.ModuleFunc("records", func(r *ak.Registry) error {
		r.Permissions(ak.PermissionDecl{Code: "records:read", Name: "Read", Category: "records"})
		for range 2 {
			r.UserSessionPolicy("portal", func(context.Context, ak.UserSessionRequest) error { return nil })
		}
		r.MountOperation("Read", "GET /records", "records:read", http.NotFoundHandler())
		r.MountOperation("Read", "GET /again", "records:read", http.NotFoundHandler())
		return nil
	})}
	want := []ak.OperationIssue{
		{Operation: "records.Missing", Code: "operation_unbound"},
		{Operation: "records.Missing", Code: "session_missing"},
		{Operation: "records.Read", Code: "operation_duplicate"},
		{Operation: "records.Read", Code: "session_duplicate"},
		{Operation: "records.Read", Code: "session_provider_mismatch"},
	}
	report, err := ak.InspectOperations(modules, common...)
	if err != nil || !slices.Equal(report.Issues, want) {
		t.Fatal(report, err)
	}
	if err := ak.New(modules, common...).BuildHandlers(t.Context()); err == nil || !strings.Contains(err.Error(), "records.Read") {
		t.Fatal(err)
	}
}

func TestInspectOperationsDryMuxAndSuppressedHTTP(t *testing.T) {
	m := ak.ModuleFunc("ping", func(r *ak.Registry) error {
		r.MountOperation("Read", "GET /ping", "", http.NotFoundHandler())
		r.MountPublic("GET /ping", http.NotFoundHandler())
		return nil
	})
	opts := []ak.Option{ak.Security(ak.SecurityMixed), ak.ExposeOperations(ak.OperationBinding{Operation: "ping.Read", Audience: "public"})}
	report, err := ak.InspectOperations([]ak.Module{m}, opts...)
	if err != nil || !slices.Equal(report.Issues, []ak.OperationIssue{{Code: "route_invalid"}}) {
		t.Fatal(report, err)
	}
	report, err = ak.InspectOperations([]ak.Module{ak.WithoutHTTP(m)}, opts...)
	if err != nil || !slices.Equal(report.Issues, []ak.OperationIssue{{Operation: "ping.Read", Code: "operation_suppressed"}}) || report.Operations[0].Bound {
		t.Fatal(report, err)
	}
	opts = append(opts, ak.Headless(), ak.Surface("web", "127.0.0.1:0", ak.SurfaceOperations("ping")))
	report, err = ak.InspectOperations([]ak.Module{m}, opts...)
	if err != nil || report.HasFailures() || !report.Operations[0].Bound {
		t.Fatal(report, err)
	}
}

func TestInspectOperationsHeadlessSelection(t *testing.T) {
	modules := []ak.Module{ak.ModuleFunc("records", func(r *ak.Registry) error {
		r.MountOperation("Read", "GET /records", "", http.NotFoundHandler())
		return nil
	})}
	for _, tc := range []struct {
		selected string
		want     []ak.OperationIssue
	}{
		{"", nil},
		{"records.Typo", []ak.OperationIssue{
			{Operation: "records.Typo", Code: "operation_unbound"},
			{Operation: "records.Typo", Code: "surface_missing"},
		}},
		{"records.Read", []ak.OperationIssue{{Operation: "records.Read", Code: "surface_missing"}}},
	} {
		opts := []ak.Option{ak.Headless()}
		if tc.selected != "" {
			opts = append(opts, ak.ExposeOperations(ak.OperationBinding{Operation: tc.selected, Audience: "public"}))
		}
		report, err := ak.InspectOperations(modules, opts...)
		if err != nil || report.HasFailures() != (tc.selected != "") || !slices.Equal(report.Issues, tc.want) {
			t.Fatal(report, err)
		}
		// Headless startup still rejects only actual HTTP mounts.
		if err := ak.New(modules, opts...).BuildHandlers(t.Context()); (err != nil) != (tc.selected == "records.Read") {
			t.Fatal(tc.selected, err)
		}
	}
}

func TestInspectOperationsNoPartialResults(t *testing.T) {
	bad := ak.OperationBinding{Operation: "records.Read", Audience: "user"}
	for _, tc := range []struct {
		mod  ak.Module
		opts []ak.Option
	}{
		{ak.ModuleFunc("records", func(*ak.Registry) error { panic("private panic") }), nil},
		{ak.ModuleFunc("records", func(*ak.Registry) error { return errors.New("private endpoint") }), nil},
		{ak.ModuleFunc("records", func(*ak.Registry) error { t.Fatal("unexpected Register"); return nil }), []ak.Option{ak.ExposeOperations(bad, bad)}},
	} {
		report, err := ak.InspectOperations([]ak.Module{tc.mod}, tc.opts...)
		if err == nil || strings.Contains(err.Error(), "private") || !reflect.DeepEqual(report, ak.OperationReport{}) {
			t.Fatal(report, err)
		}
	}
}

func TestOperationReportHasFailures(t *testing.T) {
	for _, d := range []ak.DependencyReport{
		{Bindings: []ak.DependencyBinding{{Status: "missing"}}},
		{Cycles: [][]string{{"a", "b", "a"}}},
		{RuntimeFailures: map[string]int{"a": 1}},
	} {
		if !(ak.OperationReport{Dependencies: d}).HasFailures() {
			t.Fatal(d)
		}
	}
}
