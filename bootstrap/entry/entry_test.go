package entry_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/bootstrap/entry"
)

func TestHTTPProgram(t *testing.T) {
	t.Setenv("DEMOD_ENV", "dev")
	t.Setenv("DEMOD_ADDR", "127.0.0.1:0")
	t.Setenv("DEMOD_SECURITY__MODE", "disabled")
	t.Setenv("DEMOD_DATABASE__URL", "invalid-unused")
	builds := 0
	program := entry.HTTP("demod", func(d entry.Deps) ([]appkit.Module, []appkit.Option, error) {
		builds++
		if d.Log == nil {
			t.Fatal("missing logger")
		}
		return nil, nil, nil
	})
	if err := program(t.Context(), entry.Flags{MigrateOnly: true}); err == nil || builds != 0 {
		t.Fatalf("migration: %v, builds=%d", err, builds)
	}
	t.Setenv("DEMOD_ENV", "prod")
	if err := program(t.Context(), entry.Flags{}); err == nil || !strings.Contains(err.Error(), "disabled") || builds != 0 {
		t.Fatalf("production: %v, builds=%d", err, builds)
	}
	t.Setenv("DEMOD_ENV", "dev")
	// Cancel after the server has actually completed its startup hook.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var ready bool
	program = entry.HTTP("demod", func(d entry.Deps) ([]appkit.Module, []appkit.Option, error) {
		return []appkit.Module{appkit.ModuleFunc("demo", func(r *appkit.Registry) error {
			r.OnStart(appkit.StageServer+1, func(context.Context) error { ready = true; cancel(); return nil })
			return nil
		})}, nil, nil
	})
	if err := program(ctx, entry.Flags{}); err != nil || !ready {
		t.Fatal(err, ready)
	}
}
func TestNoDrivers(t *testing.T) {
	for _, pkg := range []string{".", "../..", "../../tx", "../../cache"} {
		out, err := exec.Command("go", "list", "-deps", pkg).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v %s", pkg, err, out)
		}
		for _, dep := range strings.Fields(string(out)) {
			for _, banned := range []string{"github.com/jackc/pgx", "github.com/redis/", "github.com/forgeplex/appkit/outbox", "github.com/forgeplex/appkit/internal/cli", "github.com/forgeplex/appkit/internal/gen", "golang.org/x/tools/"} {
				if strings.HasPrefix(dep, banned) {
					t.Errorf("%s includes %s", pkg, dep)
				}
			}
		}
	}
}
