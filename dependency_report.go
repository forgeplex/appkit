package appkit

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// DependencyReport is a snapshot of declarations for one target. An empty
// report of failures does not prove that any constructor or remote will work.
type DependencyReport struct {
	Target   string              `json:"target"`
	Bindings []DependencyBinding `json:"bindings"`
	// Cycles contains closed paths witnessed during graph traversal, not all
	// permutations of each loop.
	Cycles [][]string `json:"cycles"`
	// RuntimeFailures counts failed RequireRuntime calls by module. Their
	// errors can contain connection details and are deliberately omitted.
	RuntimeFailures map[string]int `json:"runtimeFailures"`
}

// DependencyBinding describes a single DeclareDependency call. Status is
// local_pending, remote_pending, missing or optional_absent. Pending means the
// binding exists but its value has not been constructed or checked.
type DependencyBinding struct {
	Consumer string `json:"consumer"`
	Service  string `json:"service"`
	Name     string `json:"name"`
	Optional bool   `json:"optional"`
	Status   string `json:"status"`
	Provider string `json:"provider,omitempty"` // local module only
}

// InspectDependencies applies the same target selection and Register phase as
// New and Start to a fresh registry. Register must only declare resources.
// No constructors, migration runners, hooks or probes are run. Dependencies
// resolved only inside callbacks are not visible. Use non-sensitive identifiers
// for modules, targets and binding names, which appear in the report.
//
// An error indicates that registration could not be completed. Missing
// dependencies and cycles are findings in the report, not execution errors.
func InspectDependencies(modules []Module, opts ...Option) (DependencyReport, error) {
	return New(modules, opts...).inspectDependencies()
}

// Both inspectors register exactly once on a disposable App.
func (a *App) inspectDependencies() (DependencyReport, error) {
	enabled, err := a.enabledModules()
	if err != nil {
		return DependencyReport{}, errors.New("appkit: 请核对目标和模块名，名称应存在且不重复")
	}
	report := DependencyReport{
		Target:          a.cfg.target,
		Bindings:        []DependencyBinding{},
		Cycles:          [][]string{},
		RuntimeFailures: make(map[string]int),
	}
	a.reg.inspectRuntime = report.RuntimeFailures
	if err := a.register(enabled); err != nil {
		// Do not forward arbitrary errors or panic values from module code.
		if a.reg.current == "" {
			return DependencyReport{}, errors.New("appkit: 无法检查远程绑定声明")
		}
		return DependencyReport{}, fmt.Errorf("appkit: 无法检查模块 %q 的依赖声明，请检查 Register", a.reg.current)
	}
	// Order only this disposable registry. Startup retains declaration order
	// and its original first-error behavior.
	slices.SortFunc(a.reg.needs, func(x, y requirement) int {
		return cmp.Or(
			cmp.Compare(x.module, y.module),
			cmp.Compare(x.key.typ.String(), y.key.typ.String()),
			cmp.Compare(serviceBase(x.key.typ).PkgPath(), serviceBase(y.key.typ).PkgPath()),
			cmp.Compare(x.key.name, y.key.name),
		)
	})
	if err := a.validateDependencies(&report); err != nil {
		return DependencyReport{}, err
	}
	// Use only short labels. Type.String alone can leak anonymous struct tags
	// and generic arguments, and distinct packages often both declare api.Service.
	labels := map[reflect.Type]string{}
	counts := map[string]int{}
	for i, d := range a.reg.needs {
		t := d.key.typ
		if _, ok := labels[t]; !ok {
			base := serviceBase(t)
			label := base.Kind().String()
			if base.Name() != "" {
				label, _, _ = strings.Cut(t.String(), "[")
			}
			counts[label]++
			labels[t] = label
			if counts[label] > 1 {
				labels[t] = fmt.Sprintf("%s#%d", label, counts[label])
			}
		}
		report.Bindings[i].Service = labels[t]
	}
	return report, nil
}

func serviceBase(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer && t.Name() == "" {
		t = t.Elem()
	}
	return t
}

// InspectingDependencies tells a declaration-only module to leave external
// registration targets (for example a host-owned RPC mux) untouched.
func (r *Registry) InspectingDependencies() bool { return r.inspectRuntime != nil }

func (report *DependencyReport) record(d requirement, local *binding, remote bool) {
	row := DependencyBinding{Consumer: d.module, Name: d.key.name, Optional: d.optional}
	switch {
	case local != nil:
		row.Status = "local_pending"
		row.Provider = local.module
	case remote:
		row.Status = "remote_pending"
	case d.optional:
		row.Status = "optional_absent"
	default:
		row.Status = "missing"
	}
	report.Bindings = append(report.Bindings, row)
}
