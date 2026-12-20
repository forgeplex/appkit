package appkit_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	ak "github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/health"
)

func TestInspectDependenciesCollectsIndependentFindings(t *testing.T) {
	p := &phases{}
	hooks := 0
	probe := func(context.Context) error { hooks++; return nil }
	orders := ak.ModuleFunc("orders", func(r *ak.Registry) error {
		ak.DeclareDependency[catalog](r, ak.Dependency{Name: "blue"})
		ak.DeclareDependency[catalog](r, ak.Dependency{Name: "red"})
		ak.DeclareDependency[catalog](r, ak.Dependency{Name: "backup", Optional: true})
		ak.DeclareDependency[billing](r, ak.Dependency{})
		r.RequireRuntime(nil)
		r.RequireRuntime(errors.New("private connection string"))
		r.RequireRuntime(errors.New("private endpoint"))
		r.Health("probe", health.CheckFunc(probe))
		r.Worker("jobs", probe)
		r.OnStart(ak.StageInfra, probe)
		return nil
	})
	a := ak.ModuleFunc("a", func(r *ak.Registry) error {
		ak.Provide(r, func(*ak.Registry) (billing, error) { p.construct++; return billing{}, nil })
		ak.DeclareDependency[catalog](r, ak.Dependency{Name: "green"})
		return nil
	})
	b := ak.ModuleFunc("b", func(r *ak.Registry) error {
		ak.ProvideValueNamed(r, "green", catalog{})
		ak.DeclareDependency[billing](r, ak.Dependency{Optional: true})
		return nil
	})
	mods := []ak.Module{orders, b, a}
	first, err := ak.InspectDependencies(mods, p.options()...)
	if err != nil {
		t.Fatal(err)
	}
	second, err := ak.InspectDependencies([]ak.Module{a, orders, b}, p.options()...)
	if err != nil || !reflect.DeepEqual(first, second) {
		t.Fatalf("unstable result: %+v vs %+v, %v", first, second, err)
	}
	if first.Target != "all" || !reflect.DeepEqual(first.Cycles, [][]string{{"a", "b", "a"}}) || first.RuntimeFailures["orders"] != 2 || len(first.RuntimeFailures) != 1 {
		t.Fatalf("incomplete graph: %+v", first)
	}
	if len(first.Bindings) != 6 {
		t.Fatal(first.Bindings)
	}
	got := map[string]string{}
	for _, d := range first.Bindings {
		if d.Consumer == "orders" {
			got[d.Name] = d.Status
		}
	}
	want := map[string]string{"": "local_pending", "red": "missing", "blue": "missing", "backup": "optional_absent"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(first.Bindings)
	}
	encoded, err := json.Marshal(first)
	if err != nil || strings.Contains(string(encoded), "private") {
		t.Fatalf("unsafe report: %s, %v", encoded, err)
	}
	if *p != (phases{}) || hooks != 0 {
		t.Fatalf("unexpected execution: %+v hooks=%d", p, hooks)
	}
	// Startup preserves declaration order and still stops on the first missing key.
	if err := ak.New(mods, p.options()...).BuildHandlers(t.Context()); !errors.Is(err, ak.ErrNotProvided) || !strings.Contains(err.Error(), "blue") {
		t.Fatal(err)
	}
}

func TestInspectDependenciesSelectsTargetWithoutResolving(t *testing.T) {
	p := &phases{}
	provider := ak.ModuleFunc("products", func(r *ak.Registry) error {
		ak.ProvideValueNamed(r, "blue", catalog{})
		return nil
	})
	modules := []ak.Module{provider, p.consumer(true)}
	remote := ak.RemoteNamed("blue", func(*ak.Registry) (catalog, error) { p.remote++; return catalog{}, errors.New("broken") })
	for _, tc := range []struct{ target, status, provider string }{
		{"all", "local_pending", "products"}, {"orders", "remote_pending", ""}, {"products", "", ""},
	} {
		opts := append(p.options(), ak.Target(tc.target), remote)
		report, err := ak.InspectDependencies(modules, opts...)
		if err != nil || report.Target != tc.target {
			t.Fatal(report, err)
		}
		if tc.status == "" {
			if len(report.Bindings) != 0 {
				t.Fatal(report)
			}
			continue
		}
		if len(report.Bindings) != 1 {
			t.Fatal(report)
		}
		edge := report.Bindings[0]
		if !edge.Optional || edge.Name != "blue" || edge.Consumer != "orders" || !strings.HasSuffix(edge.Service, ".catalog") || edge.Status != tc.status || edge.Provider != tc.provider {
			t.Fatal(edge)
		}
	}
	if *p != (phases{}) {
		t.Fatal(p)
	}
	// Registration of a remote cannot prove construction succeeds.
	if err := ak.New(modules, append(p.options(), ak.Target("orders"), remote)...).BuildHandlers(t.Context()); err == nil || !strings.Contains(err.Error(), "broken") || p.remote != 1 {
		t.Fatal(p, err)
	}
}

func TestInspectDependenciesRejectsIncompleteRegistration(t *testing.T) {
	constructed := false
	bad := ak.ModuleFunc("bad", func(r *ak.Registry) error {
		ak.Provide(r, func(*ak.Registry) (catalog, error) { constructed = true; return catalog{}, nil })
		_, err := ak.Resolve[catalog](r)
		return err
	})
	failed := ak.ModuleFunc("failed", func(*ak.Registry) error { return errors.New("private endpoint") })
	for _, m := range []ak.Module{bad, failed} {
		report, err := ak.InspectDependencies([]ak.Module{m})
		if err == nil || strings.Contains(err.Error(), "private") || !strings.Contains(err.Error(), m.Name()) || constructed || !reflect.DeepEqual(report, ak.DependencyReport{}) {
			t.Fatal(report, err, constructed)
		}
	}
	if _, err := ak.InspectDependencies([]ak.Module{failed}, ak.Target("unknown")); err == nil {
		t.Fatal("unknown target")
	}
}

func TestInspectDependenciesOmitsUntrustedDetails(t *testing.T) {
	const secret = "private-endpoint"
	type box[T any] struct{}
	mod := ak.ModuleFunc("shop", func(r *ak.Registry) error {
		ak.DeclareDependency[struct {
			Value string `dsn:"private-endpoint"`
		}](r, ak.Dependency{})
		ak.DeclareDependency[*box[struct {
			Value string `dsn:"private-endpoint"`
		}]](r, ak.Dependency{})
		ak.DeclareDependency[*box[int]](r, ak.Dependency{})
		return nil
	})
	mods := []ak.Module{mod}
	if _, err := ak.InspectDependencies(mods, ak.Target("postgres://"+secret)); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatal(err)
	}
	report, err := ak.InspectDependencies(mods)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(report)
	if err != nil || strings.Contains(string(b), secret) {
		t.Fatal(string(b), err)
	}
	services := map[string]bool{}
	for _, edge := range report.Bindings {
		services[edge.Service] = true
	}
	if len(services) != 3 || services[""] {
		t.Fatal(report)
	}
}
