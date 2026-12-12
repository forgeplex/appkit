package scaffold

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/archcheck"
	"golang.org/x/mod/modfile"
)

// Exercise the actual copied tool against a published framework dependency,
// including the transition from migration-based sqlc input to an owned snapshot.
// Every database operation runs through that tool's random scratch database;
// TEST_DATABASE_URL is only its administrative connection, never a replay target.
func TestSchemaToolScaffoldDatabaseAdoption(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("TEST_DATABASE_URL is required for scratch-database scaffold adoption")
	}
	goCommand, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("Go toolchain required for scaffold adoption: %v", err)
	}
	env := schemaAdoptionEnv()
	for _, legacy := range []bool{true, false} {
		for _, mode := range []struct {
			name   string
			tenant bool
		}{
			{name: "plain"},
			{name: "tenant", tenant: true},
		} {
			label := "v2/"
			if legacy {
				label = "v0.9.2/"
			}
			t.Run(label+mode.name, func(t *testing.T) {
				name := "schemaprobe" + mode.name
				dir := filepath.Join(t.TempDir(), name)
				const oldSHA = "b6d2b12dd1d3f37e3d9eee06b903e4968be8a708"
				if legacy {
					// Keep the actual v1 application and published dependency. Only the
					// copied schema tool under test comes from this checkout.
					// Keep pgx at the version the original adoption matrix selected.
					// The CLI itself and the generated module use the published AppKit.
					toolDir := filepath.Dir(dir)
					runSchemaAdoptionCommand(t, goCommand, toolDir, env, "mod", "init", "example.com/scaffoldprobe")
					runSchemaAdoptionCommand(t, goCommand, toolDir, env, "mod", "edit", "-require=github.com/forgeplex/appkit@v0.9.2", "-require=github.com/jackc/pgx/v5@"+pgxVersion())
					args := []string{"run", "-mod=mod", "github.com/forgeplex/appkit/cmd/appkit", "new", "domain", name, "-module", "example.com/" + name, "-dir", dir, "-workflow-ref", oldSHA}
					if mode.tenant {
						args = append(args, "-tenant")
					}
					runSchemaAdoptionCommand(t, goCommand, toolDir, env, args...)
					if err := InstallSchemaTool(dir); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := Domain(Options{Name: name, Module: "example.com/" + name, Dir: dir, WorkflowRef: strings.Repeat("a", 40), Tenant: mode.tenant}, nil); err != nil {
						t.Fatal(err)
					}
					runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "edit", "-require=github.com/forgeplex/appkit@v0.0.0", "-replace=github.com/forgeplex/appkit="+appkitRoot(t))
				}
				original := schemaAdoptionModule(t, dir, legacy)
				runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "tidy")
				assertSchemaAdoptionModule(t, dir, original, legacy)
				initialConfig := readFile(t, dir, "sqlc.yaml")
				if !strings.Contains(initialConfig, `schema: "db/migrations"`) || !legacy && !strings.Contains(initialConfig, "db/schema.sql") {
					t.Fatal("fixture must retain migration input and the snapshot-adoption comment")
				}
				initial := runSchemaAdoptionCommand(t, goCommand, dir, env, "test", "-json", "-count=1", "./internal/postgres/schematool", "-run", "^TestRepositorySnapshot$")
				assertSchemaAdoptionTestAction(t, initial, "skip")

				generate := []string{"run", "./internal/postgres/schematool", "-domain", name}
				runSchemaAdoptionCommand(t, goCommand, dir, env, generate...)
				for _, path := range []string{"db/schema.sql", "db/schema.lock.json"} {
					if info, err := os.Stat(filepath.Join(dir, path)); err != nil || info.Size() == 0 {
						t.Fatalf("tool did not produce nonempty %s: %v", path, err)
					}
				}
				// Artifacts activate the snapshot contract even before sqlc is switched.
				// Both real CLI check paths must reject the old config before parsing
				// this deliberately invalid DSN or attempting any database connection.
				for _, flag := range []string{"-check", "-check-source"} {
					args := append(append([]string(nil), generate...), flag, "-dsn", "postgres://hidden-secret@%zz/invalid")
					ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
					cmd := exec.CommandContext(ctx, goCommand, args...)
					cmd.Dir, cmd.Env = dir, env
					cmd.WaitDelay = 5 * time.Second
					output, err := cmd.CombinedOutput()
					cancel()
					if err == nil || !strings.Contains(string(output), "schema: db/schema.sql") || strings.Contains(string(output), "hidden-secret") {
						t.Fatalf("%s did not reject migration input before connecting: %v\n%s", flag, err, output)
					}
				}
				if strings.Count(initialConfig, `schema: "db/migrations"`) != 1 {
					t.Fatal("ambiguous sqlc input in generated repository")
				}
				adoptedConfig := strings.Replace(initialConfig, `schema: "db/migrations"`, `schema: "db/schema.sql"`, 1)
				if err := os.WriteFile(filepath.Join(dir, "sqlc.yaml"), []byte(adoptedConfig), 0o600); err != nil {
					t.Fatal(err)
				}
				runSchemaAdoptionCommand(t, goCommand, dir, env, "run", sqlcCommand, "generate")
				// sqlc may make an already pinned indirect package a direct import.
				// Resolve that normal change through the configured proxy, preserving
				// the pinned versions. Local offline runs supply a file proxy; a fresh
				// CI runner can download these same published versions normally.
				runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "tidy")
				assertSchemaAdoptionModule(t, dir, original, legacy)
				adopted := runSchemaAdoptionCommand(t, goCommand, dir, env, "test", "-json", "-count=1", "./internal/postgres/schematool", "-run", "^TestRepositorySnapshot$")
				assertSchemaAdoptionTestAction(t, adopted, "pass")
				runSchemaAdoptionCommand(t, goCommand, dir, env, append(append([]string(nil), generate...), "-check")...)
				if legacy {
					// The old binary and database snapshot are our baseline, not an
					// alternative supported target. Keep migration history byte-for-byte.
					runSchemaAdoptionCommand(t, goCommand, dir, env, "build", "./...")
					if _, err := archcheck.Run(dir); err == nil || !strings.Contains(err.Error(), "version: 2") {
						t.Fatalf("old project must be rejected before conversion: %v", err)
					}
					before := dir
					dir = filepath.Join(t.TempDir(), name)
					if err := Domain(Options{Name: name, Module: "example.com/" + name, Dir: dir, WorkflowRef: strings.Repeat("b", 40), Tenant: mode.tenant}, nil); err != nil {
						t.Fatal(err)
					}
					for _, sub := range []string{"migrations", "queries"} {
						dst := filepath.Join(dir, "db", sub)
						if err := os.RemoveAll(dst); err != nil {
							t.Fatal(err)
						}
						if err := os.CopyFS(dst, os.DirFS(filepath.Join(before, "db", sub))); err != nil {
							t.Fatal(err)
						}
					}
					runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "edit", "-require=github.com/forgeplex/appkit@v0.0.0", "-replace=github.com/forgeplex/appkit="+appkitRoot(t))
					runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "tidy")
					runSchemaAdoptionCommand(t, goCommand, dir, env, generate...)
					if readFile(t, dir, "db/schema.sql") != readFile(t, before, "db/schema.sql") {
						t.Fatal("migrated application changed the database snapshot")
					}
					cfg := strings.Replace(readFile(t, dir, "sqlc.yaml"), `schema: "db/migrations"`, `schema: "db/schema.sql"`, 1)
					if err := os.WriteFile(filepath.Join(dir, "sqlc.yaml"), []byte(cfg), 0600); err != nil {
						t.Fatal(err)
					}
					if err := GenerateSQLC(t.Context(), dir); err != nil {
						t.Fatal(err)
					}
					runSchemaAdoptionCommand(t, goCommand, dir, env, "mod", "tidy")
					runSchemaAdoptionCommand(t, goCommand, dir, env, append(append([]string(nil), generate...), "-check")...)
				}
				if violations, err := archcheck.Run(dir); err != nil || len(violations) != 0 {
					t.Fatalf("generated snapshot/imports violate domain architecture: %v, %v", violations, err)
				}
				cfg, err := archcheck.LoadConfig(dir)
				if err != nil {
					t.Fatal(err)
				}
				if err := CheckSQLC(t.Context(), dir, cfg.Project); err != nil {
					t.Fatal(err)
				}
				t.Log("PASS local architecture checks including snapshot SQL/imports")
				runSchemaAdoptionCommand(t, goCommand, dir, env, "build", "./...")
			})
		}
	}
}

func schemaAdoptionEnv() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GOENV", "GOWORK", "GOFLAGS", "GOTOOLCHAIN", "GOPRIVATE", "GONOPROXY", "GOMAXPROCS", "GO111MODULE":
			continue
		}
		env = append(env, entry)
	}
	return append(env, "GOENV=off", "GOWORK=off", "GOFLAGS=-mod=readonly", "GOTOOLCHAIN=local", "GOMAXPROCS=2", "GO111MODULE=on", "GOPRIVATE=", "GONOPROXY=none")
}

func runSchemaAdoptionCommand(t *testing.T, command, dir string, env []string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Dir, cmd.Env = dir, env
	cmd.WaitDelay = 5 * time.Second
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scaffold command go %s failed: %v\n%s", strings.Join(args, " "), err, output)
	}
	t.Logf("PASS go %s", strings.Join(args, " "))
	return string(output)
}

func schemaAdoptionModule(t *testing.T, dir string, legacy bool) map[string]string {
	t.Helper()
	path := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := modfile.Parse(path, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if legacy && len(parsed.Replace) != 0 {
		t.Fatal("scaffold adoption must not depend on local module replacements")
	}
	versions := map[string]string{}
	for _, dependency := range parsed.Require {
		versions[dependency.Mod.Path] = dependency.Mod.Version
	}
	if !legacy {
		if len(parsed.Replace) != 1 || parsed.Replace[0].Old.Path != "github.com/forgeplex/appkit" || parsed.Replace[0].New.Path != appkitRoot(t) || versions["github.com/forgeplex/appkit"] != "v0.0.0" {
			t.Fatal("unexpected v2 dependency graph")
		}
	} else if versions["github.com/forgeplex/appkit"] != "v0.9.2" {
		t.Fatal("scaffold must build against published AppKit v0.9.2")
	}
	return versions
}

func assertSchemaAdoptionModule(t *testing.T, dir string, original map[string]string, legacy bool) {
	t.Helper()
	resolved := schemaAdoptionModule(t, dir, legacy)
	for path, version := range original {
		if resolved[path] != version {
			t.Fatalf("scaffold dependency changed from pinned version: %s %s -> %s", path, version, resolved[path])
		}
	}
}

func assertSchemaAdoptionTestAction(t *testing.T, output, want string) {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(output))
	action := ""
	for {
		var event struct{ Action, Test string }
		if err := decoder.Decode(&event); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("invalid go test -json output: %v\n%s", err, output)
		}
		if event.Test == "TestRepositorySnapshot" && (event.Action == "pass" || event.Action == "skip" || event.Action == "fail") {
			action = event.Action
		}
	}
	if action != want {
		t.Fatalf("TestRepositorySnapshot action=%q, want %q\n%s", action, want, output)
	}
}
