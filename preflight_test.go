package appkit_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	ak "github.com/forgeplex/appkit"
)

type catalog struct{}
type billing struct{}
type phases struct{ construct, remote, migrate, setup int }

func (p *phases) options() []ak.Option {
	return []ak.Option{ak.Headless(), ak.Migrator(func(context.Context, []ak.MigrationSet) error { p.migrate++; return nil })}
}
func (p *phases) consumer(optional bool) ak.Module {
	return ak.ModuleFunc("orders", func(r *ak.Registry) error {
		ak.DeclareDependency[catalog](r, ak.Dependency{Name: "blue", Optional: optional})
		ak.Provide(r, func(*ak.Registry) (billing, error) { p.construct++; return billing{}, nil })
		r.Migrations("orders", fstest.MapFS{})
		r.Setup(func(context.Context) error {
			p.setup++
			_, _, err := ak.ResolveOptionalNamed[catalog](r, "blue")
			return err
		})
		return nil
	})
}
func TestSkipMigrationsStillRequiresMigrationFiles(t *testing.T) {
	m := ak.ModuleFunc("orders", func(r *ak.Registry) error {
		r.Migrations("orders", nil)
		return nil
	})
	err := ak.New([]ak.Module{m}, ak.Headless(), ak.SkipMigrations()).BuildHandlers(t.Context())
	if err == nil || !strings.Contains(err.Error(), "fs.FS") || !strings.Contains(err.Error(), "orders") {
		t.Fatal(err)
	}
}

func TestPreflightSelectsTypedEdgesBeforeSideEffects(t *testing.T) {
	for _, tc := range []struct {
		target, remote string
		optional       bool
		want           phases
		failure        string
	}{
		{"orders", "", false, phases{}, "blue"},
		{"orders,orders", "", false, phases{}, "重复"},
		{"orders", "", true, phases{1, 0, 1, 1}, ""},
		{"orders", "ok", false, phases{1, 1, 1, 1}, ""},
		{"orders", "broken", true, phases{1, 1, 0, 0}, "remote failed"},
		{"products", "", false, phases{}, ""},
		{"all", "broken", false, phases{1, 0, 1, 1}, ""},
	} {
		t.Run(tc.target+tc.remote, func(t *testing.T) {
			p := &phases{}
			opts := append(p.options(), ak.Target(tc.target), ak.Remote(func(*ak.Registry) (catalog, error) { t.Error("must not fall back to unnamed"); return catalog{}, nil }))
			if tc.remote != "" {
				opts = append(opts, ak.RemoteNamed("blue", func(*ak.Registry) (catalog, error) {
					p.remote++
					if tc.remote == "broken" {
						return catalog{}, errors.New("remote failed")
					}
					return catalog{}, nil
				}))
			}
			provider := ak.ModuleFunc("products", func(r *ak.Registry) error { ak.ProvideValueNamed(r, "blue", catalog{}); return nil })
			app := ak.New([]ak.Module{p.consumer(tc.optional), provider}, opts...)
			err := app.BuildHandlers(t.Context())
			if *p != tc.want || (err != nil) != (tc.failure != "") || (err != nil && !strings.Contains(err.Error(), tc.failure)) {
				t.Fatalf("phases=%+v err=%v", p, err)
			}
			if tc.failure == "blue" && (!errors.Is(err, ak.ErrNotProvided) || !strings.Contains(err.Error(), "orders") || !strings.Contains(err.Error(), "catalog")) {
				t.Fatal(err)
			}
		})
	}
}
func TestPreflightMigrationIgnoresServingEdges(t *testing.T) {
	p := &phases{}
	app := ak.New([]ak.Module{p.consumer(false)}, p.options()...)
	if err := app.Migrate(t.Context()); err != nil || *p != (phases{migrate: 1}) {
		t.Fatal(p, err)
	}
}
func TestPreflightCycle(t *testing.T) {
	p := &phases{}
	other := ak.ModuleFunc("products", func(r *ak.Registry) error {
		ak.ProvideValueNamed(r, "blue", catalog{})
		ak.DeclareDependency[billing](r, ak.Dependency{})
		return nil
	})
	app := ak.New([]ak.Module{p.consumer(false), other}, p.options()...)
	if _, err := app.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "orders → products → orders") || *p != (phases{}) {
		t.Fatal(p, err)
	}
}
func TestPreflightSubscriptionsAndMux(t *testing.T) {
	for _, mode := range []string{"normal-first", "named-first", "setup-consumers", "conflict", "setup-conflict"} {
		t.Run(mode, func(t *testing.T) {
			p := &phases{}
			bus := &spyPlainOnlyBus{}
			mod := ak.ModuleFunc("alerts", func(r *ak.Registry) error {
				r.Migrations("alerts", fstest.MapFS{})
				ak.Provide(r, func(*ak.Registry) (int, error) { p.construct++; return 1, nil })
				h := func(context.Context, ak.Event) error { return nil }
				register := func(context.Context) error {
					p.setup++
					if mode == "named-first" {
						r.NamedConsumer("group", "x", h)
					}
					r.Consumer("x", h)
					if strings.HasSuffix(mode, "conflict") {
						r.MountPublic("GET /{x}", http.NotFoundHandler())
						r.MountPublic("GET /{y}", http.NotFoundHandler())
					} else if mode != "named-first" {
						r.NamedConsumer("group", "x", h)
					}
					return nil
				}
				if strings.HasPrefix(mode, "setup-") {
					r.Setup(register)
					return nil
				}
				return register(nil)
			})
			opts := append(p.options()[1:], ak.Security(ak.SecurityDisabled), ak.HTTPAddr("127.0.0.1:0"), ak.Bus(bus))
			app := ak.New([]ak.Module{mod}, opts...)
			h, err := app.Start(t.Context())
			if err == nil {
				_ = h.Shutdown(t.Context())
				t.Fatal("unexpected startup")
			}
			want := "NamedSubscriber"
			if strings.HasSuffix(mode, "conflict") {
				want = "路由挂载失败"
			}
			if !strings.Contains(err.Error(), want) || len(bus.topics) != 0 {
				t.Fatal(mode, bus, err)
			}
			if !strings.HasPrefix(mode, "setup-") && (p.construct != 0 || p.migrate != 0) {
				t.Fatal(p)
			}
			if !strings.HasSuffix(mode, "conflict") {
				app = ak.New([]ak.Module{mod}, p.options()...)
				if err := app.BuildHandlers(t.Context()); err != nil {
					t.Fatal("embedding should not require a bus", err)
				}
			}
		})
	}
}
func TestPreflightRejectsLateRegistration(t *testing.T) {
	for _, stage := range []string{"ctor", "setup", "recursive"} {
		t.Run(stage, func(t *testing.T) {
			p := &phases{}
			mod := ak.ModuleFunc("late", func(r *ak.Registry) error {
				if stage == "ctor" {
					ak.Provide(r, func(r *ak.Registry) (int, error) { r.Migrations("late", fstest.MapFS{}); return 1, nil })
				} else {
					r.Setup(func(context.Context) error {
						if stage == "recursive" {
							r.Setup(func(context.Context) error { return nil })
						} else {
							r.Migrations("late", fstest.MapFS{})
						}
						return nil
					})
				}
				return nil
			})
			err := ak.New([]ak.Module{mod}, p.options()...).BuildHandlers(t.Context())
			if err == nil || !strings.Contains(err.Error(), "阶段") || p.migrate != 0 {
				t.Fatal(err, p)
			}
		})
	}
}

func TestRuntimeRequirementBeforeSideEffects(t *testing.T) {
	missing := errors.New("missing application pool")
	for _, operation := range []string{"run", "handlers", "migrate", "other target"} {
		t.Run(operation, func(t *testing.T) {
			var counts phases
			opts := counts.options()
			if operation == "other target" {
				opts = append(opts, ak.Target("ready"))
			}
			mods := []ak.Module{
				ak.ModuleFunc("ready", func(r *ak.Registry) error {
					ak.Provide(r, func(*ak.Registry) (int, error) { counts.construct++; return 1, nil })
					return nil
				}),
				ak.ModuleFunc("storage", func(r *ak.Registry) error {
					r.Migrations("storage", fstest.MapFS{})
					r.RequireRuntime(missing)
					r.Setup(func(context.Context) error { counts.setup++; return nil })
					return nil
				})}
			app := ak.New(mods, opts...)
			switch operation {
			case "migrate":
				if err := app.Migrate(t.Context()); err != nil || counts != (phases{migrate: 1}) {
					t.Fatalf("migration %v %v", counts, err)
				}
			case "other target":
				if err := app.BuildHandlers(t.Context()); err != nil || counts != (phases{construct: 1}) {
					t.Fatalf("selected %v %v", counts, err)
				}
			default:
				var err error
				if operation == "handlers" {
					err = app.BuildHandlers(t.Context())
				} else {
					err = app.Run(t.Context())
				}
				if !errors.Is(err, missing) || counts != (phases{}) || !strings.Contains(err.Error(), "storage") {
					t.Fatalf("preflight %v %v", counts, err)
				}
			}
		})
	}
}

func TestMissingBusAndRuntimeDependency(t *testing.T) {
	missing := errors.New("missing storage")
	for _, operation := range []string{"start", "handlers", "migrate"} {
		t.Run(operation, func(t *testing.T) {
			var p phases
			mod := ak.ModuleFunc("catalog", func(r *ak.Registry) error {
				r.RequireRuntime(missing)
				r.Migrations("catalog", fstest.MapFS{})
				r.Consumer("catalog.created.v1", func(context.Context, ak.Event) error { return nil })
				ak.Provide(r, func(*ak.Registry) (int, error) { p.construct++; return 1, nil })
				r.Setup(func(context.Context) error { p.setup++; return nil })
				return nil
			})
			app := ak.New([]ak.Module{mod}, p.options()...)
			if operation == "migrate" {
				if err := app.Migrate(t.Context()); err != nil || p != (phases{migrate: 1}) {
					t.Fatalf("migration %v %v", err, p)
				}
				return
			}
			var err error
			if operation == "start" {
				_, err = app.Start(t.Context())
			} else {
				err = app.BuildHandlers(t.Context())
			}
			if !errors.Is(err, missing) || strings.Contains(err.Error(), "catalog.created.v1") != (operation == "start") || p != (phases{}) {
				t.Fatalf("preflight %v %v", err, p)
			}
		})
	}
}
