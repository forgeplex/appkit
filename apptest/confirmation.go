package apptest

import (
	"context"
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
