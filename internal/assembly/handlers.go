package assembly

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
)

const embeddedTargetFile = "appkit_target.gen.go"

// SurfaceOperations can select domains declared by HTTP bindings, exposure
// or an explicit protocol on this surface. That wraps the entire listener,
// including all local routes, in the process-wide middleware chain.
func (m model) mayShareTargetChain(t manifest.Target, surface string) bool {
	if surface == "" || t.HTTP != "" || len(t.Exposure)+len(m.Project.Exposure) > 0 {
		return true
	}
	for _, h := range t.Handlers {
		if h.Surface == surface && slices.ContainsFunc(m.packages.adapters[h.Adapter].Routes, func(r gen.HTTPRoute) bool { return r.Expose != "" }) {
			return true
		}
	}
	return false
}

// A package supplies exactly one Handler. Domain protocols in the same
// declaration already belong to the original domain module.
func (m model) handlerProblems() []Problem {
	var problems []Problem
	selected := map[string]bool{}
	for _, target := range m.Targets {
		// Presets replace the selected handlers, not the process-wide
		// checks. Also check listeners that can inherit the root chain.
		checkMiddleware := func(t manifest.Target, where string) {
			for _, h := range t.Handlers {
				if !m.mayShareTargetChain(t, h.Surface) {
					continue
				}
				for _, r := range m.packages.adapters[h.Adapter].Routes {
					for _, mw := range r.Middleware {
						if slices.Contains(target.Middleware, mw) {
							reason := fmt.Sprintf("middleware %s already declared on target %s%s", mw, target.Name, where)
							if h.Surface != "" {
								reason += fmt.Sprintf(". SurfaceOperations can apply it to all handlers on %q", h.Surface)
							}
							problems = append(problems, Problem{r.Source, r.Line, reason})
						}
					}
				}
			}
		}
		if len(target.Middleware) > 0 {
			checkMiddleware(target, "")
			view := m
			view.Target = target
			presets := view.ExposurePresets()
			for _, role := range slices.Sorted(maps.Keys(presets)) {
				child := presets[role].Target
				checkMiddleware(child, fmt.Sprintf(" (preset %s selects %s)", role, child.Name))
			}
		}
		muxes := map[string]*http.ServeMux{"": http.NewServeMux()}
		for _, r := range m.packages.httpSets[target.Name].Routes {
			if err := r.CheckPattern(muxes[""]); err != nil {
				problems = append(problems, Problem{r.Source, r.Line, err.Error()})
			}
		}
		for _, h := range target.Handlers {
			set, ok := m.packages.adapters[h.Adapter]
			if !ok {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("target %s: missing http/*.appkit for adapter %q", target.Name, h.Adapter)})
				continue
			}
			selected[h.Adapter] = true
			if set.LocalHandlers() != (h.Module != "") {
				problems = append(problems, Problem{declaration, 1, fmt.Sprintf("target %s: set handlers.module only for local handlers of %q", target.Name, h.Adapter)})
			}
			if muxes[h.Surface] == nil {
				muxes[h.Surface] = http.NewServeMux()
			}
			for _, r := range set.Routes {
				if err := r.CheckPattern(muxes[h.Surface]); err != nil {
					problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("target %s surface %q: %s", target.Name, h.Surface, err)})
				}
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(m.packages.adapters)) {
		set := m.packages.adapters[key]
		r := set.Routes[0]
		if !selected[key] {
			problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("请在 .appkit.yml 对应目标的 handlers 中选择 %q，声明所属模块和监听面后执行 appkit gen app", key)})
		} else if set.LocalHandlers() && set.Constructor == nil {
			problems = append(problems, Problem{r.Source, r.Line, fmt.Sprintf("请在 %s 提供 func NewHandler(deps...) *Handler 或 (*Handler, error)，再执行 appkit gen app", key)})
		}
	}
	return problems
}

// handlerPlan is the target-specific projection of the resolved HTTP sets.
// Owner order follows the enabled appkit modules. Within one owner keep the
// declared handler order and, within one handler, the original DSL order.
type handlerPlan struct {
	Role      string
	Owners    map[string][]handlerPackage
	Protocols []handlerPackage
}
type handlerPackage struct {
	manifest.Handler
	Prefix string
	Routes []gen.HTTPRoute
}
type handlerPlans struct {
	Imports          map[string]string
	Local, Protocols bool
	Plans            []handlerPlan
}

func (m model) HandlerPlans() handlerPlans {
	all := handlerPlans{Imports: map[string]string{}}
	presets := m.ExposurePresets()
	roles := slices.Sorted(maps.Keys(presets))
	for _, role := range append(roles, "") {
		t := m.Target
		if role != "" {
			t = presets[role].Target
		}
		plan := handlerPlan{Role: role, Owners: map[string][]handlerPackage{}}
		for _, h := range t.Handlers {
			set := m.packages.adapters[h.Adapter]
			pkg := handlerPackage{Handler: h}
			for _, r := range set.Routes {
				if r.Expose != "" {
					pkg.Routes = append(pkg.Routes, r)
				}
			}
			if len(pkg.Routes) > 0 {
				plan.Protocols = append(plan.Protocols, pkg)
				all.Protocols = true
			}
			if !set.LocalHandlers() {
				continue
			}
			if h.Adapter != "cmd/"+m.Target.Name && h.Adapter != m.Target.Assembly {
				imp := m.Module + "/" + h.Adapter
				if all.Imports[imp] == "" {
					all.Imports[imp] = "httpAdapter" + strconv.Itoa(len(all.Imports))
				}
				pkg.Prefix = all.Imports[imp] + "."
			}
			plan.Owners[h.Module] = append(plan.Owners[h.Module], pkg)
			all.Local = true
		}
		all.Plans = append(all.Plans, plan)
	}
	return all
}

func (m model) handlerAccess(report *Report) {
	for _, target := range m.Targets {
		if target.Assembly != "" {
			report.Access["HTTP "+target.Name+" assembly"] = RouteAccess{Policy: target.Assembly}
		}
		for i, h := range target.Handlers {
			report.Access[fmt.Sprintf("HTTP %s handler %d %s", target.Name, i, h.Adapter)] = RouteAccess{Policy: fmt.Sprintf("module=%q surface=%q", h.Module, h.Surface)}
		}
	}
}

func generatedRegistration(name string) bool {
	return name == "AppKitRegisterHTTP" || name == "RegisterRoutes" || strings.HasPrefix(name, "mount") && strings.HasSuffix(name, "HTTP") && len(name) > len("mountHTTP")
}
