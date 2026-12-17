package apptest

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
)

// UserConfirmation binds a verifier for one generated handler in an isolated
// test registry. The caller must provide the verifier and the real request to
// Confirm. No approval or identity is created by this helper.
func UserConfirmation(t testing.TB, operation, scope string, verify func(context.Context, appkit.ConfirmationRequest) error) appkit.CommandConfirmation {
	if !testing.Testing() {
		panic("apptest: UserConfirmation outside test")
	}
	t.Helper()
	domain, name, ok := strings.Cut(operation, ".")
	if !ok || domain == "" || name == "" || strings.Contains(name, ".") {
		t.Fatalf("invalid operation %q", operation)
	}
	const policy = "test_confirmation"
	permission := domain + ":test_command"
	var binding appkit.CommandConfirmation
	module := appkit.ModuleFunc(domain, func(reg *appkit.Registry) error {
		reg.Permissions(appkit.PermissionDecl{Code: permission, Name: "test command", Category: domain})
		binding = reg.CommandConfirmation(name, policy, scope)
		reg.MountOperation(name, "POST /test-command", permission, http.NotFoundHandler())
		return nil
	})
	register := appkit.ConfirmCommands
	if scope == "platform" {
		register = appkit.ConfirmPlatformCommands
	}
	app := appkit.New([]appkit.Module{module}, appkit.Security(appkit.SecurityMixed),
		appkit.ExposeOperations(appkit.OperationBinding{Operation: operation, Audience: "user"}), register(policy, verify))
	if err := app.BuildHandlers(t.Context()); err != nil {
		t.Fatal(err)
	}
	return binding
}

// ConfirmRequest lets a domain test exercise a bound verifier without importing
// HTTP packages. Supply the exact method, origin-form target, action ID and
// payload. The caller must already have an actor and the correct scope.
func ConfirmRequest(ctx context.Context, binding appkit.CommandConfirmation, method, target, actionID string, body []byte) (context.Context, error) {
	if !testing.Testing() {
		panic("apptest: ConfirmRequest outside test")
	}
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	if method == "" || !strings.HasPrefix(target, "/") || req.URL.RequestURI() != target || req.URL.Host != "" {
		return nil, errors.New("apptest: expected a method and exact origin-form request target")
	}
	req.Header.Set("X-Action-Auth-ID", actionID)
	return binding.Confirm(req, body)
}
